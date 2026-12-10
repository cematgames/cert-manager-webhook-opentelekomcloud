# Conformance test data

The manifest directory of the cert-manager DNS-01 conformance suite
([test/conformance](../../test/conformance)). The suite applies every YAML file here to its envtest API server and
passes `config.json` to the solver as the issuer's `webhook.config`.

| File | Purpose |
|---|---|
| `config.json` | Solver config: region `eu-de`, secret refs to `cert-manager-webhook-opentelekomcloud-creds` (`accessKey` / `secretKey`). |
| `secret.generated.yaml` | Created by `make test-conformance` from `OS_ACCESS_KEY` / `OS_SECRET_KEY` (mode 0600, gitignored) and removed when the run ends. Never commit it. |

Run:

```bash
OS_ACCESS_KEY=… OS_SECRET_KEY=… make test-conformance TEST_ZONE_NAME=acme-test.example.com.
```

Use a disposable test zone and the dedicated webhook IAM user only ([docs/iam.md](../../docs/iam.md)). If you change
the Secret name or keys in `config.json`, change the `test-conformance` target in the [Makefile](../../Makefile) too.
