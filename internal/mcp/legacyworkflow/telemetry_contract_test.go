package legacyworkflow_test

import (
	"testing"

	"github.com/jozala/omnigrex/internal/mcp/mcptest"
	"github.com/jozala/omnigrex/internal/telemetry"
)

func TestTelemetryToolVocabularyMatchesCatalog(t *testing.T) {
	capabilities, err := mcptest.LegacyCapabilities(mcptest.FakeBackend{})
	if err != nil {
		t.Fatal(err)
	}
	for _, capability := range capabilities {
		if name := capability.Definition().Name; !telemetry.KnownMCPToolName(name) {
			t.Errorf("missing telemetry tool %s", name)
		}
	}
	if telemetry.KnownMCPToolName("sentinel-secret") {
		t.Fatal("accepted unknown tool")
	}
}
