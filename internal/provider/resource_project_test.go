package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/compare"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/livekit/protocol/livekit"
)

// testPublicProviderConfig is a provider config for tests that inject testAPIClient,
// which bypasses provider configuration entirely.
const testPublicProviderConfig = `
provider "livekit" {
  session_token = "unused"
}
`

func TestAccProject_CreateAndImport(t *testing.T) {
	fake, _ := setupPublicTestServer(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(s *terraform.State) error {
			for _, rs := range s.RootModule().Resources {
				if rs.Type == "livekit_project" && fake.get(rs.Primary.ID) != nil {
					return fmt.Errorf("project %s still exists", rs.Primary.ID)
				}
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: testPublicProviderConfig + `
resource "livekit_project" "test" {
  name = "Voice Lab"
}
`,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("livekit_project.test", tfjsonpath.New("id"), knownvalue.StringRegexp(regexp.MustCompile(`^p_`))),
					statecheck.ExpectKnownValue("livekit_project.test", tfjsonpath.New("name"), knownvalue.StringExact("Voice Lab")),
					statecheck.ExpectKnownValue("livekit_project.test", tfjsonpath.New("subdomain"), knownvalue.StringExact("voice-lab-1")),
					statecheck.ExpectKnownValue("livekit_project.test", tfjsonpath.New("url"), knownvalue.StringExact("wss://voice-lab-1.livekit.cloud")),
					statecheck.ExpectKnownValue("livekit_project.test", tfjsonpath.New("workspace_id"), knownvalue.StringExact("wo_0001")),
					statecheck.ExpectKnownValue("livekit_project.test", tfjsonpath.New("user_data_region"), knownvalue.StringExact("us")),
					statecheck.ExpectKnownValue("livekit_project.test", tfjsonpath.New("created_at"), knownvalue.StringExact("2026-01-02T03:04:05Z")),
					statecheck.ExpectKnownValue("livekit_project.test", tfjsonpath.New("creator_id"), knownvalue.StringExact("usr_test")),
					statecheck.ExpectKnownValue("livekit_project.test", tfjsonpath.New("enable_analytics"), knownvalue.Bool(true)),
					statecheck.ExpectKnownValue("livekit_project.test", tfjsonpath.New("enable_auto_create"), knownvalue.Bool(true)),
					// The fake omits false booleans and empty lists, as proto3 JSON does.
					statecheck.ExpectKnownValue("livekit_project.test", tfjsonpath.New("is_private"), knownvalue.Bool(false)),
					statecheck.ExpectKnownValue("livekit_project.test", tfjsonpath.New("enabled_codecs"), knownvalue.SetExact([]knownvalue.Check{})),
					statecheck.ExpectKnownValue("livekit_project.test", tfjsonpath.New("pinned_regions"), knownvalue.SetExact([]knownvalue.Check{})),
				},
			},
			{
				ResourceName:      "livekit_project.test",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})

	if got := fake.requestCount("POST /v0/workspaces/{workspaceId}/projects"); got != 0 {
		t.Fatalf("expected no workspace-scoped create without workspace_id, got %d", got)
	}
}

func TestAccProject_CreateInExistingWorkspace(t *testing.T) {
	fake, _ := setupPublicTestServer(t)
	var firstID string

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testPublicProviderConfig + `
resource "livekit_project" "test" {
  name         = "shared"
  workspace_id = "wo_existing"
}
`,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("livekit_project.test", tfjsonpath.New("workspace_id"), knownvalue.StringExact("wo_existing")),
				},
				Check: func(s *terraform.State) error {
					firstID = s.RootModule().Resources["livekit_project.test"].Primary.ID
					if got := deref(fake.get(firstID).WorkspaceId); got != "wo_existing" {
						return fmt.Errorf("expected the project in workspace wo_existing, got %q", got)
					}
					return nil
				},
			},
			{
				// An unset workspace_id keeps the workspace the project is in.
				Config: testPublicProviderConfig + `
resource "livekit_project" "test" {
  name = "shared"
}
`,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
			{
				Config: testPublicProviderConfig + `
resource "livekit_project" "test" {
  name         = "shared"
  workspace_id = "wo_other"
}
`,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("livekit_project.test", plancheck.ResourceActionDestroyBeforeCreate)},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("livekit_project.test", tfjsonpath.New("workspace_id"), knownvalue.StringExact("wo_other")),
				},
				Check: func(s *terraform.State) error {
					if fake.get(firstID) != nil {
						return fmt.Errorf("expected project %s to be replaced", firstID)
					}
					return nil
				},
			},
		},
	})

	if got := fake.requestCount("POST /v0/workspaces/{workspaceId}/projects"); got != 2 {
		t.Fatalf("expected 2 workspace-scoped creates, got %d", got)
	}
	if got := fake.requestCount("POST /v0/projects"); got != 0 {
		t.Fatalf("expected no create outside a workspace, got %d", got)
	}
}

