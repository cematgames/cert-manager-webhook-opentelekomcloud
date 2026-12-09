# Architecture

The webhook is a cert-manager [DNS-01 webhook solver](https://cert-manager.io/docs/configuration/acme/dns01/webhook/)
for Open Telekom Cloud (OTC) DNS. It only adds and removes TXT values. It does not know about Certificates, Gateways or
Ingresses: cert-manager does all of that and calls the webhook for each DNS-01 challenge.

## Components

| Component | Where | Purpose |
|---|---|---|
| Webhook server | [main.go](../main.go) | cert-manager's `cmd.RunWebhookServer`: an extension API server that serves solver `opentelekomcloud` in API group `GROUP_NAME` (default `acme.opentelekomcloud.com`). |
| Solver | [pkg/dns/solver.go](../pkg/dns/solver.go) | `Present` / `CleanUp` / `Initialize`. Runs each challenge operation with its own OTC client, a timeout and a structured logger. |
| Config | [pkg/dns/config.go](../pkg/dns/config.go) | Parses the issuer's `webhook.config` strictly and validates it (region allowlist, secret refs, TTL range). |
| Credentials | [pkg/dns/credentials.go](../pkg/dns/credentials.go) | Reads the AK/SK from the issuer's Secret for each operation. Redacts them from errors and logs. |
| OTC adapter | [pkg/dns/otc.go](../pkg/dns/otc.go) | The `dnsAPI` interface and its implementation with the `gophertelekomcloud` SDK: exact zone and recordset matching, error classes, HTTP timeouts. |
| Record lifecycle | [pkg/dns/records.go](../pkg/dns/records.go) | The TXT value change, per-recordset lock, read-after-write verification and retries. |
| Helm chart | [charts/](../charts/cert-manager-webhook-opentelekomcloud) | Deployment, Service, `APIService`, RBAC, the serving certificate (chart-local CA through cert-manager). Exactly one replica, `Recreate` strategy. |

## Request flow

1. A `Certificate` (directly, or created by cert-manager from an annotated Gateway or Ingress) leads to an ACME order.
   For each DNS-01 challenge, cert-manager calls the webhook's API (`POST …/opentelekomcloud`) through the Kubernetes
   API server's aggregation layer (`APIService` → Service → pod, TLS with the chart-local CA).
2. The solver (`run`) builds a logger with `action`, `fqdn`, `zone`, `namespace` and `uid`, and starts a 25 s
   operation timeout.
3. It parses and validates the config, then reads the access and secret key from the referenced Secret in the
   challenge's resource namespace (`ch.ResourceNamespace`: the Issuer's namespace, or cert-manager's
   `--cluster-resource-namespace` for a ClusterIssuer).
4. It builds an OTC client for this operation only: AK/SK authentication against the IAM endpoint of the configured
   region (`eu-de` or `eu-nl`), DNS endpoint from the IAM catalog. Every request has a 10 s timeout and is cancelled
   when the operation ends.
5. It finds the **public** zone whose name equals `ch.ResolvedZone` exactly (`GET /v2/zones?type=public&name=…`).
6. It locks the recordset (zone ID + FQDN) and converges the TXT recordset (see below).
7. It returns `nil` or an error with redacted credentials. cert-manager retries failed calls.

The solver keeps no OTC client and no credentials between operations, so issuers with different credentials never
share a client, and a rotated Secret is used by the next challenge without a restart.

## TXT strategy

OTC keeps all TXT values of one name in **one recordset**. A `PUT` replaces the whole value list, and there is no
optimistic locking (no ETag or version). A wildcard and an apex name in one Certificate (`*.example.com` and
`example.com`) produce two challenges for the same name `_acme-challenge.example.com.` with different values.

So the webhook never owns a recordset. It owns only its value:

- `Present` adds its value to the current values (or creates the recordset with the issuer's `ttl`).
- `CleanUp` removes only its value and deletes the recordset only when no value is left.
- Values are compared without quotes (OTC stores TXT values quoted). Unrelated TXT values are kept.
- A repeated call is a no-op, so cert-manager's retries are safe.

The recordset is matched by exact name and type `TXT` (OTC's `name` filter is a fuzzy match, so the results are
filtered again). More than one match is an error instead of a guess.

## Convergence and retries

`retryPolicy.converge` in [records.go](../pkg/dns/records.go) loops:

1. Read the recordset. A recordset in `PENDING_DELETE` counts as absent.
2. If it is already in the intended state, stop.
3. If it is `PENDING_*` (OTC rejects writes then), wait 1 s and read again.
4. Otherwise send one write (create, update or delete), then go back to 1. The read after the write verifies it. If
   the write was accepted but the value is not there, another writer replaced the values in between: back off and
   write again.

Transient errors (timeouts, 5xx, 429, OTC flow control `DNS.0014`, `PENDING_*` codes), conflicts (created
concurrently) and not-found (deleted concurrently) are retried with jittered exponential backoff (0.5 s to 4 s).
Authentication and validation errors stop at once. An operation sends at most 5 writes and ends at the 25 s timeout,
whichever comes first.

## Concurrency (decision D1)

- **Inside one pod:** operations on the same recordset are serialised by a per-(zone, name) lock (`keyedMutex`), so
  two challenges for the same name never overwrite each other.
- **Across processes** (a second replica, Terraform, the console): the race cannot be removed without optimistic
  locking in the OTC API. Read-after-write verification does not help here: a value that was verified can still be
  overwritten by the other process's next write. `make test-integration` measured 7 of 16 values lost with two
  processes, with and without verification (see [test-results.md](test-results.md)). The webhook therefore
  **requires one process**: the chart only accepts `replicaCount: 1` and uses the `Recreate` strategy, so old and new
  pod never run at the same time. Other tools must not manage `_acme-challenge` names in the same zone.
- Verification still catches a write that OTC accepted but did not apply, and an external change between read and
  write, and then writes again.
- A Kubernetes `Lease` for multi-replica HA is out of scope. With one replica, a restart or upgrade delays challenges;
  cert-manager retries them.

## Timeouts and shutdown

| Limit | Value | Why |
|---|---|---|
| HTTP request | 10 s | One slow OTC call cannot use the whole operation budget. |
| Operation (`Present` / `CleanUp`) | 25 s | Below the pod's 30 s `terminationGracePeriodSeconds`, so an operation in flight can finish on shutdown. |
| Max writes per operation | 5 | Bounds the load on OTC when another writer keeps interfering. |
| SDK 429 backoff | disabled | The SDK would otherwise wait up to 20 minutes. Our own backoff applies instead. |

When the pod stops, the solver refuses new operations. Operations already running continue until they finish or time
out.

## Logging

Structured `klog` lines. Every line of a challenge operation carries `action` (`present`/`cleanup`), `fqdn`, `zone`,
`namespace` and `uid`; after the zone lookup also `zoneID`. Record writes add `recordSetID`, `attempt`, `status`,
`writes` and value counts. Each operation ends with `completed challenge operation` or `challenge operation failed`
and its `duration`. TXT values and credentials are never logged. Default verbosity logs start, end and errors; the
chart's `debug: true` (`--v=4`) adds every read, write, wait and retry.

## Dependencies

- `github.com/cert-manager/cert-manager`: webhook server and the conformance suite.
- `github.com/opentelekomcloud/gophertelekomcloud`: the official OTC SDK, for authentication and DNS calls. Two things
  are done around it: the TXT update sends its own request body (`name`, `type`, `records`), and SDK errors are
  classified by HTTP status and the OTC `DNS.xxxx` code.
- `k8s.io/client-go`: reading Secrets.
