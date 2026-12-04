data "livekit_project" "voice" {
  id = "p_xxxxxxxxxxxx"
}

output "voice_project_url" {
  value = data.livekit_project.voice.url
}
