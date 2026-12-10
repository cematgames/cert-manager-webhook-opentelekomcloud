package dns

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/cert-manager/cert-manager/pkg/acme/webhook/apis/acme/v1alpha1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/klog/v2"
)

const (
	solverReferenceName = "opentelekomcloud"

	// operationTimeout bounds one Present or CleanUp call, including reading
	// the Secret, all OTC requests, retries and waiting for a PENDING_*
	// recordset. It stays below the default pod terminationGracePeriodSeconds
	// (30s), so an operation that is in flight when the pod is stopped can
	// finish. An operation that runs out of time returns an error, and
	// cert-manager calls it again; Present and CleanUp are idempotent.
	operationTimeout = 25 * time.Second
)

// OpenTelekomCloudDNSProviderSolver implements the cert-manager webhook
// Solver interface for Open Telekom Cloud DNS.
//
// The solver holds no OTC client or credentials. Every Present and CleanUp
// reads the issuer's Secret and builds its own client, so issuers with
// different credentials never share a client.
type OpenTelekomCloudDNSProviderSolver struct {
	// ctx is the solver's lifetime, from the constructor. Once it is
	// cancelled, the solver refuses new operations and cannot be initialized
	// again. Operations already running are not cancelled by it.
	ctx    context.Context
	cancel context.CancelFunc

	// mu guards the state set by Initialize. cert-manager's conformance suite
	// initializes the same solver once per sub-suite and closes the previous
	// stopCh in between, so a stop signal ends only that initialization.
	mu        sync.RWMutex
	k8sClient kubernetes.Interface
	active    context.Context    // nil until initialized; cancelled when its stopCh closes
	stop      context.CancelFunc // cancels active

	newDNSAPI dnsAPIFactory

	// locks serialises operations on the same TXT recordset (decision D1).
	locks keyedMutex
	retry retryPolicy
}

// NewOpenTelekomCloudDNSProviderSolver returns a solver. Cancelling ctx, or
// stopping the webhook, makes it refuse new operations.
func NewOpenTelekomCloudDNSProviderSolver(ctx context.Context) *OpenTelekomCloudDNSProviderSolver {
	ctx, cancel := context.WithCancel(ctx)
	return &OpenTelekomCloudDNSProviderSolver{
		ctx:       ctx,
		cancel:    cancel,
		newDNSAPI: newOTCDNSAPI,
		retry:     defaultRetryPolicy,
	}
}

// Name is used as the name for this DNS solver when referencing it on the ACME
// Issuer resource.
func (s *OpenTelekomCloudDNSProviderSolver) Name() string {
	return solverReferenceName
}

// Initialize is called when the webhook starts. It creates the Kubernetes
// client used to read credential Secrets, and stops accepting new operations
// when stopCh is closed. A later Initialize call (as the conformance suite
// makes) starts accepting operations again.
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
	active, stop := context.WithCancel(s.ctx)

	s.mu.Lock()
	if s.stop != nil {
		s.stop() // ends the previous initialization's stop goroutine
	}
	s.k8sClient, s.active, s.stop = client, active, stop
	s.mu.Unlock()

	go func() {
		select {
		case <-stopCh:
			klog.InfoS("stop signal received, refusing new challenge operations")
			stop()
		case <-active.Done():
		}
	}()

	klog.InfoS("initialized solver", "solver", solverReferenceName)
	return nil
}

// Present adds the challenge's value to the TXT recordset of
// ch.ResolvedFQDN, creating the recordset if needed. Other values are kept.
// Calling it again with the same value is a no-op.
func (s *OpenTelekomCloudDNSProviderSolver) Present(ch *v1alpha1.ChallengeRequest) error {
	return s.run(ch, "present", s.txtOperation(ch, addTXT(ch.Key)))
}

// CleanUp removes the challenge's value from the TXT recordset of
// ch.ResolvedFQDN and keeps the other values. It deletes the recordset only
// when no value is left. Calling it again is a no-op.
func (s *OpenTelekomCloudDNSProviderSolver) CleanUp(ch *v1alpha1.ChallengeRequest) error {
	return s.run(ch, "cleanup", s.txtOperation(ch, removeTXT(ch.Key)))
}

// txtOperation returns the operation that finds the challenge's public zone
// and applies change to the TXT recordset of ch.ResolvedFQDN in it.
func (s *OpenTelekomCloudDNSProviderSolver) txtOperation(ch *v1alpha1.ChallengeRequest, change txtChange) operation {
	return func(ctx context.Context, api dnsAPI, cfg OpenTelekomCloudDNSProviderConfig) error {
		z, err := api.FindPublicZone(ch.ResolvedZone)
		if err != nil {
			return err
		}
		logger := klog.FromContext(ctx).WithValues("zoneID", z.ID)
		logger.V(4).Info("found public zone")
		return s.changeTXT(klog.NewContext(ctx, logger), api, z.ID, ch.ResolvedFQDN, cfg.TTL, change)
	}
}

// operation is one challenge operation, run with an OTC client built for it.
type operation func(ctx context.Context, api dnsAPI, cfg OpenTelekomCloudDNSProviderConfig) error

// run performs one challenge operation: it parses the config, reads the
// issuer's credentials, builds an OTC client for this operation only, and
// calls fn. Returned errors and log lines never contain the credentials.
func (s *OpenTelekomCloudDNSProviderSolver) run(ch *v1alpha1.ChallengeRequest, action string, fn operation) error {
	logger := klog.Background().WithValues(
		"action", action, "fqdn", ch.ResolvedFQDN, "zone", ch.ResolvedZone,
		"namespace", ch.ResourceNamespace, "uid", ch.UID)

	s.mu.RLock()
	k8sClient, active := s.k8sClient, s.active
	s.mu.RUnlock()

	if active == nil {
		err := fmt.Errorf("%s %s: solver is not initialized", action, ch.ResolvedFQDN)
		logger.Error(err, "challenge operation refused")
		return err
	}
	if active.Err() != nil {
		err := fmt.Errorf("%s %s: webhook is shutting down", action, ch.ResolvedFQDN)
		logger.Error(err, "challenge operation refused")
		return err
	}

	// Detach from the stop signal so that stopping the webhook does not abort
	// an operation half-way. The timeout still bounds it.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(active), operationTimeout)
	defer cancel()
	ctx = klog.NewContext(ctx, logger)

	start := time.Now()
	logger.Info("starting challenge operation")

	var creds credentials
	err := func() error {
		cfg, err := ParseConfig(ch.Config)
		if err != nil {
			return err
		}
		creds, err = loadCredentials(ctx, k8sClient, ch.ResourceNamespace, cfg)
		if err != nil {
			return err
		}
		api, err := s.newDNSAPI(ctx, cfg, creds)
		if err != nil {
			return err
		}
		return fn(ctx, api, cfg)
	}()
	if err != nil {
		err = creds.redact(fmt.Errorf("%s %s in zone %s: %w", action, ch.ResolvedFQDN, ch.ResolvedZone, err))
		logger.Error(err, "challenge operation failed", "duration", time.Since(start).Round(time.Millisecond))
		return err
	}

	logger.Info("completed challenge operation", "duration", time.Since(start).Round(time.Millisecond))
	return nil
}
