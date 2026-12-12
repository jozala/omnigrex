package mcp_test

import (
	"testing"

	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/telemetry"
)

func TestTelemetryToolVocabularyMatchesCatalog(t *testing.T) {
	provider, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies: role.BuiltinPolicyCatalog(),
		GitHub:   &mcptest.GitHub{}, Credentials: &mcptest.Credentials{}, Publisher: &mcptest.Publisher{},
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatal(err)
	}
	capabilities, err := mcptest.Capabilities(provider)
	if err != nil {
		t.Fatal(err)
	}
	for _, capability := range capabilities {
		if name := capability.Definition().Name; !telemetry.KnownMCPToolName(name) {
			t.Errorf("missing telemetry tool %s", name)
		}
	}
	for _, removed := range []string{"report_blocked", "confirm_prior_terminal_intent", "complete_planning", "publish_plan_checkpoint", "request_review", "get_handoff", "sentinel-secret"} {
		if telemetry.KnownMCPToolName(removed) {
			t.Errorf("accepted unknown tool %s", removed)
		}
	}
}
