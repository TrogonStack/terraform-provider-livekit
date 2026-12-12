package provider

import (
	"context"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/livekit/livekit-cli/v2/pkg/public/oapi"
)

var (
	_ resource.Resource                   = &webhookResource{}
	_ resource.ResourceWithImportState    = &webhookResource{}
	_ resource.ResourceWithValidateConfig = &webhookResource{}
)

func newWebhook() resource.Resource { return &webhookResource{} }

type webhookResource struct {
	client *apiClient
}

type webhookModel struct {
	Id            types.String `tfsdk:"id"`
	ProjectId     types.String `tfsdk:"project_id"`
	Name          types.String `tfsdk:"name"`
	Url           types.String `tfsdk:"url"`
	SigningKey    types.String `tfsdk:"signing_key"`
	IncludeEvents types.Set    `tfsdk:"include_events"`
	ExcludeEvents types.Set    `tfsdk:"exclude_events"`
}

func (r *webhookResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_webhook"
}

func (r *webhookResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	nonEmpty := []validator.String{stringvalidator.LengthAtLeast(1)}
	// An empty set is the value the API reads back for "no filter", since proto3
	// JSON leaves an empty list out, so an unset filter plans as one too.
	eventSet := func(description string) schema.SetAttribute {
		return schema.SetAttribute{
			Optional:            true,
			Computed:            true,
			ElementType:         types.StringType,
			Default:             setdefault.StaticValue(types.SetValueMust(types.StringType, []attr.Value{})),
			MarkdownDescription: description,
			Validators:          []validator.Set{setvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1))},
		}
	}

	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages a webhook destination of a LiveKit Cloud project through the Public API.\n\n" +
			"Requires `session_token` in the provider configuration. LiveKit Cloud sends each event as a POST " +
			"request to `url`, signed with the secret of `signing_key`. List the event names with " +
			"`lk project webhook events`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The webhook ID.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"project_id": schema.StringAttribute{
				Required:            true,
				Validators:          nonEmpty,
				MarkdownDescription: "The project that sends the events (`p_...`). Changing it replaces the webhook.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"name": schema.StringAttribute{
				Required:            true,
				Validators:          nonEmpty,
				MarkdownDescription: "A label for the destination.",
			},
			"url": schema.StringAttribute{
				Required: true,
				Validators: []validator.String{
					stringvalidator.RegexMatches(regexp.MustCompile(`^https?://.+`), "must be an http:// or https:// URL"),
				},
				MarkdownDescription: "The HTTP or HTTPS URL that receives the events as POST requests.",
			},
			"signing_key": schema.StringAttribute{
				Optional:   true,
				Computed:   true,
				Validators: nonEmpty,
				MarkdownDescription: "The API key ID (`API...`) of the project whose secret signs each delivery. " +
					"It is a key ID, not a secret. When unset at creation, LiveKit Cloud picks the oldest key of " +
					"the project and saves it on the webhook. Removing it from the configuration later keeps the " +
					"key the webhook has.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"include_events": eventSet("The only events to send. Empty, the default, sends every event that " +
				"`exclude_events` does not name. It cannot be set with a non-empty `exclude_events`."),
			"exclude_events": eventSet("The events not to send. Empty, the default, sends every event that " +
				"`include_events` allows. It cannot be set with a non-empty `include_events`."),
		},
	}
}

// ValidateConfig rejects an include filter together with an exclude filter:
// LiveKit Cloud checks only include_events when both are set, so exclude_events
// would be silently ignored.
func (r *webhookResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config webhookModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	nonEmpty := func(set types.Set) bool {
		return !set.IsNull() && !set.IsUnknown() && len(set.Elements()) > 0
	}
	if nonEmpty(config.IncludeEvents) && nonEmpty(config.ExcludeEvents) {
		resp.Diagnostics.AddAttributeError(
			path.Root("exclude_events"),
			"Conflicting Event Filters",
			"Set include_events or exclude_events, not both. LiveKit Cloud ignores exclude_events when include_events is set.",
		)
	}
}

func (r *webhookResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromProviderData(req.ProviderData, &resp.Diagnostics)
	requirePublicClient(r.client, "livekit_webhook", &resp.Diagnostics)
}

