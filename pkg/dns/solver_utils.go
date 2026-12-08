package dns

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/caarlos0/env/v11"
	"github.com/cert-manager/cert-manager/pkg/acme/webhook/apis/acme/v1alpha1"
	golangsdk "github.com/opentelekomcloud/gophertelekomcloud"
	"github.com/opentelekomcloud/gophertelekomcloud/openstack"
	"github.com/opentelekomcloud/gophertelekomcloud/openstack/dns/v2/recordsets"
	"github.com/opentelekomcloud/gophertelekomcloud/openstack/dns/v2/zones"
	"github.com/pkg/errors"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/klog/v2"
)

const (
	authURL          string = "https://iam.%s.otc.t-systems.com:443/v3"
	txtRecordSetType string = "TXT"
)

func (s *OpenTelekomCloudDNSProviderSolver) setOpenTelekomCloudDNSServiceClient(ch *v1alpha1.ChallengeRequest) error {
	if s.dnsClient != nil {
		return nil
	}

	config, err := loadConfig(ch.Config)
	if err != nil {
		return errors.Wrap(err, "loading challenge-request config failed")
	}

	klog.V(verbosity).Info("loaded challenge request config")

	inCluster := false
	secret := &OpenTelekomCloudDNSProviderSecrets{}
	err = env.Parse(secret)
	if err != nil {
		klog.V(verbosity).Info("no ak/sk pair found in env variables, falling back to kubernetes secrets")
		inCluster = true
	}

	if inCluster {
		secret, err = s.getOpenTelekomCloudDNSProviderSecrets(config, ch)
		if err != nil {
			return errors.Wrap(err, "failed to load access and secret keys")
		}
	}

	authOpts := golangsdk.AKSKAuthOptions{
		IdentityEndpoint: fmt.Sprintf(authURL, config.Region),
		AccessKey:        secret.AccessKey,
		SecretKey:        secret.SecretKey,
	}

	if config.ProjectName != "" {
		authOpts.ProjectName = config.ProjectName
	}

	endpointOpts := golangsdk.EndpointOpts{
		Region: config.Region,
	}

	providerClient, err := openstack.AuthenticatedClient(authOpts)
	if err != nil {
		return errors.Wrap(err, "creating an opentelekomcloud provider client failed")
	}

	dnsServiceClient, err := openstack.NewDNSV2(providerClient, endpointOpts)
	if err != nil {
		return errors.Wrap(err, "creating an opentelekomcloud dns service client failed")
	}

	klog.V(verbosity).Info("created an opentelekomcloud dns service client")

	s.dnsClient = dnsServiceClient
	return nil
}

func (s *OpenTelekomCloudDNSProviderSolver) getOpenTelekomCloudDNSProviderSecrets(
	config OpenTelekomCloudDNSProviderConfig,
	ch *v1alpha1.ChallengeRequest,
) (*OpenTelekomCloudDNSProviderSecrets, error) {
	ak, err := s.getSecret(ch.ResourceNamespace, config.AccessKeySecretRef)
	if err != nil {
		return nil, err
	}

	sk, err := s.getSecret(ch.ResourceNamespace, config.SecretKeySecretRef)
	if err != nil {
		return nil, err
	}

	secret := OpenTelekomCloudDNSProviderSecrets{
		AccessKey: ak,
		SecretKey: sk,
	}

	return &secret, nil
}

func (s *OpenTelekomCloudDNSProviderSolver) getSecret(namespace string, secretKeyRef *corev1.SecretKeySelector) (string, error) {
	secret, err := s.k8sClient.CoreV1().Secrets(namespace).Get(s.context, secretKeyRef.Name, metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("could not fetch secret %s: %w", secretKeyRef.Name, err)
	}

	data, ok := secret.Data[secretKeyRef.Key]
	if !ok {
		return "", fmt.Errorf("could not get key %s in secret %s", secretKeyRef.Key, secretKeyRef.Name)
	}

	klog.V(verbosity).Info(fmt.Sprintf("fetched secret: %s", secretKeyRef.Name))
	return string(data), nil
}

func (s *OpenTelekomCloudDNSProviderSolver) getResolvedZone(ch *v1alpha1.ChallengeRequest) (*zones.Zone, error) {
	action := strings.ToLower(string(ch.Action))

	listOpts := zones.ListOpts{
		Name: ch.ResolvedZone,
	}

	allPages, err := zones.List(s.dnsClient, listOpts).AllPages()
	if err != nil {
		return nil, errors.Wrap(err, fmt.Sprintf("%s up failed", action))
	}

	allZones, err := zones.ExtractZones(allPages)
	if err != nil {
		return nil, errors.Wrap(err, fmt.Sprintf("%s up failed", strings.ToLower(string(ch.Action))))
	}

	if len(allZones) < 1 {
		return nil, fmt.Errorf("found %v while expecting 1 for zone %s", len(allZones), ch.ResolvedZone)
	}

	minZoneNameLength := 256
	zoneIdx := 0

	for idx, zone := range allZones {
		if len(zone.Name) < minZoneNameLength {
			minZoneNameLength = len(zone.Name)
			zoneIdx = idx
		}
	}

	return &allZones[zoneIdx], nil
}

func (s *OpenTelekomCloudDNSProviderSolver) getTxtRecordSetsByZone(ch *v1alpha1.ChallengeRequest, zone *zones.Zone) ([]recordsets.RecordSet, error) {
	action := strings.ToLower(string(ch.Action))

	recordsetsListOpts := recordsets.ListOpts{
		Name: ch.ResolvedFQDN,
		Type: txtRecordSetType,
		Data: getQuotedString(ch.Key),
	}

	allRecordPages, err := recordsets.ListByZone(s.dnsClient, zone.ID, recordsetsListOpts).AllPages()
	if err != nil {
		return nil, errors.Wrap(err, fmt.Sprintf("%s failed", action))
	}

	allRecordSets, err := recordsets.ExtractRecordSets(allRecordPages)
	if err != nil {
		return nil, errors.Wrap(err, fmt.Sprintf("%s failed", action))
	}

	return allRecordSets, nil
}

func getQuotedString(s string) string {
	if strings.HasPrefix(s, "\"") && strings.HasSuffix(s, "\"") {
		return s
	}
	return strconv.Quote(s)
}
