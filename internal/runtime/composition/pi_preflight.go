package composition

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jozala/omnigrex/internal/agentinstructions"
	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/agentturn"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/pi"
	"github.com/jozala/omnigrex/internal/runtime/turnlaunch"
	"github.com/jozala/omnigrex/internal/workflow"
)

// ValidatePiLaunchInputs checks that Pi accepts checked launch inputs with the
// given MCP endpoint and provider credentials.
func ValidatePiLaunchInputs(inputs turnlaunch.Inputs, endpoint agent.MCPEndpoint, credentials []byte) error {
	_, err := pi.Render(inputs, endpoint, credentials)
	return err
}

// PiConfigurationDiagnostic composes fixture-only checked inputs for one
// built-in Role through the legacy launch input path and renders them with
// fixture-only credentials. The bearer token selects the Role's disposable
// authority in the Pi fixture gateway, which registers the Developer and then
// the Reviewer.
func PiConfigurationDiagnostic(roleID role.ID) (pi.Configuration, error) {
	policies := role.BuiltinPolicyCatalog()
	policy, ok := policies.Lookup(roleID)
	if !ok {
		return pi.Configuration{}, pi.ErrConfiguration
	}
	permissions := "  read: allow\n  skill: allow\n  grep: allow\n  find: allow\n  ls: allow\n  bash: allow\n"
	keyByte := byte(2)
	if roleID == role.Developer {
		permissions += "  edit: allow\n  write: allow\n"
		keyByte = 1
	}
	profile, err := agentprofile.Parse(".omnigrex/team/fixture.md", []byte(fmt.Sprintf("---\nname: fixture\nrole: %s\nruntime: pi-rpc/v2\nmodel: diagnostic/controlled\nthinking: off\npermissions:\n%s---\nCURRENT_OPERATOR_GUIDANCE\n", roleID, permissions)), policies)
	if err != nil {
		return pi.Configuration{}, err
	}
	inputs, err := agentturn.LegacyProfileInputs(profile, policy, agentinstructions.Operator{}, workflow.StageDefinition{Role: roleID, Instructions: "CURRENT_STAGE_OBJECTIVE"}, workflow.TurnPurpose("fixture"))
	if err != nil {
		return pi.Configuration{}, err
	}
	inputs.MCPTools = agentturn.LegacyToolGrant(policy)
	endpoint := agent.MCPEndpoint{Name: "omnigrex", URL: "http://127.0.0.1:8844/mcp", Headers: []agent.Header{{Name: "Authorization", Value: "Bearer " + base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{keyByte}, 32))}}}
	return pi.Render(inputs, endpoint, []byte(`{"diagnostic":{"type":"api_key","key":"configuration-only-key-$$-$!-$9"},"unrelated":{"type":"api_key","key":"must-not-be-delivered"}}`))
}

// ConnectPiDiagnostic uses the production runner and disposable MCP authority.
// The caller prepares only, never submits a prompt or supplies deployment keys.
func ConnectPiDiagnostic(ctx context.Context, transport io.ReadWriteCloser, endpoint agent.MCPEndpoint, selection agent.ModelSelection) (agent.Connection, error) {
	id := uuid.NewString()
	provider, _, _ := strings.Cut(selection.Model, "/")
	auth, err := json.Marshal(map[string]any{provider: map[string]string{"type": "api_key", "key": "doctor-fixture-only"}})
	if err != nil {
		return nil, err
	}
	return pi.Start(ctx, transport, pi.Configuration{
		Selection: selection, Tools: []string{}, Instructions: "Initialize the diagnostic only; do not submit a model prompt.",
		MCP: endpoint, MCPTools: []string{"get_issue"}, Auth: auth,
		Session: &agent.SessionIdentity{AgentSessionID: id, RuntimeSessionID: id},
	}, pi.Options{RequestTimeout: 10 * time.Second})
}
