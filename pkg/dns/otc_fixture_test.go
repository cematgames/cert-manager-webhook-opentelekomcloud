package dns

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	golangsdk "github.com/opentelekomcloud/gophertelekomcloud"
)

// fakeOTC is an httptest server that speaks the OTC DNS v2 API with the JSON
// shapes the SDK decodes. It serves one public zone example.com. (plus a
// private zone of the same name and a public sub zone, to test zone
// picking) and keeps the recordsets of the public zone.
type fakeOTC struct {
	t   *testing.T
	srv *httptest.Server

	mu       sync.Mutex
	sets     map[string]map[string]any // by id, in the OTC JSON shape
	nextID   int
	requests []fakeRequest
	// fail holds canned error responses by "METHOD", used in order.
	fail map[string][]cannedResponse
}

type fakeRequest struct {
	Method string
	Path   string
	Query  url.Values
	Body   map[string]any
}

type cannedResponse struct {
	status int
	body   string
}

const (
	fixtureZoneID        = "ff8080825b8fc86c015b94bc6f8712c3"
	fixturePrivateZoneID = "ff8080825b8fc86c015b94bc6f8712c4"
)

func newFakeOTC(t *testing.T) *fakeOTC {
	f := &fakeOTC{t: t, sets: map[string]map[string]any{}, fail: map[string][]cannedResponse{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	// Unrelated recordsets that a fuzzy name filter returns.
	f.add("_acme-challenge.sub.example.com.", "TXT", "ACTIVE", `"sub-value"`)
	f.add("_acme-challenge.example.com.", "CNAME", "ACTIVE", "target.example.net.")
	return f
}

// api returns an otcDNS that talks to the fake server. The provider has no
// AK/SK, so the SDK sends unsigned requests.
func (f *fakeOTC) api() *otcDNS {
	provider := &golangsdk.ProviderClient{}
	configureHTTP(context.Background(), provider)
	return &otcDNS{client: &golangsdk.ServiceClient{
		ProviderClient: provider,
		Endpoint:       f.srv.URL + "/",
		ResourceBase:   f.srv.URL + "/v2/",
	}}
}

func (f *fakeOTC) add(name, typ, status string, records ...string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.addLocked(name, typ, status, 300, records)
}

func (f *fakeOTC) addLocked(name, typ, status string, ttl int, records []string) string {
	f.nextID++
	id := fmt.Sprintf("2c9eb155587228570158722b6ac30%03d", f.nextID)
	f.sets[id] = map[string]any{
		"id": id, "name": name, "type": typ, "ttl": ttl, "records": records, "status": status,
		"description": nil, "zone_id": fixtureZoneID, "zone_name": "example.com.",
		"project_id": "e55c6f3dc4e34c9f86353b664ae0e70c", "default": false, "version": 1,
		"created_at": "2026-12-08T10:00:00.123", "updated_at": nil,
		"links": map[string]any{"self": f.srv.URL + "/v2/zones/" + fixtureZoneID + "/recordsets/" + id},
	}
	return id
}

// txt returns the records of the TXT recordset name, or nil.
func (f *fakeOTC) txt(name string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, rs := range f.sets {
		if rs["name"] == name && rs["type"] == "TXT" {
			return slices.Clone(rs["records"].([]string))
		}
	}
	return nil
}

func (f *fakeOTC) failNext(method string, status int, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail[method] = append(f.fail[method], cannedResponse{status, body})
}

func (f *fakeOTC) requestsFor(method string) []fakeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []fakeRequest
	for _, r := range f.requests {
		if r.Method == method {
			out = append(out, r)
		}
	}
	return out
}

func (f *fakeOTC) writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		f.t.Error(err)
	}
}

