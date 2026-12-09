# Security

## Assets

| Asset | Why it matters |
|---|---|
| OTC access key / secret key | Can change **every record in every zone** of the OTC account (see [iam.md](iam.md)). Whoever has them can redirect traffic or obtain certificates for your domains. |
| DNS zones | A changed record can hijack a domain or pass another party's ACME challenge. |
| The webhook's API (`APIService`) | Whoever can create challenge payloads in `groupName` can make the webhook write TXT records with an issuer's credentials. |
| The webhook's serving key (chart-local CA) | Lets someone impersonate the webhook to the API server. |

## Threat model and controls

| Threat | Control |
|---|---|
| Credentials of one issuer used for another issuer's challenge | No client cache: each operation reads its issuer's Secret and builds its own client ([solver.go](../pkg/dns/solver.go)). Regression test `TestEachChallengeUsesItsOwnIssuerCredentials`. |
| Credentials in Helm values, release history or GitOps repositories | The chart takes no credential values and creates no Secrets. Deliver the Secret with External Secrets, Sealed Secrets or similar. |
| Credentials in logs, errors or events | `credentials` never prints its keys, error messages are scrubbed (`redact`), TXT values are not logged. Tests: `TestCredentialsNotInErrorsOrLogs`, `TestOperationLogKeys`. |
| Credentials from the pod environment overriding the issuer's | Removed: the webhook never reads `OS_ACCESS_KEY` / `OS_SECRET_KEY`. |
| Webhook reading other Secrets in the cluster | Namespaced `Role` with `get` only, limited by `resourceNames` to `secretAccess.secretNames` in `secretAccess.namespace`. No `list`, no `watch`, no cluster-wide access. |
| Wrong or malicious issuer config (host injection, typos) | Strict JSON (unknown fields rejected), region allowlist mapped to fixed IAM endpoints (no URL built from input, no endpoint override), required secret refs, TTL range. |
| Webhook touching the wrong record or zone | Exact public-zone match; exact TXT recordset match; only the operation's own value is added or removed. |
| Lost or stale TXT values from concurrent writers | Per-recordset lock in the pod, exactly one replica enforced by the chart, `Recreate` rollouts (see [Known limitations](#known-limitations)). |
| Hung OTC calls blocking cert-manager | 10 s per request, 25 s per operation, bounded retries. |
| Compromised container | Distroless static image, non-root UID 65532, read-only root filesystem, all capabilities dropped, `RuntimeDefault` seccomp, no privilege escalation, port 8443 (no `NET_BIND_SERVICE`). |
| Tampered image or chart | Base images pinned by digest, GitHub Actions pinned by SHA. Releases are signed with cosign (keyless) and carry an SPDX SBOM and SLSA provenance; the released chart pins the image digest. CI runs govulncheck and a Grype image scan. |
| Unauthorised callers of the webhook API | The API is served through the aggregation layer with delegated authentication and authorization (`system:auth-delegator`). Only cert-manager's ServiceAccount is granted `create` in `groupName` (`domain-solver` ClusterRole). |

## Credential handling

1. You create an OTC IAM user with programmatic access only and the minimum policy from [iam.md](iam.md).
2. You store its AK/SK in a Kubernetes Secret in `secretAccess.namespace` with your own secret tooling.
3. The issuer references the Secret (`accessKeySecretRef`, `secretKeySecretRef`). The chart lists the Secret name in
   `secretAccess.secretNames`, which becomes the Role's `resourceNames`.
4. For each challenge, the webhook reads the Secret, signs OTC requests with the keys, and drops the client when the
   operation ends. The keys are never written to disk, logs or events.

Rotation: see [operations.md](operations.md#rotate-the-otc-access-key).

## RBAC granted by the chart

| Subject | Permission | Why |
|---|---|---|
| Webhook ServiceAccount | `get` on the listed Secrets in `secretAccess.namespace` (Role) | Read the issuer's credentials. |
| Webhook ServiceAccount | `system:auth-delegator` (ClusterRoleBinding) | Delegate authentication and authorization of API requests to the API server. |
| Webhook ServiceAccount | `extension-apiserver-authentication-reader` in `kube-system` (RoleBinding) | Read the API server's client CA. |
| cert-manager ServiceAccount | `create` on all resources in `groupName` (ClusterRole) | Call the webhook. |

## Known limitations

- **IAM blast radius.** OTC DNS policies cannot be limited to one zone (no resource types or condition keys; to be
  confirmed, see [iam.md](iam.md)). The webhook's keys can change any record in any zone of the account. Mitigation:
  delegate `_acme-challenge` names with a CNAME into a zone in a separate account or project used only by the webhook.
- **Exactly one replica (decision D1).** OTC has no optimistic locking on recordsets. Operations on a name are
  serialised only inside one pod. Two processes writing the same name lose values: measured 7 of 16 lost, with and
  without read-after-write verification ([test-results.md](test-results.md)). The webhook therefore **requires**
  `replicaCount: 1` (the chart rejects other values) and rolls out with `Recreate`. Running a second installation, or
  managing `_acme-challenge` names with other tools (Terraform, the console), is unsupported.
- **One Secret namespace (decision D5).** The webhook can read Secrets only in `secretAccess.namespace`. Namespaced
  `Issuer`s in other namespaces are not supported; use a `ClusterIssuer`, or an `Issuer` in that namespace.
- **No HA.** With one replica, a restart, node drain or upgrade delays challenges until the pod is back (a few seconds
  without the API). cert-manager retries.
- **Endpoint discovery.** The DNS endpoint comes from the IAM service catalog of the configured region. OTC serves
  public zones from `eu-de` only, so `eu-nl` may not work for public zones (to be confirmed by the integration tests).
- **Not yet proven against OTC.** Integration and strict conformance tests exist but have not been run against a real
  account yet; see [test-results.md](test-results.md). Do not consider the webhook production-ready before they pass.
- **Access keys do not expire** in OTC. Rotate them yourself.

## Reporting a vulnerability

Open a private security advisory on the GitHub repository
([Security → Advisories](https://github.com/cematgames/cert-manager-webhook-opentelekomcloud/security/advisories/new))
instead of a public issue.
