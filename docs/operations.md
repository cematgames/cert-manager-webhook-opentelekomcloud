# Operations

Upgrade and maintenance of the webhook. For installation see the [README](../README.md); for credentials and RBAC see
[security.md](security.md) and [iam.md](iam.md).

## Compatibility

| Component | Supported | Notes |
|---|---|---|
| Kubernetes | ≥ 1.32 | The conformance suite uses envtest 1.35. Target: OTC CCE. |
| cert-manager | ≥ 1.20 | The webhook is built against cert-manager v1.21 libraries. The chart never installs cert-manager. |
| OTC regions | `eu-de`, `eu-nl` | Public zones are served by `eu-de`; see [security.md](security.md#known-limitations). |

The webhook API (`webhook.acme.cert-manager.io/v1alpha1` `ChallengePayload`) has been stable across cert-manager
releases. When cert-manager changes it, update `github.com/cert-manager/cert-manager` in `go.mod` to the cluster's
minor version and run `make test test-conformance`.

## Upgrade the webhook

1. Read the [CHANGELOG](../CHANGELOG.md) for breaking changes.
2. Bump `targetRevision` (ArgoCD) or `--version` (Helm) to the new chart version. The released chart pins the image by
   digest, so chart version and image always match.
3. Check the rollout: `kubectl -n cert-manager rollout status deploy/<release>`, then the `APIService`:
   `kubectl get apiservice v1alpha1.acme.opentelekomcloud.com` must be `Available=True`.

The Deployment uses the `Recreate` strategy: the old pod stops before the new one starts, because two pods writing the
same name lose TXT values (see [architecture.md](architecture.md#concurrency-decision-d1)). The webhook's API is
unavailable for a few seconds during a rollout; cert-manager retries challenges. An operation in flight on the old pod
finishes within the 25 s operation timeout, before the 30 s grace period ends.

> [!IMPORTANT]
> Chart 0.4.0 changed the Deployment selector to `app.kubernetes.io/*` labels. A release installed from an older chart
> (upstream, ≤ 0.3.x) cannot be upgraded in place: uninstall it, then install 0.4.0. Wait until no challenge
> is pending (`kubectl get challenges -A`).

## Upgrade cert-manager

The webhook does not depend on a specific cert-manager patch version. Before a cert-manager minor upgrade:

- Check cert-manager's release notes for changes to the webhook API or `--cluster-resource-namespace`.
- If `--cluster-resource-namespace` changes, change `secretAccess.namespace` and move the credentials Secret with it.
- If cert-manager's ServiceAccount name or namespace changes, set `certManager.serviceAccountName` /
  `certManager.namespace`.

## Rotate the OTC access key

OTC access keys do not expire; an IAM user can hold two at a time.

1. Create a second access key for the webhook user (console: *My Credentials → Access Keys*, or IAM admin).
2. Update the Secret (via your secret tooling). The webhook reads the Secret for every challenge: no restart is needed.
3. Trigger a challenge (e.g. `cmctl renew <certificate>` on a test certificate) or wait for the next renewal, and check
   the logs for `completed challenge operation`.
4. Delete the old key.

To change the **Secret name**, add the new name to `secretAccess.secretNames` first, roll out the chart, then switch the
issuers, then remove the old name.

## Rotate the webhook's serving certificate

The chart creates a CA and a serving certificate through cert-manager (`pki.caDuration`, default 5 years;
`pki.servingCertificateDuration`, default 1 year). cert-manager renews both automatically, and cainjector updates the
`APIService` `caBundle`. Nothing to do, unless cainjector is disabled.

## Dependency updates

| What | How | When |
|---|---|---|
| GitHub Actions | Dependabot (SHA pins), weekly | Merge after CI is green. |
| Base images (`golang`, `distroless`) | Dependabot (digest pins), weekly | Merge after CI and the Grype scan are green. |
| Go modules | Dependabot **security updates only** (enable in the repo settings) | On a CVE. `make vuln` must stay clean. |
| Go toolchain | Edit `toolchain` in `go.mod` and the `golang` image in the `Dockerfile` | On Go security releases. |
| cert-manager library | Manual, see [Compatibility](#compatibility) | With the cluster's cert-manager minor version. |
| `gophertelekomcloud` | Manual | When a fix or OTC API change is needed; run `make test-integration` afterwards. |
| Lint / scan tools | `GOLANGCI_LINT_VERSION`, `GOVULNCHECK_VERSION`, `SETUP_ENVTEST_VERSION` in the `Makefile` | As needed. |

After any update: `make test lint vuln helm-lint`. After changes to `pkg/dns/otc.go`, `records.go` or the SDK, also
`make test-integration test-conformance` against the test zone, and record the run in [test-results.md](test-results.md).

## Release

1. Update `version` and `appVersion` in `charts/cert-manager-webhook-opentelekomcloud/Chart.yaml` (`X.Y.Z` /
   `vX.Y.Z`) and the [CHANGELOG](../CHANGELOG.md).
2. Merge to `master`, then push the tag `vX.Y.Z`. [release.yml](../.github/workflows/release.yml) runs CI, builds and
   scans the multi-arch image, pushes and signs it, pushes the chart with the pinned digest, and creates the GitHub
   release.
3. After the first release, set the GHCR image and chart packages to public (they start private).

## Monitoring and troubleshooting

There are no metrics. Use the logs (structured `klog`; see [architecture.md](architecture.md#logging)) and the
cert-manager resources:

```bash
kubectl get certificates,certificaterequests,orders,challenges -A
kubectl describe challenge <name> -n <namespace>          # the webhook's error is in .status.reason
kubectl logs -n cert-manager deploy/<release> | grep 'challenge operation'
```

Set `debug: true` in the chart values for every read, write, wait and retry (`--v=4`). Common errors are listed in the
README's [Troubleshooting](../README.md#troubleshooting) section.
