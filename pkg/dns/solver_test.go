package dns

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cert-manager/cert-manager/pkg/acme/webhook/apis/acme/v1alpha1"
	extapi "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/klog/v2"
)

// fakeDNS is an in-memory dnsAPI with one public zone. Every call is atomic,
// like a single OTC request.
type fakeDNS struct {
	mu       sync.Mutex
	zoneName string
	records  map[string]*recordSet // by normalized fqdn
	ttls     map[string]int        // by normalized fqdn
	nextID   int
	calls    []string
	failWith error

	// hook, if set, runs before each call and can fail it. It runs without
	// f.mu held, so it may change f through its methods.
	hook func(call string) error
	// afterWrite, if set, runs after each successful write with f.mu held.
	// It simulates another writer.
	afterWrite func(f *fakeDNS)
	// pendingReads makes the next reads of a written recordset report
	// PENDING_UPDATE.
	pendingReads int
	pending      map[string]int // remaining pending reads by normalized fqdn
}

func newFakeDNS(zoneName string) *fakeDNS {
	return &fakeDNS{zoneName: zoneName, records: map[string]*recordSet{}}
}

func (f *fakeDNS) record(call string) error {
	f.mu.Lock()
	f.calls = append(f.calls, call)
	failWith, hook := f.failWith, f.hook
	f.mu.Unlock()
	if failWith != nil {
		return failWith
	}
	if hook != nil {
		return hook(call)
	}
	return nil
}

// set stores a recordset directly, as if another writer had created it.
func (f *fakeDNS) set(fqdn, status string, values ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.setLocked(fqdn, status, values...)
}

func (f *fakeDNS) setLocked(fqdn, status string, values ...string) {
	key := normalizeFQDN(fqdn)
	if rs, ok := f.records[key]; ok {
		rs.Records, rs.Status = slices.Clone(values), status
		return
	}
	f.nextID++
	f.records[key] = &recordSet{ID: fmt.Sprintf("rs-%d", f.nextID), Name: key, Status: status, Records: slices.Clone(values)}
}

// values returns the stored values of fqdn, or nil.
func (f *fakeDNS) values(fqdn string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if rs, ok := f.records[normalizeFQDN(fqdn)]; ok {
		return slices.Clone(rs.Records)
	}
	return nil
}

// countCalls returns how many calls start with prefix.
func (f *fakeDNS) countCalls(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func (f *fakeDNS) writes() int {
	return f.countCalls("CreateTXT") + f.countCalls("UpdateTXT") + f.countCalls("DeleteRecordSet")
}

func (f *fakeDNS) wrote(fqdn string) {
	if f.pendingReads > 0 {
		if f.pending == nil {
			f.pending = map[string]int{}
		}
		f.pending[normalizeFQDN(fqdn)] = f.pendingReads
	}
	if f.afterWrite != nil {
		f.afterWrite(f)
	}
}

func (f *fakeDNS) FindPublicZone(name string) (zone, error) {
	if err := f.record("FindPublicZone " + name); err != nil {
		return zone{}, err
	}
	if normalizeFQDN(name) != normalizeFQDN(f.zoneName) {
		return zone{}, fmt.Errorf("no public zone named %s: %w", name, errNotFound)
	}
	return zone{ID: "zone-1", Name: f.zoneName}, nil
}

func (f *fakeDNS) GetTXT(_, fqdn string) (*recordSet, error) {
	if err := f.record("GetTXT " + fqdn); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	key := normalizeFQDN(fqdn)
	rs, ok := f.records[key]
	if !ok {
		return nil, nil
	}
	cp := *rs
	cp.Records = slices.Clone(rs.Records)
	if f.pending[key] > 0 {
		f.pending[key]--
		cp.Status = "PENDING_UPDATE"
	}
	return &cp, nil
}

func (f *fakeDNS) CreateTXT(_, fqdn string, values []string, ttl int) error {
	if err := f.record("CreateTXT " + fqdn); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	key := normalizeFQDN(fqdn)
	if _, ok := f.records[key]; ok {
		return fmt.Errorf("recordset %s exists: %w", fqdn, errConflict)
	}
	f.setLocked(fqdn, "ACTIVE", values...)
	if f.ttls == nil {
		f.ttls = map[string]int{}
	}
	f.ttls[key] = ttl
	f.wrote(fqdn)
	return nil
}

func (f *fakeDNS) UpdateTXT(_, id, fqdn string, values []string) error {
	if err := f.record("UpdateTXT " + fqdn); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	rs, ok := f.records[normalizeFQDN(fqdn)]
	if !ok || rs.ID != id {
		return fmt.Errorf("recordset %s: %w", id, errNotFound)
	}
	rs.Records = slices.Clone(values)
	f.wrote(fqdn)
	return nil
}

func (f *fakeDNS) DeleteRecordSet(_, id string) error {
	if err := f.record("DeleteRecordSet " + id); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for k, rs := range f.records {
		if rs.ID == id {
			delete(f.records, k)
			f.wrote(k)
			return nil
		}
	}
	return fmt.Errorf("recordset %s: %w", id, errNotFound)
}

// factoryCall records what the solver passed to the dnsAPI factory.
type factoryCall struct {
	cfg   OpenTelekomCloudDNSProviderConfig
	creds credentials
}

type recordingFactory struct {
	mu    sync.Mutex
	calls []factoryCall
	api   dnsAPI
	err   error
}

func (r *recordingFactory) build(_ context.Context, cfg OpenTelekomCloudDNSProviderConfig, creds credentials) (dnsAPI, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, factoryCall{cfg: cfg, creds: creds})
	return r.api, r.err
}

