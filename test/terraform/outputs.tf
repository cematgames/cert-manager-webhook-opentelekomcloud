output "test_zone_name" {
  value = opentelekomcloud_dns_zone_v2.test.name
}

output "test_zone_id" {
  value = opentelekomcloud_dns_zone_v2.test.id
}

output "delegation" {
  description = "Add these NS records for the test zone in its parent zone."
  value = [
    "${opentelekomcloud_dns_zone_v2.test.name} NS ns1.open-telekom-cloud.com.",
    "${opentelekomcloud_dns_zone_v2.test.name} NS ns2.open-telekom-cloud.com.",
  ]
}

output "webhook_user_name" {
  description = "Create the access key for this user in the OTC console (IAM > Users > Security Settings)."
  value       = opentelekomcloud_identity_user_v3.webhook.name
}
