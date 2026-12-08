package dns

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fastRetry keeps the production retry counts with millisecond waits.
var fastRetry = retryPolicy{
	maxWrites:    defaultRetryPolicy.maxWrites,
	backoffBase:  time.Millisecond,
	backoffMax:   4 * time.Millisecond,
	pollInterval: time.Millisecond,
}

const testFQDN = "_acme-challenge.example.com."

// converge runs the lifecycle directly against api, with a bounded context.
func converge(t *testing.T, api dnsAPI, change txtChange) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return fastRetry.converge(ctx, api, "zone-1", testFQDN, 120, change)
}

func mustEqual(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("values = %q, want %q", got, want)
	}
}

func TestPresentCreatesWithTTL(t *testing.T) {
	api := newFakeDNS("example.com.")
	if err := converge(t, api, addTXT("k1")); err != nil {
		t.Fatal(err)
	}
	mustEqual(t, api.values(testFQDN), `"k1"`)
	if api.ttls[testFQDN] != 120 {
		t.Errorf("TTL = %d, want 120", api.ttls[testFQDN])
	}
	if n := api.writes(); n != 1 {
		t.Errorf("writes = %d, want 1", n)
	}
}

func TestPresentKeepsUnrelatedValues(t *testing.T) {
	api := newFakeDNS("example.com.")
	api.set(testFQDN, "ACTIVE", `"v=spf1 -all"`, `"other-token"`)

	if err := converge(t, api, addTXT("k1")); err != nil {
		t.Fatal(err)
	}
	mustEqual(t, api.values(testFQDN), `"v=spf1 -all"`, `"other-token"`, `"k1"`)
	if api.countCalls("CreateTXT") != 0 || api.countCalls("UpdateTXT") != 1 {
		t.Fatalf("want exactly one update, calls: %q", api.calls)
	}
}

func TestPresentIsIdempotent(t *testing.T) {
	api := newFakeDNS("example.com.")
	// The value is already there, stored with or without quotes.
	for _, stored := range []string{`"k1"`, "k1", ` "k1" `} {
		api.set(testFQDN, "ACTIVE", `"other"`, stored)
		if err := converge(t, api, addTXT("k1")); err != nil {
			t.Fatal(err)
		}
		mustEqual(t, api.values(testFQDN), `"other"`, stored)
	}
	if n := api.writes(); n != 0 {
		t.Fatalf("an existing value must not be written again, writes = %d", n)
	}
}

func TestMultipleChallengeValues(t *testing.T) {
	// A wildcard and an apex name share one recordset: two values.
	api := newFakeDNS("example.com.")
	for _, k := range []string{"k1", "k2", "k1"} {
		if err := converge(t, api, addTXT(k)); err != nil {
			t.Fatal(err)
		}
	}
	mustEqual(t, api.values(testFQDN), `"k1"`, `"k2"`)

	// Clean up one of two values: the other stays.
	if err := converge(t, api, removeTXT("k1")); err != nil {
		t.Fatal(err)
	}
	mustEqual(t, api.values(testFQDN), `"k2"`)
	if api.countCalls("DeleteRecordSet") != 0 {
		t.Fatal("the recordset must not be deleted while a value remains")
	}

	// Repeated cleanup is a no-op.
	writes := api.writes()
	if err := converge(t, api, removeTXT("k1")); err != nil {
		t.Fatal(err)
	}
	if api.writes() != writes {
		t.Fatal("a repeated cleanup must not write")
	}

	// The last value: the recordset is deleted.
	if err := converge(t, api, removeTXT("k2")); err != nil {
		t.Fatal(err)
	}
	if v := api.values(testFQDN); v != nil {
		t.Fatalf("recordset still exists with %q", v)
	}
	if api.countCalls("DeleteRecordSet") != 1 {
		t.Fatalf("want one delete, calls: %q", api.calls)
	}
}

func TestCleanUpKeepsUnrelatedValues(t *testing.T) {
	api := newFakeDNS("example.com.")
	api.set(testFQDN, "ACTIVE", `"v=spf1 -all"`, "k1", `"k1"`, `"other-token"`)

	if err := converge(t, api, removeTXT("k1")); err != nil {
		t.Fatal(err)
	}
	// Every copy of the key goes; the other values are kept verbatim.
	mustEqual(t, api.values(testFQDN), `"v=spf1 -all"`, `"other-token"`)
}

