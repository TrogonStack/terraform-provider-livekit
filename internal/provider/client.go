package provider

import (
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/livekit/livekit-cli/v2/pkg/public"
	lksdk "github.com/livekit/server-sdk-go/v2"
)

// apiClient holds one client per LiveKit Cloud API. Each is nil when the provider
// configuration lacks the credentials it needs, so a configuration that only
// manages projects never has to carry an API key pair, and the reverse.
type apiClient struct {
	// agent calls the CloudAgent Twirp service, authenticated with a project API key pair.
	agent *lksdk.AgentClient
	// public calls the LiveKit Cloud Public API, authenticated with a user session token.
	public *public.Client
}

// clientFromProviderData unwraps the provider data handed to a resource or data
// source Configure method. It returns nil without diagnostics when the provider is
// not configured yet, which Terraform does during validation.
func clientFromProviderData(providerData any, diags *diag.Diagnostics) *apiClient {
	if providerData == nil {
		return nil
	}
	client, ok := providerData.(*apiClient)
	if !ok {
		diags.AddError("Unexpected Configure Type", fmt.Sprintf("Expected *apiClient, got: %T", providerData))
		return nil
	}
	return client
}

// requireAgentClient reports a configuration error when the CloudAgent client is missing.
func requireAgentClient(client *apiClient, typeName string, diags *diag.Diagnostics) {
	if client != nil && client.agent == nil {
		diags.AddError(
			"Missing CloudAgent Credentials",
			typeName+" calls the CloudAgent API, which needs url, api_key, and api_secret in the provider "+
				"configuration (or the LIVEKIT_URL, LIVEKIT_API_KEY, and LIVEKIT_API_SECRET environment variables).",
		)
	}
}

// requirePublicClient reports a configuration error when the Public API client is missing.
func requirePublicClient(client *apiClient, typeName string, diags *diag.Diagnostics) {
	if client != nil && client.public == nil {
		diags.AddError(
			"Missing Public API Credentials",
			typeName+" calls the LiveKit Cloud Public API, which needs session_token in the provider "+
				"configuration (or the LIVEKIT_SESSION_TOKEN environment variable). Get one with "+
				"`lk cloud auth --user-auth`.",
		)
	}
}
