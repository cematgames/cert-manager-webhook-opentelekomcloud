//go:build integration

// Integration tests against a real, disposable OTC DNS zone. They answer the
// open questions that need live OTC (nolint summary §7) and measure lost
// updates between two processes (decision D1).
//
// Run with `make test-integration TEST_ZONE_NAME=acme-test.example.com.`.
// Needs OS_ACCESS_KEY / OS_SECRET_KEY of the dedicated webhook IAM user.
// Optional: OS_REGION (default eu-de), OS_PROJECT_NAME, TEST_DNS_NAMESERVER
// (default ns1.open-telekom-cloud.com:53).
//
// Every test works on its own random name below the zone and deletes it
// afterwards. Results that are measurements, not pass/fail checks, are logged
// with a "RESULT" prefix.
package dns

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cert-manager/cert-manager/pkg/issuer/acme/dns/util"
	mdns "github.com/miekg/dns"
	"github.com/opentelekomcloud/gophertelekomcloud/openstack/dns/v2/recordsets"
)

type integrationEnv struct {
	cfg        OpenTelekomCloudDNSProviderConfig
	creds      credentials
	zone       string
	nameserver string
}

func loadIntegrationEnv(t *testing.T) integrationEnv {
	t.Helper()
	env := integrationEnv{
		creds: credentials{accessKey: os.Getenv("OS_ACCESS_KEY"), secretKey: os.Getenv("OS_SECRET_KEY")},
		zone:  os.Getenv("TEST_ZONE_NAME"),
		cfg: OpenTelekomCloudDNSProviderConfig{
			Region:      os.Getenv("OS_REGION"),
			ProjectName: strings.TrimSpace(os.Getenv("OS_PROJECT_NAME")),
			TTL:         DefaultTTL,
		},
		nameserver: os.Getenv("TEST_DNS_NAMESERVER"),
	}
	if env.creds.accessKey == "" || env.creds.secretKey == "" || env.zone == "" {
		t.Fatal("OS_ACCESS_KEY, OS_SECRET_KEY and TEST_ZONE_NAME must be set (disposable zone only)")
	}
	if env.cfg.Region == "" {
		env.cfg.Region = DefaultRegion
	}
	if env.nameserver == "" {
		env.nameserver = "ns1.open-telekom-cloud.com:53"
	}
	env.zone = normalizeFQDN(env.zone)
	return env
}

// api builds a client bound to ctx, as the solver does for one operation.
func (e integrationEnv) api(ctx context.Context, t *testing.T) (*otcDNS, zone) {
	t.Helper()
	api, err := newOTCDNSAPI(ctx, e.cfg, e.creds)
	if err != nil {
		t.Fatal(e.creds.redact(err))
	}
	z, err := api.FindPublicZone(e.zone)
	if err != nil {
		t.Fatal(e.creds.redact(err))
	}
	return api.(*otcDNS), z
}

// name returns a random, unused name below the zone and deletes its TXT
// recordset when the test ends.
func (e integrationEnv) name(t *testing.T, prefix string) string {
	t.Helper()
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	fqdn := fmt.Sprintf("_%s-%s.%s", prefix, hex.EncodeToString(b), e.zone)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		api, z := e.api(ctx, t)
		_ = util.WaitFor(time.Minute, 2*time.Second, func() (bool, error) {
			rs, err := api.GetTXT(z.ID, fqdn)
			if err != nil || rs == nil {
				return rs == nil, nil
			}
			if isPending(rs.Status) {
				return false, nil
			}
			err = api.DeleteRecordSet(z.ID, rs.ID)
			return err == nil || errors.Is(err, errNotFound), nil
		})
	})
	return fqdn
}

