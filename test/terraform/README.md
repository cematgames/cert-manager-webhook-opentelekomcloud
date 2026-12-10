# OTC test environment

Terraform for the webhook's tests against real Open Telekom Cloud: a **disposable public DNS zone** and a
**dedicated, DNS-only IAM user** with the minimum policy from [docs/iam.md](../../docs/iam.md). Then run the integration
and conformance tests with that user's key.

Never use a production zone, and never run the tests with admin or personal keys.

| Creates | Purpose |
|---|---|
| `opentelekomcloud_dns_zone_v2.test` | Public test zone (`test_zone_name`) |
| `opentelekomcloud_identity_role_v3.webhook_dns` | Custom policy: 7 `dns:*` actions |
| `opentelekomcloud_identity_group_v3.webhook` + role assignment | Group with the policy on the region project |
| `opentelekomcloud_identity_user_v3.webhook` + membership | Programmatic webhook user, **without** an access key |

The webhook user's access key is created by hand in the console, so the secret key never enters the Terraform state.

## Prerequisites

- Terraform ≥ 1.5, `make`, Go, `dig`.
- An OTC admin user's access key (IAM and DNS rights) for `terraform apply`.
- A domain whose DNS you control, so you can delegate a subdomain (e.g. `acme-test.example.com.`) to OTC.

## 1. Configure

```bash
cd test/terraform
cp .env.example .env                       # credentials, gitignored
cp terraform.tfvars.example terraform.tfvars   # zone settings, gitignored
```

- `terraform.tfvars`: `test_zone_name` (trailing dot), `zone_email` (SOA contact), `region` (`eu-de` or `eu-nl`; the
  project the policy is assigned on and the tests authenticate against).
- `.env`: the admin key as `TF_VAR_otc_*` (only Terraform uses them), your OTC account (domain) name, and
  `TEST_ZONE_NAME`. Leave `OS_ACCESS_KEY` / `OS_SECRET_KEY` empty for now.

Load it into your shell:

```bash
set -a; . ./.env; set +a
```

## 2. Create the environment

```bash
terraform init
terraform plan
terraform apply
terraform output
```

Commit the `.terraform.lock.hcl` that `terraform init` creates.

### Delegate the zone

Add the two `NS` records from `terraform output delegation` to the **parent** zone, wherever it is hosted. Check:

```bash
dig +short NS "$TEST_ZONE_NAME"     # ns1.open-telekom-cloud.com. / ns2.open-telekom-cloud.com.
dig +short SOA "$TEST_ZONE_NAME"    # answered by OTC
```

### Create the webhook user's access key

OTC console → IAM → Users → `terraform output webhook_user_name` → Security Settings → Access Keys → Create. Put the
key into `.env` as `OS_ACCESS_KEY` / `OS_SECRET_KEY` (and your password manager), then reload `.env`.

## 3. Run the tests

From the repository root, with `.env` loaded:

```bash
cd ../..
make test-integration     # pkg/dns integration tests, ~ a few minutes
make test-conformance     # cert-manager's strict DNS-01 conformance suite (downloads envtest on first run)
```

Both read `TEST_ZONE_NAME`, `OS_ACCESS_KEY`, `OS_SECRET_KEY` from the environment. Optional: `OS_REGION`,
`OS_PROJECT_NAME`, `TEST_DNS_NAMESERVER` (integration tests only).

### Integration tests

Output goes to `_out/integration.log`; the measurements are printed as `RESULT` lines at the end. Each test uses a
random `_int-…` name and deletes it afterwards.

| Test | Must pass? | What to record in [docs/test-results.md](../../docs/test-results.md) |
|---|---|---|
| `TestIntegrationLifecycle` | yes | PENDING duration, time until `ns1` serves the change, delete works without CES actions |
| `TestIntegrationUpdateWithoutNameAndType` | informational | does a PUT without `name`/`type` work? |
| `TestIntegrationTTL` | informational | lowest accepted TTL; if `1` is rejected, raise `MinTTL` in `pkg/dns/config.go` |
| `TestIntegrationWriteWhilePending` | informational | error codes for a write during `PENDING_*` and a duplicate create; add unknown ones to `dnsErrorCodeClasses` in `pkg/dns/otc.go` |
| `TestIntegrationConcurrentProcesses` | yes (verified variant loses no values) | lost values: naive vs. verified |

### Conformance tests

All `Basic` and `Extended` tests must pass in strict mode. `make test-conformance` writes the key into a temporary,
gitignored Secret manifest in `testdata/opentelekomcloud/` and removes it afterwards; check that `git status` is
clean.

### After the run

- Fill the tables in [docs/test-results.md](../../docs/test-results.md) (date, commit, region, outcome, answers).
- Remove the answered "*(to verify)*" marks in [docs/iam.md](../../docs/iam.md).
- Check that no `_int-…` or `_acme-challenge` TXT records are left in the test zone (OTC console).

## 4. Tear down

When the environment is no longer needed:

1. Delete the webhook user's access key in the console (Terraform did not create it).
2. `terraform destroy` (with `.env` loaded).
3. Remove the delegation `NS` records from the parent zone.
