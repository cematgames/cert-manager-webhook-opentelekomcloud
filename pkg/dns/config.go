// Package dns implements the cert-manager DNS-01 webhook solver for
// Open Telekom Cloud DNS.
package dns

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	extapi "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
)

// OpenTelekomCloudDNSProviderConfig is the solver configuration that users set in
// `issuer.spec.acme.solvers[].dns01.webhook.config`.
//
// **Do not include sensitive information here.** Credentials are referenced
// through Kubernetes Secrets and read at challenge time.
type OpenTelekomCloudDNSProviderConfig struct {
	// Region is the OTC region of the credentials: "eu-de" or "eu-nl".
	// Optional, defaults to DefaultRegion.
	Region string `json:"region,omitempty"`
	// ProjectName optionally scopes the credentials to an OTC project. Falls
	// back to the OS_PROJECT_NAME environment variable when empty.
	ProjectName string `json:"projectName,omitempty"`
	// AccessKeySecretRef references the Secret key holding the access key. Required.
	AccessKeySecretRef *corev1.SecretKeySelector `json:"accessKeySecretRef,omitempty"`
	// SecretKeySecretRef references the Secret key holding the secret key. Required.
	SecretKeySecretRef *corev1.SecretKeySelector `json:"secretKeySecretRef,omitempty"`
}

// OpenTelekomCloudDNSProviderSecrets is a structure that is used to load the credentials from
// environment variables when solving a DNS01 challenge locally as the config.json
// refers only to Kubernetes secrets for the Open Telekom Cloud Access and Secret keys.
//
// **DESIGN NOTE**
//
// Access and Secret keys could had been set as environment variables for the Webhook
// and not for each Solver, but in that case we would be limiting each Webhook to a
// specific Domain/Project. Moving the credential keys as environment variables defined
// individually for each Solver, via a SecretRef and not directly, gives us the flexibility
// to work with multiple tenants from the same Webhook.
type OpenTelekomCloudDNSProviderSecrets struct {
	AccessKey string `env:"OS_ACCESS_KEY,required"`
	SecretKey string `env:"OS_SECRET_KEY,required"`
}

// DefaultRegion is used when the solver config does not set a region.
const DefaultRegion = "eu-de"

// regionIdentityEndpoints lists the supported regions and their IAM endpoints.
// The IAM endpoint is never built from user input. Only regions with verified
// endpoints are listed (see decision D6).
var regionIdentityEndpoints = map[string]string{
	"eu-de": "https://iam.eu-de.otc.t-systems.com:443/v3",
	"eu-nl": "https://iam.eu-nl.otc.t-systems.com:443/v3",
}

// SupportedRegions returns the supported regions in sorted order.
func SupportedRegions() []string {
	regions := make([]string, 0, len(regionIdentityEndpoints))
	for r := range regionIdentityEndpoints {
		regions = append(regions, r)
	}
	slices.Sort(regions)
	return regions
}

// identityEndpoint returns the IAM endpoint for a supported region.
func identityEndpoint(region string) (string, error) {
	endpoint, ok := regionIdentityEndpoints[region]
	if !ok {
		return "", fmt.Errorf("unsupported region %q, supported regions: %s",
			region, strings.Join(SupportedRegions(), ", "))
	}
	return endpoint, nil
}

// ParseConfig decodes and validates the solver configuration.
//
// Unknown fields are rejected to catch typos. ProjectName is trimmed and falls
// back to OS_PROJECT_NAME (see ResolveProjectName).
func ParseConfig(cfgJSON *extapi.JSON) (OpenTelekomCloudDNSProviderConfig, error) {
	cfg := OpenTelekomCloudDNSProviderConfig{}
	if cfgJSON == nil || len(bytes.TrimSpace(cfgJSON.Raw)) == 0 {
		return cfg, errors.New("solver config is missing")
	}

	dec := json.NewDecoder(bytes.NewReader(cfgJSON.Raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("decoding solver config: %w", err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return cfg, errors.New("decoding solver config: unexpected data after the JSON object")
	}

	cfg.Region = strings.TrimSpace(cfg.Region)
	if cfg.Region == "" {
		cfg.Region = DefaultRegion
	}
	cfg.ProjectName = ResolveProjectName(cfg)

	if err := cfg.validate(); err != nil {
		return cfg, fmt.Errorf("invalid solver config: %w", err)
	}
	return cfg, nil
}

func (c OpenTelekomCloudDNSProviderConfig) validate() error {
	var errs []error
	if _, err := identityEndpoint(c.Region); err != nil {
		errs = append(errs, err)
	}
	errs = append(errs,
		validateSecretRef("accessKeySecretRef", c.AccessKeySecretRef),
		validateSecretRef("secretKeySecretRef", c.SecretKeySecretRef),
	)
	return errors.Join(errs...)
}

func validateSecretRef(field string, ref *corev1.SecretKeySelector) error {
	if ref == nil {
		return fmt.Errorf("%s is required", field)
	}
	var errs []error
	if strings.TrimSpace(ref.Name) == "" {
		errs = append(errs, fmt.Errorf("%s.name is required", field))
	}
	if strings.TrimSpace(ref.Key) == "" {
		errs = append(errs, fmt.Errorf("%s.key is required", field))
	}
	return errors.Join(errs...)
}

// ResolveProjectName returns the project name from the config if set,
// otherwise it falls back to the OS_PROJECT_NAME environment variable
// when available. Both values are trimmed of surrounding whitespace.
func ResolveProjectName(config OpenTelekomCloudDNSProviderConfig) string {
	if name := strings.TrimSpace(config.ProjectName); name != "" {
		return name
	}

	return strings.TrimSpace(os.Getenv("OS_PROJECT_NAME"))
}
