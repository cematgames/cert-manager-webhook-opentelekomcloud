package dns

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"k8s.io/klog/v2"
)

// TXT record lifecycle.
//
// OTC stores all TXT values of a name in one recordset, a PUT replaces the
// whole value list, and there is no optimistic locking. Present therefore
// adds its value to the existing ones, and CleanUp removes only its own value
// and deletes the recordset only when no value is left.
//
// Operations on the same recordset are serialised inside this process by a
// per-(zone, name) lock. Writes from other processes (another replica, the
// console, Terraform) can still interleave. After every write the recordset
// is read again and the change is written again if it was lost, a bounded
// number of times. This narrows the race but cannot remove it (decision D1).

const (
	statusPendingDelete = "PENDING_DELETE"
)

// retryPolicy bounds how often and how fast an operation retries.
type retryPolicy struct {
	// maxWrites is the most write requests (create, update, delete) one
	// operation sends, retries included.
	maxWrites int
	// backoffBase and backoffMax bound the jittered exponential backoff
	// after a failed request or a lost write.
	backoffBase time.Duration
	backoffMax  time.Duration
	// pollInterval is the wait between reads while the recordset is in a
	// PENDING_* state, in which OTC rejects writes.
	pollInterval time.Duration
}

var defaultRetryPolicy = retryPolicy{
	maxWrites:    5,
	backoffBase:  500 * time.Millisecond,
	backoffMax:   4 * time.Second,
	pollInterval: time.Second,
}

// backoff returns the wait before retry n (n >= 1): a random duration in
// [d/2, d], where d = backoffBase * 2^(n-1), capped at backoffMax.
func (p retryPolicy) backoff(n int) time.Duration {
	d := p.backoffMax
	if n < 32 {
		d = min(p.backoffBase<<(n-1), p.backoffMax)
	}
	if d <= 1 {
		return d
	}
	// Jitter only spreads out retries; it needs no secure randomness.
	return d/2 + rand.N(d/2+1) //nolint:gosec // G404: jitter, not a secret
}

// txtChange computes the values a TXT recordset should have, from its
// current values (nil when it does not exist). It returns done when the
// recordset already is in the intended state. Otherwise want is the new
// value list, and an empty want means the recordset must be deleted.
type txtChange func(current []string) (want []string, done bool)

// addTXT adds key to the values and keeps every other value.
func addTXT(key string) txtChange {
	return func(current []string) ([]string, bool) {
		if containsTXT(current, key) {
			return nil, true
		}
		return append(slices.Clone(current), quoteTXT(key)), false
	}
}

// removeTXT removes key from the values and keeps every other value.
func removeTXT(key string) txtChange {
	return func(current []string) ([]string, bool) {
		if !containsTXT(current, key) {
			return nil, true
		}
		return slices.DeleteFunc(slices.Clone(current), func(v string) bool { return sameTXT(v, key) }), false
	}
}

// changeTXT brings the TXT recordset fqdn in zoneID into the state that
// change describes, and verifies it by reading it back. ttl applies only when
// the recordset is created.
func (s *OpenTelekomCloudDNSProviderSolver) changeTXT(ctx context.Context, api dnsAPI, zoneID, fqdn string, ttl int, change txtChange) error {
	unlock, err := s.locks.lock(ctx, zoneID+" "+normalizeFQDN(fqdn))
	if err != nil {
		return err
	}
	defer unlock()
	klog.FromContext(ctx).V(4).Info("acquired recordset lock")
	return s.retry.converge(ctx, api, zoneID, fqdn, ttl, change)
}

