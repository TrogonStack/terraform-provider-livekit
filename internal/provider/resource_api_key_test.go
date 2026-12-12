package provider

import (
	"context"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	frameworkresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/compare"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

func apiKeyConfig(projectID, extra string) string {
	return testPublicProviderConfig + fmt.Sprintf(`
resource "livekit_api_key" "test" {
  project_id = %q
%s}
`, projectID, extra)
}

// projectScopedImportID builds the <project_id>/<id> import ID of a resource in state.
func projectScopedImportID(name string) resource.ImportStateIdFunc {
	return func(s *terraform.State) (string, error) {
		rs, ok := s.RootModule().Resources[name]
		if !ok {
			return "", fmt.Errorf("resource %s not found in state", name)
		}
		return rs.Primary.Attributes["project_id"] + "/" + rs.Primary.ID, nil
	}
}

func checkAPIKeysDestroyed(fake *fakePublicAPI) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		for _, rs := range s.RootModule().Resources {
			if rs.Type == "livekit_api_key" && fake.key(rs.Primary.Attributes["project_id"], rs.Primary.ID) != nil {
				return fmt.Errorf("API key %s still exists", rs.Primary.ID)
			}
		}
		return nil
	}
}

func TestAccAPIKey_CreateImportAndDelete(t *testing.T) {
	fake, _ := setupPublicTestServer(t)
	projectID := fake.seed("keys")
	// Keys made elsewhere, including an agent key, push the new key to the second page.
	fake.seedKey(projectID, "dashboard", false)
	fake.seedAgentKey(projectID, "CA_agent")
	config := apiKeyConfig(projectID, `  description = "backend"
`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             checkAPIKeysDestroyed(fake),
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("livekit_api_key.test", tfjsonpath.New("id"), knownvalue.StringExact("APItest0003")),
					statecheck.ExpectKnownValue("livekit_api_key.test", tfjsonpath.New("api_key"), knownvalue.StringExact("APItest0003")),
					statecheck.ExpectKnownValue("livekit_api_key.test", tfjsonpath.New("secret"), knownvalue.StringExact("secret0003")),
					statecheck.ExpectKnownValue("livekit_api_key.test", tfjsonpath.New("description"), knownvalue.StringExact("backend")),
					statecheck.ExpectKnownValue("livekit_api_key.test", tfjsonpath.New("service_account"), knownvalue.Bool(false)),
					statecheck.ExpectKnownValue("livekit_api_key.test", tfjsonpath.New("owner_email"), knownvalue.StringExact("developer@example.com")),
					statecheck.ExpectKnownValue("livekit_api_key.test", tfjsonpath.New("created_at"), knownvalue.StringExact("2026-02-01T00:00:03Z")),
				},
				Check: func(s *terraform.State) error {
					if key := fake.key(projectID, "APItest0003"); key == nil || deref(key.Description) != "backend" || deref(key.OwnerId) != "usr_test" {
						return fmt.Errorf("expected a user-owned key described as backend, got %+v", key)
					}
					return nil
				},
			},
			{
				ResourceName:            "livekit_api_key.test",
				ImportState:             true,
				ImportStateIdFunc:       projectScopedImportID("livekit_api_key.test"),
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"secret"},
			},
			{
				ResourceName:      "livekit_api_key.test",
				ImportState:       true,
				ImportStateIdFunc: projectScopedImportID("livekit_api_key.test"),
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 {
						return fmt.Errorf("expected 1 imported resource, got %d", len(states))
					}
					if secret, ok := states[0].Attributes["secret"]; ok && secret != "" {
						return fmt.Errorf("expected no secret after import, got one")
					}
					return nil
				},
			},
			{
				ResourceName:  "livekit_api_key.test",
				ImportState:   true,
				ImportStateId: "APItest0003",
				ExpectError:   regexp.MustCompile(`expected import ID in the format <project_id>/<api_key>`),
			},
		},
	})

	if got := fake.requestCount("POST /v0/projects/{id}/keys"); got != 1 {
		t.Fatalf("expected 1 GenerateKey request, got %d", got)
	}
	if fake.key(projectID, "APItest0001") == nil {
		t.Fatalf("expected the key made elsewhere to remain")
	}
}