func (f *fakeOTC) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	req := fakeRequest{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query()}
	if raw, _ := io.ReadAll(r.Body); len(raw) > 0 {
		if err := json.Unmarshal(raw, &req.Body); err != nil {
			f.t.Errorf("%s %s: body is not a JSON object: %s", r.Method, r.URL.Path, raw)
		}
	}
	f.requests = append(f.requests, req)

	if canned := f.fail[r.Method]; len(canned) > 0 {
		f.fail[r.Method] = canned[1:]
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(canned[0].status)
		_, _ = io.WriteString(w, canned[0].body)
		return
	}

	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v2/zones":
		zone := func(id, name, typ string) map[string]any {
			return map[string]any{"id": id, "name": name, "zone_type": typ, "status": "ACTIVE", "ttl": 300,
				"email": "hostmaster@example.com", "record_num": 2, "serial": 1, "pool_id": "p",
				"project_id": "e55c6f3dc4e34c9f86353b664ae0e70c", "created_at": "2026-12-08T10:00:00.123",
				"updated_at": nil, "masters": []string{}, "links": map[string]any{"self": "x"}}
		}
		f.writeJSON(w, http.StatusOK, map[string]any{
			"links": map[string]any{"self": r.URL.String()},
			"zones": []any{
				zone("sub-zone", "sub.example.com.", "public"),
				zone(fixturePrivateZoneID, "example.com.", "private"),
				zone(fixtureZoneID, "example.com.", "public"),
			},
			"metadata": map[string]any{"total_count": 3},
		})

	case len(parts) == 4 && parts[3] == "recordsets" && parts[2] == fixtureZoneID && r.Method == http.MethodGet:
		var list []any
		for _, rs := range f.sets {
			list = append(list, rs)
		}
		f.writeJSON(w, http.StatusOK, map[string]any{
			"links": map[string]any{"self": r.URL.String()}, "recordsets": list,
			"metadata": map[string]any{"total_count": len(list)},
		})
		// A write is PENDING_* for one read, then ACTIVE.
		for _, rs := range f.sets {
			rs["status"] = "ACTIVE"
		}

	case len(parts) == 4 && parts[3] == "recordsets" && parts[2] == fixtureZoneID && r.Method == http.MethodPost:
		name, _ := req.Body["name"].(string)
		typ, _ := req.Body["type"].(string)
		for _, rs := range f.sets {
			if rs["name"] == name && rs["type"] == typ {
				f.writeJSON(w, http.StatusBadRequest, map[string]any{"code": "DNS.0312", "message": "Attribute 'name' conflicts with Record Set"})
				return
			}
		}
		ttl := 300
		if v, ok := req.Body["ttl"].(float64); ok {
			ttl = int(v)
		}
		id := f.addLocked(name, typ, "PENDING_CREATE", ttl, toStrings(req.Body["records"]))
		f.writeJSON(w, http.StatusAccepted, f.sets[id])

	case len(parts) == 5 && parts[3] == "recordsets" && parts[2] == fixtureZoneID:
		rs, ok := f.sets[parts[4]]
		if !ok {
			f.writeJSON(w, http.StatusNotFound, map[string]any{"code": "DNS.0313", "message": "Record set does not exist."})
			return
		}
		switch r.Method {
		case http.MethodPut:
			rs["records"] = toStrings(req.Body["records"])
			rs["status"] = "PENDING_UPDATE"
			f.writeJSON(w, http.StatusAccepted, rs)
		case http.MethodDelete:
			delete(f.sets, parts[4])
			rs["status"] = "PENDING_DELETE"
			f.writeJSON(w, http.StatusAccepted, rs)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}

	default:
		f.writeJSON(w, http.StatusNotFound, map[string]any{"code": "DNS.0302", "message": "Zone does not exist."})
	}
}

func toStrings(v any) []string {
	items, _ := v.([]any)
	out := make([]string, 0, len(items))
	for _, it := range items {
		s, _ := it.(string)
		out = append(out, s)
	}
	return out
}

func TestOTCFindPublicZone(t *testing.T) {
	f := newFakeOTC(t)
	z, err := f.api().FindPublicZone("example.com.")
	if err != nil || z.ID != fixtureZoneID {
		t.Fatalf("FindPublicZone() = %+v, %v; want the public zone, not the private one or the sub zone", z, err)
	}
	q := f.requestsFor(http.MethodGet)[0].Query
	if q.Get("type") != "public" || q.Get("name") != "example.com." {
		t.Errorf("zone query = %v, want name and type=public", q)
	}
}

