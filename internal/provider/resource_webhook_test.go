package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/compare"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

func webhookConfig(projectID, body string) string {
	return testPublicProviderConfig + fmt.Sprintf(`
resource "livekit_api_key" "signer" {
  project_id      = %q
  service_account = true
}

resource "livekit_webhook" "test" {
  project_id = %q
%s}
`, projectID, projectID, body)
}

func checkWebhooksDestroyed(fake *fakePublicAPI) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		for _, rs := range s.RootModule().Resources {
			if rs.Type == "livekit_webhook" && fake.webhook(rs.Primary.Attributes["project_id"], rs.Primary.ID) != nil {
				return fmt.Errorf("webhook %s still exists", rs.Primary.ID)
			}
		}
		return nil
	}
}

func eventsExact(events ...string) knownvalue.Check {
	checks := []knownvalue.Check{}
	for _, event := range events {
		checks = append(checks, knownvalue.StringExact(event))
	}
	return knownvalue.SetExact(checks)
}

func TestAccWebhook_CreateUpdateImportAndDelete(t *testing.T) {
	fake, _ := setupPublicTestServer(t)
	projectID := fake.seed("hooks")
	sameID := statecheck.CompareValue(compare.ValuesSame())

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             checkWebhooksDestroyed(fake),
		Steps: []resource.TestStep{
			{
				Config: webhookConfig(projectID, `  name           = "events"
  url            = "https://example.com/livekit"
  signing_key    = livekit_api_key.signer.api_key
  include_events = ["room_started", "room_finished"]
`),
				ConfigStateChecks: []statecheck.StateCheck{
					sameID.AddStateValue("livekit_webhook.test", tfjsonpath.New("id")),
					statecheck.ExpectKnownValue("livekit_webhook.test", tfjsonpath.New("id"), knownvalue.StringExact("wh_0001")),
					statecheck.ExpectKnownValue("livekit_webhook.test", tfjsonpath.New("name"), knownvalue.StringExact("events")),
					statecheck.ExpectKnownValue("livekit_webhook.test", tfjsonpath.New("url"), knownvalue.StringExact("https://example.com/livekit")),
					statecheck.ExpectKnownValue("livekit_webhook.test", tfjsonpath.New("signing_key"), knownvalue.StringExact("APItest0001")),
					statecheck.ExpectKnownValue("livekit_webhook.test", tfjsonpath.New("include_events"), eventsExact("room_started", "room_finished")),
					statecheck.ExpectKnownValue("livekit_webhook.test", tfjsonpath.New("exclude_events"), eventsExact()),
				},
			},
			{
				ResourceName:      "livekit_webhook.test",
				ImportState:       true,
				ImportStateIdFunc: projectScopedImportID("livekit_webhook.test"),
				ImportStateVerify: true,
			},
			{
				Config: webhookConfig(projectID, `  name           = "renamed"
  url            = "http://example.com/other"
  exclude_events = ["track_published"]
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("livekit_webhook.test", plancheck.ResourceActionUpdate),
						// An unset signing_key keeps the key the webhook has.
						plancheck.ExpectKnownValue("livekit_webhook.test", tfjsonpath.New("signing_key"), knownvalue.StringExact("APItest0001")),
					},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					sameID.AddStateValue("livekit_webhook.test", tfjsonpath.New("id")),
					statecheck.ExpectKnownValue("livekit_webhook.test", tfjsonpath.New("name"), knownvalue.StringExact("renamed")),
					statecheck.ExpectKnownValue("livekit_webhook.test", tfjsonpath.New("url"), knownvalue.StringExact("http://example.com/other")),
					statecheck.ExpectKnownValue("livekit_webhook.test", tfjsonpath.New("include_events"), eventsExact()),
					statecheck.ExpectKnownValue("livekit_webhook.test", tfjsonpath.New("exclude_events"), eventsExact("track_published")),
				},
			},
			{
				// Removing the filter sends every event again.
				Config: webhookConfig(projectID, `  name = "renamed"
  url  = "http://example.com/other"
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("livekit_webhook.test", plancheck.ResourceActionUpdate)},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					sameID.AddStateValue("livekit_webhook.test", tfjsonpath.New("id")),
					statecheck.ExpectKnownValue("livekit_webhook.test", tfjsonpath.New("exclude_events"), eventsExact()),
				},
				Check: func(*terraform.State) error {
					webhook := fake.webhook(projectID, "wh_0001")
					if events := deref(webhook.FilterParams).ExcludeEvents; events != nil && len(*events) > 0 {
						return fmt.Errorf("expected the filter to be cleared, got exclude_events %v", *events)
					}
					return nil
				},
			},
			{
				// An explicit empty set is the same as an unset one.
				Config: webhookConfig(projectID, `  name           = "renamed"
  url            = "http://example.com/other"
  include_events = []
  exclude_events = []
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})

	if got := fake.requestCount("PATCH /v0/projects/{id}/webhooks/{webhookId}"); got != 2 {
		t.Fatalf("expected 2 UpdateWebhook requests, got %d", got)
	}
}

func TestAccWebhook_DefaultSigningKeyIsTheOldestKey(t *testing.T) {
	fake, _ := setupPublicTestServer(t)
	projectID := fake.seed("defaults")
	oldest := fake.seedKey(projectID, "first", true)
	fake.seedKey(projectID, "second", true)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testPublicProviderConfig + fmt.Sprintf(`
resource "livekit_webhook" "test" {
  project_id = %q
  name       = "default signer"
  url        = "https://example.com/hook"
}
`, projectID),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("livekit_webhook.test", tfjsonpath.New("signing_key"), knownvalue.StringExact(oldest)),
				},
			},
		},
	})
}

func TestAccWebhook_ProjectChangeReplaces(t *testing.T) {
	fake, _ := setupPublicTestServer(t)
	firstProject := fake.seed("first")
	secondProject := fake.seed("second")
	body := `  name        = "moving"
  url         = "https://example.com/hook"
  signing_key = livekit_api_key.signer.api_key
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             checkWebhooksDestroyed(fake),
		Steps: []resource.TestStep{
			{Config: webhookConfig(firstProject, body)},
			{
				Config: webhookConfig(secondProject, body),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("livekit_webhook.test", plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: func(s *terraform.State) error {
					if fake.webhook(firstProject, "wh_0001") != nil {
						return fmt.Errorf("expected the webhook of project %s to be deleted", firstProject)
					}
					id := s.RootModule().Resources["livekit_webhook.test"].Primary.ID
					if fake.webhook(secondProject, id) == nil {
						return fmt.Errorf("expected webhook %s in project %s", id, secondProject)
					}
					return nil
				},
			},
		},
	})
}

func TestAccWebhook_DeletedOutsideTerraformIsRecreated(t *testing.T) {
	fake, _ := setupPublicTestServer(t)
	projectID := fake.seed("ephemeral")
	config := webhookConfig(projectID, `  name        = "ephemeral"
  url         = "https://example.com/hook"
  signing_key = livekit_api_key.signer.api_key
`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() { fake.removeWebhook(projectID, "wh_0001") },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("livekit_webhook.test", plancheck.ResourceActionCreate)},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("livekit_webhook.test", tfjsonpath.New("id"), knownvalue.StringExact("wh_0002")),
				},
			},
		},
	})
}

