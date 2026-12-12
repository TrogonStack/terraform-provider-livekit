# terraform-provider-livekit

Always use `/claude-md-improver` when updating this file.

Terraform provider for managing LiveKit Cloud agents and their secrets through the CloudAgent API, and LiveKit Cloud projects, API keys, and webhooks through the Public API.

- **Module**: `github.com/TrogonStack/terraform-provider-livekit`
- **Package**: `internal/provider/` (single flat package, all resources here)

## Commands

```bash
mise run test          # go test -count=1 -cover ./...
mise run lint          # golangci-lint run --fix ./...
mise run build         # full CI pipeline (download, tidy, lint, test, docs, diff)
mise run docs          # regenerate docs/ from schema descriptions
```

Single test:

```bash
go test ./internal/provider/ -v -run TestAccAgent
```

Runtime credentials the provider itself needs (not required to run the test suite, which never calls a real API). Each set is optional on its own; a resource fails in Configure when its own set is missing:

- `LIVEKIT_URL`, `LIVEKIT_API_KEY`, `LIVEKIT_API_SECRET`: the project URL and API key pair used to sign the admin JWT for every CloudAgent call. All three or none.
- `LIVEKIT_SESSION_TOKEN`: a user session token from `lk cloud auth --user-auth` for the Public API (about 30 days, not refreshed). `LIVEKIT_API_URL` overrides the base URL.

## Skills

Always load `terraform-provider-dev` when working on a resource or data source.

## Architecture

- File naming: `resource_<name>.go`, `resource_<name>_test.go`, `data_source_<name>.go`
- Provider client: `*apiClient` holds one client per API, each nil when its credentials are absent:
  - `agent`: `*lksdk.AgentClient` (`github.com/livekit/server-sdk-go/v2`), which signs an agent-admin JWT from the API key pair and dials the CloudAgent Twirp service. `livekit_agent`, `livekit_agent_secret`.
  - `public`: `*public.Client` from `github.com/livekit/livekit-cli/v2/pkg/public` (the CLI's generated OpenAPI client), authenticated with a bearer session token. `livekit_project`, `livekit_api_key`, `livekit_webhook`, `data.livekit_project`, `data.livekit_projects`. The Public API is pre-v1 (`v0`).
- Configure: use `clientFromProviderData` plus `requireAgentClient` or `requirePublicClient` so a missing credential set is a clear diagnostic
- `go.mod` mirrors server-sdk-go's `replace` directives for LiveKit's pion forks; move them whenever server-sdk-go is bumped
- New resources must be registered in `provider.go` `Resources()` / `DataSources()`

## Conventions

### Resource naming

Use the same terminology as the CloudAgent API. `livekit_agent` maps to `AgentInfo`, `livekit_agent_secret` maps to `AgentSecret`. Never abbreviate to jargon that doesn't appear in the API surface.

### Not-found handling

Twirp reports a missing agent or secret as an error with code `twirp.NotFound`, never as an empty success response. The Public API reports a missing project as HTTP 404 with gRPC code 5, surfaced as `*public.APIError`. Detect both with the shared `isNotFound(err)` helper in `errors.go`, which unwraps with `errors.As` rather than a type assertion, since a wrapped error would otherwise fail a direct type check.

- **Read**: call `resp.State.RemoveResource(ctx)` and return (resource was deleted externally)
- **Delete**: return without error (idempotent)

### Testing

Tests use in-memory fakes, never real API calls. For the CloudAgent Twirp service:

- `fake_cloud_agent_test.go`: `fakeCloudAgent` implements the full `CloudAgent` interface; the RPCs the provider actually calls are backed by mutex-guarded maps, the rest return `twirp.Unimplemented`
- `setupTestServer()`: wraps the fake in `livekit.NewCloudAgentServer(fake)` and serves it from an `httptest.Server`
- `setupTestClient()`: points a real `lksdk.AgentClient` at that server (via `LK_AGENTS_URL`) and injects it as `testAPIClient.agent`, bypassing provider configuration entirely

For the Public API, `fake_public_api_test.go` serves the project, API key, and webhook REST endpoints from `fakePublicAPI`. It is strict on purpose: it requires the bearer token, rejects unknown JSON fields and query parameters, omits false booleans, empty strings, and empty lists like proto3 JSON, and pages project and key lists two at a time (webhook lists are not paged, as in the real API). `deleteWithState` calls a resource `Delete` directly, since a test step refreshes first and drops a missing resource before Delete runs. `setupPublicTestServer()` injects `testAPIClient.public`; `newPublicTestServer()` does not, for tests that run the real provider configuration.

### Context propagation

Every `apiClient.agent` method takes `ctx` as its first argument and threads it straight through to the underlying Twirp client, so passing the resource CRUD method's own `ctx` is enough for Terraform cancellation (user Ctrl+C, timeouts) to reach in-flight requests. There is no separate `.Context(ctx)` call to remember.

### Write-only secret values

`livekit_agent_secret.value_wo` is a write-only argument: read from `req.Config`, never `req.Plan`, and never written back to state. It is paired with `value_wo_version` (a plain `Int64`) so that bumping the version is what tells the provider to send a new value; the value itself is never diffed.

### API key secrets and list-based reads

`livekit_api_key.secret` is the one secret the provider keeps in state, because the API returns it only from `GenerateKey`. It is computed, Sensitive, and kept with `UseStateForUnknown`. Read never writes it, since `ListKeys` never returns a secret, and an imported key has a null secret. Keys and webhooks have no single-item GET, so Read lists them (keys with `IncludeAgentKeys` and no owner filter, so service account keys appear) and a missing entry is treated like a not-found error.

### Retry

Automatic retry on 429 and 5xx except 501. No configuration attribute: the transport in `retry.go` is fixed, since there is no per-request quota signal on these APIs worth special-casing. Public API POST requests retry only on 429, because `CreateProject`, `GenerateKey`, and `CreateWebhook` are not idempotent and a retried transport error or 5xx could create a second project, key, or webhook.

## API reference

Read the LiveKit Cloud API reference before you add or change a Public API resource. It documents each request, field, default, and error code. The generated client does not show these rules.

- Overview and authentication: https://docs.livekit.io/reference/api/
- Projects: https://docs.livekit.io/reference/api/projects/
- API keys: https://docs.livekit.io/reference/api/projects/keys/
- Webhooks: https://docs.livekit.io/reference/api/projects/webhooks/
- The `lk` commands for the same operations: https://docs.livekit.io/reference/developer-tools/livekit-cli/projects/

The Public API types come from `github.com/livekit/livekit-cli/v2/pkg/public`. When the reference and that client disagree, the client is what the provider sends, so record the difference here.

## Benchmarking

When designing resources or solving implementation questions, reference [`livekit/livekit-cli`](https://github.com/livekit/livekit-cli) for prior art on how the CloudAgent API is called, particularly `cmd/lk/agent.go`, which covers agent creation, secret listing and updates, and the fields the CLI chooses to display versus keep hidden (it never prints a secret's `value`, only its name and timestamps).

## CI

- PR: lint + test + build (GitHub Actions)
- Release: release-please + goreleaser on push to main
