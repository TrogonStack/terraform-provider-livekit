package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/livekit/livekit-cli/v2/pkg/public"
	"github.com/livekit/livekit-cli/v2/pkg/public/oapi"
)

var (
	_ resource.Resource                = &projectResource{}
	_ resource.ResourceWithImportState = &projectResource{}
)

func newProject() resource.Resource { return &projectResource{} }

type projectResource struct {
	client *apiClient
}

// projectBoolAttributes are the optional boolean settings. Each keeps its prior
// value when left out of the configuration, since LiveKit Cloud picks a default.
var projectBoolAttributes = []string{
	"is_private",
	"enable_analytics",
	"enable_auto_create",
	"enable_remote_unmute",
	"enable_user_data_recording",
	"enable_user_data_training",
	"require_explicit_dispatch",
	"enable_inference_region_restriction",
	"enable_pii_redaction",
}

func (r *projectResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_project"
}

func (r *projectResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	computedString := func(name string) schema.StringAttribute {
		return schema.StringAttribute{
			Computed:            true,
			MarkdownDescription: projectAttributeDescriptions[name],
			PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		}
	}
	optionalSet := func(name string) schema.SetAttribute {
		return schema.SetAttribute{
			Optional:            true,
			Computed:            true,
			ElementType:         types.StringType,
			MarkdownDescription: projectAttributeDescriptions[name],
			PlanModifiers:       []planmodifier.Set{setplanmodifier.UseStateForUnknown()},
		}
	}

	attributes := map[string]schema.Attribute{
		"id": rsId(),
		"name": schema.StringAttribute{
			Required:            true,
			Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			MarkdownDescription: projectAttributeDescriptions["name"],
		},
		"subdomain": schema.StringAttribute{
			Optional:            true,
			Computed:            true,
			Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			MarkdownDescription: projectAttributeDescriptions["subdomain"],
			PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		},
		"workspace_id": schema.StringAttribute{
			Optional:   true,
			Computed:   true,
			Validators: []validator.String{stringvalidator.LengthAtLeast(1)},
			MarkdownDescription: projectAttributeDescriptions["workspace_id"] + " Changing it replaces the project. " +
				"When unset, LiveKit Cloud creates a new workspace named after the project.",
			PlanModifiers: []planmodifier.String{
				stringplanmodifier.RequiresReplaceIfConfigured(),
				stringplanmodifier.UseStateForUnknown(),
			},
		},
		"user_data_region": schema.StringAttribute{
			Optional:            true,
			Computed:            true,
			MarkdownDescription: projectAttributeDescriptions["user_data_region"] + " Changing it replaces the project. LiveKit Cloud uses its default region when unset.",
			PlanModifiers: []planmodifier.String{
				stringplanmodifier.RequiresReplaceIfConfigured(),
				stringplanmodifier.UseStateForUnknown(),
			},
		},
		"enabled_codecs": optionalSet("enabled_codecs"),
		"pinned_regions": optionalSet("pinned_regions"),
		"url": schema.StringAttribute{
			Computed:            true,
			MarkdownDescription: projectAttributeDescriptions["url"],
			PlanModifiers:       []planmodifier.String{useStateUnlessChanged{dependsOn: path.Root("subdomain")}},
		},
		"created_at": computedString("created_at"),
		"creator_id": computedString("creator_id"),
	}
	for _, name := range projectBoolAttributes {
		attributes[name] = schema.BoolAttribute{
			Optional:            true,
			Computed:            true,
			MarkdownDescription: projectAttributeDescriptions[name] + " LiveKit Cloud picks the default when unset.",
			PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
		}
	}

	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages a LiveKit Cloud project through the Public API.\n\n" +
			"Requires `session_token` in the provider configuration. Deleting the resource deletes the project " +
			"with its API keys, webhooks, and member list, and cannot be undone.",
		Attributes: attributes,
	}
}

func (r *projectResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromProviderData(req.ProviderData, &resp.Diagnostics)
	requirePublicClient(r.client, "livekit_project", &resp.Diagnostics)
}

