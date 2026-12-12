# terraform-provider-livekit

**A Terraform provider that manages LiveKit Cloud agents and projects as code.** It covers the CloudAgent API and the projects, API keys, and webhooks of the LiveKit Cloud Public API behind a single provider configuration.

**The provider turns agent deployment into declarative resources.** An agent's deployment regions and its per-agent secrets both become Terraform resources with full create, read, update, delete, and import support. Authentication runs through a LiveKit API key and secret, which the provider uses to sign an admin-scoped JWT for every request, so no separate credential store is involved.

**It exists because agent configuration otherwise drifts between dashboard and deploy scripts.** Regions get adjusted by hand in the LiveKit Cloud dashboard, secrets get rotated ad hoc, and neither leaves the kind of record that a code review or a rollout pipeline can rely on. Expressing agents and their secrets as Terraform configuration puts those changes under review, makes them reproducible across projects, and lets agent state live alongside the rest of your infrastructure.

**It is useful to teams already running Terraform** who want their LiveKit Cloud agents deployed and rotated by the same pipeline as their other infrastructure, without hand-editing regions or secrets in the dashboard.

## Provider configuration

```hcl
provider "livekit" {
  url        = "https://my-project.livekit.cloud"
  api_key    = "APIxxxxxxxx"
  api_secret = "secretxxxxxxxxxxxxxxxxxxxxxxxxxxxx"

  session_token = var.livekit_session_token
}
```

| Attribute        | Environment variable    | Description                                                                 |
| ---------------- | ----------------------- | --------------------------------------------------------------------------- |
| `url`            | `LIVEKIT_URL`           | The LiveKit Cloud project URL. CloudAgent API.                              |
| `api_key`        | `LIVEKIT_API_KEY`       | LiveKit API key. CloudAgent API.                                            |
| `api_secret`     | `LIVEKIT_API_SECRET`    | LiveKit API secret, used to sign the admin JWT. CloudAgent API, sensitive.  |
| `session_token`  | `LIVEKIT_SESSION_TOKEN` | User session token from `lk cloud auth --user-auth`. Public API, sensitive. |
| `public_api_url` | `LIVEKIT_API_URL`       | Public API base URL. Defaults to `https://api.livekit.cloud`.               |

Every attribute falls back to its environment variable when unset in configuration. Configure only the credentials for the resources you use: `url`, `api_key`, and `api_secret` go together, and `session_token` stands alone. A resource whose credentials are missing fails with a diagnostic.

The session token acts as your user, lasts about 30 days, and is not refreshed, so a long-lived pipeline must replace it before it expires. The Public API is pre-release (`v0`) and may change before `v1`. Its reference is at https://docs.livekit.io/reference/api/.

## Resources

| Type                    | Kind        | API        |
| ----------------------- | ----------- | ---------- |
| `livekit_agent`         | Resource    | CloudAgent |
| `livekit_agent_secret`  | Resource    | CloudAgent |
| `livekit_project`       | Resource    | Public API |
| `livekit_api_key`       | Resource    | Public API |
| `livekit_webhook`       | Resource    | Public API |
| `livekit_project`       | Data source | Public API |
| `livekit_projects`      | Data source | Public API |

## Example

```hcl
terraform {
  required_providers {
    livekit = {
      source = "trogonstack/livekit"
    }
  }
}

resource "livekit_agent" "voice_assistant" {
  regions = ["us-east", "eu-west"]
}

resource "livekit_agent_secret" "openai_key" {
  agent_id         = livekit_agent.voice_assistant.id
  name             = "OPENAI_API_KEY"
  value_wo         = var.openai_api_key
  value_wo_version = 1
}
```

`value_wo` is write-only: it is read from configuration on create and update, sent to LiveKit Cloud, and never stored in state. Bump `value_wo_version` whenever `value_wo` changes to tell the provider to send the new value.
