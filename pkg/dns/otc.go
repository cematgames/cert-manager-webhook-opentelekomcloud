package dns

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	golangsdk "github.com/opentelekomcloud/gophertelekomcloud"
	"github.com/opentelekomcloud/gophertelekomcloud/openstack"
	"github.com/opentelekomcloud/gophertelekomcloud/openstack/dns/v2/recordsets"
	"github.com/opentelekomcloud/gophertelekomcloud/openstack/dns/v2/zones"
)

const (
	// httpRequestTimeout bounds a single HTTP request to OTC.
	httpRequestTimeout = 10 * time.Second

	txtRecordSetType = "TXT"
	publicZoneType   = "public"
)

// Error classes for OTC API failures. Wrapped errors keep the original error,
// so callers can use errors.Is for the class and still print the details.
var (
	errAuth      = errors.New("OTC authentication or authorization failed")
	errNotFound  = errors.New("OTC resource not found")
	errConflict  = errors.New("OTC conflict")
	errTransient = errors.New("OTC transient error")
)

// zone is the subset of an OTC DNS zone the solver needs.
type zone struct {
	ID   string
	Name string
}

// recordSet is the subset of an OTC DNS recordset the solver needs.
type recordSet struct {
	ID      string
	Name    string
	Status  string
	Records []string
}

// dnsAPI is the small set of OTC DNS operations the solver uses. It is the
// seam for unit tests. An implementation is bound to one operation's context
// when it is created, so the methods take no context.
type dnsAPI interface {
	// FindPublicZone returns the public zone whose name exactly matches name.
	FindPublicZone(name string) (zone, error)
	// GetTXT returns the TXT recordset whose name exactly matches fqdn, or nil
	// if there is none.
	GetTXT(zoneID, fqdn string) (*recordSet, error)
	// CreateTXT creates a TXT recordset. ttl <= 0 uses the zone default.
	CreateTXT(zoneID, fqdn string, values []string, ttl int) error
	// UpdateTXT replaces all values of the TXT recordset recordSetID, whose
	// name is fqdn. Its TTL is kept.
	UpdateTXT(zoneID, recordSetID, fqdn string, values []string) error
	// DeleteRecordSet deletes a recordset.
	DeleteRecordSet(zoneID, recordSetID string) error
}

// dnsAPIFactory builds a dnsAPI for one operation.
type dnsAPIFactory func(ctx context.Context, cfg OpenTelekomCloudDNSProviderConfig, creds credentials) (dnsAPI, error)

// otcDNS implements dnsAPI with the gophertelekomcloud SDK.
type otcDNS struct {
	client *golangsdk.ServiceClient
}

// newOTCDNSAPI authenticates against OTC IAM with the given credentials and
// returns a DNS client bound to ctx: every HTTP request is cancelled when ctx
// ends, and each request is also limited by httpRequestTimeout.
func newOTCDNSAPI(ctx context.Context, cfg OpenTelekomCloudDNSProviderConfig, creds credentials) (dnsAPI, error) {
	endpoint, err := identityEndpoint(cfg.Region)
	if err != nil {
		return nil, err
	}

	provider, err := openstack.NewClient(endpoint)
	if err != nil {
		return nil, fmt.Errorf("creating OTC provider client: %w", err)
	}
	configureHTTP(ctx, provider)

	authOpts := golangsdk.AKSKAuthOptions{
		IdentityEndpoint: endpoint,
		AccessKey:        creds.accessKey,
		SecretKey:        creds.secretKey,
		ProjectName:      cfg.ProjectName,
		Region:           cfg.Region,
	}
	if err := openstack.Authenticate(provider, authOpts); err != nil {
		return nil, fmt.Errorf("authenticating against OTC IAM %s: %w", endpoint, classify(err))
	}

	client, err := openstack.NewDNSV2(provider, golangsdk.EndpointOpts{Region: cfg.Region})
	if err != nil {
		return nil, fmt.Errorf("creating OTC DNS client: %w", classify(err))
	}
	return &otcDNS{client: client}, nil
}

// configureHTTP sets a request timeout and context cancellation on the SDK's
// HTTP client, and disables the SDK's built-in 429 backoff (by default up to
// 20 sleeps of 60s on a shared, never-reset counter). A 429 is returned as a
// transient error instead, and cert-manager retries the challenge.
func configureHTTP(ctx context.Context, provider *golangsdk.ProviderClient) {
	base := http.DefaultTransport.(*http.Transport).Clone()
	provider.HTTPClient = http.Client{
		Timeout:   httpRequestTimeout,
		Transport: contextTransport{ctx: ctx, next: base},
	}
	noBackoffRetries := 0
	provider.MaxBackoffRetries = &noBackoffRetries
}

// contextTransport cancels every request when ctx ends. The SDK builds its
// requests without a context, so this is the only way to cancel them.
type contextTransport struct {
	ctx  context.Context
	next http.RoundTripper
}