func configJSON(secretName string) *extapi.JSON {
	return &extapi.JSON{Raw: []byte(fmt.Sprintf(`{"region":"eu-de",`+
		`"accessKeySecretRef":{"name":%q,"key":"accessKey"},`+
		`"secretKeySecretRef":{"name":%q,"key":"secretKey"}}`, secretName, secretName))}
}

func challenge(namespace, secretName, key string) *v1alpha1.ChallengeRequest {
	return &v1alpha1.ChallengeRequest{
		UID:               "uid-1",
		ResourceNamespace: namespace,
		ResolvedZone:      "example.com.",
		ResolvedFQDN:      "_acme-challenge.example.com.",
		Key:               key,
		Config:            configJSON(secretName),
	}
}

// newTestSolver returns an initialized solver with a fake clientset and the
// given factory. The stop channel is returned for shutdown tests.
func newTestSolver(t *testing.T, factory *recordingFactory) (*OpenTelekomCloudDNSProviderSolver, chan struct{}) {
	t.Helper()
	t.Setenv("OS_PROJECT_NAME", "")
	client := fake.NewClientset(
		secret("tenant-a", "creds-a", map[string]string{"accessKey": "AK-TENANT-A", "secretKey": "SK-TENANT-A"}),
		secret("tenant-b", "creds-b", map[string]string{"accessKey": "AK-TENANT-B", "secretKey": "SK-TENANT-B"}),
		secret("cert-manager", "creds", map[string]string{"accessKey": testAK, "secretKey": testSK}),
	)
	s := NewOpenTelekomCloudDNSProviderSolver(context.Background())
	s.newDNSAPI = factory.build
	s.retry = fastRetry
	stop := make(chan struct{})
	if err := s.initialize(client, stop); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		select {
		case <-stop:
		default:
			close(stop)
		}
		s.cancel()
	})
	return s, stop
}

// syncBuffer is a bytes.Buffer safe for concurrent writes and reads: the
// solver's stop goroutine may log while the test reads.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// klogFlagsOnce configures klog once per test binary. klog's flag variables
// are not synchronised, so setting them while a goroutine of an earlier test
// still logs (e.g. "stop signal received") is a data race. Only the output,
// which klog guards with a lock, is switched per test.
var klogFlagsOnce sync.Once

// captureKlog redirects klog output into a buffer for the test.
func captureKlog(t *testing.T) *syncBuffer {
	t.Helper()
	klogFlagsOnce.Do(func() {
		fs := flag.NewFlagSet("klog", flag.ContinueOnError)
		klog.InitFlags(fs)
		for k, v := range map[string]string{"logtostderr": "false", "alsologtostderr": "false", "v": "4"} {
			if err := fs.Set(k, v); err != nil {
				t.Fatal(err)
			}
		}
	})
	buf := &syncBuffer{}
	klog.SetOutput(buf)
	t.Cleanup(func() {
		klog.Flush()
		klog.SetOutput(os.Stderr)
	})
	return buf
}

// F1 regression: every challenge uses its own issuer's credentials.
func TestEachChallengeUsesItsOwnIssuerCredentials(t *testing.T) {
	factory := &recordingFactory{api: newFakeDNS("example.com.")}
	s, _ := newTestSolver(t, factory)

	if err := s.Present(challenge("tenant-a", "creds-a", "key-a")); err != nil {
		t.Fatal(err)
	}
	if err := s.Present(challenge("tenant-b", "creds-b", "key-b")); err != nil {
		t.Fatal(err)
	}
	if err := s.CleanUp(challenge("tenant-a", "creds-a", "key-a")); err != nil {
		t.Fatal(err)
	}

	want := []string{"AK-TENANT-A", "AK-TENANT-B", "AK-TENANT-A"}
	if len(factory.calls) != len(want) {
		t.Fatalf("factory called %d times, want %d (one client per operation)", len(factory.calls), len(want))
	}
	for i, c := range factory.calls {
		if c.creds.accessKey != want[i] || c.creds.secretKey != strings.Replace(want[i], "AK", "SK", 1) {
			t.Errorf("operation %d used the wrong credentials", i)
		}
	}
}

