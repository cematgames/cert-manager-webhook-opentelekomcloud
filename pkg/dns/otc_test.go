package dns

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	golangsdk "github.com/opentelekomcloud/gophertelekomcloud"
	"github.com/opentelekomcloud/gophertelekomcloud/openstack"
	"github.com/opentelekomcloud/gophertelekomcloud/openstack/dns/v2/recordsets"
	"github.com/opentelekomcloud/gophertelekomcloud/openstack/dns/v2/zones"
)

func TestPickPublicZone(t *testing.T) {
	all := []zones.Zone{
		{ID: "pub", Name: "example.com.", ZoneType: "public"},
		{ID: "priv", Name: "example.com.", ZoneType: "private"},
		{ID: "sub", Name: "sub.example.com.", ZoneType: "public"},
		{ID: "other", Name: "myexample.com.", ZoneType: "public"},
	}

	for _, name := range []string{"example.com.", "example.com", "EXAMPLE.com."} {
		got, err := pickPublicZone(all, name)
		if err != nil || got.ID != "pub" {
			t.Errorf("pickPublicZone(%q) = %+v, %v; want the public example.com zone", name, got, err)
		}
	}

	if got, err := pickPublicZone(all, "sub.example.com."); err != nil || got.ID != "sub" {
		t.Errorf("pickPublicZone(sub) = %+v, %v", got, err)
	}

	onlyPrivate := []zones.Zone{{ID: "priv", Name: "example.com.", ZoneType: "private"}}
	if _, err := pickPublicZone(onlyPrivate, "example.com."); !errors.Is(err, errNotFound) {
		t.Errorf("a private zone must not match, got %v", err)
	}
	if _, err := pickPublicZone(all, "com."); !errors.Is(err, errNotFound) {
		t.Errorf("fuzzy name matches must be ignored, got %v", err)
	}

	dup := []zones.Zone{
		{ID: "a", Name: "example.com.", ZoneType: "public"},
		{ID: "b", Name: "example.com.", ZoneType: "public"},
	}
	if _, err := pickPublicZone(dup, "example.com."); err == nil || !strings.Contains(err.Error(), "found 2 public zones") {
		t.Errorf("duplicate zones must fail, got %v", err)
	}
}

func TestPickTXT(t *testing.T) {
	all := []recordsets.RecordSet{
		{ID: "fuzzy", Name: "_acme-challenge.sub.example.com.", Type: "TXT", Records: []string{`"other"`}},
		{ID: "a-record", Name: "_acme-challenge.example.com.", Type: "A", Records: []string{"192.0.2.1"}},
		{ID: "want", Name: "_acme-challenge.example.com.", Type: "TXT", Status: "ACTIVE", Records: []string{`"v1"`}},
	}

	got, err := pickTXT(all, "_acme-challenge.Example.com")
	if err != nil || got == nil || got.ID != "want" {
		t.Fatalf("pickTXT() = %+v, %v; want recordset \"want\"", got, err)
	}
	if got.Status != "ACTIVE" || len(got.Records) != 1 || got.Records[0] != `"v1"` {
		t.Errorf("pickTXT() did not copy fields: %+v", got)
	}

	got, err = pickTXT(all[:2], "_acme-challenge.example.com.")
	if err != nil || got != nil {
		t.Errorf("only fuzzy or non-TXT matches must give nil, got %+v, %v", got, err)
	}

	dup := []recordsets.RecordSet{all[2], all[2]}
	if _, err := pickTXT(dup, "_acme-challenge.example.com."); err == nil {
		t.Error("duplicate TXT recordsets must fail")
	}
}

func sdkErr(code int) error {
	base := golangsdk.ErrUnexpectedResponseCode{Actual: code, Method: "GET", URL: "https://dns.example/v2/zones"}
	switch code {
	case 400:
		return golangsdk.ErrDefault400{ErrUnexpectedResponseCode: base}
	case 401:
		return golangsdk.ErrDefault401{ErrUnexpectedResponseCode: base}
	case 403:
		return golangsdk.ErrDefault403{ErrUnexpectedResponseCode: base}
	case 404:
		return golangsdk.ErrDefault404{ErrUnexpectedResponseCode: base}
	case 409:
		return golangsdk.ErrDefault409{ErrUnexpectedResponseCode: base}
	case 429:
		return golangsdk.ErrDefault429{ErrUnexpectedResponseCode: base}
	case 500:
		return golangsdk.ErrDefault500{ErrUnexpectedResponseCode: base}
	case 503:
		return golangsdk.ErrDefault503{ErrUnexpectedResponseCode: base}
	default:
		return base
	}
}