func TestOTCLifecycle(t *testing.T) {
	f := newFakeOTC(t)
	api := f.api()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	run := func(change txtChange) {
		t.Helper()
		if err := fastRetry.converge(ctx, api, fixtureZoneID, testFQDN, 60, change); err != nil {
			t.Fatal(err)
		}
	}

	// Present creates the recordset with the configured TTL.
	run(addTXT("k1"))
	posts := f.requestsFor(http.MethodPost)
	if len(posts) != 1 {
		t.Fatalf("POSTs = %d, want 1", len(posts))
	}
	want := map[string]any{"name": testFQDN, "type": "TXT", "ttl": float64(60), "records": []any{`"k1"`}}
	if fmt.Sprint(posts[0].Body) != fmt.Sprint(want) {
		t.Errorf("create body = %v, want %v", posts[0].Body, want)
	}
	gets := f.requestsFor(http.MethodGet)
	if q := gets[0].Query; q.Get("name") != testFQDN || q.Get("type") != "TXT" || q.Has("data") {
		t.Errorf("recordset query = %v, want name and type, and no data filter", q)
	}

	// A second value is added with a PUT that carries name and type, and
	// no TTL (the recordset keeps its own).
	run(addTXT("k2"))
	puts := f.requestsFor(http.MethodPut)
	if len(puts) != 1 {
		t.Fatalf("PUTs = %d, want 1", len(puts))
	}
	want = map[string]any{"name": testFQDN, "type": "TXT", "records": []any{`"k1"`, `"k2"`}}
	if fmt.Sprint(puts[0].Body) != fmt.Sprint(want) {
		t.Errorf("update body = %v, want %v", puts[0].Body, want)
	}

	// Removing one value keeps the other, and the unrelated recordsets.
	run(removeTXT("k1"))
	mustEqual(t, f.txt(testFQDN), `"k2"`)
	mustEqual(t, f.txt("_acme-challenge.sub.example.com."), `"sub-value"`)

	// Removing the last value deletes the recordset.
	run(removeTXT("k2"))
	if v := f.txt(testFQDN); v != nil {
		t.Fatalf("recordset still exists with %q", v)
	}
	if n := len(f.requestsFor(http.MethodDelete)); n != 1 {
		t.Fatalf("DELETEs = %d, want 1", n)
	}
	mustEqual(t, f.txt("_acme-challenge.sub.example.com."), `"sub-value"`)
}

func TestOTCRetriesOTCErrors(t *testing.T) {
	f := newFakeOTC(t)
	f.add(testFQDN, "TXT", "ACTIVE", `"other"`)
	f.failNext(http.MethodPut, http.StatusBadRequest, `{"code":"DNS.0314","message":"Record set is not in a steady state."}`)
	f.failNext(http.MethodPut, http.StatusForbidden, `{"code":"DNS.0014","message":"Flow control."}`)
	f.failNext(http.MethodPut, http.StatusInternalServerError, `{"code":"DNS.0001","message":"Internal error."}`)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := fastRetry.converge(ctx, f.api(), fixtureZoneID, testFQDN, 0, addTXT("k1")); err != nil {
		t.Fatal(err)
	}
	mustEqual(t, f.txt(testFQDN), `"other"`, `"k1"`)
	if n := len(f.requestsFor(http.MethodPut)); n != 4 {
		t.Fatalf("PUTs = %d, want 4", n)
	}
}

func TestOTCErrorClasses(t *testing.T) {
	tests := []struct {
		status int
		body   string
		want   error // nil: no class
	}{
		{401, `{"code":"APIGW.0301","message":"Incorrect IAM authentication information"}`, errAuth},
		{403, `{"code":"DNS.0030","message":"Forbidden"}`, errAuth},
		{403, `{"code":"DNS.0014","message":"Flow control"}`, errTransient},
		{400, `{"code":"DNS.0314","message":"not in a steady state"}`, errTransient},
		{409, `{"code":"DNS.0314","message":"not in a steady state"}`, errTransient},
		{400, `{"code":"DNS.0209","message":"zone not in a normal state"}`, errTransient},
		{400, `{"code":"DNS.0312","message":"name exists"}`, errConflict},
		{400, `{"code":"DNS.0016","message":"record exists"}`, errConflict},
		{404, `{"code":"DNS.0313","message":"Record set does not exist."}`, errNotFound},
		{400, `{"error":{"code":"DNS.0302","message":"zone does not exist"}}`, errNotFound},
		{400, `{"error_code":"DNS.0312","error_msg":"name exists"}`, errConflict},
		{409, `{}`, errConflict},
		{429, `not json`, errTransient},
		{500, ``, errTransient},
		{503, `<html>unavailable</html>`, errTransient},
		{400, `{"code":"DNS.0308","message":"Invalid record"}`, nil},
		{400, `{"code":"DNS.0319","message":"TTL out of range"}`, nil},
	}
	classes := []error{errAuth, errNotFound, errConflict, errTransient}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%d %s", tt.status, tt.body), func(t *testing.T) {
			f := newFakeOTC(t)
			f.failNext(http.MethodPost, tt.status, tt.body)
			err := f.api().CreateTXT(fixtureZoneID, testFQDN, []string{`"k"`}, 0)
			if err == nil {
				t.Fatal("expected an error")
			}
			for _, c := range classes {
				if is := errors.Is(err, c); is != (c == tt.want) {
					t.Errorf("errors.Is(%v) = %v, want %v; err = %v", c, is, c == tt.want, err)
				}
			}
			if code, _ := httpStatus(err); code != tt.status {
				t.Errorf("status = %d, want %d", code, tt.status)
			}
		})
	}
}
