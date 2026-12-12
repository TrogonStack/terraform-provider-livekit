package provider

import (
	"context"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/livekit/livekit-cli/v2/pkg/public"
	"github.com/livekit/livekit-cli/v2/pkg/public/oapi"
)

var (
	_ resource.Resource                = &apiKeyResource{}
	_ resource.ResourceWithImportState = &apiKeyResource{}
)

func newAPIKey() resource.Resource { return &apiKeyResource{} }

type apiKeyResource struct {
	client *apiClient
}

type apiKeyModel struct {
	Id             types.String `tfsdk:"id"`
	ProjectId      types.String `tfsdk:"project_id"`
	Description    types.String `tfsdk:"description"`
	ServiceAccount types.Bool   `tfsdk:"service_account"`
	ApiKey         types.String `tfsdk:"api_key"`
	Secret         types.String `tfsdk:"secret"`
	OwnerEmail     types.String `tfsdk:"owner_email"`
	CreatedAt      types.String `tfsdk:"created_at"`
}

func (r *apiKeyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_api_key"
}

func (r *apiKeyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	computedString := func(description string) schema.StringAttribute {
		return schema.StringAttribute{
			Computed:            true,
			MarkdownDescription: description,
			PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		}
	}

	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages an API key of a LiveKit Cloud project through the Public API.\n\n" +
			"Requires `session_token` in the provider configuration. The API has no way to change a key, " +
			"so a change to any argument revokes the key and generates a new one.\n\n" +
			"~> **Security:** the API returns the key secret only once, when the key is generated, and the " +
			"provider stores it in the Terraform state in plain text. Anyone who can read the state can sign " +
			"tokens for the project. Protect the state, for example with an encrypted remote backend that " +
			"restricts access. An imported key has no `secret`, since the API never returns it again.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The API key ID (`API...`), the same as `api_key`.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"project_id": schema.StringAttribute{
				Required:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
				MarkdownDescription: "The project that owns the key (`p_...`). Changing it replaces the key.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"description": schema.StringAttribute{
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
				MarkdownDescription: "A label for the key. Changing it replaces the key.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"service_account": schema.BoolAttribute{
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(false),
				MarkdownDescription: "True generates a key with no owner that belongs to the project, so it stays " +
					"when the user who generated it leaves the project. False generates a key owned by the user of " +
					"`session_token`. Defaults to `false`. Changing it replaces the key.",
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.RequiresReplace()},
			},
			"api_key": computedString("The API key ID (`API...`), which LiveKit Cloud generates."),
			"secret": schema.StringAttribute{
				Computed:  true,
				Sensitive: true,
				MarkdownDescription: "The API secret. The API returns it only when the key is generated, and the " +
					"provider keeps it in the Terraform state. It is null after `terraform import`.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"owner_email": computedString("The email address of the user who owns the key. Empty for a service account key."),
			"created_at":  computedString("RFC3339 timestamp of when the key was generated."),
		},
	}
}

func (r *apiKeyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromProviderData(req.ProviderData, &resp.Diagnostics)
	requirePublicClient(r.client, "livekit_api_key", &resp.Diagnostics)
}

