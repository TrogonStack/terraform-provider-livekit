package provider

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/livekit/livekit-cli/v2/pkg/public"
	"github.com/livekit/livekit-cli/v2/pkg/public/oapi"
	lksdk "github.com/livekit/server-sdk-go/v2"
	"github.com/twitchtv/twirp"
)

// cliVersionHeaderOption sets the X-LIVEKIT-CLI-VERSION header on every CloudAgent
// request. The API rejects requests missing it with a malformed-request error,
// regardless of caller.
func cliVersionHeaderOption() lksdk.AgentClientOption {
	return lksdk.WithTwirpClientOptions(twirp.WithClientHooks(&twirp.ClientHooks{
		RequestPrepared: func(ctx context.Context, r *http.Request) (context.Context, error) {
			r.Header.Set("X-LIVEKIT-CLI-VERSION", lksdk.Version)
			return ctx, nil
		},
	}))
}

var _ provider.Provider = &livekitProvider{}

// testAPIClient is set by tests to bypass authentication and inject a mock client.
var testAPIClient *apiClient

type livekitProvider struct {
	version string
}

type livekitProviderModel struct {
	URL          types.String `tfsdk:"url"`
	APIKey       types.String `tfsdk:"api_key"`
	APISecret    types.String `tfsdk:"api_secret"`
	SessionToken types.String `tfsdk:"session_token"`
	PublicAPIURL types.String `tfsdk:"public_api_url"`
}

func (p *livekitProvider) Metadata(ctx context.Context, req provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "livekit"
	resp.Version = p.version
}

func (p *livekitProvider) Schema(ctx context.Context, req provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: `Manage LiveKit Cloud agents and projects with Terraform.

The provider talks to two LiveKit Cloud APIs, each with its own credentials.
Configure only the credentials for the resources you use.

## CloudAgent API

` + "`livekit_agent`" + ` and ` + "`livekit_agent_secret`" + ` call the CloudAgent API. Every
request is signed with a JWT built from ` + "`api_key`" + ` and ` + "`api_secret`" + `, carrying
an agent admin grant. Generate a key pair from the LiveKit Cloud dashboard under
Settings > API Keys. ` + "`url`" + `, ` + "`api_key`" + `, and ` + "`api_secret`" + ` must be set together.

## Public API

` + "`livekit_project`" + `, ` + "`livekit_api_key`" + `, ` + "`livekit_webhook`" + `, and the project data
sources call the LiveKit Cloud Public API,
authenticated with a user session token rather than a project key pair. Get one
with ` + "`lk cloud auth --user-auth`" + `. The token acts as you, lasts about 30 days,
and is not refreshed, so a long-lived pipeline must replace it before it expires.
The Public API is pre-release (` + "`v0`" + `) and LiveKit may change it before ` + "`v1`" + `.

## Environment variables

| Attribute        | Environment variable    |
| ---------------- | ----------------------- |
| ` + "`url`" + `            | ` + "`LIVEKIT_URL`" + `           |
| ` + "`api_key`" + `        | ` + "`LIVEKIT_API_KEY`" + `       |
| ` + "`api_secret`" + `     | ` + "`LIVEKIT_API_SECRET`" + `    |
| ` + "`session_token`" + `  | ` + "`LIVEKIT_SESSION_TOKEN`" + ` |
| ` + "`public_api_url`" + ` | ` + "`LIVEKIT_API_URL`" + `       |`,
		Attributes: map[string]schema.Attribute{
			"url": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "The URL of the LiveKit Cloud project, e.g. `https://my-project.livekit.cloud`. Used by the CloudAgent API.",
			},
			"api_key": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "The LiveKit API key. Used by the CloudAgent API.",
			},
			"api_secret": schema.StringAttribute{
				Optional:            true,
				Sensitive:           true,
				MarkdownDescription: "The LiveKit API secret. Used by the CloudAgent API.",
			},
			"session_token": schema.StringAttribute{
				Optional:            true,
				Sensitive:           true,
				MarkdownDescription: "A LiveKit Cloud user session token from `lk cloud auth --user-auth`. Used by the Public API.",
			},
			"public_api_url": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "The base URL of the LiveKit Cloud Public API. Defaults to `" + public.DefaultBaseURL + "`.",
			},
		},
	}
}