// waitActive polls until the recordset is ACTIVE or gone, and returns how long
// that took.
func waitActive(ctx context.Context, t *testing.T, api dnsAPI, zoneID, fqdn string) time.Duration {
	t.Helper()
	start := time.Now()
	for {
		rs, err := api.GetTXT(zoneID, fqdn)
		if err != nil {
			t.Fatal(err)
		}
		if rs == nil || strings.EqualFold(rs.Status, "ACTIVE") {
			return time.Since(start)
		}
		if err := sleep(ctx, time.Second); err != nil {
			t.Fatalf("recordset %s still %s: %v", fqdn, rs.Status, err)
		}
	}
}

// served returns the TXT values the nameserver serves for fqdn.
func (e integrationEnv) served(ctx context.Context, fqdn string) ([]string, error) {
	msg, err := util.DNSQuery(ctx, fqdn, mdns.TypeTXT, []string{e.nameserver}, false)
	if err != nil {
		return nil, err
	}
	var values []string
	for _, rr := range msg.Answer {
		if txt, ok := rr.(*mdns.TXT); ok {
			values = append(values, strings.Join(txt.Txt, ""))
		}
	}
	slices.Sort(values)
	return values, nil
}

// waitServed polls the nameserver until it serves exactly want, and returns
// how long that took.
func (e integrationEnv) waitServed(t *testing.T, fqdn string, want ...string) time.Duration {
	t.Helper()
	want = slices.Clone(want)
	slices.Sort(want)
	start := time.Now()
	var last []string
	err := util.WaitFor(3*time.Minute, 2*time.Second, func() (bool, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		got, err := e.served(ctx, fqdn)
		if err != nil {
			return false, nil
		}
		last = got
		return slices.Equal(got, want), nil
	})
	if err != nil {
		t.Fatalf("%s served %q, want %q: %v", e.nameserver, last, want, err)
	}
	return time.Since(start)
}

// opCtx is the budget of one production operation (Present or CleanUp).
func opCtx(t *testing.T) context.Context {
	return timeoutCtx(t, operationTimeout)
}

// testCtx is the budget of a test step that waits for OTC, longer than an
// operation.
func testCtx(t *testing.T) context.Context {
	return timeoutCtx(t, 3*time.Minute)
}

func timeoutCtx(t *testing.T, d time.Duration) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	t.Cleanup(cancel)
	return ctx
}

// The production path end to end: values are added and removed one by one,
// unrelated values stay, and the last value deletes the recordset. Logs how
// long PENDING_* lasts and how long the nameserver takes to serve a change.
func TestIntegrationLifecycle(t *testing.T) {
	env := loadIntegrationEnv(t)
	fqdn := env.name(t, "int-lifecycle")
	ctx := testCtx(t)
	api, z := env.api(ctx, t)

	step := func(change txtChange) {
		t.Helper()
		ctx := opCtx(t)
		api, _ := env.api(ctx, t)
		if err := defaultRetryPolicy.converge(ctx, api, z.ID, fqdn, env.cfg.TTL, change); err != nil {
			t.Fatal(env.creds.redact(err))
		}
	}

	step(addTXT("unrelated"))
	t.Logf("RESULT create: PENDING_CREATE -> ACTIVE took %v", waitActive(ctx, t, api, z.ID, fqdn))
	t.Logf("RESULT create: served after %v", env.waitServed(t, fqdn, "unrelated"))

	start := time.Now()
	step(addTXT("k1"))
	step(addTXT("k2"))
	t.Logf("RESULT two adds took %v", time.Since(start))
	step(addTXT("k1")) // idempotent
	t.Logf("RESULT update: served after %v", env.waitServed(t, fqdn, "unrelated", "k1", "k2"))

	step(removeTXT("k1"))
	step(removeTXT("k1")) // idempotent
	env.waitServed(t, fqdn, "unrelated", "k2")
	step(removeTXT("k2"))
	step(removeTXT("unrelated"))
	t.Logf("RESULT delete: served as absent after %v", env.waitServed(t, fqdn))

	rs, err := api.GetTXT(z.ID, fqdn)
	if err != nil {
		t.Fatal(err)
	}
	if rs != nil && !strings.EqualFold(rs.Status, statusPendingDelete) {
		t.Fatalf("recordset still exists: %+v", rs)
	}
}

