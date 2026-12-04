package provider

import (
	"context"
	"sort"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/livekit/livekit-cli/v2/pkg/public/oapi"
)

// projectModel is the Terraform shape of a Public API Project. The resource, the
// livekit_project data source, and each element of livekit_projects share it.
type projectModel struct {
	Id                               types.String `tfsdk:"id"`
	Name                             types.String `tfsdk:"name"`
	Subdomain                        types.String `tfsdk:"subdomain"`
	WorkspaceId                      types.String `tfsdk:"workspace_id"`
	UserDataRegion                   types.String `tfsdk:"user_data_region"`
	IsPrivate                        types.Bool   `tfsdk:"is_private"`
	EnableAnalytics                  types.Bool   `tfsdk:"enable_analytics"`
	EnableAutoCreate                 types.Bool   `tfsdk:"enable_auto_create"`
	EnableRemoteUnmute               types.Bool   `tfsdk:"enable_remote_unmute"`
	EnableUserDataRecording          types.Bool   `tfsdk:"enable_user_data_recording"`
	EnableUserDataTraining           types.Bool   `tfsdk:"enable_user_data_training"`
	RequireExplicitDispatch          types.Bool   `tfsdk:"require_explicit_dispatch"`
	EnableInferenceRegionRestriction types.Bool   `tfsdk:"enable_inference_region_restriction"`
	EnablePiiRedaction               types.Bool   `tfsdk:"enable_pii_redaction"`
	EnabledCodecs                    types.Set    `tfsdk:"enabled_codecs"`
	PinnedRegions                    types.Set    `tfsdk:"pinned_regions"`
	Url                              types.String `tfsdk:"url"`
	CreatedAt                        types.String `tfsdk:"created_at"`
	CreatorId                        types.String `tfsdk:"creator_id"`
}

// projectAttrTypes lists the attribute types of projectModel, for the nested
// objects of livekit_projects.
var projectAttrTypes = map[string]attr.Type{
	"id":                                  types.StringType,
	"name":                                types.StringType,
	"subdomain":                           types.StringType,
	"workspace_id":                        types.StringType,
	"user_data_region":                    types.StringType,
	"is_private":                          types.BoolType,
	"enable_analytics":                    types.BoolType,
	"enable_auto_create":                  types.BoolType,
	"enable_remote_unmute":                types.BoolType,
	"enable_user_data_recording":          types.BoolType,
	"enable_user_data_training":           types.BoolType,
	"require_explicit_dispatch":           types.BoolType,
	"enable_inference_region_restriction": types.BoolType,
	"enable_pii_redaction":                types.BoolType,
	"enabled_codecs":                      types.SetType{ElemType: types.StringType},
	"pinned_regions":                      types.SetType{ElemType: types.StringType},
	"url":                                 types.StringType,
	"created_at":                          types.StringType,
	"creator_id":                          types.StringType,
}

// projectAttributeDescriptions documents each projectModel attribute once, so the
// resource and the data sources describe them the same way.
var projectAttributeDescriptions = map[string]string{
	"id":               "The project ID (`p_...`).",
	"name":             "The project name.",
	"subdomain":        "The project subdomain, which forms `url`. LiveKit Cloud generates one from `name` when unset.",
	"workspace_id":     "The workspace that holds the project (`wo_...`).",
	"user_data_region": "The region where the project stores session analytics and agent observability data. It can only be chosen when the project is created.",
	"is_private":       "True when the project keeps its own member list instead of taking the members of its workspace.",
	"enable_analytics": "True turns on analytics for the project.",
	"enable_auto_create": "True lets the first participant to join a room that does not yet exist " +
		"create it.",
	"enable_remote_unmute":       "True lets an admin unmute the tracks of another participant.",
	"enable_user_data_recording": "True records traces, transcripts, and audio from agent sessions for agent observability.",
	"enable_user_data_training":  "True lets LiveKit use the observability data from this project to improve models and services.",
	"require_explicit_dispatch": "True rejects an agent server that registers without an explicit agent " +
		"name.",
	"enable_inference_region_restriction": "True restricts inference to the models in the same data region as the project.",
	"enable_pii_redaction":                "True redacts PII from the recorded session data.",
	"enabled_codecs":                      "The media codecs the project allows, by MIME type, such as `video/VP9`.",
	"pinned_regions":                      "The SFU regions the project pins its traffic to. Empty leaves it unpinned.",
	"url":                                 "The LiveKit server URL of the project (`wss://...`), derived from `subdomain`.",
	"created_at":                          "RFC3339 timestamp of when the project was created.",
	"creator_id":                          "The user who created the project.",
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

// stringSetValue converts a list from the API into a set. The API omits an empty
// list from its JSON, so nil and empty both become an empty set: Terraform then
// sees the same value whether the configuration says `[]` or leaves it unset.
func stringSetValue(ctx context.Context, values *[]string, diags *diag.Diagnostics) types.Set {
	sorted := append([]string{}, deref(values)...)
	sort.Strings(sorted)
	set, d := types.SetValueFrom(ctx, types.StringType, sorted)
	diags.Append(d...)
	return set
}

// projectModelFrom maps an API project onto the Terraform model. Booleans and
// strings the API leaves out of its JSON mean false and empty, following the
// proto3 JSON convention of omitting default values.
func projectModelFrom(ctx context.Context, p *oapi.LivekitPublicapiProjectsV1Project, diags *diag.Diagnostics) projectModel {
	createdAt := types.StringNull()
	if p.CreatedAt != nil && !p.CreatedAt.IsZero() {
		createdAt = types.StringValue(p.CreatedAt.UTC().Format(time.RFC3339))
	}
	return projectModel{
		Id:                               types.StringValue(deref(p.Id)),
		Name:                             types.StringValue(deref(p.Name)),
		Subdomain:                        types.StringValue(deref(p.Subdomain)),
		WorkspaceId:                      types.StringValue(deref(p.WorkspaceId)),
		UserDataRegion:                   types.StringValue(deref(p.UserDataRegion)),
		IsPrivate:                        types.BoolValue(deref(p.IsPrivate)),
		EnableAnalytics:                  types.BoolValue(deref(p.EnableAnalytics)),
		EnableAutoCreate:                 types.BoolValue(deref(p.EnableAutoCreate)),
		EnableRemoteUnmute:               types.BoolValue(deref(p.EnableRemoteUnmute)),
		EnableUserDataRecording:          types.BoolValue(deref(p.EnableUserDataRecording)),
		EnableUserDataTraining:           types.BoolValue(deref(p.EnableUserDataTraining)),
		RequireExplicitDispatch:          types.BoolValue(deref(p.RequireExplicitDispatch)),
		EnableInferenceRegionRestriction: types.BoolValue(deref(p.EnableInferenceRegionRestriction)),
		EnablePiiRedaction:               types.BoolValue(deref(p.EnablePiiRedaction)),
		EnabledCodecs:                    stringSetValue(ctx, p.EnabledCodecs, diags),
		PinnedRegions:                    stringSetValue(ctx, p.PinnedRegions, diags),
		Url:                              types.StringValue(deref(p.Url)),
		CreatedAt:                        createdAt,
		CreatorId:                        types.StringValue(deref(p.CreatorId)),
	}
}
