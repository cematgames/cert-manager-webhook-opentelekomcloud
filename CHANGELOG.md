# Changelog

All notable changes to this project are documented here. Versions follow [Semantic Versioning](https://semver.org/);
the chart `version` and the image tag / chart `appVersion` are released together (`X.Y.Z` / `vX.Y.Z`).

## v0.4.0 — 2026-12-10

First release of the [cematgames](https://github.com/cematgames/cert-manager-webhook-opentelekomcloud) fork of
[akyriako/cert-manager-webhook-opentelekomcloud](https://github.com/akyriako/cert-manager-webhook-opentelekomcloud).

### Breaking changes
- Module path, image and chart moved to `cematgames`. Image: `ghcr.io/cematgames/cert-manager-webhook-opentelekomcloud`,
  chart: `oci://ghcr.io/cematgames/charts/cert-manager-webhook-opentelekomcloud` (no GitHub Pages chart repo).
- Chart values: `credentialsSecretRef`, `opentelekomcloud.accessKey` and `opentelekomcloud.secretKey` are removed; the
  chart never creates or holds credentials. New `secretAccess.namespace` / `secretAccess.secretNames` name the Secrets
  the webhook may read. `values.schema.json` rejects unknown keys.
- Chart labels switched to `app.kubernetes.io/*`. The Deployment selector changed, so a release installed from an
  older chart cannot be upgraded in place: uninstall and install again.
- The webhook no longer reads `OS_ACCESS_KEY` / `OS_SECRET_KEY` from its environment. Credentials always come from the
  Secret referenced by the issuer.
- Issuer config is validated strictly: unknown fields, regions other than `eu-de` / `eu-nl`, and missing
  `accessKeySecretRef` / `secretKeySecretRef` are rejected. `OS_DEBUG` was removed (use the chart's `debug`).
- The container listens on port 8443 (Service port stays 443).
- `replicaCount` must be 1 (the schema rejects other values), and the Deployment always uses the `Recreate` strategy.
  The values `strategy` and `podDisruptionBudget` are removed. Two pods writing the same name lose TXT values.

### Fixed
- Credentials of the first issuer were cached and reused for every later challenge (cross-issuer credential leak).
- Present overwrote the whole TXT recordset and CleanUp deleted it, and both could hit a different name's recordset
  (fuzzy name match). Present now adds its value, CleanUp removes only its own value, and names are matched exactly.
- The zone lookup could pick a private zone or a wrong zone; it now requires an exact public-zone match.
- Nil secret references caused a panic; the region was interpolated unvalidated into the IAM URL.

### Added
- Optional issuer `ttl` for created TXT recordsets (default 300).
- Per-recordset locking, read-after-write verification and bounded retries; waiting while a recordset is `PENDING_*`.
- Timeouts (10s per request, 25s per operation), no 20-minute SDK 429 backoff, graceful shutdown.
- Credentials are redacted from errors and logs.
- Structured logs with the same keys on every line of a challenge operation (`action`, `fqdn`, `zone`, `zoneID`,
  `namespace`, `uid`), and the operation's `duration`. TXT values are never logged.
- Documentation: [architecture](docs/architecture.md), [security](docs/security.md), [operations](docs/operations.md),
  [OTC IAM policy](docs/iam.md), [test results](docs/test-results.md); README with ArgoCD, Gateway API and
  troubleshooting sections.
- Chart: namespaced, name-scoped Secret RBAC; non-root, read-only, distroless image; topology spread,
  priority class, resources, configurable CA/serving certificate durations, NOTES with a ClusterIssuer example.
- CI (tests with `-race`, golangci-lint, govulncheck, helm lint, image build + Grype scan) and a tag-triggered release
  with a multi-arch image, SBOM, SLSA provenance and cosign signatures. Dependabot for Actions, base images and Go
  security updates.

### Security
- Go toolchain 1.26.11 (standard library fixes), OpenTelemetry v1.47.0 (GO-2026-6974, GO-2026-6975).
- Base images pinned by digest; GitHub Actions pinned by commit SHA.
