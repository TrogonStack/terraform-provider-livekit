resource "livekit_project" "voice" {
  name             = "voice-assistant"
  subdomain        = "voice-assistant"
  user_data_region = "us"

  enable_auto_create        = false
  require_explicit_dispatch = true
  enabled_codecs            = ["audio/opus", "video/VP8"]
}