func TestCleanUpAbsentIsNoOp(t *testing.T) {
	api := newFakeDNS("example.com.")
	if err := converge(t, api, removeTXT("k1")); err != nil {
		t.Fatal(err)
	}
	api.set(testFQDN, "ACTIVE", `"other"`)
	if err := converge(t, api, removeTXT("k1")); err != nil {
		t.Fatal(err)
	}
	mustEqual(t, api.values(testFQDN), `"other"`)
	if n := api.writes(); n != 0 {
		t.Fatalf("writes = %d, want 0", n)
	}
}

func TestWaitsWhileRecordSetIsPending(t *testing.T) {
	api := newFakeDNS("example.com.")
	api.set(testFQDN, "PENDING_UPDATE", `"other"`)
	var reads atomic.Int32
	api.hook = func(call string) error {
		if strings.HasPrefix(call, "GetTXT") && reads.Add(1) == 3 {
			api.set(testFQDN, "ACTIVE", `"other"`)
		}
		if strings.HasPrefix(call, "UpdateTXT") && reads.Load() < 3 {
			return errors.New("wrote while PENDING_UPDATE")
		}
		return nil
	}
	if err := converge(t, api, addTXT("k1")); err != nil {
		t.Fatal(err)
	}
	mustEqual(t, api.values(testFQDN), `"other"`, `"k1"`)
}

func TestPresentWaitsForPendingDelete(t *testing.T) {
	// The key is still listed, but the recordset is being deleted: Present
	// must not count that as done.
	api := newFakeDNS("example.com.")
	api.set(testFQDN, "PENDING_DELETE", `"k1"`)
	var reads atomic.Int32
	api.hook = func(call string) error {
		if strings.HasPrefix(call, "GetTXT") && reads.Add(1) == 3 {
			_ = api.DeleteRecordSet("zone-1", "rs-1")
		}
		return nil
	}
	if err := converge(t, api, addTXT("k1")); err != nil {
		t.Fatal(err)
	}
	mustEqual(t, api.values(testFQDN), `"k1"`)
	if api.countCalls("CreateTXT") != 1 {
		t.Fatalf("want the recordset created again, calls: %q", api.calls)
	}
}

func TestCleanUpOfPendingDeleteIsDone(t *testing.T) {
	api := newFakeDNS("example.com.")
	api.set(testFQDN, "PENDING_DELETE", `"k1"`)
	if err := converge(t, api, removeTXT("k1")); err != nil {
		t.Fatal(err)
	}
	if n := api.countCalls("GetTXT"); n != 1 || api.writes() != 0 {
		t.Fatalf("want one read and no write, calls: %q", api.calls)
	}
}

func TestWritesDuringPendingAfterOwnWriteAreVerified(t *testing.T) {
	// After our write, reads report PENDING_UPDATE. The new values are
	// visible, so the operation is done without waiting for ACTIVE.
	api := newFakeDNS("example.com.")
	api.pendingReads = 100
	api.set(testFQDN, "ACTIVE", `"other"`)
	if err := converge(t, api, addTXT("k1")); err != nil {
		t.Fatal(err)
	}
	if n := api.countCalls("GetTXT"); n != 2 {
		t.Fatalf("want one read before and one after the write, got %d", n)
	}
}

func TestPendingTimesOut(t *testing.T) {
	api := newFakeDNS("example.com.")
	api.set(testFQDN, "PENDING_UPDATE", `"other"`)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	err := fastRetry.converge(ctx, api, "zone-1", testFQDN, 0, addTXT("k1"))
	if err == nil || !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "PENDING_UPDATE") {
		t.Fatalf("converge() = %v, want a deadline error naming the PENDING state", err)
	}
	if !errors.Is(err, errTransient) {
		t.Errorf("a pending timeout must be transient: %v", err)
	}
	if api.writes() != 0 {
		t.Fatal("no write may be sent while PENDING")
	}
}

func TestRetriesTransientErrors(t *testing.T) {
	for _, call := range []string{"GetTXT", "CreateTXT", "UpdateTXT", "DeleteRecordSet"} {
		t.Run(call, func(t *testing.T) {
			api := newFakeDNS("example.com.")
			change := addTXT("k1")
			switch call {
			case "UpdateTXT":
				api.set(testFQDN, "ACTIVE", `"other"`)
			case "DeleteRecordSet":
				api.set(testFQDN, "ACTIVE", `"k1"`)
				change = removeTXT("k1")
			}
			var failed atomic.Int32
			api.hook = func(c string) error {
				if strings.HasPrefix(c, call) && failed.Add(1) <= 2 {
					return fmt.Errorf("HTTP 503: %w", errTransient)
				}
				return nil
			}
			if err := converge(t, api, change); err != nil {
				t.Fatal(err)
			}
			if failed.Load() < 3 {
				t.Fatalf("%s was not retried", call)
			}
		})
	}
}

