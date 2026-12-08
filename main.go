// Command cert-manager-webhook-opentelekomcloud runs the cert-manager DNS-01
// webhook server for Open Telekom Cloud DNS.
package main

import (
	"context"

	"github.com/caarlos0/env/v11"
	"github.com/cert-manager/cert-manager/pkg/acme/webhook/cmd"
	"k8s.io/klog/v2"

	"github.com/cematgames/cert-manager-webhook-opentelekomcloud/pkg/dns"
)

type config struct {
	GroupName string `env:"GROUP_NAME" envDefault:"acme.opentelekomcloud.com"`
}

const (
	// As defined in /usr/include/sysexits.h => #define EX_CONFIG 78
	// For more information on linux exit codes and their special meaning, refer to:
	// https://tldp.org/LDP/abs/html/exitcodes.html
	exitCodeConfigurationError int = 78
)

var (
	cfg config

	// version is set at build time with -ldflags "-X main.version=…".
	version = "dev"
)

func init() {
	err := env.Parse(&cfg)
	if err != nil {
		klog.ErrorS(err, "parsing environment variables failed")
		klog.FlushAndExit(klog.ExitFlushTimeout, exitCodeConfigurationError)
	}
}

func main() {
	klog.InfoS("starting cert-manager-webhook-opentelekomcloud", "version", version, "groupName", cfg.GroupName)

	// This will register our custom DNS provider with the webhook serving
	// library, making it available as an API under the provided GroupName.
	// You can register multiple DNS provider implementations with a single
	// webhook, where the Name() method will be used to disambiguate between
	// the different implementations.
	cmd.RunWebhookServer(cfg.GroupName, dns.NewOpenTelekomCloudDNSProviderSolver(context.Background()))
}