// Open item: does OTC accept a PUT without name and type (the SDK's
// UpdateOpts)? Our adapter always sends them.
func TestIntegrationUpdateWithoutNameAndType(t *testing.T) {
	env := loadIntegrationEnv(t)
	fqdn := env.name(t, "int-put")
	ctx := testCtx(t)
	api, z := env.api(ctx, t)

	if err := api.CreateTXT(z.ID, fqdn, []string{`"a"`}, 300); err != nil {
		t.Fatal(err)
	}
	waitActive(ctx, t, api, z.ID, fqdn)
	rs, err := api.GetTXT(z.ID, fqdn)
	if err != nil || rs == nil {
		t.Fatal(rs, err)
	}

	_, err = recordsets.Update(api.client, z.ID, rs.ID, recordsets.UpdateOpts{Records: []string{`"a"`, `"b"`}}).Extract()
	t.Logf("RESULT PUT without name/type: err = %v", classify(err))

	waitActive(ctx, t, api, z.ID, fqdn)
	err = api.UpdateTXT(z.ID, rs.ID, rs.Name, []string{`"a"`, `"c"`})
	if err != nil {
		t.Fatalf("PUT with name/type (our adapter) failed: %v", err)
	}
}

// Open item: the minimum TTL OTC accepts for public zones.
func TestIntegrationTTL(t *testing.T) {
	env := loadIntegrationEnv(t)
	for _, ttl := range []int{1, 60, 299, 300} {
		fqdn := env.name(t, "int-ttl"+strconv.Itoa(ttl))
		ctx := opCtx(t)
		api, z := env.api(ctx, t)
		err := api.CreateTXT(z.ID, fqdn, []string{`"ttl"`}, ttl)
		t.Logf("RESULT create with ttl=%d: err = %v", ttl, err)
	}
}

// Open item: what does OTC return for a write while the recordset is
// PENDING_*, and how is it classified?
func TestIntegrationWriteWhilePending(t *testing.T) {
	env := loadIntegrationEnv(t)
	fqdn := env.name(t, "int-pending")
	ctx := testCtx(t)
	api, z := env.api(ctx, t)

	if err := api.CreateTXT(z.ID, fqdn, []string{`"a"`}, 300); err != nil {
		t.Fatal(err)
	}
	rs, err := api.GetTXT(z.ID, fqdn)
	if err != nil || rs == nil {
		t.Fatal(rs, err)
	}
	t.Logf("RESULT status right after create: %s", rs.Status)
	err = api.UpdateTXT(z.ID, rs.ID, rs.Name, []string{`"a"`, `"b"`})
	code, _ := httpStatus(err)
	sdkErr, _ := findSDKError(err)
	t.Logf("RESULT update during %s: status %d, code %q, transient=%v, conflict=%v, err=%v",
		rs.Status, code, dnsErrorCode(sdkErr.Body), errors.Is(err, errTransient), errors.Is(err, errConflict), err)

	err = api.CreateTXT(z.ID, fqdn, []string{`"dup"`}, 300)
	sdkErr, _ = findSDKError(err)
	t.Logf("RESULT duplicate create: code %q, conflict=%v, err=%v", dnsErrorCode(sdkErr.Body), errors.Is(err, errConflict), err)
	if err == nil {
		t.Error("a second create of the same name must fail")
	}
}