func TestConcurrentCreateConflict(t *testing.T) {
	// Another writer creates the recordset between our read and our create.
	api := newFakeDNS("example.com.")
	var once sync.Once
	api.hook = func(call string) error {
		if strings.HasPrefix(call, "CreateTXT") {
			once.Do(func() { api.set(testFQDN, "ACTIVE", `"theirs"`) })
		}
		return nil
	}
	if err := converge(t, api, addTXT("k1")); err != nil {
		t.Fatal(err)
	}
	mustEqual(t, api.values(testFQDN), `"theirs"`, `"k1"`)
}

func TestConcurrentDelete(t *testing.T) {
	t.Run("update of a deleted recordset recreates it", func(t *testing.T) {
		api := newFakeDNS("example.com.")
		api.set(testFQDN, "ACTIVE", `"theirs"`)
		var once sync.Once
		api.hook = func(call string) error {
			if strings.HasPrefix(call, "UpdateTXT") {
				once.Do(func() { _ = api.DeleteRecordSet("zone-1", "rs-1") })
			}
			return nil
		}
		if err := converge(t, api, addTXT("k1")); err != nil {
			t.Fatal(err)
		}
		mustEqual(t, api.values(testFQDN), `"k1"`)
	})

	t.Run("delete of a deleted recordset succeeds", func(t *testing.T) {
		api := newFakeDNS("example.com.")
		api.set(testFQDN, "ACTIVE", `"k1"`)
		var once sync.Once
		api.hook = func(call string) error {
			if strings.HasPrefix(call, "DeleteRecordSet") {
				once.Do(func() { api.mu.Lock(); delete(api.records, testFQDN); api.mu.Unlock() })
			}
			return nil
		}
		if err := converge(t, api, removeTXT("k1")); err != nil {
			t.Fatal(err)
		}
	})
}

func TestLostWriteIsWrittenAgain(t *testing.T) {
	// Another writer replaces the values right after our update (a lost
	// update: OTC has no optimistic locking). The re-read notices it, and the
	// next write keeps the other writer's value and adds ours again.
	api := newFakeDNS("example.com.")
	api.set(testFQDN, "ACTIVE", `"old"`)
	var once sync.Once
	api.afterWrite = func(f *fakeDNS) {
		once.Do(func() { f.setLocked(testFQDN, "ACTIVE", `"old"`, `"theirs"`) })
	}
	if err := converge(t, api, addTXT("k1")); err != nil {
		t.Fatal(err)
	}
	mustEqual(t, api.values(testFQDN), `"old"`, `"theirs"`, `"k1"`)
	if n := api.countCalls("UpdateTXT"); n != 2 {
		t.Fatalf("updates = %d, want 2", n)
	}
}

func TestGivesUpAfterMaxWrites(t *testing.T) {
	api := newFakeDNS("example.com.")
	api.set(testFQDN, "ACTIVE", `"old"`)
	api.afterWrite = func(f *fakeDNS) { f.setLocked(testFQDN, "ACTIVE", `"old"`) }

	err := converge(t, api, addTXT("k1"))
	if !errors.Is(err, errConflict) || !strings.Contains(err.Error(), "after 5 writes") {
		t.Fatalf("converge() = %v, want a conflict after 5 writes", err)
	}
	if n := api.writes(); n != fastRetry.maxWrites {
		t.Fatalf("writes = %d, want %d", n, fastRetry.maxWrites)
	}
}

func TestNonRetryableErrorsStopAtOnce(t *testing.T) {
	for name, err := range map[string]error{
		"auth":    fmt.Errorf("HTTP 403: %w", errAuth),
		"invalid": errors.New("HTTP 400: DNS.0308 invalid record"),
	} {
		t.Run(name, func(t *testing.T) {
			api := newFakeDNS("example.com.")
			api.set(testFQDN, "ACTIVE", `"other"`)
			api.hook = func(call string) error {
				if strings.HasPrefix(call, "UpdateTXT") {
					return err
				}
				return nil
			}
			if got := converge(t, api, addTXT("k1")); got == nil || got.Error() != err.Error() {
				t.Fatalf("converge() = %v, want %v", got, err)
			}
			if n := api.writes(); n != 1 {
				t.Fatalf("writes = %d, want 1", n)
			}
		})
	}

	api := newFakeDNS("example.com.")
	api.failWith = fmt.Errorf("HTTP 401: %w", errAuth)
	if err := converge(t, api, addTXT("k1")); !errors.Is(err, errAuth) || api.countCalls("GetTXT") != 1 {
		t.Fatalf("a read auth error must stop at once: %v, calls %q", err, api.calls)
	}
}

