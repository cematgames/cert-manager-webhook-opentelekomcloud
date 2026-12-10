> [!NOTE]
> This repository, [cematgames/cert-manager-webhook-opentelekomcloud](https://github.com/cematgames/cert-manager-webhook-opentelekomcloud),
> is a fork of [akyriako/cert-manager-webhook-opentelekomcloud](https://github.com/akyriako/cert-manager-webhook-opentelekomcloud).

# ACME webhook for Open Telekom Cloud DNS

A [cert-manager](https://cert-manager.io/) DNS-01 webhook for [Open Telekom Cloud (OTC) DNS](https://www.open-telekom-cloud.com/en/products-services/core-services/domain-name-service).
cert-manager uses it to prove domain ownership to an ACME CA such as Let's Encrypt, including for wildcard
certificates. The webhook only adds and removes `_acme-challenge` TXT values; cert-manager handles Certificates,
Gateways and Ingresses.

- Each challenge uses its own issuer's credentials; nothing is cached between challenges.
- `Present` adds its value and `CleanUp` removes only its value. Other TXT values on the same name are kept, so
  wildcard + apex certificates work.
- Exact public-zone and recordset matching, read-after-write verification, bounded retries and timeouts.
- The chart creates no Secrets and grants `get` on named Secrets in one namespace only. Non-root, read-only,
  distroless image; signed releases with SBOM and provenance.

More: [architecture](docs/architecture.md) · [security](docs/security.md) · [OTC IAM policy](docs/iam.md) ·
[operations](docs/operations.md) · [test results](docs/test-results.md) · [changelog](CHANGELOG.md)

> [!WARNING]
> No release has been published yet. The integration and strict conformance tests pass against a real OTC account
> (tested on `eu-de` only; see [test results](docs/test-results.md)). Releases are built from a `vX.Y.Z` tag by
> [release.yml](.github/workflows/release.yml): the image goes to `ghcr.io/cematgames/cert-manager-webhook-opentelekomcloud`
> and the chart to `oci://ghcr.io/cematgames/charts`. Until then, build and push your own with
> `make docker-push helm-push REGISTRY=<host> REGISTRY_NAMESPACE=<namespace>`.

## Requirements

- Kubernetes ≥ 1.32 (e.g. OTC CCE) and cert-manager ≥ 1.20, installed separately. The chart never installs cert-manager.
- A **public** OTC DNS zone that holds the names to validate (or a zone that `_acme-challenge` CNAMEs point to).
- A dedicated OTC IAM user with programmatic access and the minimum DNS policy from [docs/iam.md](docs/iam.md).

## Install

### 1. Credentials Secret

Create a Secret with the IAM user's access key and secret key, in cert-manager's cluster resource namespace (default
`cert-manager`), with your own secret tooling (External Secrets, Sealed Secrets, …). The chart never takes credentials
as values. Its plain form:

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: cert-manager-webhook-opentelekomcloud-creds
  namespace: cert-manager
type: Opaque
stringData:
  accessKey: "<ACCESS_KEY>"
  secretKey: "<SECRET_KEY>"
```

### 2. Webhook

With Helm:

```bash
helm upgrade --install cert-manager-webhook-opentelekomcloud \
  oci://ghcr.io/cematgames/charts/cert-manager-webhook-opentelekomcloud --version 0.4.0 \
  --namespace cert-manager
```

With ArgoCD:

```yaml
apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: cert-manager-webhook-opentelekomcloud
  namespace: argocd
spec:
  project: default
  source:
    repoURL: ghcr.io/cematgames/charts   # register it as a Helm repository with enableOCI: "true"
    chart: cert-manager-webhook-opentelekomcloud
    targetRevision: 0.4.0
    helm:
      valuesObject:
        secretAccess:
          namespace: cert-manager
          secretNames:
            - cert-manager-webhook-opentelekomcloud-creds
  destination:
    server: https://kubernetes.default.svc
    namespace: cert-manager
  syncPolicy:
    automated: {}
```

The chart renders the same output on every sync: no `lookup`, no random values, no generated Secrets.

### Verify the image

The released chart pulls the image by digest. Images and charts are signed with cosign (keyless, GitHub OIDC); the
image carries an SPDX SBOM and SLSA build provenance.

```bash
cosign verify ghcr.io/cematgames/cert-manager-webhook-opentelekomcloud:v0.4.0 \
  --certificate-identity-regexp '^https://github.com/cematgames/cert-manager-webhook-opentelekomcloud/' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

## Usage

### ClusterIssuer

```yaml
apiVersion: cert-manager.io/v1
kind: ClusterIssuer
metadata:
  name: letsencrypt-staging-otc
spec:
  acme:
    email: you@example.com
    server: https://acme-staging-v02.api.letsencrypt.org/directory
    privateKeySecretRef:
      name: letsencrypt-staging-otc-account-key
    solvers:
      - dns01:
          webhook:
            groupName: acme.opentelekomcloud.com
            solverName: opentelekomcloud
            config:
              region: eu-de
              accessKeySecretRef:
                name: cert-manager-webhook-opentelekomcloud-creds
                key: accessKey
              secretKeySecretRef:
                name: cert-manager-webhook-opentelekomcloud-creds
                key: secretKey
```

Switch `server` to `https://acme-v02.api.letsencrypt.org/directory` once staging works.

A namespaced `Issuer` works too, but only in `secretAccess.namespace`: the webhook reads the Secret from the Issuer's
namespace and may read Secrets in that one namespace only.

#### Solver config reference (`webhook.config`)

| Field | Required | Default | Description |
|---|---|---|---|
| `accessKeySecretRef` | yes | | `name` and `key` of the Secret entry holding the access key. The Secret must be listed in the chart's `secretAccess.secretNames`. |
| `secretKeySecretRef` | yes | | Same for the secret key. |
| `region` | no | `eu-de` | OTC region of the credentials: `eu-de` or `eu-nl`. Tested on `eu-de` only. |
| `projectName` | no | chart's `opentelekomcloud.projectName` | OTC project to scope the credentials to (e.g. `eu-de_myproject`). |
| `ttl` | no | `300` | TTL in seconds (1–86400) of TXT recordsets the webhook creates. An existing recordset keeps its TTL. |

`solverName` is always `opentelekomcloud`; `groupName` must match the chart's `groupName`. Unknown fields are
rejected, so a typo fails the challenge with a clear error.

### Certificate

```yaml
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: dev-example-com
  namespace: web
spec:
  secretName: dev-example-com-tls
  dnsNames:
    - dev.example.com
    - "*.dev.example.com"
  issuerRef:
    kind: ClusterIssuer
    name: letsencrypt-staging-otc
```

The apex and the wildcard share the TXT name `_acme-challenge.dev.example.com.`; the webhook keeps both values.

### Gateway API

cert-manager creates Certificates for annotated Gateways when its Gateway API support is enabled (cert-manager Helm
values: `config.enableGatewayAPI: true`). The webhook needs no change for this.

```yaml
apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata:
  name: web
  namespace: web
  annotations:
    cert-manager.io/cluster-issuer: letsencrypt-staging-otc
spec:
  gatewayClassName: traefik   # any Gateway API implementation
  listeners:
    - name: https-wildcard
      hostname: "*.dev.example.com"
      port: 443
      protocol: HTTPS
      tls:
        mode: Terminate
        certificateRefs:
          - name: dev-example-com-tls
```

### Delegating challenges with a CNAME

To keep the webhook's credentials away from your production zone, point `_acme-challenge.<name>` with a CNAME at a
zone that only the webhook can change, and set `cnameStrategy: Follow` on the solver:

```yaml
solvers:
  - dns01:
      cnameStrategy: Follow
      webhook: { ... }
```

See [docs/iam.md](docs/iam.md#blast-radius) for why.

## Chart values

All values are in [values.yaml](charts/cert-manager-webhook-opentelekomcloud/values.yaml) and validated by
[values.schema.json](charts/cert-manager-webhook-opentelekomcloud/values.schema.json); unknown keys are rejected.

| Value | Default | Description |
|---|---|---|
| `groupName` | `acme.opentelekomcloud.com` | API group of the solver; issuers use it as `groupName`. |
| `secretAccess.namespace` | `cert-manager` | The only namespace in which the webhook may read Secrets. For ClusterIssuers, cert-manager's `--cluster-resource-namespace`. |
| `secretAccess.secretNames` | `[cert-manager-webhook-opentelekomcloud-creds]` | Secrets the webhook may `get` (at least one). |
| `opentelekomcloud.projectName` | `""` | Default `projectName` for issuers that set none. |
| `debug` | `false` | `true` adds `--v=4`: logs every OTC read, write and retry. Must be a boolean. |
| `certManager.namespace`, `certManager.serviceAccountName` | `cert-manager`, `cert-manager` | The cert-manager that may call the webhook. |
| `image.registry`, `image.repository`, `image.tag`, `image.digest` | GHCR, chart `appVersion` | Image reference; `digest` pins it. |
| `replicaCount` | `1` | Must be 1; the chart rejects other values. Two pods writing the same name lose TXT values (see [security.md](docs/security.md#known-limitations)). The Deployment uses `Recreate`, so old and new pod never overlap. |
| `resources`, `priorityClassName`, `topologySpreadConstraints`, `nodeSelector`, `tolerations`, `affinity` | | Scheduling. |
| `pki.caDuration`, `pki.servingCertificateDuration` | `43800h`, `8760h` | Lifetime of the webhook's own CA and serving certificate. |

## Troubleshooting

Start with the challenge (`kubectl describe challenge -n <ns> <name>`, field `Reason`) and the webhook's logs
(`kubectl logs -n cert-manager deploy/cert-manager-webhook-opentelekomcloud`). Each operation logs
`starting challenge operation` and then `completed challenge operation` or `challenge operation failed`, with `action`,
`fqdn`, `zone`, `zoneID`, `namespace`, `uid` and `duration`. Set `debug: true` for every step.

| Error | Cause and fix |
|---|---|
| `invalid solver config: …` / `decoding solver config: …` | Wrong `webhook.config`: an unknown field, unsupported region, missing secret ref or TTL out of range. Fix the issuer. |
| `…SecretRef: secret <ns>/<name> not found` | The Secret does not exist in the challenge's namespace. For ClusterIssuers that is cert-manager's cluster resource namespace. |
| `…SecretRef: reading secret <ns>/<name>: … forbidden` | The Secret is not in `secretAccess.secretNames`, or is in another namespace than `secretAccess.namespace`. |
| `…SecretRef: key "…" not found in secret` / `is empty` | Wrong `key` in the issuer, or an empty value. |
| `OTC authentication or authorization failed` | Wrong AK/SK, the policy is not assigned on the region project, or a wrong `projectName`. See [docs/iam.md](docs/iam.md). |
| `no public zone named <zone>` | cert-manager resolved a zone that is not a public zone in this OTC account (private zone, other account, missing delegation). Check `dig SOA <name>`. |
| `found N public zones named …` / `found N TXT recordsets named …` | Duplicates in the account; the webhook refuses to guess. Remove the duplicate. |
| `TXT recordset … is not in the intended state after 5 writes` | Another writer (Terraform, the console, a second webhook installation) keeps changing the same name. Don't manage `_acme-challenge` names elsewhere. |
| `giving up on …: context deadline exceeded` | OTC did not finish within 25 s (slow API, recordset stuck in `PENDING_*`). cert-manager retries; check the OTC status page if it persists. |
| `webhook is shutting down` | The pod is stopping. cert-manager retries on the new pod. |
| `APIService … not available` / `the server is currently unable to handle the request` | The webhook pod is not ready, or the serving certificate / CA injection is broken. Check the pod, `kubectl get apiservice v1alpha1.<groupName>` and the chart's Certificates. |

## Development

```bash
make help                 # all targets
make test                 # offline unit tests with -race
make lint vuln helm-lint  # golangci-lint, govulncheck, helm lint
make docker-build         # image (needs a Docker daemon)
```

Lint and test tools are installed at pinned versions into `_test/bin`. CI runs the same targets plus an image scan
([ci.yml](.github/workflows/ci.yml)).

### Integration and conformance tests (real OTC)

Both need a **disposable** public test zone and the AK/SK of the dedicated webhook IAM user (never an admin, never a
production zone). [test/terraform](test/terraform) creates both and guides through the run. See [docs/test-results.md](docs/test-results.md) for what they check and the recorded runs.

```bash
export OS_ACCESS_KEY=… OS_SECRET_KEY=…
make test-integration TEST_ZONE_NAME=acme-test.example.com.
make test-conformance TEST_ZONE_NAME=acme-test.example.com.
```

- `test-integration` runs the `integration`-tagged tests in `pkg/dns`: record lifecycle, OTC API behaviour (TTL
  limits, writes during `PENDING_*`, update semantics) and lost updates between two concurrent processes.
- `test-conformance` runs cert-manager's strict DNS-01 conformance suite (`conformance` tag) with envtest. It writes the
  keys into a temporary, gitignored Secret manifest in [testdata/opentelekomcloud](testdata/opentelekomcloud) and
  removes it afterwards. The webhook itself never reads these variables.
- Keep the trailing `.` in `TEST_ZONE_NAME`.

### Dev Container

[.devcontainer](.devcontainer) sets up Go, Docker in Docker, kubectl, Helm, kind and k9s, and creates a kind cluster with
cert-manager. It is optional; nothing in the build depends on it.

### Extending the solver config

Add the field to `OpenTelekomCloudDNSProviderConfig` in [pkg/dns/config.go](pkg/dns/config.go), validate it in
`validate()`, and document it in the [config reference](#solver-config-reference-webhookconfig). Never put credentials
in the config or in the webhook's environment: reference Secrets.
