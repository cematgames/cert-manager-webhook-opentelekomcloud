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
| 2026-12-09 | `880fdfc` + solver re-initialize fix | `eu-de` | pass | pass (`Basic`, `Extended/DeletingOneRecordRetainsOthers`) | 2 processes lose 7 of 16 values, with and without verification → exactly 1 replica required. Manual existing-record test passed. |

## Open questions answered by the runs

| Question | Test | Answer |
|---|---|---|
| Does OTC accept a PUT without `name`/`type`? | `TestIntegrationUpdateWithoutNameAndType` | Yes. The webhook sends both anyway. |
| Minimum TTL for public zones (1 / 60 / 299 / 300) | `TestIntegrationTTL` | All accepted, including 1 (`MinTTL = 1` stays). |
| Error code and class for a write during `PENDING_*` | `TestIntegrationWriteWhilePending` | Not observed: the recordset was already `ACTIVE` right after create, and the update succeeded. `DNS.0314` stays assumed. |
| Error code for a duplicate create (`DNS.0312`?) | `TestIntegrationWriteWhilePending` | `DNS.0312`, classified as conflict. |
| How long `PENDING_*` lasts; time until OTC's nameservers serve a change | `TestIntegrationLifecycle` | `PENDING_CREATE` → `ACTIVE` in ~0.3 s. `ns1` serves a create after ~2 s, an update and a delete after ~6 s. |
| Lost updates with 2 concurrent processes, naive vs. verified | `TestIntegrationConcurrentProcesses` | 7 of 16 lost in both modes. Verification does not prevent cross-process loss, so the chart requires exactly 1 replica. |
| Delete works without the CES actions | `TestIntegrationLifecycle` (last value → delete) | Yes. |
| `GET /v3/projects?name=` allowed for the DNS-only user | any test, with `OS_PROJECT_NAME` set | Not tested. |
| Can a custom policy be limited to one zone (`Resource`)? | manual: policy variant + console | Not tested. |
| Public and private zone with the same name: does `type=public` isolate them? | manual: private zone of the same name | Not tested. |
| Does `eu-nl` work for public zones? | any test, with `OS_REGION=eu-nl` | Not tested; `eu-de` only. |
| Are values on an existing, hand-made recordset kept? | `TestIntegrationExistingRecordRetained` (manual, needs `cert-manager-dns01-existing.<zone>`) | Yes: same recordset ID, original values unchanged after Present and CleanUp. |