func TestPresentAndCleanUp(t *testing.T) {
	api := newFakeDNS("example.com.")
	s, _ := newTestSolver(t, &recordingFactory{api: api})
	ch := challenge("cert-manager", "creds", "token-1")

	if err := s.Present(ch); err != nil {
		t.Fatal(err)
	}
	rs, _ := api.GetTXT("zone-1", ch.ResolvedFQDN)
	if rs == nil || len(rs.Records) != 1 || rs.Records[0] != `"token-1"` {
		t.Fatalf("Present did not create the quoted value, got %+v", rs)
	}

	// Calling Present again with the same key must not fail.
	if err := s.Present(ch); err != nil {
		t.Fatal(err)
	}

	if err := s.CleanUp(ch); err != nil {
		t.Fatal(err)
	}
	if rs, _ := api.GetTXT("zone-1", ch.ResolvedFQDN); rs != nil {
		t.Fatalf("CleanUp left %+v", rs)
	}
	// A repeated CleanUp is a no-op.
	if err := s.CleanUp(ch); err != nil {
		t.Fatal(err)
	}
}

func TestPresentUnknownZone(t *testing.T) {
	s, _ := newTestSolver(t, &recordingFactory{api: newFakeDNS("other.org.")})
	err := s.Present(challenge("cert-manager", "creds", "k"))
	if !errors.Is(err, errNotFound) || !strings.Contains(err.Error(), "example.com.") {
		t.Fatalf("Present() = %v, want a not-found error naming the zone", err)
	}
}

func TestInvalidConfigFailsBeforeOTC(t *testing.T) {
	factory := &recordingFactory{api: newFakeDNS("example.com.")}
	s, _ := newTestSolver(t, factory)

	ch := challenge("cert-manager", "creds", "k")
	ch.Config = &extapi.JSON{Raw: []byte(`{"region":"us-east-1"}`)}
	if err := s.Present(ch); err == nil || !strings.Contains(err.Error(), "unsupported region") {
		t.Fatalf("Present() = %v, want a config error", err)
	}

	ch = challenge("cert-manager", "missing", "k")
	if err := s.Present(ch); err == nil || !strings.Contains(err.Error(), "secret cert-manager/missing not found") {
		t.Fatalf("Present() = %v, want a missing-secret error", err)
	}

	if len(factory.calls) != 0 {
		t.Fatalf("no OTC client may be built for an invalid challenge, got %d", len(factory.calls))
	}
}

func TestCredentialsNotInErrorsOrLogs(t *testing.T) {
	logs := captureKlog(t)

	leak := fmt.Errorf("%w: signature for %s with secret %s rejected", errAuth, testAK, testSK)
	cases := map[string]*recordingFactory{
		"factory error": {err: leak},
		"api error":     {api: &fakeDNS{zoneName: "example.com.", records: map[string]*recordSet{}, failWith: leak}},
	}
	for name, factory := range cases {
		t.Run(name, func(t *testing.T) {
			s, _ := newTestSolver(t, factory)
			for _, op := range []func(*v1alpha1.ChallengeRequest) error{s.Present, s.CleanUp} {
				err := op(challenge("cert-manager", "creds", "k"))
				if err == nil {
					t.Fatal("expected an error")
				}
				if strings.Contains(err.Error(), testAK) || strings.Contains(err.Error(), testSK) {
					t.Fatalf("error leaks credentials: %v", err)
				}
				if !strings.Contains(err.Error(), redacted) {
					t.Fatalf("error should show where credentials were redacted: %v", err)
				}
			}
		})
	}

	klog.Flush()
	out := logs.String()
	if !strings.Contains(out, "challenge operation failed") {
		t.Fatalf("expected failure log lines, got:\n%s", out)
	}
	if strings.Contains(out, testAK) || strings.Contains(out, testSK) {
		t.Fatalf("logs leak credentials:\n%s", out)
	}
}

