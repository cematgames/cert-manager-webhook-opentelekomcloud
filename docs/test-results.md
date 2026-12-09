# Test results against real OTC

Evidence for the claims in the README and in [iam.md](iam.md). Runs use a disposable, delegated test zone and the
dedicated webhook IAM user with the minimum policy only. Never production zones.

How to run (set up the zone and user with [test/terraform](../test/terraform/README.md) first):

```bash
export OS_ACCESS_KEY=… OS_SECRET_KEY=…        # the webhook IAM user, not an admin
make test-integration TEST_ZONE_NAME=acme-test.example.com.
make test-conformance TEST_ZONE_NAME=acme-test.example.com.
```

`make test-integration` prints every measurement as a `RESULT` line (also in `_out/integration.log`).

End-to-end issuance against Let's Encrypt staging and Gateway API (planned Phase 8) was skipped by decision: only the
webhook is tested, not the deployment. Strict conformance covers two values on one name
(`Extended/DeleteOneRetainsOthers`), which is what a wildcard + apex certificate needs.

## Runs

| Date | Commit | Region | Integration | Conformance (strict) | Notes |
|---|---|---|---|---|---|
| — | — | — | not run yet | not run yet | |

## Open questions answered by the runs

| Question | Test | Answer |
|---|---|---|
| Does OTC accept a PUT without `name`/`type`? | `TestIntegrationUpdateWithoutNameAndType` | — |
| Minimum TTL for public zones (1 / 60 / 299 / 300) | `TestIntegrationTTL` | — |
| Error code and class for a write during `PENDING_*` | `TestIntegrationWriteWhilePending` | — |
| Error code for a duplicate create (`DNS.0312`?) | `TestIntegrationWriteWhilePending` | — |
| How long `PENDING_*` lasts; time until OTC's nameservers serve a change | `TestIntegrationLifecycle` | — |
| Lost updates with 2 concurrent processes, naive vs. verified | `TestIntegrationConcurrentProcesses` | — |
| Delete works without the CES actions | `TestIntegrationLifecycle` (last value → delete) | — |
| `GET /v3/projects?name=` allowed for the DNS-only user | any test, with `OS_PROJECT_NAME` set | — |
| Can a custom policy be limited to one zone (`Resource`)? | manual: policy variant + console | — |
| Public and private zone with the same name: does `type=public` isolate them? | manual: private zone of the same name | — |
