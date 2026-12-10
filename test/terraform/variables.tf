variable "region" {
  description = "OTC region project the webhook authenticates against (the issuer's `region`)."
  type        = string
  default     = "eu-de"

  validation {
    condition     = contains(["eu-de", "eu-nl"], var.region)
    error_message = "The webhook supports eu-de and eu-nl."
  }
}

variable "test_zone_name" {
  description = "Disposable public test zone, a subdomain you can delegate, e.g. \"acme-test.example.com.\" (trailing dot)."
  type        = string

  validation {
    condition     = endswith(var.test_zone_name, ".")
    error_message = "The zone name needs a trailing dot."
  }
}

variable "zone_email" {
  description = "Administrator e-mail in the zone's SOA record."
  type        = string
}

variable "name_prefix" {
  description = "Prefix for the IAM user, group and policy."
  type        = string
  default     = "cert-manager-webhook-otc-test"
}

# OTC admin credentials for applying this configuration. Set them in the
# environment (TF_VAR_otc_domain_name, TF_VAR_otc_access_key,
# TF_VAR_otc_secret_key), never in a tfvars file in the repository.

variable "otc_domain_name" {
  description = "OTC account (domain) name, e.g. OTC-EU-DE-00000000001000000000."
  type        = string
}

variable "otc_access_key" {
  description = "Access key of an OTC admin user (IAM and DNS rights)."
  type        = string
  sensitive   = true
}

variable "otc_secret_key" {
  description = "Secret key of an OTC admin user."
  type        = string
  sensitive   = true
}