func (r *projectResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if !r.client.publicReady(&resp.Diagnostics) {
		return
	}
	var plan projectModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	settings := projectSettings(ctx, plan, nil, &resp.Diagnostics)
	settings.UserDataRegion = knownString(plan.UserDataRegion)
	if resp.Diagnostics.HasError() {
		return
	}

	var (
		project *oapi.LivekitPublicapiProjectsV1Project
		err     error
	)
	if workspaceID := knownString(plan.WorkspaceId); workspaceID != nil {
		project, err = r.client.public.CreateWorkspaceProject(ctx, *workspaceID, settings)
	} else {
		project, err = r.client.public.CreateProject(ctx, settings)
	}
	if err != nil {
		resp.Diagnostics.AddError("Error creating project", err.Error())
		return
	}

	state := projectModelFrom(ctx, project, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *projectResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !r.client.publicReady(&resp.Diagnostics) {
		return
	}
	var state projectModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	project, err := r.client.public.GetProject(ctx, state.Id.ValueString())
	if err != nil {
		if isNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading project", err.Error())
		return
	}

	state = projectModelFrom(ctx, project, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *projectResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if !r.client.publicReady(&resp.Diagnostics) {
		return
	}
	var plan, prior projectModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}

	settings := projectSettings(ctx, plan, &prior, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	id := prior.Id.ValueString()
	var (
		project *oapi.LivekitPublicapiProjectsV1Project
		err     error
	)
	if settings.IsZero() {
		// Nothing the API accepts changed, so read the project back to refresh state.
		project, err = r.client.public.GetProject(ctx, id)
	} else {
		project, err = r.client.public.UpdateProject(ctx, id, settings)
	}
	if err != nil {
		resp.Diagnostics.AddError("Error updating project", err.Error())
		return
	}

	state := projectModelFrom(ctx, project, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *projectResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !r.client.publicReady(&resp.Diagnostics) {
		return
	}
	var state projectModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := r.client.public.DeleteProject(ctx, state.Id.ValueString()); err != nil && !isNotFound(err) {
		resp.Diagnostics.AddError("Error deleting project", err.Error())
	}
}

func (r *projectResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// projectSettings builds the settings to send. With no prior state (create) it
// sends every value the plan knows; otherwise it sends only the values that
// differ from the prior state, since the API leaves unsent fields unchanged.
func projectSettings(ctx context.Context, plan projectModel, prior *projectModel, diags *diag.Diagnostics) public.ProjectSettings {
	str := func(planned types.String, before func(projectModel) types.String) *string {
		if prior != nil && planned.Equal(before(*prior)) {
			return nil
		}
		return knownString(planned)
	}
	boolean := func(planned types.Bool, before func(projectModel) types.Bool) *bool {
		if planned.IsNull() || planned.IsUnknown() || (prior != nil && planned.Equal(before(*prior))) {
			return nil
		}
		v := planned.ValueBool()
		return &v
	}
	set := func(planned types.Set, before func(projectModel) types.Set) *[]string {
		if planned.IsNull() || planned.IsUnknown() || (prior != nil && planned.Equal(before(*prior))) {
			return nil
		}
		values := []string{}
		diags.Append(planned.ElementsAs(ctx, &values, false)...)
		return &values
	}

	return public.ProjectSettings{
		Name:                             str(plan.Name, func(m projectModel) types.String { return m.Name }),
		Subdomain:                        str(plan.Subdomain, func(m projectModel) types.String { return m.Subdomain }),
		IsPrivate:                        boolean(plan.IsPrivate, func(m projectModel) types.Bool { return m.IsPrivate }),
		EnableAnalytics:                  boolean(plan.EnableAnalytics, func(m projectModel) types.Bool { return m.EnableAnalytics }),
		EnableAutoCreate:                 boolean(plan.EnableAutoCreate, func(m projectModel) types.Bool { return m.EnableAutoCreate }),
		EnableRemoteUnmute:               boolean(plan.EnableRemoteUnmute, func(m projectModel) types.Bool { return m.EnableRemoteUnmute }),
		EnableUserDataRecording:          boolean(plan.EnableUserDataRecording, func(m projectModel) types.Bool { return m.EnableUserDataRecording }),
		EnableUserDataTraining:           boolean(plan.EnableUserDataTraining, func(m projectModel) types.Bool { return m.EnableUserDataTraining }),
		RequireExplicitDispatch:          boolean(plan.RequireExplicitDispatch, func(m projectModel) types.Bool { return m.RequireExplicitDispatch }),
		EnableInferenceRegionRestriction: boolean(plan.EnableInferenceRegionRestriction, func(m projectModel) types.Bool { return m.EnableInferenceRegionRestriction }),
		EnablePiiRedaction:               boolean(plan.EnablePiiRedaction, func(m projectModel) types.Bool { return m.EnablePiiRedaction }),
		EnabledCodecs:                    set(plan.EnabledCodecs, func(m projectModel) types.Set { return m.EnabledCodecs }),
		PinnedRegions:                    set(plan.PinnedRegions, func(m projectModel) types.Set { return m.PinnedRegions }),
	}
}

// knownString returns a pointer to a known, non-empty value, or nil.
func knownString(v types.String) *string {
	if v.IsNull() || v.IsUnknown() || v.ValueString() == "" {
		return nil
	}
	s := v.ValueString()
	return &s
}

// useStateUnlessChanged keeps a computed string's prior value unless the attribute
// it is derived from is changing, in which case the value stays unknown until apply.
// The attribute it depends on must be optional and computed with UseStateForUnknown,
// so leaving it out of the configuration means it does not change.
type useStateUnlessChanged struct {
	dependsOn path.Path
}

func (m useStateUnlessChanged) Description(_ context.Context) string {
	return "Keeps the prior value unless " + m.dependsOn.String() + " changes."
}

func (m useStateUnlessChanged) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (m useStateUnlessChanged) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.StateValue.IsNull() || !req.PlanValue.IsUnknown() || req.ConfigValue.IsUnknown() {
		return
	}
	var configured, prior types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, m.dependsOn, &configured)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, m.dependsOn, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// An unset optional and computed attribute keeps its prior value.
	if configured.IsNull() || configured.Equal(prior) {
		resp.PlanValue = req.StateValue
	}
}