func TestAccProject_ImportWithWorkspaceIdHasNoDiff(t *testing.T) {
	fake, _ := setupPublicTestServer(t)
	seeded := fake.seedInWorkspace("imported", "wo_existing")
	config := testPublicProviderConfig + `
resource "livekit_project" "test" {
  name         = "imported"
  workspace_id = "wo_existing"
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:             config,
				ResourceName:       "livekit_project.test",
				ImportState:        true,
				ImportStateId:      seeded,
				ImportStatePersist: true,
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 {
						return fmt.Errorf("expected 1 imported resource, got %d", len(states))
					}
					if got := states[0].Attributes["workspace_id"]; got != "wo_existing" {
						return fmt.Errorf("expected workspace_id wo_existing from the API, got %q", got)
					}
					return nil
				},
			},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

func TestAccProject_UpdateInPlace(t *testing.T) {
	fake, _ := setupPublicTestServer(t)
	sameID := statecheck.CompareValue(compare.ValuesSame())

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testPublicProviderConfig + `
resource "livekit_project" "test" {
  name               = "one"
  subdomain          = "one-sub"
  enable_auto_create = true
  enabled_codecs     = ["video/VP8"]
}
`,
				ConfigStateChecks: []statecheck.StateCheck{
					sameID.AddStateValue("livekit_project.test", tfjsonpath.New("id")),
					statecheck.ExpectKnownValue("livekit_project.test", tfjsonpath.New("enabled_codecs"), knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact("video/VP8")})),
				},
			},
			{
				Config: testPublicProviderConfig + `
resource "livekit_project" "test" {
  name                      = "two"
  subdomain                 = "two-sub"
  enable_auto_create        = false
  enable_remote_unmute      = true
  require_explicit_dispatch = true
  enabled_codecs            = ["video/VP9", "video/H264"]
  pinned_regions            = ["us-east"]
}
`,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("livekit_project.test", plancheck.ResourceActionUpdate),
						// A new subdomain means a new url, known only after apply.
						plancheck.ExpectUnknownValue("livekit_project.test", tfjsonpath.New("url")),
					},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					sameID.AddStateValue("livekit_project.test", tfjsonpath.New("id")),
					statecheck.ExpectKnownValue("livekit_project.test", tfjsonpath.New("name"), knownvalue.StringExact("two")),
					statecheck.ExpectKnownValue("livekit_project.test", tfjsonpath.New("url"), knownvalue.StringExact("wss://two-sub.livekit.cloud")),
					statecheck.ExpectKnownValue("livekit_project.test", tfjsonpath.New("enable_auto_create"), knownvalue.Bool(false)),
					statecheck.ExpectKnownValue("livekit_project.test", tfjsonpath.New("enable_remote_unmute"), knownvalue.Bool(true)),
					statecheck.ExpectKnownValue("livekit_project.test", tfjsonpath.New("require_explicit_dispatch"), knownvalue.Bool(true)),
					statecheck.ExpectKnownValue("livekit_project.test", tfjsonpath.New("enabled_codecs"), knownvalue.SetExact([]knownvalue.Check{
						knownvalue.StringExact("video/VP9"), knownvalue.StringExact("video/H264"),
					})),
					statecheck.ExpectKnownValue("livekit_project.test", tfjsonpath.New("pinned_regions"), knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact("us-east")})),
				},
			},
			{
				// Clearing the lists sends empty lists, which the API omits from its JSON.
				Config: testPublicProviderConfig + `
resource "livekit_project" "test" {
  name           = "two"
  enabled_codecs = []
  pinned_regions = []
}
`,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						// Leaving subdomain unset keeps it, so url stays known.
						plancheck.ExpectKnownValue("livekit_project.test", tfjsonpath.New("url"), knownvalue.StringExact("wss://two-sub.livekit.cloud")),
					},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					sameID.AddStateValue("livekit_project.test", tfjsonpath.New("id")),
					statecheck.ExpectKnownValue("livekit_project.test", tfjsonpath.New("enabled_codecs"), knownvalue.SetExact([]knownvalue.Check{})),
					statecheck.ExpectKnownValue("livekit_project.test", tfjsonpath.New("pinned_regions"), knownvalue.SetExact([]knownvalue.Check{})),
					// Settings left out of the configuration keep their values.
					statecheck.ExpectKnownValue("livekit_project.test", tfjsonpath.New("subdomain"), knownvalue.StringExact("two-sub")),
					statecheck.ExpectKnownValue("livekit_project.test", tfjsonpath.New("enable_remote_unmute"), knownvalue.Bool(true)),
				},
			},
			{
				Config: testPublicProviderConfig + `
resource "livekit_project" "test" {
  name = "two"
}
`,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})

	if got := fake.requestCount("PATCH /v0/projects/{id}"); got != 2 {
		t.Fatalf("expected 2 PATCH requests, got %d", got)
	}
}

func TestAccProject_UserDataRegionReplaces(t *testing.T) {
	setupPublicTestServer(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testPublicProviderConfig + `
resource "livekit_project" "test" {
  name             = "regional"
  user_data_region = "us"
}
`,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("livekit_project.test", tfjsonpath.New("user_data_region"), knownvalue.StringExact("us")),
				},
			},
			{
				Config: testPublicProviderConfig + `
resource "livekit_project" "test" {
  name             = "regional"
  user_data_region = "eu"
}
`,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("livekit_project.test", plancheck.ResourceActionDestroyBeforeCreate)},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("livekit_project.test", tfjsonpath.New("user_data_region"), knownvalue.StringExact("eu")),
				},
			},
		},
	})
}

func TestAccProject_DeletedOutsideTerraformIsRecreated(t *testing.T) {
	fake, _ := setupPublicTestServer(t)
	config := testPublicProviderConfig + `
resource "livekit_project" "test" {
  name = "ephemeral"
}
`
	var firstID string

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: func(s *terraform.State) error {
					firstID = s.RootModule().Resources["livekit_project.test"].Primary.ID
					return nil
				},
			},
			{
				PreConfig: func() { fake.remove(firstID) },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("livekit_project.test", plancheck.ResourceActionCreate)},
				},
				Check: func(s *terraform.State) error {
					if id := s.RootModule().Resources["livekit_project.test"].Primary.ID; id == firstID {
						return fmt.Errorf("expected a new project, got the deleted ID %s again", id)
					}
					return nil
				},
			},
		},
	})
}

func TestAccProjectDataSources(t *testing.T) {
	fake, _ := setupPublicTestServer(t)
	seeded := fake.seed("alpha")
	fake.seed("beta")
	fake.seed("gamma")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				// Four projects at two per page make ListProjects read two pages.
				Config: testPublicProviderConfig + fmt.Sprintf(`
resource "livekit_project" "test" {
  name = "delta"
}

data "livekit_projects" "all" {
  depends_on = [livekit_project.test]
}

data "livekit_project" "alpha" {
  id = %q
}
`, seeded),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("data.livekit_projects.all", tfjsonpath.New("projects"), knownvalue.ListSizeExact(4)),
					statecheck.ExpectKnownValue("data.livekit_projects.all", tfjsonpath.New("projects").AtSliceIndex(0).AtMapKey("name"), knownvalue.StringExact("alpha")),
					statecheck.ExpectKnownValue("data.livekit_projects.all", tfjsonpath.New("projects").AtSliceIndex(3).AtMapKey("name"), knownvalue.StringExact("delta")),
					statecheck.ExpectKnownValue("data.livekit_project.alpha", tfjsonpath.New("name"), knownvalue.StringExact("alpha")),
					statecheck.ExpectKnownValue("data.livekit_project.alpha", tfjsonpath.New("enable_analytics"), knownvalue.Bool(true)),
					statecheck.ExpectKnownValue("data.livekit_project.alpha", tfjsonpath.New("enabled_codecs"), knownvalue.SetExact([]knownvalue.Check{})),
				},
			},
			{
				Config: testPublicProviderConfig + `
data "livekit_project" "missing" {
  id = "p_missing"
}
`,
				ExpectError: regexp.MustCompile(`project not found`),
			},
		},
	})
}

// clearLiveKitEnv keeps the developer's LIVEKIT_* environment out of tests that
// run the provider's own configuration.
func clearLiveKitEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{"LIVEKIT_URL", "LIVEKIT_API_KEY", "LIVEKIT_API_SECRET", "LIVEKIT_SESSION_TOKEN", "LIVEKIT_API_URL"} {
		t.Setenv(name, "")
	}
}

func TestAccProvider_SessionTokenOnly(t *testing.T) {
	clearLiveKitEnv(t)
	fake, server := newPublicTestServer(t)
	config := fmt.Sprintf(`
provider "livekit" {
  session_token  = %q
  public_api_url = %q
}
`, testSessionToken, server.URL)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config + `
resource "livekit_project" "test" {
  name = "configured"
}
`,
				Check: func(s *terraform.State) error {
					if fake.get(s.RootModule().Resources["livekit_project.test"].Primary.ID) == nil {
						return fmt.Errorf("expected the project to exist in the fake API")
					}
					return nil
				},
			},
			{
				Config: config + `
resource "livekit_agent" "test" {}
`,
				ExpectError: regexp.MustCompile(`Missing CloudAgent Credentials`),
			},
		},
	})
}

func TestAccProvider_SessionTokenFromEnvironment(t *testing.T) {
	clearLiveKitEnv(t)
	_, server := newPublicTestServer(t)
	t.Setenv("LIVEKIT_SESSION_TOKEN", testSessionToken)
	t.Setenv("LIVEKIT_API_URL", server.URL)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
provider "livekit" {}

data "livekit_projects" "all" {}
`,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("data.livekit_projects.all", tfjsonpath.New("projects"), knownvalue.ListSizeExact(0)),
				},
			},
		},
	})
}

