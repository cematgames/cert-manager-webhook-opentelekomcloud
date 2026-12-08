package dns

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/cert-manager/cert-manager/pkg/acme/webhook/apis/acme/v1alpha1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/klog/v2"
)

const (
	solverReferenceName = "opentelekomcloud"

	// operationTimeout bounds one Present or CleanUp call, including reading
	// the Secret and all OTC requests. It stays below the default pod
	// terminationGracePeriodSeconds (30s), so an operation that is in flight
	// when the pod is stopped can finish.
	operationTimeout = 25 * time.Second
)

// OpenTelekomCloudDNSProviderSolver implements the cert-manager webhook
// Solver interface for Open Telekom Cloud DNS.
//
// The solver holds no OTC client or credentials. Every Present and CleanUp
// reads the issuer's Secret and builds its own client, so issuers with
// different credentials never share a client.
type OpenTelekomCloudDNSProviderSolver struct {
	// ctx is cancelled when the webhook stops. New operations are refused
	// after that. Operations already running are not cancelled by it.
	ctx    context.Context
	cancel context.CancelFunc

	k8sClient kubernetes.Interface
	newDNSAPI dnsAPIFactory
}

// NewOpenTelekomCloudDNSProviderSolver returns a solver. Cancelling ctx, or
// stopping the webhook, makes it refuse new operations.
func NewOpenTelekomCloudDNSProviderSolver(ctx context.Context) *OpenTelekomCloudDNSProviderSolver {
	ctx, cancel := context.WithCancel(ctx)
	return &OpenTelekomCloudDNSProviderSolver{
		ctx:       ctx,
		cancel:    cancel,
		newDNSAPI: newOTCDNSAPI,
	}
}

// Name is used as the name for this DNS solver when referencing it on the ACME
// Issuer resource.
func (s *OpenTelekomCloudDNSProviderSolver) Name() string {
	return solverReferenceName
}

// Initialize is called once when the webhook starts. It creates the
// Kubernetes client used to read credential Secrets, and stops accepting new
// operations when stopCh is closed.
func (s *OpenTelekomCloudDNSProviderSolver) Initialize(kubeClientConfig *rest.Config, stopCh <-chan struct{}) error {
	client, err := kubernetes.NewForConfig(kubeClientConfig)
	if err != nil {
		return fmt.Errorf("initializing %s solver: creating kubernetes client: %w", solverReferenceName, err)
	}
	return s.initialize(client, stopCh)
}

func (s *OpenTelekomCloudDNSProviderSolver) initialize(client kubernetes.Interface, stopCh <-chan struct{}) error {
	if err := s.ctx.Err(); err != nil {
		return fmt.Errorf("initializing %s solver: %w", solverReferenceName, err)
	}
	s.k8sClient = client

	go func() {
		select {
		case <-stopCh:
			klog.InfoS("stop signal received, refusing new challenge operations")
			s.cancel()
		case <-s.ctx.Done():
		}
	}()

	klog.InfoS("initialized solver", "solver", solverReferenceName)
	return nil
}

// Present creates the TXT record for the challenge.
// It must tolerate being called several times with the same value.
func (s *OpenTelekomCloudDNSProviderSolver) Present(ch *v1alpha1.ChallengeRequest) error {
	return s.run(ch, "present", func(api dnsAPI) error {
		z, err := api.FindPublicZone(ch.ResolvedZone)
		if err != nil {
			return err
		}
		rs, err := api.GetTXT(z.ID, ch.ResolvedFQDN)
		if err != nil {
			return err
		}
		value := quoteTXT(ch.Key)
		if rs == nil {
			return api.CreateTXT(z.ID, ch.ResolvedFQDN, []string{value}, 0)
		}
		// TODO(phase 4): add the value to the existing ones instead of
		// replacing them (F2).
		return api.UpdateTXT(z.ID, rs.ID, []string{value})
	})
}

// CleanUp removes the TXT record for the challenge. If several values exist
// for the same name, only the challenge's own value should be removed.
func (s *OpenTelekomCloudDNSProviderSolver) CleanUp(ch *v1alpha1.ChallengeRequest) error {
	return s.run(ch, "cleanup", func(api dnsAPI) error {
		z, err := api.FindPublicZone(ch.ResolvedZone)
		if err != nil {
			return err
		}
		rs, err := api.GetTXT(z.ID, ch.ResolvedFQDN)
		if err != nil {
			return err
		}
		if rs == nil {
			klog.V(4).InfoS("no TXT recordset to clean up", "fqdn", ch.ResolvedFQDN, "zone", ch.ResolvedZone)
			return nil
		}
		// TODO(phase 4): remove only this challenge's value and keep the
		// others (F3).
		err = api.DeleteRecordSet(z.ID, rs.ID)
		if errors.Is(err, errNotFound) {
			return nil
		}
		return err
	})
}

// run performs one challenge operation: it parses the config, reads the
// issuer's credentials, builds an OTC client for this operation only, and
// calls fn. Returned errors and log lines never contain the credentials.
func (s *OpenTelekomCloudDNSProviderSolver) run(ch *v1alpha1.ChallengeRequest, action string, fn func(dnsAPI) error) error {
	logger := klog.Background().WithValues(
		"action", action, "fqdn", ch.ResolvedFQDN, "zone", ch.ResolvedZone, "uid", ch.UID)

	if s.ctx.Err() != nil {
		err := fmt.Errorf("%s %s: webhook is shutting down", action, ch.ResolvedFQDN)
		logger.Error(err, "challenge operation refused")
		return err
	}
	if s.k8sClient == nil {
		return fmt.Errorf("%s %s: solver is not initialized", action, ch.ResolvedFQDN)
	}

	// Detach from s.ctx so that stopping the webhook does not abort an
	// operation half-way. The timeout still bounds it.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(s.ctx), operationTimeout)
	defer cancel()

	logger.Info("starting challenge operation")

	var creds credentials
	err := func() error {
		cfg, err := ParseConfig(ch.Config)
		if err != nil {
			return err
		}
		creds, err = loadCredentials(ctx, s.k8sClient, ch.ResourceNamespace, cfg)
		if err != nil {
			return err
		}
		api, err := s.newDNSAPI(ctx, cfg, creds)
		if err != nil {
			return err
		}
		return fn(api)
	}()
	if err != nil {
		err = creds.redact(fmt.Errorf("%s %s in zone %s: %w", action, ch.ResolvedFQDN, ch.ResolvedZone, err))
		logger.Error(err, "challenge operation failed")
		return err
	}

	logger.Info("completed challenge operation")
	return nil
}

// quoteTXT returns value as a quoted TXT string, as OTC expects.
func quoteTXT(value string) string {
	if len(value) >= 2 && strings.HasPrefix(value, `"`) && strings.HasSuffix(value, `"`) {
		return value
	}
	return strconv.Quote(value)
}