func TestAccAPIKey_ServiceAccountInManagedProject(t *testing.T) {
	fake, _ := setupPublicTestServer(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             checkAPIKeysDestroyed(fake),
		Steps: []resource.TestStep{
			{
				Config: testPublicProviderConfig + `
resource "livekit_project" "test" {
  name = "service"
}

resource "livekit_api_key" "test" {
  project_id      = livekit_project.test.id
  service_account = true
}
`,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("livekit_api_key.test", tfjsonpath.New("service_account"), knownvalue.Bool(true)),
					statecheck.ExpectKnownValue("livekit_api_key.test", tfjsonpath.New("owner_email"), knownvalue.StringExact("")),
					statecheck.ExpectKnownValue("livekit_api_key.test", tfjsonpath.New("description"), knownvalue.Null()),
					statecheck.ExpectKnownValue("livekit_api_key.test", tfjsonpath.New("secret"), knownvalue.NotNull()),
				},
			},
			{
				// The import derives service_account from the key having no owner.
				ResourceName:            "livekit_api_key.test",
				ImportState:             true,
				ImportStateIdFunc:       projectScopedImportID("livekit_api_key.test"),
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"secret"},
			},
		},
	})
}

func TestAccAPIKey_SecretSurvivesRefresh(t *testing.T) {
	fake, _ := setupPublicTestServer(t)
	projectID := fake.seed("refresh")
	config := apiKeyConfig(projectID, "")
	sameSecret := statecheck.CompareValue(compare.ValuesSame())
	var listsBeforeRefresh int

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigStateChecks: []statecheck.StateCheck{
					sameSecret.AddStateValue("livekit_api_key.test", tfjsonpath.New("secret")),
				},
				Check: func(*terraform.State) error {
					listsBeforeRefresh = fake.requestCount("GET /v0/projects/{id}/keys")
					return nil
				},
			},
			{
				RefreshState: true,
				Check: func(s *terraform.State) error {
					if fake.requestCount("GET /v0/projects/{id}/keys") <= listsBeforeRefresh {
						return fmt.Errorf("expected the refresh to list the keys")
					}
					if got := s.RootModule().Resources["livekit_api_key.test"].Primary.Attributes["secret"]; got != "secret0001" {
						return fmt.Errorf("expected the secret to survive the refresh, got %q", got)
					}
					return nil
				},
			},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					sameSecret.AddStateValue("livekit_api_key.test", tfjsonpath.New("secret")),
				},
			},
		},
	})
}

