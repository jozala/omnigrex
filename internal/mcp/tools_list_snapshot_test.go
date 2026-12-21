package mcp_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
	"github.com/jozala/omnigrex/internal/role"
)

var updateToolsListSnapshots = flag.Bool("update-tools-list-snapshots", false, "rewrite testdata/tools_list snapshots from the current gateway")

// Phase-one plan section 8: moving tools into capability groups keeps every
// tool name, description, and input schema, including Role-specific schema
// changes. This guard snapshots the complete tools/list payload, in order,
// for the production grant of each built-in Role (mcptest.ProductionRoleGrant),
// so a Role's snapshot shows exactly the tools it is served in production. It
// uses only the shared gateway test composition (NewTestGateway, GrantScope,
// Initialize, RPCRequest) that every gateway test uses. The Dispatcher's
// snapshot holds its read and clarification tools; create_work_item and
// list_work_items, like complete_stage, are served only by the
// coordinator's Turn ports, which these fixtures do not compose, and the
// createworkitem and listworkitems packages test their definitions.
func TestToolsListSnapshotPerBuiltinRole(t *testing.T) {
	for _, roleID := range []role.ID{role.Planner, role.Developer, role.Reviewer, role.Dispatcher} {
		t.Run(string(roleID), func(t *testing.T) {
			now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
			gateway := mcptest.NewTestGateway(t, now, &mcptest.Store{}, mcptest.FakeBackend{})
			scope := mcptest.GrantScope(now, roleID)
			scope.AllowedTools = mcptest.ProductionRoleGrant(roleID)
			registration, err := gateway.Register(scope)
			if err != nil {
				t.Fatalf("Register() error = %v", err)
			}
			t.Cleanup(func() { gateway.Revoke(registration) })
			mcptest.Initialize(t, gateway, registration)

			response := httptest.NewRecorder()
			gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`))
			if response.Code != http.StatusOK {
				t.Fatalf("tools/list status = %d, body = %s", response.Code, response.Body.String())
			}
			var payload struct {
				Result struct {
					Tools json.RawMessage `json:"tools"`
				} `json:"result"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil || len(payload.Result.Tools) == 0 {
				t.Fatalf("decode tools/list %s: %v", response.Body.String(), err)
			}
			var got bytes.Buffer
			if err := json.Indent(&got, payload.Result.Tools, "", "  "); err != nil {
				t.Fatal(err)
			}
			got.WriteByte('\n')

			path := filepath.Join("testdata", "tools_list", strings.ToLower(string(roleID))+".json")
			if *updateToolsListSnapshots {
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, got.Bytes(), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read snapshot: %v", err)
			}
			if !bytes.Equal(got.Bytes(), want) {
				t.Fatalf("%s tools/list differs from %s; tool names, descriptions, and schemas must not change.\ngot:\n%s", roleID, path, got.String())
			}
		})
	}
}
