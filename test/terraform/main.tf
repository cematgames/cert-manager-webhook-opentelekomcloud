# Test environment for the cert-manager OTC DNS-01 webhook: a disposable
# public zone and a dedicated, DNS-only IAM user. See README.md.
#
# Apply with OTC admin credentials, passed as TF_VAR_otc_* (see .env.example).
# They are kept apart from OS_ACCESS_KEY / OS_SECRET_KEY, which hold the
# webhook user's key for the tests. Provider settings are not stored in the
# state.
#
# The webhook user's access key is NOT created here: create it in the console,
# so that the secret key never enters the Terraform state.

provider "opentelekomcloud" {
  auth_url    = "https://iam.${var.region}.otc.t-systems.com/v3"
  domain_name = var.otc_domain_name
  tenant_name = var.region
  access_key  = var.otc_access_key
  secret_key  = var.otc_secret_key
}

data "opentelekomcloud_identity_project_v3" "region" {
  name = var.region
}

resource "opentelekomcloud_dns_zone_v2" "test" {
  name        = var.test_zone_name
  email       = var.zone_email
  ttl         = 300
  type        = "public"
  description = "Disposable test zone for the cert-manager webhook. No production records."
}

# Minimum permissions of the webhook (see docs/iam.md in the webhook repo).
# OTC DNS actions have no resource types, so this cannot be limited to the
# test zone: the user can change every zone in the account.
resource "opentelekomcloud_identity_role_v3" "webhook_dns" {
  display_name  = "${var.name_prefix}-dns"
  description   = "cert-manager webhook: list zones, manage recordsets"
  display_layer = "project"

  statement {
    effect = "Allow"
    action = [
      "dns:zone:list",
      "dns:zone:get",
      "dns:recordset:list",
      "dns:recordset:get",
      "dns:recordset:create",
      "dns:recordset:update",
      "dns:recordset:delete",
    ]
  }
}

resource "opentelekomcloud_identity_group_v3" "webhook" {
  name        = var.name_prefix
  description = "cert-manager webhook (DNS-01), test environment"
}

resource "opentelekomcloud_identity_role_assignment_v3" "webhook_dns" {
  group_id   = opentelekomcloud_identity_group_v3.webhook.id
  project_id = data.opentelekomcloud_identity_project_v3.region.id
  role_id    = opentelekomcloud_identity_role_v3.webhook_dns.id
}

resource "opentelekomcloud_identity_user_v3" "webhook" {
  name        = var.name_prefix
  description = "cert-manager webhook (DNS-01), test environment. Programmatic access only."
  enabled     = true
  access_type = "programmatic"
}

resource "opentelekomcloud_identity_group_membership_v3" "webhook" {
  group = opentelekomcloud_identity_group_v3.webhook.id
  users = [opentelekomcloud_identity_user_v3.webhook.id]
}