func TestAccWebhook_InvalidConfigurationIsRejected(t *testing.T) {
	setupPublicTestServer(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: webhookConfig("p_any", `  name           = "both"
  url            = "https://example.com/hook"
  include_events = ["room_started"]
  exclude_events = ["room_finished"]
`),
				ExpectError: regexp.MustCompile(`Set include_events or exclude_events, not both`),
			},
			{
				Config: webhookConfig("p_any", `  name = "ftp"
  url  = "ftp://example.com/hook"
`),
				ExpectError: regexp.MustCompile(`must be an http:// or https:// URL`),
			},
			{
				ResourceName: "livekit_webhook.test",
				Config: webhookConfig("p_any", `  name = "imported"
  url  = "https://example.com/hook"
`),
				ImportState:   true,
				ImportStateId: "wh_0001",
				ExpectError:   regexp.MustCompile(`expected import ID in the format <project_id>/<webhook_id>`),
			},
		},
	})
}

func TestWebhook_DeleteOfMissingWebhookSucceeds(t *testing.T) {
	fake, _ := setupPublicTestServer(t)
	projectID := fake.seed("gone")
	emptyEvents := types.SetValueMust(types.StringType, []attr.Value{})

	diags := deleteWithState(t, newWebhook(), &webhookModel{
		Id:            types.StringValue("wh_gone"),
		ProjectId:     types.StringValue(projectID),
		Name:          types.StringValue("gone"),
		Url:           types.StringValue("https://example.com/hook"),
		SigningKey:    types.StringValue("APIgone"),
		IncludeEvents: emptyEvents,
		ExcludeEvents: emptyEvents,
	})
	if diags.HasError() {
		t.Fatalf("expected deleting a missing webhook to succeed, got %v", diags)
	}
	if got := fake.requestCount("DELETE /v0/projects/{id}/webhooks/{webhookId}"); got != 1 {
		t.Fatalf("expected 1 DeleteWebhook request, got %d", got)
	}
}
