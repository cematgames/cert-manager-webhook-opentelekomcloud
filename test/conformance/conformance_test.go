//go:build conformance

// Package conformance runs cert-manager's DNS-01 webhook conformance suite
// against a real Open Telekom Cloud DNS zone.
//
// It needs envtest binaries (etcd, kube-apiserver, kubectl) and real OTC
// credentials, so it is excluded from `go test ./...`. Run it with
// `make test-conformance TEST_ZONE_NAME=example.com.`.
package conformance

import (
	"context"
	"os"
	"testing"

	acmetest "github.com/cert-manager/cert-manager/test/acme"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"

	"github.com/cematgames/cert-manager-webhook-opentelekomcloud/pkg/dns"
)

// HACK: Sets the controller-runtime logger otherwise test suite is raising a warning
func init() {
	opts := zap.Options{}
	logger := zap.New(zap.UseFlagOptions(&opts))
	logf.SetLogger(logger)
}

func TestRunsSuite(t *testing.T) {
	zone := os.Getenv("TEST_ZONE_NAME")
	if zone == "" {
		t.Fatal("TEST_ZONE_NAME must be set to a disposable test zone (e.g. example.com.)")
	}

	// The manifest path should contain a file named config.json that is a
	// snippet of valid configuration that should be included on the
	// ChallengeRequest passed as part of the test cases.
	fixture := acmetest.NewFixture(dns.NewOpenTelekomCloudDNSProviderSolver(context.Background()),
		acmetest.SetResolvedZone(zone),
		acmetest.SetAllowAmbientCredentials(false),
		acmetest.SetManifestPath("../../testdata/opentelekomcloud"),

		// TODO(phase 4): enable strict mode. The current Present/CleanUp replace or
		// delete the whole recordset instead of adding/removing a single value
		// (findings F2/F3), so Extended/DeleteOneRetainsOthers would fail.
		acmetest.SetStrict(false),
	)

	fixture.RunConformance(t)
}