func TestAccAPIKey_ArgumentChangesReplace(t *testing.T) {
	fake, _ := setupPublicTestServer(t)
	firstProject := fake.seed("first")
	secondProject := fake.seed("second")
	differentSecret := statecheck.CompareValue(compare.ValuesDiffer())

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             checkAPIKeysDestroyed(fake),
		Steps: []resource.TestStep{
			{
				Config: apiKeyConfig(firstProject, `  description = "one"
`),
				ConfigStateChecks: []statecheck.StateCheck{
					differentSecret.AddStateValue("livekit_api_key.test", tfjsonpath.New("secret")),
				},
			},
			{
				Config: apiKeyConfig(firstProject, `  description = "two"
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("livekit_api_key.test", plancheck.ResourceActionDestroyBeforeCreate),
						plancheck.ExpectUnknownValue("livekit_api_key.test", tfjsonpath.New("secret")),
					},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					differentSecret.AddStateValue("livekit_api_key.test", tfjsonpath.New("secret")),
					statecheck.ExpectKnownValue("livekit_api_key.test", tfjsonpath.New("id"), knownvalue.StringExact("APItest0002")),
				},
				Check: func(*terraform.State) error {
					if fake.key(firstProject, "APItest0001") != nil {
						return fmt.Errorf("expected the replaced key APItest0001 to be revoked")
					}
					return nil
				},
			},
			{
				Config: apiKeyConfig(firstProject, `  description     = "two"
  service_account = true
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("livekit_api_key.test", plancheck.ResourceActionDestroyBeforeCreate)},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					differentSecret.AddStateValue("livekit_api_key.test", tfjsonpath.New("secret")),
				},
			},
			{
				Config: apiKeyConfig(secondProject, `  description     = "two"
  service_account = true
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("livekit_api_key.test", plancheck.ResourceActionDestroyBeforeCreate)},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					differentSecret.AddStateValue("livekit_api_key.test", tfjsonpath.New("secret")),
					statecheck.ExpectKnownValue("livekit_api_key.test", tfjsonpath.New("project_id"), knownvalue.StringExact(secondProject)),
				},
				Check: func(s *terraform.State) error {
					id := s.RootModule().Resources["livekit_api_key.test"].Primary.ID
					if fake.key(secondProject, id) == nil {
						return fmt.Errorf("expected key %s in project %s", id, secondProject)
					}
					if fake.key(firstProject, "APItest0003") != nil {
						return fmt.Errorf("expected the key in project %s to be revoked", firstProject)
					}
					return nil
				},
			},
		},
	})
}

func TestAccAPIKey_RevokedOutsideTerraformIsRegenerated(t *testing.T) {
	fake, _ := setupPublicTestServer(t)
	projectID := fake.seed("revoked")
	config := apiKeyConfig(projectID, "")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() { fake.removeKey(projectID, "APItest0001") },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("livekit_api_key.test", plancheck.ResourceActionCreate)},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("livekit_api_key.test", tfjsonpath.New("id"), knownvalue.StringExact("APItest0002")),
					statecheck.ExpectKnownValue("livekit_api_key.test", tfjsonpath.New("secret"), knownvalue.StringExact("secret0002")),
				},
			},
			{
				// A deleted project takes its keys with it.
				PreConfig:   func() { fake.remove(projectID) },
				Config:      config,
				ExpectError: regexp.MustCompile(`project not found`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("livekit_api_key.test", plancheck.ResourceActionCreate)},
				},
			},
		},
	})
}

func TestAccAPIKey_MissingSecretKeepsKeyForReplacement(t *testing.T) {
	fake, _ := setupPublicTestServer(t)
	projectID := fake.seed("no-secret")
	config := apiKeyConfig(projectID, "")
	fake.omitGeneratedSecret = true

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             checkAPIKeysDestroyed(fake),
		Steps: []resource.TestStep{
			{
				Config:      config,
				ExpectError: regexp.MustCompile(`missing secret for API key APItest0001`),
			},
			{
				PreConfig: func() { fake.omitGeneratedSecret = false },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("livekit_api_key.test", plancheck.ResourceActionDestroyBeforeCreate)},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("livekit_api_key.test", tfjsonpath.New("id"), knownvalue.StringExact("APItest0002")),
					statecheck.ExpectKnownValue("livekit_api_key.test", tfjsonpath.New("secret"), knownvalue.StringExact("secret0002")),
				},
				Check: func(*terraform.State) error {
					if fake.key(projectID, "APItest0001") != nil {
						return fmt.Errorf("expected the key without a secret to be revoked")
					}
					return nil
				},
			},
		},
	})
}

func TestAPIKey_DeleteOfRevokedKeySucceeds(t *testing.T) {
	fake, _ := setupPublicTestServer(t)
	projectID := fake.seed("gone")

	diags := deleteWithState(t, newAPIKey(), &apiKeyModel{
		Id:             types.StringValue("APIgone"),
		ProjectId:      types.StringValue(projectID),
		Description:    types.StringNull(),
		ServiceAccount: types.BoolValue(false),
		ApiKey:         types.StringValue("APIgone"),
		Secret:         types.StringValue("secret"),
		OwnerEmail:     types.StringValue(""),
		CreatedAt:      types.StringNull(),
	})
	if diags.HasError() {
		t.Fatalf("expected deleting a missing key to succeed, got %v", diags)
	}
	if got := fake.requestCount("DELETE /v0/projects/{id}/keys/{apiKey}"); got != 1 {
		t.Fatalf("expected 1 DeleteKey request, got %d", got)
	}
}

// deleteWithState calls Delete on a resource configured with testAPIClient, with
// the given model as its state. It reaches Delete without a refresh first, which
// would otherwise drop a missing resource from state before Delete runs.
func deleteWithState(t *testing.T, r frameworkresource.Resource, model any) diag.Diagnostics {
	t.Helper()
	ctx := context.Background()

	var schemaResponse frameworkresource.SchemaResponse
	r.Schema(ctx, frameworkresource.SchemaRequest{}, &schemaResponse)
	state := tfsdk.State{
		Schema: schemaResponse.Schema,
		Raw:    tftypes.NewValue(schemaResponse.Schema.Type().TerraformType(ctx), nil),
	}
	if diags := state.Set(ctx, model); diags.HasError() {
		t.Fatalf("failed to build state: %v", diags)
	}

	configurable, ok := r.(frameworkresource.ResourceWithConfigure)
	if !ok {
		t.Fatalf("resource %T does not take a client", r)
	}
	var configureResponse frameworkresource.ConfigureResponse
	configurable.Configure(ctx, frameworkresource.ConfigureRequest{ProviderData: testAPIClient}, &configureResponse)
	if configureResponse.Diagnostics.HasError() {
		t.Fatalf("failed to configure resource: %v", configureResponse.Diagnostics)
	}

	deleteResponse := frameworkresource.DeleteResponse{State: state}
	r.Delete(ctx, frameworkresource.DeleteRequest{State: state}, &deleteResponse)
	return deleteResponse.Diagnostics
}
