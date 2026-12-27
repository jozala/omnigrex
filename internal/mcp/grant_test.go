package mcp_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
	"github.com/jozala/omnigrex/internal/role"
)

// Section 8.2 of the phase-one plan: zero tools must never expand to full
// Role authority. A registration may reject an omitted or empty grant, or
// register it with no tools, but it must never advertise or authorize the
// Role's tool set that the caller did not grant explicitly.
func TestRegisterNeverExpandsAnOmittedOrEmptyGrantToRoleAuthority(t *testing.T) {
	for _, roleID := range []role.ID{role.Planner, role.Developer, role.Reviewer} {
		for _, grant := range []struct {
			name  string
			tools []string
		}{
			{name: "omitted", tools: nil},
			{name: "empty", tools: []string{}},
		} {
			t.Run(string(roleID)+"/"+grant.name, func(t *testing.T) {
				now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
				durable := &mcptest.Store{}
				backend := &mcptest.RecordingBackend{Result: json.RawMessage(`{}`)}
				gateway := mcptest.NewTestGateway(t, now, durable, backend)
				scope := mcptest.GrantScope(now, roleID)
				scope.AllowedTools = grant.tools

				registration, err := gateway.Register(scope)
				if err != nil {
					if !errors.Is(err, mcp.ErrInvalidConfiguration) {
						t.Fatalf("Register() error = %v, want fail-closed ErrInvalidConfiguration", err)
					}
					return
				}
				t.Cleanup(func() { gateway.Revoke(registration) })
				mcptest.Initialize(t, gateway, registration)
				if tools := mcptest.ListToolNames(t, gateway, registration); len(tools) != 0 {
					t.Fatalf("%s %s grant advertised %d tools %v, want none", roleID, grant.name, len(tools), tools)
				}
				response := httptest.NewRecorder()
				gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_work_item","arguments":{}}}`))
				if response.Code == http.StatusOK && !strings.Contains(response.Body.String(), `"code":-32602`) {
					t.Fatalf("%s %s grant authorized get_work_item: %s", roleID, grant.name, response.Body.String())
				}
				if backend.Count() != 0 {
					t.Fatalf("%s %s grant reached the backend %d times", roleID, grant.name, backend.Count())
				}
			})
		}
	}
}

func TestRegisterAdvertisesAndAuthorizesExactlyTheExplicitGrant(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	durable := &mcptest.Store{}
	backend := &mcptest.RecordingBackend{Result: json.RawMessage(`{"number":12}`)}
	gateway := mcptest.NewTestGateway(t, now, durable, backend)
	scope := mcptest.GrantScope(now, role.Developer)
	granted := []string{mcp.ToolGetWorkItem, "post_message"}
	scope.AllowedTools = granted

	registration, err := gateway.Register(scope)
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	t.Cleanup(func() { gateway.Revoke(registration) })
	granted[0] = "publish_changes"
	mcptest.Initialize(t, gateway, registration)
	if got, want := slices.Sorted(slices.Values(mcptest.ListToolNames(t, gateway, registration))), []string{"get_work_item", "post_message"}; !slices.Equal(got, want) {
		t.Fatalf("advertised tools = %v, want exactly the explicit grant %v", got, want)
	}

	response := httptest.NewRecorder()
	gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_conversation","arguments":{}}}`))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"code":-32602`) || backend.Count() != 0 {
		t.Fatalf("Role tool outside the explicit grant was not rejected: %d %s, backend calls = %d", response.Code, response.Body.String(), backend.Count())
	}
	response = httptest.NewRecorder()
	gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"publish_changes","arguments":{"operation_id":"publish-1","message":"no"}}}`))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"code":-32602`) || backend.Count() != 0 {
		t.Fatalf("caller mutation of the grant slice widened authority: %d %s, backend calls = %d", response.Code, response.Body.String(), backend.Count())
	}
	response = httptest.NewRecorder()
	gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"get_work_item","arguments":{}}}`))
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), `"error"`) || backend.Count() != 1 {
		t.Fatalf("granted get_work_item = %d %s, backend calls = %d", response.Code, response.Body.String(), backend.Count())
	}
}

// Duplicate, unknown, and blank tools are rejected by the generic gateway,
// and no bearer authority is issued.
func TestRegisterRejectsInvalidExplicitGrants(t *testing.T) {
	for _, testCase := range []struct {
		name  string
		role  role.ID
		tools []string
	}{
		{name: "duplicate tool", role: role.Developer, tools: []string{"get_work_item", "post_message", "get_work_item"}},
		{name: "unknown tool", role: role.Developer, tools: []string{"get_work_item", "delete_repository"}},
		{name: "blank tool name", role: role.Developer, tools: []string{"get_work_item", ""}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
			gateway := mcptest.NewTestGateway(t, now, &mcptest.Store{}, &mcptest.RecordingBackend{})
			scope := mcptest.GrantScope(now, testCase.role)
			scope.AllowedTools = testCase.tools
			registration, err := gateway.Register(scope)
			if !errors.Is(err, mcp.ErrInvalidConfiguration) {
				gateway.Revoke(registration)
				t.Fatalf("Register(%v) error = %v, want ErrInvalidConfiguration", testCase.tools, err)
			}
			if len(registration.Server.Headers) != 0 {
				t.Fatal("rejected grant returned bearer authority")
			}
		})
	}
}