func (t contextTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := t.ctx.Err(); err != nil {
		return nil, err
	}
	// Keep the request's own context (it carries http.Client.Timeout) and
	// also cancel it when the operation context ends.
	reqCtx, cancel := context.WithCancelCause(req.Context())
	context.AfterFunc(t.ctx, func() { cancel(context.Cause(t.ctx)) })
	return t.next.RoundTrip(req.WithContext(reqCtx))
}

func (o *otcDNS) FindPublicZone(name string) (zone, error) {
	pages, err := zones.List(o.client, zones.ListOpts{Name: name, Type: publicZoneType}).AllPages()
	if err != nil {
		return zone{}, fmt.Errorf("listing zones named %s: %w", name, classify(err))
	}
	all, err := zones.ExtractZones(pages)
	if err != nil {
		return zone{}, fmt.Errorf("decoding zones named %s: %w", name, err)
	}
	return pickPublicZone(all, name)
}

func (o *otcDNS) GetTXT(zoneID, fqdn string) (*recordSet, error) {
	// The zone-scoped list endpoint matches `name` fuzzily and ignores `data`,
	// so filter for the exact name and type on our side.
	opts := recordsets.ListOpts{Name: fqdn, Type: txtRecordSetType}
	pages, err := recordsets.ListByZone(o.client, zoneID, opts).AllPages()
	if err != nil {
		return nil, fmt.Errorf("listing TXT recordsets named %s: %w", fqdn, classify(err))
	}
	all, err := recordsets.ExtractRecordSets(pages)
	if err != nil {
		return nil, fmt.Errorf("decoding TXT recordsets named %s: %w", fqdn, err)
	}
	return pickTXT(all, fqdn)
}

func (o *otcDNS) CreateTXT(zoneID, fqdn string, values []string, ttl int) error {
	opts := recordsets.CreateOpts{Name: normalizeFQDN(fqdn), Type: txtRecordSetType, Records: values}
	if ttl > 0 {
		opts.TTL = ttl
	}
	if _, err := recordsets.Create(o.client, zoneID, opts).Extract(); err != nil {
		return fmt.Errorf("creating TXT recordset %s: %w", fqdn, classify(err))
	}
	return nil
}

func (o *otcDNS) UpdateTXT(zoneID, recordSetID, fqdn string, values []string) error {
	opts := updateTXTOpts{Name: normalizeFQDN(fqdn), Type: txtRecordSetType, Records: values}
	if _, err := recordsets.Update(o.client, zoneID, recordSetID, opts).Extract(); err != nil {
		return fmt.Errorf("updating TXT recordset %s (%s): %w", fqdn, recordSetID, classify(err))
	}
	return nil
}

// updateTXTOpts is the PUT body for a TXT recordset. The OTC API documents
// name and type as mandatory in a PUT, but the SDK's recordsets.UpdateOpts
// does not send them. records always replaces the whole value list.
type updateTXTOpts struct {
	Name    string
	Type    string
	Records []string
}

func (o updateTXTOpts) ToRecordSetUpdateMap() (map[string]any, error) {
	return map[string]any{"name": o.Name, "type": o.Type, "records": o.Records}, nil
}

func (o *otcDNS) DeleteRecordSet(zoneID, recordSetID string) error {
	if err := recordsets.Delete(o.client, zoneID, recordSetID).ExtractErr(); err != nil {
		return fmt.Errorf("deleting recordset %s: %w", recordSetID, classify(err))
	}
	return nil
}

// normalizeFQDN lowercases a DNS name and makes it absolute (trailing dot).
func normalizeFQDN(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	if !strings.HasSuffix(name, ".") {
		name += "."
	}
	return name
}

// pickPublicZone returns the single public zone that exactly matches name.
func pickPublicZone(all []zones.Zone, name string) (zone, error) {
	want := normalizeFQDN(name)
	var matches []zones.Zone
	for _, z := range all {
		if normalizeFQDN(z.Name) == want && strings.EqualFold(z.ZoneType, publicZoneType) {
			matches = append(matches, z)
		}
	}
	switch len(matches) {
	case 0:
		return zone{}, fmt.Errorf("no public zone named %s: %w", want, errNotFound)
	case 1:
		return zone{ID: matches[0].ID, Name: matches[0].Name}, nil
	default:
		return zone{}, fmt.Errorf("found %d public zones named %s, expected 1", len(matches), want)
	}
}

// pickTXT returns the TXT recordset that exactly matches fqdn, or nil.
func pickTXT(all []recordsets.RecordSet, fqdn string) (*recordSet, error) {
	want := normalizeFQDN(fqdn)
	var matches []recordsets.RecordSet
	for _, rs := range all {
		if normalizeFQDN(rs.Name) == want && strings.EqualFold(rs.Type, txtRecordSetType) {
			matches = append(matches, rs)
		}
	}
	switch len(matches) {
	case 0:
		return nil, nil
	case 1:
		rs := matches[0]
		return &recordSet{ID: rs.ID, Name: rs.Name, Status: rs.Status, Records: rs.Records}, nil
	default:
		return nil, fmt.Errorf("found %d TXT recordsets named %s, expected at most 1", len(matches), want)
	}
}