// Phase 9: every operation log line carries the same keys, and no TXT value
// or credential is logged.
func TestOperationLogKeys(t *testing.T) {
	logs := captureKlog(t)
	s, _ := newTestSolver(t, &recordingFactory{api: newFakeDNS("example.com.")})
	const key = "challenge-token-must-not-be-logged"
	ch := challenge("cert-manager", "creds", key)

	if err := s.Present(ch); err != nil {
		t.Fatal(err)
	}
	if err := s.CleanUp(ch); err != nil {
		t.Fatal(err)
	}
	klog.Flush()
	out := logs.String()

	for _, action := range []string{"present", "cleanup"} {
		var completed string
		for line := range strings.Lines(out) {
			if strings.Contains(line, `"completed challenge operation"`) && strings.Contains(line, `action="`+action+`"`) {
				completed = line
			}
		}
		if completed == "" {
			t.Fatalf("no completion line for %s in:\n%s", action, out)
		}
		for _, kv := range []string{
			`fqdn="_acme-challenge.example.com."`, `zone="example.com."`, `namespace="cert-manager"`,
			`uid="uid-1"`, `duration="`,
		} {
			if !strings.Contains(completed, kv) {
				t.Errorf("%s completion line lacks %s: %s", action, kv, completed)
			}
		}
	}
	for _, msg := range []string{"creating TXT recordset", "deleting TXT recordset", "TXT recordset is in the intended state"} {
		found := false
		for line := range strings.Lines(out) {
			if strings.Contains(line, msg) {
				found = true
				if !strings.Contains(line, `zoneID="zone-1"`) || !strings.Contains(line, `action="`) {
					t.Errorf("record log line lacks zoneID or action: %s", line)
				}
			}
		}
		if !found {
			t.Errorf("no %q line in:\n%s", msg, out)
		}
	}
	if strings.Contains(out, key) || strings.Contains(out, testAK) || strings.Contains(out, testSK) {
		t.Fatalf("logs contain a TXT value or credentials:\n%s", out)
	}
}

func TestRefusesNewOperationsAfterStop(t *testing.T) {
	factory := &recordingFactory{api: newFakeDNS("example.com.")}
	s, stop := newTestSolver(t, factory)
	close(stop)

	waitStopped(t, s)

	err := s.Present(challenge("cert-manager", "creds", "k"))
	if err == nil || !strings.Contains(err.Error(), "shutting down") {
		t.Fatalf("Present() after stop = %v, want a shutting-down error", err)
	}
	if len(factory.calls) != 0 {
		t.Fatal("no OTC client may be built after stop")
	}
}

// cert-manager's conformance suite initializes the same solver once per
// sub-suite and closes the previous stop channel in between.
func TestInitializeAgainAfterStop(t *testing.T) {
	factory := &recordingFactory{api: newFakeDNS("example.com.")}
	s, stop := newTestSolver(t, factory)
	close(stop)
	waitStopped(t, s)

	stop2 := make(chan struct{})
	defer close(stop2)
	if err := s.initialize(fake.NewClientset(
		secret("cert-manager", "creds", map[string]string{"accessKey": testAK, "secretKey": testSK}),
	), stop2); err != nil {
		t.Fatalf("initialize() after stop = %v", err)
	}
	if err := s.Present(challenge("cert-manager", "creds", "k")); err != nil {
		t.Fatalf("Present() after initializing again = %v", err)
	}
}

func TestInitializeRefusedAfterCancel(t *testing.T) {
	s := NewOpenTelekomCloudDNSProviderSolver(context.Background())
	s.cancel()
	if err := s.initialize(fake.NewClientset(), make(chan struct{})); err == nil {
		t.Fatal("initialize() after the solver's context ended must fail")
	}
}

// waitStopped waits until the solver has reacted to its stop channel.
func waitStopped(t *testing.T, s *OpenTelekomCloudDNSProviderSolver) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		s.mu.RLock()
		stopped := s.active.Err() != nil
		s.mu.RUnlock()
		if stopped {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("solver did not react to the stop signal")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestNotInitialized(t *testing.T) {
	s := NewOpenTelekomCloudDNSProviderSolver(context.Background())
	defer s.cancel()
	if err := s.Present(challenge("cert-manager", "creds", "k")); err == nil || !strings.Contains(err.Error(), "not initialized") {
		t.Fatalf("Present() = %v, want not-initialized error", err)
	}
}

func TestSolverName(t *testing.T) {
	if got := NewOpenTelekomCloudDNSProviderSolver(context.Background()).Name(); got != "opentelekomcloud" {
		t.Fatalf("Name() = %q; it is part of every Issuer's config and must not change", got)
	}
}

func TestQuoteTXT(t *testing.T) {
	for in, want := range map[string]string{
		"abc":   `"abc"`,
		`"abc"`: `"abc"`,
		`"`:     `"\""`,
		`a"b`:   `"a\"b"`,
		"":      `""`,
	} {
		if got := quoteTXT(in); got != want {
			t.Errorf("quoteTXT(%q) = %q, want %q", in, got, want)
		}
	}
}