// Concurrent Present and CleanUp of many keys on the same name, through the
// solver: every Present must be visible and every CleanUp must remove only
// its own value. Run with -race.
func TestConcurrentPresentAndCleanUp(t *testing.T) {
	api := newFakeDNS("example.com.")
	api.set(testFQDN, "ACTIVE", `"unrelated"`)
	s, _ := newTestSolver(t, &recordingFactory{api: api})

	const n = 20
	key := func(i int) string { return fmt.Sprintf("key-%02d", i) }

	var wg sync.WaitGroup
	errs := make(chan error, 2*n)
	for i := range n {
		wg.Go(func() { errs <- s.Present(challenge("cert-manager", "creds", key(i))) })
	}
	wg.Wait()
	for i := range n {
		if i%2 == 0 {
			wg.Go(func() { errs <- s.CleanUp(challenge("cert-manager", "creds", key(i))) })
		} else {
			wg.Go(func() { errs <- s.Present(challenge("cert-manager", "creds", key(i))) })
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}

	got := api.values(testFQDN)
	slices.Sort(got)
	want := []string{`"unrelated"`}
	for i := 1; i < n; i += 2 {
		want = append(want, quoteTXT(key(i)))
	}
	slices.Sort(want)
	mustEqual(t, got, want...)

	if size := s.locks.size(); size != 0 {
		t.Fatalf("%d locks left after all operations", size)
	}
}

// Without the per-name lock, interleaved read-modify-write cycles lose
// values. This shows the fake can lose updates, so the test above means
// something.
func TestFakeLosesUpdatesWithoutLock(t *testing.T) {
	api := newFakeDNS("example.com.")
	api.set(testFQDN, "ACTIVE", `"base"`)
	rs, _ := api.GetTXT("zone-1", testFQDN)
	// Two writers read the same state, then both write.
	_ = api.UpdateTXT("zone-1", rs.ID, testFQDN, append(slices.Clone(rs.Records), `"a"`))
	_ = api.UpdateTXT("zone-1", rs.ID, testFQDN, append(slices.Clone(rs.Records), `"b"`))
	mustEqual(t, api.values(testFQDN), `"base"`, `"b"`)
}

func TestKeyedMutex(t *testing.T) {
	var k keyedMutex
	unlock, err := k.lock(context.Background(), "a")
	if err != nil {
		t.Fatal(err)
	}

	// Another key is independent.
	unlockB, err := k.lock(context.Background(), "b")
	if err != nil {
		t.Fatal(err)
	}
	unlockB()

	// The same key waits, and gives up when its context ends.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := k.lock(ctx, "a"); !errors.Is(err, errTransient) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("lock() = %v, want a transient deadline error", err)
	}

	acquired := make(chan func())
	go func() {
		u, err := k.lock(context.Background(), "a")
		if err != nil {
			t.Error(err)
		}
		acquired <- u
	}()
	select {
	case <-acquired:
		t.Fatal("lock acquired while held")
	case <-time.After(20 * time.Millisecond):
	}
	unlock()
	(<-acquired)()

	if k.size() != 0 {
		t.Fatalf("size() = %d, want 0", k.size())
	}
}

func TestBackoff(t *testing.T) {
	p := retryPolicy{backoffBase: 100 * time.Millisecond, backoffMax: time.Second}
	for n, want := range map[int]time.Duration{1: 100, 2: 200, 3: 400, 4: 800, 5: 1000, 64: 1000} {
		want *= time.Millisecond
		for range 50 {
			if d := p.backoff(n); d < want/2 || d > want {
				t.Fatalf("backoff(%d) = %v, want in [%v, %v]", n, d, want/2, want)
			}
		}
	}
}

func TestTXTComparison(t *testing.T) {
	for _, tt := range []struct {
		a, b string
		same bool
	}{
		{`"abc"`, "abc", true},
		{" \"abc\" ", `"abc"`, true},
		{`"a\"b"`, `a"b`, true},
		{`"abc"`, `"abcd"`, false},
		{`"abc"`, `"ABC"`, false},
		{`""`, "", true},
	} {
		if got := sameTXT(tt.a, tt.b); got != tt.same {
			t.Errorf("sameTXT(%q, %q) = %v, want %v", tt.a, tt.b, got, tt.same)
		}
	}
}