// OTC DNS error codes (from the response body) that change how an error is
// classified. The HTTP status alone is ambiguous: flow control is a 403, and
// "not in a steady state" is a 400 or 409.
var dnsErrorCodeClasses = map[string]error{
	"DNS.0014": errTransient, // flow control
	"DNS.0209": errTransient, // zone not in a normal state
	"DNS.0314": errTransient, // recordset not in a steady state (PENDING_*)
	"DNS.0016": errConflict,  // record exists or conflicts
	"DNS.0312": errConflict,  // recordset name already exists
	"DNS.0004": errNotFound,  // no recordsets found
	"DNS.0302": errNotFound,  // zone does not exist
	"DNS.0313": errNotFound,  // recordset does not exist
}

// classify wraps an SDK or transport error with its error class.
func classify(err error) error {
	if err == nil {
		return nil
	}
	if sdkErr, ok := findSDKError(err); ok {
		if class, ok := dnsErrorCodeClasses[dnsErrorCode(sdkErr.Body)]; ok {
			return fmt.Errorf("%w: %w", class, err)
		}
		switch code := sdkErr.Actual; {
		case code == http.StatusUnauthorized || code == http.StatusForbidden:
			return fmt.Errorf("%w: %w", errAuth, err)
		case code == http.StatusNotFound:
			return fmt.Errorf("%w: %w", errNotFound, err)
		case code == http.StatusConflict:
			return fmt.Errorf("%w: %w", errConflict, err)
		case code == http.StatusRequestTimeout || code == http.StatusTooManyRequests || code >= 500:
			return fmt.Errorf("%w: %w", errTransient, err)
		}
		return err
	}
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || errors.As(err, &netErr) {
		return fmt.Errorf("%w: %w", errTransient, err)
	}
	return err
}

// dnsErrorCode returns the OTC error code ("DNS.0312") from an error
// response body, or "" if there is none. OTC uses {"code": …}, and some
// services use {"error_code": …} or {"error": {"code": …}}.
func dnsErrorCode(body []byte) string {
	var b struct {
		Code      string `json:"code"`
		ErrorCode string `json:"error_code"`
		Error     struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &b) != nil {
		return ""
	}
	for _, c := range []string{b.Code, b.ErrorCode, b.Error.Code} {
		if c != "" {
			return c
		}
	}
	return ""
}

// httpStatus extracts the HTTP status code from an SDK error anywhere in
// err's tree.
func httpStatus(err error) (int, bool) {
	sdkErr, ok := findSDKError(err)
	return sdkErr.Actual, ok
}

// findSDKError returns the SDK response error anywhere in err's tree. It
// follows both Unwrap() error and Unwrap() []error, because classify wraps
// with two %w verbs. errors.As cannot be used: the SDK has one type per
// status code, and they are values, not pointers.
func findSDKError(err error) (golangsdk.ErrUnexpectedResponseCode, bool) {
	if err == nil {
		return golangsdk.ErrUnexpectedResponseCode{}, false
	}
	if e, ok := sdkResponseError(err); ok {
		return e, true
	}
	switch u := err.(type) {
	case interface{ Unwrap() error }:
		return findSDKError(u.Unwrap())
	case interface{ Unwrap() []error }:
		for _, e := range u.Unwrap() {
			if found, ok := findSDKError(e); ok {
				return found, true
			}
		}
	}
	return golangsdk.ErrUnexpectedResponseCode{}, false
}

func sdkResponseError(e error) (golangsdk.ErrUnexpectedResponseCode, bool) {
	switch v := e.(type) {
	case golangsdk.ErrDefault400:
		return v.ErrUnexpectedResponseCode, true
	case golangsdk.ErrDefault401:
		return v.ErrUnexpectedResponseCode, true
	case golangsdk.ErrDefault403:
		return v.ErrUnexpectedResponseCode, true
	case golangsdk.ErrDefault404:
		return v.ErrUnexpectedResponseCode, true
	case golangsdk.ErrDefault405:
		return v.ErrUnexpectedResponseCode, true
	case golangsdk.ErrDefault408:
		return v.ErrUnexpectedResponseCode, true
	case golangsdk.ErrDefault409:
		return v.ErrUnexpectedResponseCode, true
	case golangsdk.ErrDefault429:
		return v.ErrUnexpectedResponseCode, true
	case golangsdk.ErrDefault500:
		return v.ErrUnexpectedResponseCode, true
	case golangsdk.ErrDefault503:
		return v.ErrUnexpectedResponseCode, true
	case golangsdk.ErrUnexpectedResponseCode:
		return v, true
	}
	return golangsdk.ErrUnexpectedResponseCode{}, false
}