func (r *apiKeyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if !r.client.publicReady(&resp.Diagnostics) {
		return
	}
	var plan apiKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	projectID := plan.ProjectId.ValueString()
	generated, err := r.client.public.GenerateKey(ctx, projectID, plan.Description.ValueString(), plan.ServiceAccount.ValueBool())
	if err != nil {
		resp.Diagnostics.AddError("Error generating API key", err.Error())
		return
	}
	apiKey := deref(generated.ApiKey)
	if apiKey == "" {
		resp.Diagnostics.AddError("Error generating API key", "unexpected response from server: missing API key")
		return
	}
	secret := deref(generated.Secret)

	plan.Id = types.StringValue(apiKey)
	plan.ApiKey = types.StringValue(apiKey)
	plan.Secret = types.StringNull()
	if secret != "" {
		plan.Secret = types.StringValue(secret)
	}

	// Save the secret before anything else can fail: it is never returned again, and
	// a later error then leaves the key tainted in state instead of orphaned.
	resp.Diagnostics.Append(resp.State.Set(ctx, &apiKeyModel{
		Id:             plan.Id,
		ProjectId:      plan.ProjectId,
		Description:    plan.Description,
		ServiceAccount: plan.ServiceAccount,
		ApiKey:         plan.ApiKey,
		Secret:         plan.Secret,
		OwnerEmail:     types.StringNull(),
		CreatedAt:      types.StringNull(),
	})...)
	if resp.Diagnostics.HasError() {
		return
	}
	if secret == "" {
		resp.Diagnostics.AddError("Error generating API key", "unexpected response from server: missing secret for API key "+apiKey+". The key is saved as tainted, so the next apply revokes it and generates a new one.")
		return
	}

	key, err := r.findKey(ctx, projectID, apiKey)
	if err != nil {
		resp.Diagnostics.AddError("Error reading generated API key", err.Error())
		return
	}
	if key == nil {
		resp.Diagnostics.AddError("Error reading generated API key", "API key "+apiKey+" is missing from the keys of project "+projectID)
		return
	}
	applyAccessKey(&plan, key)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *apiKeyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !r.client.publicReady(&resp.Diagnostics) {
		return
	}
	var state apiKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	key, err := r.findKey(ctx, state.ProjectId.ValueString(), state.Id.ValueString())
	if err != nil {
		if isNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading API key", err.Error())
		return
	}
	if key == nil {
		resp.State.RemoveResource(ctx)
		return
	}

	applyAccessKey(&state, key)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update only runs when no argument changed, since each one replaces the key, so
// it keeps the planned values, which hold the prior computed values.
func (r *apiKeyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan apiKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *apiKeyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !r.client.publicReady(&resp.Diagnostics) {
		return
	}
	var state apiKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := r.client.public.DeleteKey(ctx, state.ProjectId.ValueString(), state.Id.ValueString()); err != nil && !isNotFound(err) {
		resp.Diagnostics.AddError("Error deleting API key", err.Error())
	}
}

func (r *apiKeyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	projectID, apiKey, err := parseProjectScopedImportID(req.ID, "api_key")
	if err != nil {
		resp.Diagnostics.AddError("Invalid Import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), apiKey)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), projectID)...)
}

// findKey lists every key of the project, agent keys and keys of every owner
// included, and returns the one named apiKey, or nil when there is none.
func (r *apiKeyResource) findKey(ctx context.Context, projectID, apiKey string) (*oapi.LivekitPublicapiProjectsV1AccessKey, error) {
	keys, err := r.client.public.ListKeys(ctx, projectID, public.KeyFilter{IncludeAgentKeys: true})
	if err != nil {
		return nil, err
	}
	for i := range keys {
		if deref(keys[i].ApiKey) == apiKey {
			return &keys[i], nil
		}
	}
	return nil, nil
}

// applyAccessKey copies the listed metadata of a key onto the model. The secret is
// left alone, since a list never includes it. service_account is only derived
// when it is null, after an import: the key cannot change, so the configured
// value stays authoritative and a surprise in the owner field cannot force a
// replacement.
func applyAccessKey(model *apiKeyModel, key *oapi.LivekitPublicapiProjectsV1AccessKey) {
	apiKey := deref(key.ApiKey)
	model.Id = types.StringValue(apiKey)
	model.ApiKey = types.StringValue(apiKey)
	model.Description = types.StringNull()
	if description := deref(key.Description); description != "" {
		model.Description = types.StringValue(description)
	}
	if model.ServiceAccount.IsNull() || model.ServiceAccount.IsUnknown() {
		model.ServiceAccount = types.BoolValue(deref(key.OwnerId) == "" && deref(key.AgentId) == "")
	}
	model.OwnerEmail = types.StringValue(deref(key.OwnerEmail))
	model.CreatedAt = types.StringNull()
	if key.CreatedAt != nil && !key.CreatedAt.IsZero() {
		model.CreatedAt = types.StringValue(key.CreatedAt.UTC().Format(time.RFC3339))
	}
}
