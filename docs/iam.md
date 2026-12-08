# OTC IAM for the webhook

The webhook authenticates with the access key (AK) and secret key (SK) of an OTC IAM user. Give it a **dedicated
programmatic user** with only the DNS permissions below. Never reuse personal or broad credentials.

> [!NOTE]
> Items marked *(to verify)* are documented by OTC but not yet confirmed against a live account. They are checked by
> `make test-integration` and `make test-conformance`; see [test-results.md](test-results.md).

## Minimum policy

A custom policy (IAM "role" of type project-level policy) with these actions:

```json
{
  "Version": "1.1",
  "Statement": [
    {
      "Effect": "Allow",
      "Action": [
        "dns:zone:list",
        "dns:zone:get",
        "dns:recordset:list",
        "dns:recordset:get",
        "dns:recordset:create",
        "dns:recordset:update",
        "dns:recordset:delete"
      ]
    }
  ]
}
```

What the webhook calls with it:

| Call | Action |
|---|---|
| `GET /v2/zones?type=public&name=…` (find the zone) | `dns:zone:list` |
| `GET /v2/zones/{id}/recordsets?name=…&type=TXT` | `dns:recordset:list` |
| `POST /v2/zones/{id}/recordsets` (first value) | `dns:recordset:create` |
| `PUT /v2/zones/{id}/recordsets/{rs}` (add or remove a value) | `dns:recordset:update` |
| `DELETE /v2/zones/{id}/recordsets/{rs}` (last value) | `dns:recordset:delete` |

`dns:zone:get` and `dns:recordset:get` are not called today; they are kept so that the policy matches OTC's read
actions and future lookups by ID work.

- OTC lists Cloud Eye (CES) actions as dependencies of `dns:recordset:delete`. Deleting a TXT recordset is expected to
  work without them *(to verify)*.
- With `projectName` set, the SDK also calls `GET /v3/projects?name=…`. IAM lists no action for it; it is expected to
  be allowed for any authenticated user *(to verify)*.

## Where to assign it

Public zones are global, but OTC grants DNS permissions per **region project**, not in the global service project.
Assign the policy to a group containing the webhook user, on the project of the issuer's `region` (e.g. `eu-de`).
The user needs programmatic access only (no console password).

## Blast radius

OTC's DNS actions list **no resource types or condition keys**, so the policy cannot be limited to one zone
*(to verify: a `Resource` restriction in a custom policy)*. Assume the webhook's credentials can create, change and
delete **any record in any zone of the account**, not only `_acme-challenge` TXT records.

Ways to reduce it:

- **Delegate the challenge names.** Point `_acme-challenge.<name>` in the production zone at a dedicated zone with a
  CNAME (cert-manager follows CNAMEs: set `cnameStrategy: Follow` on the issuer's DNS-01 solver), and host that zone in
  a separate OTC account or project used only by the webhook.
- Keep the Secret holding the AK/SK readable only by the webhook (the chart's Role grants `get` on the listed Secrets
  only, see `secretAccess` in the chart values).

## Key rotation

An IAM user can hold at most two access keys, and keys do not expire. To rotate:

1. Create a second access key for the webhook user.
2. Update the Secret referenced by the issuers (`accessKeySecretRef` / `secretKeySecretRef`). The webhook reads the
   Secret for every challenge, so no restart is needed.
3. Delete the old key after the next successful challenge.