func (r *webhookResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if !r.client.publicReady(&resp.Diagnostics) {
		return
	}
	var plan webhookModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	filter := webhookFilter(ctx, plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if filter.IncludeEvents == nil && filter.ExcludeEvents == nil {
		filter = nil
	}

	projectID := plan.ProjectId.ValueString()
	webhook, err := r.client.public.CreateWebhook(ctx, projectID, oapi.ProjectServiceCreateWebhookJSONRequestBody{
		Name:         knownString(plan.Name),
		Url:          knownString(plan.Url),
		SigningKey:   knownString(plan.SigningKey),
		FilterParams: filter,
	})
	if err != nil {
		resp.Diagnostics.AddError("Error creating webhook", err.Error())
		return
	}

	state := webhookModelFrom(ctx, projectID, webhook, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *webhookResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !r.client.publicReady(&resp.Diagnostics) {
		return
	}
	var state webhookModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	projectID := state.ProjectId.ValueString()
	webhook, err := r.findWebhook(ctx, projectID, state.Id.ValueString())
	if err != nil {
		if isNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading webhook", err.Error())
		return
	}
	if webhook == nil {
		resp.State.RemoveResource(ctx)
		return
	}

	state = webhookModelFrom(ctx, projectID, webhook, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *webhookResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if !r.client.publicReady(&resp.Diagnostics) {
		return
	}
	var plan, prior webhookModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}

	filter := webhookFilter(ctx, plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	projectID := prior.ProjectId.ValueString()
	// A non-nil filter replaces the whole filter, and an empty one sends every event.
	webhook, err := r.client.public.UpdateWebhook(ctx, projectID, prior.Id.ValueString(), oapi.ProjectServiceUpdateWebhookJSONRequestBody{
		Name:         knownString(plan.Name),
		Url:          knownString(plan.Url),
		SigningKey:   knownString(plan.SigningKey),
		FilterParams: filter,
	})
	if err != nil {
		resp.Diagnostics.AddError("Error updating webhook", err.Error())
		return
	}

	state := webhookModelFrom(ctx, projectID, webhook, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *webhookResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !r.client.publicReady(&resp.Diagnostics) {
		return
	}
	var state webhookModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := r.client.public.DeleteWebhook(ctx, state.ProjectId.ValueString(), state.Id.ValueString()); err != nil && !isNotFound(err) {
		resp.Diagnostics.AddError("Error deleting webhook", err.Error())
	}
}

func (r *webhookResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	projectID, webhookID, err := parseProjectScopedImportID(req.ID, "webhook_id")
	if err != nil {
		resp.Diagnostics.AddError("Invalid Import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), webhookID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), projectID)...)
}

// findWebhook returns the webhook of the project with the given ID, or nil when
// there is none. The API has no endpoint that reads a single webhook.
func (r *webhookResource) findWebhook(ctx context.Context, projectID, webhookID string) (*oapi.LivekitPublicapiProjectsV1Webhook, error) {
	webhooks, err := r.client.public.ListWebhooks(ctx, projectID)
	if err != nil {
		return nil, err
	}
	for i := range webhooks {
		if deref(webhooks[i].Id) == webhookID {
			return &webhooks[i], nil
		}
	}
	return nil, nil
}

// webhookFilter builds the event filter of the plan, leaving an empty list out.
func webhookFilter(ctx context.Context, plan webhookModel, diags *diag.Diagnostics) *oapi.LivekitFilterParams {
	events := func(set types.Set) *[]string {
		if set.IsNull() || set.IsUnknown() || len(set.Elements()) == 0 {
			return nil
		}
		values := []string{}
		diags.Append(set.ElementsAs(ctx, &values, false)...)
		return &values
	}
	return &oapi.LivekitFilterParams{
		IncludeEvents: events(plan.IncludeEvents),
		ExcludeEvents: events(plan.ExcludeEvents),
	}
}

// webhookModelFrom maps an API webhook onto the Terraform model. A filter the API
// leaves out of its JSON means no filter, so both event sets become empty.
func webhookModelFrom(ctx context.Context, projectID string, webhook *oapi.LivekitPublicapiProjectsV1Webhook, diags *diag.Diagnostics) webhookModel {
	filter := deref(webhook.FilterParams)
	return webhookModel{
		Id:            types.StringValue(deref(webhook.Id)),
		ProjectId:     types.StringValue(projectID),
		Name:          types.StringValue(deref(webhook.Name)),
		Url:           types.StringValue(deref(webhook.Url)),
		SigningKey:    types.StringValue(deref(webhook.SigningKey)),
		IncludeEvents: stringSetValue(ctx, filter.IncludeEvents, diags),
		ExcludeEvents: stringSetValue(ctx, filter.ExcludeEvents, diags),
	}
}
