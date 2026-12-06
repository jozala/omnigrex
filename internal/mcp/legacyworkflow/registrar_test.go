package legacyworkflow_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/workflow"
)

// The current Role Policy configured on the legacy registration path, not the
// built-in catalog, is the upper bound for an explicit grant. The generic
// gateway never sees a Role Policy; the legacy registrar bounds the grant
// before any token is issued.
func TestRegisterBoundsExplicitGrantByConfiguredRolePolicy(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	policies, err := role.NewPolicyCatalog([]role.ID{role.Developer}, []role.Policy{{
		Role: role.Developer, MCPTools: []string{"get_issue", "comment_on_issue"},
		RepositoryCredentialAuthority: role.OrchestratorAuthority, AllowFileEdits: true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	gateway, err := mcptest.NewLegacyGateway(mcptest.LegacyConfig{
		EndpointURL: "https://gateway.internal/mcp", Store: &mcptest.LegacyStore{}, Backend: &mcptest.RecordingBackend{}, Policies: policies,
		Now: func() time.Time { return now }, Random: strings.NewReader(strings.Repeat("g", 64)),
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	scope := mcptest.GrantScope(now, workflow.RoleDeveloper)
	scope.AllowedTools = []string{"get_issue", "list_issue_comments"}
	if registration, err := gateway.Register(scope); !errors.Is(err, mcp.ErrInvalidConfiguration) {
		gateway.Revoke(registration)
		t.Fatalf("grant beyond the configured Role Policy: Register() error = %v, want ErrInvalidConfiguration", err)
	}
	scope.AllowedTools = []string{"comment_on_issue"}
	registration, err := gateway.Register(scope)
	if err != nil {
		t.Fatalf("grant within the configured Role Policy: Register() error = %v", err)
	}
	t.Cleanup(func() { gateway.Revoke(registration) })
	mcptest.Initialize(t, gateway, registration)
	if got := mcptest.ListToolNames(t, gateway, registration); !slices.Equal(got, []string{"comment_on_issue"}) {
		t.Fatalf("advertised tools = %v, want [comment_on_issue]", got)
	}
}
