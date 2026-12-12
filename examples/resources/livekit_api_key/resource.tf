resource "livekit_api_key" "backend" {
  project_id      = livekit_project.voice.id
  description     = "backend token signer"
  service_account = true
}

# The secret is stored in the Terraform state. Hand it to the systems that need
# it, such as a secret manager, rather than printing it.
output "backend_api_key" {
  value = livekit_api_key.backend.api_key
}

output "backend_api_secret" {
  value     = livekit_api_key.backend.secret
  sensitive = true
}
