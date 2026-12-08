
> [!NOTE]
> This repository, [cematgames/cert-manager-webhook-opentelekomcloud](https://github.com/cematgames/cert-manager-webhook-opentelekomcloud),
> is a fork of [akyriako/cert-manager-webhook-opentelekomcloud](https://github.com/akyriako/cert-manager-webhook-opentelekomcloud).

# ACME webhook for Open Telekom Cloud DNS

[Cert-manager](https://cert-manager.io/) DNS providers are integrations with various DNS (Domain Name System) service 
providers that allow cert-manager, a Kubernetes add-on, to automate the management of SSL/TLS certificates. 
DNS providers enable cert-manager to automatically perform challenges to prove domain ownership and obtain certificates 
from certificate authorities like [Let's Encrypt](https://letsencrypt.org/).

By configuring cert-manager with the compatible Open Telekom Cloud DNS provider, using this webhook, you can set up 
automatic certificate issuance and renewal for your Open Telekom Cloud CCE workloads without manual intervention. 
This automation is crucial for securing web applications and services deployed on CCE clusters.

## Installation

> [!WARNING]
> No release has been published yet. Releases are built from a `vX.Y.Z` tag by
> [release.yml](.github/workflows/release.yml): the image goes to `ghcr.io/cematgames/cert-manager-webhook-opentelekomcloud`
> and the chart to `oci://ghcr.io/cematgames/charts`. Until the first release, build and push with
> `make docker-push helm-push REGISTRY=<host> REGISTRY_NAMESPACE=<namespace>` and set `image.registry` /
> `image.repository` in your values.

This webhook is installed exclusively via [Helm](https://helm.sh/). 

> [!NOTE]
> If you dont't have a Kubernetes cluster in place, this project
> comes with "batteries included"; a [Dev Container](https://containers.dev) (a `.devcontainer.json` specifications file that can be 
> found in the repo and will be discussed in a later chapter) will instruct any IDE that supports Dev Containers, to set up 
> an isolated containerized Kubernetes environment for you along with all necessary tooling (cert-manager, Helm etc.)

### Configuration 

The chart never creates or holds credentials. Deliver the OTC credentials Secret with your own tooling (External
Secrets, Sealed Secrets, …), then install the chart. The main parameters (see [values.yaml](charts/cert-manager-webhook-opentelekomcloud/values.yaml),
validated by [values.schema.json](charts/cert-manager-webhook-opentelekomcloud/values.schema.json); unknown keys are rejected):

- `groupName`: sets environment variable `GROUP_NAME`, defaults to `acme.opentelekomcloud.com`
- `debug`: defaults to `false`. When `true`, adds `--v=4` to raise `klog` verbosity. It must be **boolean**
- `secretAccess.namespace` (default `cert-manager`) and `secretAccess.secretNames` (default
  `[cert-manager-webhook-opentelekomcloud-creds]`, at least one): the webhook may only `get` these Secrets, in this one
  namespace (a namespaced `Role` with `resourceNames`). For `ClusterIssuers` this is cert-manager's
  `--cluster-resource-namespace`. `Issuers` in other namespaces are not supported
- `opentelekomcloud.projectName`: the OTC project name in plain text, **not required**. When set, it is exposed to the
  webhook as environment variable `OS_PROJECT_NAME`; when empty, the variable is **not** added to the deployment
- `image.registry`, `image.repository`, `image.tag` (defaults to the chart's `appVersion`), `image.digest` (optional)
- `replicaCount`: keep `1` (OTC DNS has no optimistic locking, see below)
- `podDisruptionBudget`, `priorityClassName`, `topologySpreadConstraints`, `resources`, `pki.caDuration`,
  `pki.servingCertificateDuration`

The pod runs as non-root (UID 65532) on a distroless image with a read-only root filesystem and no capabilities. It
listens on port 8443; the Service keeps port 443.

> [!NOTE]
> `credentialsSecretRef`, `opentelekomcloud.accessKey` and `opentelekomcloud.secretKey` were removed: credentials no
> longer pass through Helm values, release history or GitOps repositories. The `app.kubernetes.io/*` selector labels
> replace the legacy `app`/`release` labels, so a release installed from an older chart cannot be upgraded in place.

### Install

First create the `Secret` with the OTC access and secret keys, named as in `secretAccess.secretNames`:

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: cert-manager-webhook-opentelekomcloud-creds
  namespace: cert-manager
type: Opaque
data:
  accessKey: "<ACCESS_KEY_in_Base64>"
  secretKey: "<SECRET_KEY_in_Base64>"
```

Then deploy the webhook:

```bash
helm upgrade --install $CHART_RELEASE_NAME \
  oci://ghcr.io/cematgames/charts/cert-manager-webhook-opentelekomcloud --version 0.4.0 \
  --namespace cert-manager
```

The released chart pulls the image by digest. Images and charts are signed with cosign (keyless, GitHub OIDC) and the
image carries an SPDX SBOM and SLSA build provenance. Verify an image before use:

```bash
cosign verify ghcr.io/cematgames/cert-manager-webhook-opentelekomcloud:v0.4.0 \
  --certificate-identity-regexp '^https://github.com/cematgames/cert-manager-webhook-opentelekomcloud/' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

With ArgoCD, use the OCI chart as an Application source (`repoURL: ghcr.io/cematgames/charts`,
`chart: cert-manager-webhook-opentelekomcloud`, `targetRevision: 0.4.0`).

## Usage

### Issuers & ClusterIssuers

`Issuers`, and `ClusterIssuers`, are Kubernetes resources that represent certificate authorities (CAs) that are able to 
generate signed certificates by honoring certificate signing requests. All cert-manager certificates require a 
referenced issuer that is in a ready condition to attempt to honor the request. The former is namespaced-scoped while the
latter is cluster-wide.

```yaml
apiVersion: cert-manager.io/v1
kind: ClusterIssuer
metadata:
  name: opentelekomcloud-letsencrypt-staging
  namespace: cert-manager
spec:
  acme:
    email: user@example.com
    server: https://acme-staging-v02.api.letsencrypt.org/directory
    privateKeySecretRef:
      name: opentelekomcloud-letsencrypt-staging-tls-key
    solvers:
    - dns01:
        webhook:
          groupName: acme.opentelekomcloud.com
          solverName: opentelekomcloud
          config:
            region: "eu-de"
            accessKeySecretRef:
              name: cert-manager-webhook-opentelekomcloud-creds
              key: accessKey
            secretKeySecretRef:
              name: cert-manager-webhook-opentelekomcloud-creds
              key: secretKey
```

- `groupName` can be set in the respective chart parameter, otherwise defaults to `acme.opentelekomcloud.com`
- `solverName` should be `opentelekomcloud`, it is **not configurable**
- `region`, optional, defaults to `eu-de`. Supported values: `eu-de`, `eu-nl`. Any other value is rejected
- `projectName`, optional, the OTC project name to scope the credentials against. **Leave it out of the `config` stanza
  if you don't need it**, it is only serialized when it has a value
- `accessKeySecretRef` and `secretKeySecretRef`, required, each with a non-empty `name` and `key`. The Secret must be listed in
  chart parameter `secretAccess.secretNames` (default `cert-manager-webhook-opentelekomcloud-creds`)
- `ttl`, optional, the TTL in seconds of the TXT recordsets the webhook creates. Defaults to `300` (OTC's default),
  allowed range `1`–`86400`. A recordset that already exists keeps its TTL
- Unknown fields in `config` are rejected, so a typo fails the challenge with a clear error instead of being ignored

Deploy the manifest above with `kubectl`.

### Certificate

In cert-manager, the `Certificate` resource represents a human readable definition of a certificate request. 
cert-manager uses this input to generate a private key and `CertificateRequest` resource in order to obtain a signed 
certificate from an `Issuer` or `ClusterIssuer`. The signed certificate and private key are then stored in the 
specified Secret resource. cert-manager will ensure that the certificate is auto-renewed before it expires and re-issued
if requested.

> [!CAUTION]
> In order to issue any certificates, you'll need to configure an `Issuer` or `ClusterIssuer` resource first. **Nevertheless**,
> at the time of this writing, cert-manager webhooks seems to have a known bug working with `Issuers` in this scenario 
> and you are strongly recommended to create a `ClusterIssuer` instead, until it is officially solved.

```yaml
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: certificate-subdomain-example-com
  namespace: cert-manager
spec:
  dnsNames:
  - '*.subdomain.example.com'
  issuerRef:
    kind: ClusterIssuer
    name: opentelekomcloud-letsencrypt-staging
  secretName: certificate-subdomain-example-com-tls
```

Deploy the manifest above with `kubectl`.

## Development

As mentioned already in the preface, this project is harnessing the versatilly of [Dev Containers](https://containers.dev) 
to provide to you, on any IDE that supports Dev Containers, an isolated containerized Kubernetes environment 
along with all necessary tooling (Cert-Manager, Helm, K9s, Dive etc.) so you can start directly developing without 
wasting time and energy on how to jumpstart yet another project's environment and dependencies.

### Dev Container

> [!NOTE]
> Although you can use any IDE that supports Dev Containers, the extensions and features added on the base image are 
> tailored for Visual Studio Code.

#### Extensions & Features

A Dev Container will be created, with all the necessary prerequisites to get you started developing immediately. A
container, based on `mcr.microsoft.com/devcontainers/go:1.21-bullseye` will be spawned with the following features pre-installed:

- Golang 1.21
- Tooltitude for Go (Free License)
- Git, GitHub Actions, GitHub CLI, Git Graph
- Docker in Docker
- Kubectl, Helm, Helmfile, K9s, KinD, Dive
- [Bridge to Kubernetes](https://learn.microsoft.com/en-us/visualstudio/bridge/overview-bridge-to-kubernetes) Visual Studio Code Extension
- Resource Monitor

A `postCreateCommand` (**.devcontainer/setup.sh**) will provision:

- A containerized **Kubernetes cluster** with 1 control and 3 worker nodes **and** a private registry, using KinD (cluster manifest is in **.devcontainer/cluster.yaml**)
- A fully functional installation of Cert-Manager 

### Installation

In order to test the changes on a Kubernetes cluster, you need to build a new image, push the image to the container
registry of your choice and recreate the manifests that Helm will deploy to the Kubernetes cluster:

For building new image, execute:

```shell
make docker-build
```

For pushing the new image to a container registry, execute:

```shell
make docker-push
```

For creating the manifests out of the helm template, execute:

```shell
make rendered-manifest.yaml
```

> [!NOTE]
> The rendered manifests contain no credentials. Create the credentials Secret separately.

The last one will create a yaml file that will contain all required manifests, `rendered-manifest.yaml`, in folder `_out`:
You can then deploy them in your Kubernetes cluster using `kubectl`:

```shell
kubectl apply -f _out/rendered-manifest.yaml
```

### Extend

#### Webhook Configuration

The webhook reads one environment variable, `GROUP_NAME` (default `acme.opentelekomcloud.com`), in
[main.go](main.go). Add new settings there in the same way.

> [!CAUTION]
> No sensitive information (either in plain or encoded text) should be added here for any reason.

Consequently, you might need to change the chart template values so they acknowledge and use the new parameters in the manifests.

#### DNS Solver Configuration

If you need to extend the configuration of the solver, extending its API Specs, you should extend struct `OpenTelekomCloudDNSProviderConfig`
which can be found in [config.go](pkg%2Fdns%2Fconfig.go), and add its validation to `validate()`:

```go
type OpenTelekomCloudDNSProviderConfig struct {
	// These fields will be set by users in the
	// `issuer.spec.acme.solvers[].dns01.webhook.config` field.
	Region             string                    `json:"region,omitempty"`
	ProjectName        string                    `json:"projectName,omitempty"`
	AccessKeySecretRef *corev1.SecretKeySelector `json:"accessKeySecretRef,omitempty"`
	SecretKeySecretRef *corev1.SecretKeySelector `json:"secretKeySecretRef,omitempty"`
	TTL                int                       `json:"ttl,omitempty"`
}
```

> [!CAUTION]
> No sensitive information (either in plain or encoded text) should be added here for any reason.

Consequently, you might need to change the chart template values so they acknowledge and use the new parameters in the manifests.

#### Secrets

The webhook never reads credentials from its own environment. For every challenge it reads the access and secret keys
from the Kubernetes Secret referenced by the issuer (`accessKeySecretRef`, `secretKeySecretRef`) in the challenge's
resource namespace, and builds an OTC client for that challenge only. Issuers with different credentials never share a
client. The keys stay in memory and are redacted from errors and logs. See
[credentials.go](pkg%2Fdns%2Fcredentials.go).

> [!TIP]
> Access & Secret keys are enough to create an Open Telekom Cloud Provider Client and a DNS Service Client. User, Password,
> Domain or Tenant identifiers are not needed for the DNS Solver to work. 

### Integration Testing

`make test-integration TEST_ZONE_NAME=acme-test.example.com.` runs the `integration`-tagged tests in `pkg/dns` against a
real, disposable OTC zone with `OS_ACCESS_KEY` / `OS_SECRET_KEY` of the dedicated webhook IAM user (see
[docs/iam.md](docs/iam.md)). They check the record lifecycle, OTC's API behaviour (TTL limits, writes during
`PENDING_*`, update semantics) and measure lost updates between two concurrent processes. Results are recorded in
[docs/test-results.md](docs/test-results.md).

### Conformance Testing

All DNS providers must run the DNS01 provider conformance testing suite, else they will have undetermined behaviour 
when used with cert-manager.

```bash
$ OS_ACCESS_KEY={AccessKey} OS_SECRET_KEY={SecretKey} TEST_ZONE_NAME=example.com. make test-conformance
```
> [!NOTE]
> Fill in the values of `OS_ACCESS_KEY` and `OS_SECRET_KEY`: the target writes them into a temporary, gitignored Secret
> manifest in `testdata/opentelekomcloud/`, which the suite applies, and removes it afterwards. The webhook does not read
> these variables itself. Replace `example.com.` with your own (sub)domain.
> Make sure not to forget the trailing `.` in the `TEST_ZONE_NAME` value. You can omit any variable already defined
> in your session's environment variables. Use a disposable test zone only. The suite is behind the `conformance`
> build tag and downloads envtest binaries via `setup-envtest`; `make test` runs only the offline unit tests.