// configValue returns the configured value of an attribute, falling back to its
// environment variable only when the attribute is absent. An unknown value never
// falls back: it reports unknown, so a credential computed from another resource
// is not silently replaced by whatever the environment holds.
func configValue(v types.String, env string) (value string, unknown bool) {
	if v.IsUnknown() {
		return "", true
	}
	if s := v.ValueString(); s != "" {
		return s, false
	}
	return os.Getenv(env), false
}

func (p *livekitProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var data livekitProviderModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// In tests, skip authentication and use the injected mock client.
	if testAPIClient != nil {
		resp.DataSourceData = testAPIClient
		resp.ResourceData = testAPIClient
		return
	}

	client := &apiClient{}

	url, urlUnknown := configValue(data.URL, "LIVEKIT_URL")
	apiKey, apiKeyUnknown := configValue(data.APIKey, "LIVEKIT_API_KEY")
	apiSecret, apiSecretUnknown := configValue(data.APISecret, "LIVEKIT_API_SECRET")
	client.agentDeferred = urlUnknown || apiKeyUnknown || apiSecretUnknown
	if !client.agentDeferred && (url != "" || apiKey != "" || apiSecret != "") {
		var missing []string
		for _, c := range []struct{ value, attr, env string }{
			{url, "url", "LIVEKIT_URL"},
			{apiKey, "api_key", "LIVEKIT_API_KEY"},
			{apiSecret, "api_secret", "LIVEKIT_API_SECRET"},
		} {
			if c.value == "" {
				missing = append(missing, fmt.Sprintf("%s (or %s)", c.attr, c.env))
			}
		}
		if len(missing) > 0 {
			resp.Diagnostics.AddError("Configuration Error",
				"url, api_key, and api_secret must be set together for the CloudAgent API. Missing: "+strings.Join(missing, ", "))
			return
		}
		agentClient, err := lksdk.NewAgentClient(url, apiKey, apiSecret, lksdk.WithHTTPClient(newRetryableClient()), cliVersionHeaderOption())
		if err != nil {
			resp.Diagnostics.AddError("Configuration Error", "Unable to create LiveKit agent client: "+err.Error())
			return
		}
		client.agent = agentClient
	}

	sessionToken, sessionTokenUnknown := configValue(data.SessionToken, "LIVEKIT_SESSION_TOKEN")
	publicAPIURL, publicAPIURLUnknown := configValue(data.PublicAPIURL, "LIVEKIT_API_URL")
	client.publicDeferred = sessionTokenUnknown || publicAPIURLUnknown
	if !client.publicDeferred && sessionToken != "" {
		publicClient, err := public.New(
			publicAPIURL,
			sessionToken,
			oapi.WithHTTPClient(newPublicAPIDoer()),
			public.WithClientInfo(public.ClientInfo{Name: "terraform-provider-livekit", Version: p.version}),
		)
		if err != nil {
			resp.Diagnostics.AddError("Configuration Error", "Unable to create LiveKit Public API client: "+err.Error())
			return
		}
		client.public = publicClient
	}

	if client.agent == nil && client.public == nil && !client.agentDeferred && !client.publicDeferred {
		resp.Diagnostics.AddError("Configuration Error",
			"No LiveKit Cloud credentials are configured. Set url, api_key, and api_secret for the CloudAgent API, "+
				"session_token for the Public API, or both (or their LIVEKIT_* environment variables).")
		return
	}

	resp.DataSourceData = client
	resp.ResourceData = client
}

func (p *livekitProvider) Resources(ctx context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		newAgent,
		newAgentSecret,
		newAPIKey,
		newProject,
		newWebhook,
	}
}

func (p *livekitProvider) DataSources(ctx context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		newProjectDataSource,
		newProjectsDataSource,
	}
}

func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &livekitProvider{
			version: version,
		}
	}
}
