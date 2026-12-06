package agentturn_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/agentinstructions"
	"github.com/jozala/omnigrex/internal/agentturn"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/turnlaunch"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/workflow"
)

// grantChangingMaterializer returns MCP tools other than the registered grant.
type grantChangingMaterializer struct {
	tools func(grant []string) []string
}

func (materializer grantChangingMaterializer) Materialize(_ context.Context, request agentturn.LegacyLaunchMaterialization) (turnlaunch.Inputs, error) {
	return turnlaunch.Inputs{
		Selection: agent.ModelSelection{Model: "openai/gpt-5"}, Instructions: "CHECKED_GUIDANCE",
		MCPTools: materializer.tools(slices.Clone(request.Grant)),
	}, nil
}

// The Launcher hands the agent exactly the registered grant: materialized MCP
// tools that narrow, widen, or reorder it fail closed before configuration
// and the started process is cleaned up.
func TestLauncherRejectsMaterializedToolsThatDifferFromTheRegisteredGrant(t *testing.T) {
	for name, tools := range map[string]func([]string) []string{
		"narrowed":  func(grant []string) []string { return grant[:1] },
		"widened":   func(grant []string) []string { return append(grant, "submit_review") },
		"reordered": func(grant []string) []string { slices.Reverse(grant); return grant },
		"empty":     func([]string) []string { return nil },
	} {
		t.Run(name, func(t *testing.T) {
			operations := []string{}
			runtimeProfile := runtimeLauncherProfile(t)
			execution, lease := runtimeExecutionContext(t, runtimeProfile, workflow.RoleDeveloper, nil)
			adapter := &runtimeTurnAdapter{operations: &operations}
			launcher := runtimeLauncher(t, legacyLaunchConfig{
				Store:     &runtimeStore{operations: &operations, execution: execution},
				Registry:  &runtimeRegistry{operations: &operations, runtimeProfile: runtimeProfile},
				Workspace: &runtimeWorkspace{operations: &operations},
				Gateway: &runtimeGateway{operations: &operations, registration: mcp.Registration{Server: agent.MCPEndpoint{
					Name: "omnigrex", URL: "http://mcp:8080/mcp", Headers: []agent.Header{{Name: "Authorization", Value: "Bearer mcp-secret"}},
				}}},
				Execution: &runtimeEngineFactory{operations: &operations}, AgentAdapters: runtimeAdapters(adapter),
				Materializer: grantChangingMaterializer{tools: tools},
			})
			handle, err := launcher.Launch(context.Background(), legacyLaunchRequest{
				Lease: lease, LeaseDuration: time.Minute, RepositoryURL: "https://github.example/acme/widgets.git",
				DefaultBranchName: "trunk", DefaultBranchSHA: runtimeTestDefaultSHA, InitialFeatureBranch: "omnigrex/issue-17",
				RepositoryCredential: runtimeTestCredential, ProviderCredentialJSON: json.RawMessage(`{"openai":{"apiKey":"provider-secret"}}`),
			})
			if handle != nil || !errors.Is(err, turnexecution.ErrRuntimeBinding) {
				t.Fatalf("Launch() returned handle %t, error %v; want ErrRuntimeBinding without a handle", handle != nil, err)
			}
			if slices.Contains(operations, "session-prepare") || !slices.Contains(operations, "process-remove") {
				t.Fatalf("operations = %v, want no agent configuration and a removed process", operations)
			}
		})
	}
}

// The registered grant is an upper bound the current Role Policy must still
// contain; the materializer never launches a grant wider than the policy.
func TestLaunchMaterializerRejectsAGrantWiderThanTheRolePolicy(t *testing.T) {
	request := preparedDeveloperLaunch(t)
	request.Grant = append(request.Grant, "submit_review")
	materializer := legacyLaunchMaterializer(t, agentinstructions.Operator{}, role.BuiltinPolicyCatalog())
	if inputs, err := materializer.Materialize(context.Background(), request); !errors.Is(err, turnexecution.ErrRuntimeBinding) {
		t.Fatalf("Materialize() = (%#v, %v), want ErrRuntimeBinding", inputs, err)
	}
}