// Lost updates between two processes that write the same recordset without a
// shared lock (two replicas, or webhook + Terraform). Each worker adds its own
// values; afterwards the test counts the values that are missing. "naive" is
// one read and one write per value; "verified" is the production path
// (converge: read-after-write verification and retries). Informational: both
// lose values (a verified value can be overwritten later), which is why the
// chart requires exactly one replica (decision D1).
func TestIntegrationConcurrentProcesses(t *testing.T) {
	env := loadIntegrationEnv(t)
	const workers, values = 2, 8

	for _, mode := range []string{"naive", "verified"} {
		t.Run(mode, func(t *testing.T) {
			fqdn := env.name(t, "int-race-"+mode)
			startAt := time.Now().Add(3 * time.Second).UnixMilli()

			var wg sync.WaitGroup
			outputs := make([]string, workers)
			for w := range workers {
				wg.Go(func() {
					// Runs this test binary again, as the worker.
					cmd := exec.Command(os.Args[0], "-test.run=^TestIntegrationWorker$", "-test.v", "-test.timeout=10m") //nolint:gosec // G204: own test binary
					cmd.Env = append(os.Environ(),
						"INTEGRATION_WORKER=1",
						"WORKER_MODE="+mode,
						"WORKER_FQDN="+fqdn,
						fmt.Sprintf("WORKER_PREFIX=w%d-", w),
						"WORKER_VALUES="+strconv.Itoa(values),
						"WORKER_START_AT="+strconv.FormatInt(startAt, 10),
					)
					out, err := cmd.CombinedOutput()
					outputs[w] = fmt.Sprintf("worker %d (err=%v):\n%s", w, err, out)
				})
			}
			wg.Wait()
			for _, o := range outputs {
				t.Log(env.creds.redact(errors.New(o)))
			}

			ctx := testCtx(t)
			api, z := env.api(ctx, t)
			waitActive(ctx, t, api, z.ID, fqdn)
			rs, err := api.GetTXT(z.ID, fqdn)
			if err != nil {
				t.Fatal(err)
			}
			var stored []string
			if rs != nil {
				stored = rs.Records
			}
			missing := 0
			for w := range workers {
				for i := range values {
					if !containsTXT(stored, fmt.Sprintf("w%d-%d", w, i)) {
						missing++
					}
				}
			}
			t.Logf("RESULT %s: %d of %d values lost with %d concurrent processes", mode, missing, workers*values, workers)
		})
	}
}

// TestIntegrationWorker is one process of TestIntegrationConcurrentProcesses.
// It only runs when started by that test.
func TestIntegrationWorker(t *testing.T) {
	if os.Getenv("INTEGRATION_WORKER") != "1" {
		t.Skip("started by TestIntegrationConcurrentProcesses")
	}
	env := loadIntegrationEnv(t)
	fqdn := os.Getenv("WORKER_FQDN")
	prefix := os.Getenv("WORKER_PREFIX")
	n, _ := strconv.Atoi(os.Getenv("WORKER_VALUES"))
	startAt, _ := strconv.ParseInt(os.Getenv("WORKER_START_AT"), 10, 64)
	verified := os.Getenv("WORKER_MODE") == "verified"

	time.Sleep(time.Until(time.UnixMilli(startAt)))
	for i := range n {
		key := fmt.Sprintf("%s%d", prefix, i)
		ctx := opCtx(t)
		api, z := env.api(ctx, t)
		var err error
		if verified {
			err = defaultRetryPolicy.converge(ctx, api, z.ID, fqdn, 300, addTXT(key))
		} else {
			err = naiveAdd(ctx, api, z.ID, fqdn, key)
		}
		t.Logf("%s: err=%v", key, err)
	}
}

// naiveAdd is one read-modify-write without verification. It retries only
// requests that fail, as a simple client would.
func naiveAdd(ctx context.Context, api dnsAPI, zoneID, fqdn, key string) error {
	for {
		rs, err := api.GetTXT(zoneID, fqdn)
		if err == nil {
			if rs == nil {
				err = api.CreateTXT(zoneID, fqdn, []string{quoteTXT(key)}, 300)
			} else {
				err = api.UpdateTXT(zoneID, rs.ID, rs.Name, append(slices.Clone(rs.Records), quoteTXT(key)))
			}
		}
		if err == nil || (!errors.Is(err, errTransient) && !errors.Is(err, errConflict) && !errors.Is(err, errNotFound)) {
			return err
		}
		if err := sleep(ctx, 500*time.Millisecond); err != nil {
			return err
		}
	}
}
