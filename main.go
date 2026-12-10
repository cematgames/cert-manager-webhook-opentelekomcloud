// Command cert-manager-webhook-opentelekomcloud runs the cert-manager DNS-01
// webhook server for Open Telekom Cloud DNS.
package main

import (
	"context"
	"os"
	"strings"

	"github.com/cert-manager/cert-manager/pkg/acme/webhook/cmd"
	"k8s.io/klog/v2"

	"github.com/cematgames/cert-manager-webhook-opentelekomcloud/pkg/dns"
)

// defaultGroupName is the API group served when GROUP_NAME is not set.
const defaultGroupName = "acme.opentelekomcloud.com"

// version is set at build time with -ldflags "-X main.version=…".
var version = "dev"

// groupName returns the API group from the GROUP_NAME environment variable,
// or defaultGroupName when it is unset or blank.
func groupName() string {
	if name := strings.TrimSpace(os.Getenv("GROUP_NAME")); name != "" {
		return name
	}
	return defaultGroupName
}

func main() {
	group := groupName()
	klog.InfoS("starting cert-manager-webhook-opentelekomcloud", "version", version, "groupName", group)

	// This will register our custom DNS provider with the webhook serving
	// library, making it available as an API under the provided GroupName.
	// You can register multiple DNS provider implementations with a single
	// webhook, where the Name() method will be used to disambiguate between
	// the different implementations.
	cmd.RunWebhookServer(group, dns.NewOpenTelekomCloudDNSProviderSolver(context.Background()))
}