func TestAccProvider_WrongSessionTokenIsReported(t *testing.T) {
	clearLiveKitEnv(t)
	_, server := newPublicTestServer(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
provider "livekit" {
  session_token  = "expired"
  public_api_url = %q
}

data "livekit_projects" "all" {}
`, server.URL),
				ExpectError: regexp.MustCompile(`missing or invalid session token`),
			},
		},
	})
}

func TestAccProvider_AgentCredentialsOnly(t *testing.T) {
	clearLiveKitEnv(t)
	fake := newFakeCloudAgent()
	server := setupTestServer(t, livekit.NewCloudAgentServer(fake))
	t.Setenv("LK_AGENTS_URL", server.URL)
	config := fmt.Sprintf(`
provider "livekit" {
  url        = %q
  api_key    = "test-key"
  api_secret = "test-secret"
}
`, server.URL)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config + `
resource "livekit_agent" "test" {
  regions = ["us-east"]
}
`,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("livekit_agent.test", tfjsonpath.New("regions"), knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact("us-east")})),
				},
			},
			{
				Config: config + `
resource "livekit_project" "test" {
  name = "needs a session token"
}
`,
				ExpectError: regexp.MustCompile(`Missing Public API Credentials`),
			},
			{
				Config: config + `
data "livekit_projects" "all" {}
`,
				ExpectError: regexp.MustCompile(`Missing Public API Credentials`),
			},
		},
	})
}

func TestAccProvider_PartialAgentCredentials(t *testing.T) {
	clearLiveKitEnv(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
provider "livekit" {
  url           = "https://test.livekit.cloud"
  session_token = "token"
}

data "livekit_projects" "all" {}
`,
				ExpectError: regexp.MustCompile(`(?s)must be set together.*api_key \(or LIVEKIT_API_KEY\)`),
			},
		},
	})
}

