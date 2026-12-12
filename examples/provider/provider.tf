terraform {
  required_providers {
    livekit = {
      source = "trogonstack/livekit"
    }
  }
}

provider "livekit" {
  # CloudAgent API: livekit_agent and livekit_agent_secret.
  url        = "https://my-project.livekit.cloud"
  api_key    = "APIxxxxxxxx"
  api_secret = "secretxxxxxxxxxxxxxxxxxxxxxxxxxxxx"

  # Public API: livekit_project, livekit_api_key, livekit_webhook, and the project data sources.
  # Get a token with `lk cloud auth --user-auth`.
  session_token = var.livekit_session_token
}

variable "livekit_session_token" {
  type      = string
  sensitive = true
}
