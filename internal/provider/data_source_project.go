package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ datasource.DataSource = &projectDataSource{}
	_ datasource.DataSource = &projectsDataSource{}
)

// projectDataSourceAttributes returns the projectModel attributes for a data
// source, all computed except an optionally required id.
func projectDataSourceAttributes(idRequired bool) map[string]schema.Attribute {
	attributes := map[string]schema.Attribute{}
	for name, typ := range projectAttrTypes {
		description := projectAttributeDescriptions[name]
		switch {
		case name == "id":
			attributes[name] = schema.StringAttribute{Required: idRequired, Computed: !idRequired, MarkdownDescription: description}
		case typ == types.BoolType:
			attributes[name] = schema.BoolAttribute{Computed: true, MarkdownDescription: description}
		case typ == types.StringType:
			attributes[name] = schema.StringAttribute{Computed: true, MarkdownDescription: description}
		default:
			attributes[name] = schema.SetAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: description}
		}
	}
	return attributes
}

func newProjectDataSource() datasource.DataSource { return &projectDataSource{} }

type projectDataSource struct {
	client *apiClient
}

func (d *projectDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_project"
}

func (d *projectDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads a LiveKit Cloud project by ID through the Public API. Requires `session_token` in the provider configuration.",
		Attributes:          projectDataSourceAttributes(true),
	}
}

func (d *projectDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFromProviderData(req.ProviderData, &resp.Diagnostics)
	requirePublicClient(d.client, "data.livekit_project", &resp.Diagnostics)
}

func (d *projectDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !d.client.publicReady(&resp.Diagnostics) {
		return
	}
	var config projectModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	project, err := d.client.public.GetProject(ctx, config.Id.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Error reading project", err.Error())
		return
	}

	state := projectModelFrom(ctx, project, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func newProjectsDataSource() datasource.DataSource { return &projectsDataSource{} }

type projectsDataSource struct {
	client *apiClient
}

type projectsDataSourceModel struct {
	Projects types.List `tfsdk:"projects"`
}

func (d *projectsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_projects"
}

func (d *projectsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Lists the LiveKit Cloud projects that the session token's user is a member of, " +
			"ordered by project ID. Requires `session_token` in the provider configuration.",
		Attributes: map[string]schema.Attribute{
			"projects": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "The projects.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: projectDataSourceAttributes(false),
				},
			},
		},
	}
}

func (d *projectsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFromProviderData(req.ProviderData, &resp.Diagnostics)
	requirePublicClient(d.client, "data.livekit_projects", &resp.Diagnostics)
}

func (d *projectsDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	if !d.client.publicReady(&resp.Diagnostics) {
		return
	}
	projects, err := d.client.public.ListProjects(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Error listing projects", err.Error())
		return
	}

	models := make([]projectModel, 0, len(projects))
	for i := range projects {
		models = append(models, projectModelFrom(ctx, &projects[i], &resp.Diagnostics))
	}
	list, diags := types.ListValueFrom(ctx, types.ObjectType{AttrTypes: projectAttrTypes}, models)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &projectsDataSourceModel{Projects: list})...)
}