func TestAccProvider_NoCredentials(t *testing.T) {
	clearLiveKitEnv(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
provider "livekit" {}

data "livekit_projects" "all" {}
`,
				ExpectError: regexp.MustCompile(`No LiveKit Cloud credentials`),
			},
		},
	})
}

// An unknown session_token (computed from another resource) must not fall back to
// LIVEKIT_SESSION_TOKEN: a data source read during plan would otherwise run as the
// identity in the environment instead of the one the configuration names.
func TestAccProvider_UnknownSessionTokenDoesNotUseEnvironment(t *testing.T) {
	clearLiveKitEnv(t)
	_, server := newPublicTestServer(t)
	t.Setenv("LIVEKIT_SESSION_TOKEN", testSessionToken)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "terraform_data" "token" {
  input = %q
}

provider "livekit" {
  session_token  = terraform_data.token.output
  public_api_url = %q
}

data "livekit_projects" "all" {}
`, testSessionToken, server.URL),
				ExpectError: regexp.MustCompile(`Public API Credentials Not Known`),
			},
		},
	})
}

// An unknown session_token must not fail planning on its own: the resource plans
// without calling the API, and apply configures the provider with the known value.
func TestAccProvider_UnknownSessionTokenPlansAndApplies(t *testing.T) {
	clearLiveKitEnv(t)
	_, server := newPublicTestServer(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "terraform_data" "token" {
  input = %q
}

provider "livekit" {
  session_token  = terraform_data.token.output
  public_api_url = %q
}

resource "livekit_project" "test" {
  name = "from-unknown-token"
}
`, testSessionToken, server.URL),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("livekit_project.test", tfjsonpath.New("name"), knownvalue.StringExact("from-unknown-token")),
				},
			},
		},
	})
}

func TestAccProject_EmptyNameAndSubdomainAreRejected(t *testing.T) {
	setupPublicTestServer(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testPublicProviderConfig + `
resource "livekit_project" "test" {
  name = ""
}
`,
				ExpectError: regexp.MustCompile(`(?s)name.*length must be at least 1`),
			},
			{
				Config: testPublicProviderConfig + `
resource "livekit_project" "test" {
  name      = "voice-lab"
  subdomain = ""
}
`,
				ExpectError: regexp.MustCompile(`(?s)subdomain.*length must be at least 1`),
			},
		},
	})
}
