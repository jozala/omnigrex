package legacyworkflow_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/workflow"
)

// The Role question limit is a legacy Workflow schema hook applied at
// registration; other Roles keep their own bound definitions.
func TestPlannerToolDiscoveryPreservesOtherRoleSchemas(t *testing.T) {
	policies, err := role.NewBuiltinPolicyCatalog([]role.ID{role.Planner, role.Developer})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	gateway, err := mcptest.NewLegacyGateway(mcptest.LegacyConfig{EndpointURL: "https://gateway.internal/mcp", Store: &mcptest.LegacyStore{}, Backend: mcptest.FakeBackend{}, Policies: policies, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	for _, roleID := range []workflow.Role{workflow.RolePlanner, workflow.RoleDeveloper, workflow.RolePlanner, workflow.RoleDeveloper} {
		policy, ok := policies.Lookup(roleID)
		if !ok {
			t.Fatalf("Role Policy %s missing", roleID)
		}
		scope := mcptest.GrantScope(now, roleID)
		scope.AllowedTools = policy.MCPTools
		registration, err := gateway.Register(scope)
		if err != nil {
			t.Fatal(err)
		}
		mcptest.Initialize(t, gateway, registration)
		response := httptest.NewRecorder()
		gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`))
		gateway.Revoke(registration)
		if response.Code != http.StatusOK {
			t.Fatalf("tools/list = %d %s", response.Code, response.Body.String())
		}
		var payload struct {
			Result struct {
				Tools []mcp.ToolDefinition `json:"tools"`
			} `json:"result"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		found := false
		for _, tool := range payload.Result.Tools {
			if roleID == workflow.RolePlanner {
				switch tool.Name {
				case mcp.ToolPublishChanges, mcp.ToolOpenPR, mcp.ToolRequestReview, mcp.ToolSubmitReview:
					t.Fatalf("Planner exposed implementation tool %s", tool.Name)
				}
			}
			if tool.Name != mcp.ToolRequestClarification {
				continue
			}
			found = true
			questions := tool.InputSchema["properties"].(map[string]any)["questions"].(map[string]any)
			want := 50
			if roleID == workflow.RolePlanner {
				want = 5
			}
			if questions["maxItems"] != nil || !strings.Contains(tool.Description, fmt.Sprintf("at most %d questions", want)) {
				t.Fatalf("%s count limit must reach authoritative admission through Pi: schema=%v description=%s", roleID, questions, tool.Description)
			}
		}
		if !found {
			t.Fatal("clarification unavailable")
		}
	}
}
