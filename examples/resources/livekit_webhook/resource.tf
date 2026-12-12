resource "livekit_api_key" "webhook_signer" {
  project_id      = livekit_project.voice.id
  description     = "webhook signer"
  service_account = true
}

resource "livekit_webhook" "events" {
  project_id     = livekit_project.voice.id
  name           = "room events"
  url            = "https://example.com/livekit/webhook"
  signing_key    = livekit_api_key.webhook_signer.api_key
  include_events = ["room_started", "room_finished"]
}