// converge reads the recordset, writes the change if it is not applied yet,
// and repeats until a read shows the intended state. It retries transient
// errors, conflicts and lost writes with backoff, waits while the recordset is
// PENDING_*, and stops after maxWrites writes or when ctx ends.
func (p retryPolicy) converge(ctx context.Context, api dnsAPI, zoneID, fqdn string, ttl int, change txtChange) error {
	logger := klog.FromContext(ctx)
	var (
		writes   int
		failures int   // failed attempts since the last successful write, for backoff
		lastErr  error // why the last attempt did not reach the intended state
		wrote    bool  // the previous iteration wrote successfully
	)
	wait := func(d time.Duration) error {
		if err := sleep(ctx, d); err != nil {
			if lastErr != nil {
				return fmt.Errorf("giving up on %s: %w; last error: %w", fqdn, err, lastErr)
			}
			return fmt.Errorf("giving up on %s: %w", fqdn, err)
		}
		return nil
	}

	for {
		rs, err := api.GetTXT(zoneID, fqdn)
		if err != nil {
			if !errors.Is(err, errTransient) {
				return err
			}
			lastErr, wrote = err, false
			failures++
			logger.V(4).Info("retrying after a transient read error", "attempt", failures, "err", err)
			if err := wait(p.backoff(failures)); err != nil {
				return err
			}
			continue
		}

		// A recordset that is being deleted counts as absent. If that is not
		// the intended state, wait: OTC rejects writes to it until the
		// deletion completes, and a create fails while the name exists.
		deleting := rs != nil && strings.EqualFold(rs.Status, statusPendingDelete)
		var current []string
		if rs != nil && !deleting {
			current = rs.Records
		}
		want, done := change(current)
		if done {
			logger.V(2).Info("TXT recordset is in the intended state", "writes", writes, "values", len(current))
			return nil
		}
		if deleting {
			lastErr = fmt.Errorf("TXT recordset %s is %s: %w", fqdn, rs.Status, errTransient)
			wrote = false
			logger.V(4).Info("waiting for recordset deletion to complete", "recordSetID", rs.ID, "status", rs.Status)
			if err := wait(p.pollInterval); err != nil {
				return err
			}
			continue
		}

		if wrote {
			// Our last write was accepted but is not visible: another writer
			// replaced the values in between. Back off and write again.
			lastErr = fmt.Errorf("TXT recordset %s changed concurrently, write was lost: %w", fqdn, errConflict)
			failures++
			logger.V(2).Info("write was lost, retrying", "attempt", failures)
			if err := wait(p.backoff(failures)); err != nil {
				return err
			}
			wrote = false
			continue
		}

		if rs != nil && isPending(rs.Status) {
			lastErr = fmt.Errorf("TXT recordset %s is %s: %w", fqdn, rs.Status, errTransient)
			logger.V(4).Info("waiting for recordset to become ACTIVE", "recordSetID", rs.ID, "status", rs.Status)
			if err := wait(p.pollInterval); err != nil {
				return err
			}
			continue
		}

		if writes >= p.maxWrites {
			return fmt.Errorf("TXT recordset %s is not in the intended state after %d writes: %w", fqdn, writes, lastErr)
		}
		writes++
		err = writeTXT(logger, api, zoneID, fqdn, ttl, rs, want)
		if err == nil {
			wrote, failures = true, 0
			continue
		}
		if !errors.Is(err, errTransient) && !errors.Is(err, errConflict) && !errors.Is(err, errNotFound) {
			return err
		}
		// errConflict: created concurrently. errNotFound: deleted
		// concurrently. Both are resolved by reading again.
		lastErr = err
		failures++
		logger.V(2).Info("retrying after a failed write", "attempt", failures, "err", err)
		if err := wait(p.backoff(failures)); err != nil {
			return err
		}
	}
}

// writeTXT sends the one request that turns rs into want.
func writeTXT(logger klog.Logger, api dnsAPI, zoneID, fqdn string, ttl int, rs *recordSet, want []string) error {
	switch {
	case rs == nil:
		logger.V(2).Info("creating TXT recordset", "values", len(want), "ttl", ttl)
		return api.CreateTXT(zoneID, fqdn, want, ttl)
	case len(want) == 0:
		logger.V(2).Info("deleting TXT recordset", "recordSetID", rs.ID)
		return api.DeleteRecordSet(zoneID, rs.ID)
	default:
		logger.V(2).Info("updating TXT recordset", "recordSetID", rs.ID, "values", len(want), "previousValues", len(rs.Records))
		return api.UpdateTXT(zoneID, rs.ID, rs.Name, want)
	}
}

func isPending(status string) bool {
	return strings.HasPrefix(strings.ToUpper(status), "PENDING")
}

// sleep waits for d or until ctx ends.
func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

// quoteTXT returns value as a quoted TXT string, as OTC expects.
func quoteTXT(value string) string {
	if len(value) >= 2 && strings.HasPrefix(value, `"`) && strings.HasSuffix(value, `"`) {
		return value
	}
	return strconv.Quote(value)
}

// unquoteTXT returns the content of a TXT value, without the surrounding
// quotes that OTC stores.
func unquoteTXT(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= 2 && strings.HasPrefix(value, `"`) && strings.HasSuffix(value, `"`) {
		if s, err := strconv.Unquote(value); err == nil {
			return s
		}
		return value[1 : len(value)-1]
	}
	return value
}

// sameTXT reports whether two TXT values are equal, ignoring quoting.
func sameTXT(a, b string) bool {
	return unquoteTXT(a) == unquoteTXT(b)
}

func containsTXT(values []string, key string) bool {
	return slices.ContainsFunc(values, func(v string) bool { return sameTXT(v, key) })
}

// keyedMutex is a set of mutexes, one per key, that are created on demand
// and removed when no longer used. Waiting for a lock respects ctx.
type keyedMutex struct {
	mu    sync.Mutex
	locks map[string]*keyedLock
}

type keyedLock struct {
	ch   chan struct{} // holds a token while locked
	refs int           // holders and waiters; guarded by keyedMutex.mu
}

// lock acquires the lock for key. It returns the unlock function, or an
// error if ctx ends first.
func (k *keyedMutex) lock(ctx context.Context, key string) (func(), error) {
	k.mu.Lock()
	if k.locks == nil {
		k.locks = map[string]*keyedLock{}
	}
	l := k.locks[key]
	if l == nil {
		l = &keyedLock{ch: make(chan struct{}, 1)}
		k.locks[key] = l
	}
	l.refs++
	k.mu.Unlock()

	release := func() {
		k.mu.Lock()
		defer k.mu.Unlock()
		l.refs--
		if l.refs == 0 {
			delete(k.locks, key)
		}
	}

	select {
	case l.ch <- struct{}{}:
		return func() {
			<-l.ch
			release()
		}, nil
	case <-ctx.Done():
		release()
		return nil, fmt.Errorf("waiting for another operation on the same TXT recordset: %w: %w", errTransient, context.Cause(ctx))
	}
}

// size returns the number of keys in use. For tests.
func (k *keyedMutex) size() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.locks)
}