func TestClassify(t *testing.T) {
	tests := []struct {
		err  error
		want error // nil: no class
	}{
		{sdkErr(400), nil},
		{sdkErr(401), errAuth},
		{sdkErr(403), errAuth},
		{sdkErr(404), errNotFound},
		{sdkErr(409), errConflict},
		{sdkErr(429), errTransient},
		{sdkErr(500), errTransient},
		{sdkErr(502), errTransient},
		{sdkErr(503), errTransient},
		{sdkErr(504), errTransient},
		{fmt.Errorf("wrapped: %w", sdkErr(401)), errAuth},
		{context.DeadlineExceeded, errTransient},
		{errors.New("boom"), nil},
	}
	classes := []error{errAuth, errNotFound, errConflict, errTransient}
	for _, tt := range tests {
		got := classify(tt.err)
		// SDK error structs hold slices, so errors.Is cannot compare them:
		// check that the original message and status code are kept instead.
		if !strings.Contains(got.Error(), tt.err.Error()) {
			t.Errorf("classify(%v) must keep the original message, got %q", tt.err, got)
		}
		if wantCode, ok := httpStatus(tt.err); ok {
			if code, _ := httpStatus(got); code != wantCode {
				t.Errorf("classify(%v) lost the status code: %d", tt.err, code)
			}
		}
		for _, c := range classes {
			want := c == tt.want
			if is := errors.Is(got, c); is != want {
				t.Errorf("classify(%v): errors.Is(%v) = %v, want %v", tt.err, c, is, want)
			}
		}
	}
	if classify(nil) != nil {
		t.Error("classify(nil) must be nil")
	}
}

func TestConfigureHTTP(t *testing.T) {
	provider, err := openstack.NewClient("https://iam.eu-de.otc.t-systems.com:443/v3")
	if err != nil {
		t.Fatal(err)
	}
	configureHTTP(context.Background(), provider)
	if provider.HTTPClient.Timeout != httpRequestTimeout {
		t.Errorf("HTTP timeout = %v, want %v", provider.HTTPClient.Timeout, httpRequestTimeout)
	}
	if provider.MaxBackoffRetries == nil || *provider.MaxBackoffRetries != 0 {
		t.Error("the SDK's 429 backoff must be disabled")
	}
}

func TestContextTransport(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}
		_, _ = io.WriteString(w, "ok")
	}))
	defer srv.Close()
	defer close(release)

	newClient := func(ctx context.Context, timeout time.Duration) *http.Client {
		return &http.Client{Timeout: timeout, Transport: contextTransport{ctx: ctx, next: http.DefaultTransport}}
	}

	t.Run("succeeds and body stays readable", func(t *testing.T) {
		resp, err := newClient(context.Background(), time.Second).Get(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		if err != nil || string(body) != "ok" {
			t.Fatalf("body = %q, %v", body, err)
		}
	})

	t.Run("operation context cancels a running request", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(50*time.Millisecond, cancel)
		start := time.Now()
		resp, err := newClient(ctx, time.Minute).Get(srv.URL + "/slow")
		if err == nil {
			_ = resp.Body.Close()
			t.Fatal("expected an error")
		}
		if time.Since(start) > 5*time.Second {
			t.Fatalf("request was not cancelled promptly (%v)", time.Since(start))
		}
		if !errors.Is(classify(err), errTransient) {
			t.Errorf("a cancelled request must be transient, got %v", err)
		}
	})

	t.Run("an ended operation context refuses new requests", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if resp, err := newClient(ctx, time.Minute).Get(srv.URL); err == nil {
			_ = resp.Body.Close()
			t.Fatal("expected an error")
		}
	})

	t.Run("http client timeout still applies", func(t *testing.T) {
		start := time.Now()
		resp, err := newClient(context.Background(), 100*time.Millisecond).Get(srv.URL + "/slow")
		if err == nil {
			_ = resp.Body.Close()
			t.Fatal("expected a timeout")
		}
		if time.Since(start) > 5*time.Second {
			t.Fatalf("client timeout was ignored (%v)", time.Since(start))
		}
	})
}
