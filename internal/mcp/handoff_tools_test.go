package mcp_test

// Phase-two slice F2d (plan section 6.4 row F2d): request_review and
// get_handoff are removed with the Handoffs port, so no capability group
// registers them and the gateway rejects a grant that names either one,
// fail closed, as it rejects any unknown tool.

import (
	"errors"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
	"github.com/jozala/omnigrex/internal/role"
)

func TestTheGatewayRejectsAGrantOfARemovedHandoffTool(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	for _, roleID := range []role.ID{role.Developer, role.Reviewer} {
		for _, removed := range []string{"request_review", "get_handoff"} {
			t.Run(string(roleID)+"/"+removed, func(t *testing.T) {
				gateway := mcptest.NewTestGateway(t, now, &mcptest.Store{}, mcptest.FakeBackend{})
				scope := mcptest.GrantScope(now, roleID)
				scope.AllowedTools = append(mcptest.ProductionRoleGrant(roleID), removed)
				registration, err := gateway.Register(scope)
				if err == nil {
					gateway.Revoke(registration)
				}
				if !errors.Is(err, mcp.ErrInvalidConfiguration) {
					t.Fatalf("Register() of a %s grant naming %s: error = %v, want ErrInvalidConfiguration: no capability group offers it", roleID, removed, err)
				}
			})
		}
	}
}
