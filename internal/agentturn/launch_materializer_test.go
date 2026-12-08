package agentturn_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/agentinstructions"
	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/agentturn"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/turnlaunch"
	"github.com/jozala/omnigrex/internal/stepbudget"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/workflow"
)

// deploymentOperator loads the startup operator guidance of one deployment.
func deploymentOperator(t *testing.T, common, developer string) agentinstructions.Operator {
	t.Helper()
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "common.md"), []byte(common), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(directory, "roles"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "roles", string(role.Developer)+".md"), []byte(developer), 0o600); err != nil {
		t.Fatal(err)
	}
	operator, err := agentinstructions.Load(directory, role.BuiltinPolicyCatalog())
	if err != nil {
		t.Fatal(err)
	}
	return operator
}

func legacyLaunchMaterializer(t *testing.T, operator agentinstructions.Operator, policies role.PolicyCatalog) *agentturn.LegacyLaunchMaterializer {
	t.Helper()
	materializer, err := agentturn.NewLegacyLaunchMaterializer(agentturn.LegacyLaunchMaterializerConfig{
		Definition: builtinDefinition(t), Policies: policies, Operator: operator,
	})
	if err != nil {
		t.Fatalf("NewLegacyLaunchMaterializer() error = %v", err)
	}
	return materializer
}

// preparedDeveloperLaunch is the durable intent of a Developer Turn prepared
// under a deployment whose step-budget fallback resolved to 3.
func preparedDeveloperLaunch(t *testing.T) agentturn.LegacyLaunchMaterialization {
	t.Helper()
	execution, _ := runtimeExecutionContext(t, runtimeLauncherProfile(t), workflow.RoleDeveloper, nil)
	execution.Turn.TurnConfiguration = json.RawMessage(`{"step_budget":3,"directories":{},"environment":{}}`)
	budget, err := stepbudget.Parse("3")
	if err != nil {
		t.Fatal(err)
	}
	return agentturn.LegacyLaunchMaterialization{Execution: execution, Grant: slices.Clone(legacyRoleToolGrants[workflow.RoleDeveloper]), StepBudget: &budget}
}

// The input-lifecycle matrix: the effective step budget is frozen at
// PREPARE_AGENT_TURN, while code-owned and operator guidance is composed from
// the launching deployment on every launch. The prepared Profile provenance is
// retained rather than rediscovered.
func TestLaunchMaterializerFreezesPreparedStepBudgetAndComposesCurrentGuidance(t *testing.T) {
	request := preparedDeveloperLaunch(t)
	policies := role.BuiltinPolicyCatalog()
	operatorA := deploymentOperator(t, "DEPLOYMENT_A_COMMON", "DEPLOYMENT_A_DEVELOPER")
	operatorB := deploymentOperator(t, "DEPLOYMENT_B_COMMON", "DEPLOYMENT_B_DEVELOPER")
	captured, err := agentprofile.DecodeSnapshot(request.Execution.Turn.AgentProfileConfig, policies)
	if err != nil {
		t.Fatal(err)
	}
	policy, _ := policies.Lookup(role.Developer)
	stage, _ := builtinDefinition(t).Stage(request.Execution.Turn.Stage)
	for _, deployment := range []struct {
		name     string
		operator agentinstructions.Operator
		current  []string
		replaced []string
	}{
		{"A", operatorA, []string{"DEPLOYMENT_A_COMMON", "DEPLOYMENT_A_DEVELOPER"}, []string{"DEPLOYMENT_B_COMMON", "DEPLOYMENT_B_DEVELOPER"}},
		{"B", operatorB, []string{"DEPLOYMENT_B_COMMON", "DEPLOYMENT_B_DEVELOPER"}, []string{"DEPLOYMENT_A_COMMON", "DEPLOYMENT_A_DEVELOPER"}},
	} {
		t.Run("deployment "+deployment.name, func(t *testing.T) {
			materializer := legacyLaunchMaterializer(t, deployment.operator, policies)
			for launch := 1; launch <= 2; launch++ {
				inputs, err := materializer.Materialize(context.Background(), request)
				if err != nil {
					t.Fatalf("launch %d: Materialize() error = %v", launch, err)
				}
				if inputs.StepBudget == nil || inputs.StepBudget.String() != "3" {
					t.Fatalf("launch %d: step budget = %v, want the prepared budget 3", launch, inputs.StepBudget)
				}
				if want := deployment.operator.Compose(policy, agentturn.LegacyStage(stage, request.Execution.Turn.Purpose), captured.Instructions()); inputs.Instructions != want {
					t.Fatalf("launch %d: instructions were not composed from the launching deployment:\n%s", launch, inputs.Instructions)
				}
				for _, text := range append([]string{captured.Instructions()}, deployment.current...) {
					if !strings.Contains(inputs.Instructions, text) {
						t.Fatalf("launch %d: instructions omit %q", launch, text)
					}
				}
				for _, text := range deployment.replaced {
					if strings.Contains(inputs.Instructions, text) {
						t.Fatalf("launch %d: instructions replay another deployment's %q", launch, text)
					}
				}
				if inputs.Selection.Model != captured.Model() {
					t.Fatalf("launch %d: model = %q, want the prepared Profile's %q", launch, inputs.Selection.Model, captured.Model())
				}
			}
		})
	}
}

// A Turn prepared before step budgets existed has no captured budget. The
// launching deployment never substitutes a fallback of its own.
func TestLaunchMaterializerDoesNotSubstituteADeploymentStepBudget(t *testing.T) {
	request := preparedDeveloperLaunch(t)
	request.Execution.Turn.TurnConfiguration = nil
	request.StepBudget = nil
	inputs, err := legacyLaunchMaterializer(t, agentinstructions.Operator{}, role.BuiltinPolicyCatalog()).Materialize(context.Background(), request)
	if err != nil {
		t.Fatalf("Materialize() error = %v", err)
	}
	if inputs.StepBudget != nil {
		t.Fatalf("step budget = %v, want none for a Turn prepared without one", inputs.StepBudget)
	}
}

// The checked MCP tool configuration is the registered, frozen grant, never
// the current Role Policy's full tool set.
func TestLaunchMaterializerUsesTheRegisteredGrantNotTheRolePolicy(t *testing.T) {
	request := preparedDeveloperLaunch(t)
	request.Grant = []string{"get_issue", "report_blocked"}
	inputs, err := legacyLaunchMaterializer(t, agentinstructions.Operator{}, role.BuiltinPolicyCatalog()).Materialize(context.Background(), request)
	if err != nil {
		t.Fatalf("Materialize() error = %v", err)
	}
	if got := slices.Sorted(slices.Values(inputs.MCPTools)); !slices.Equal(got, []string{"get_issue", "report_blocked"}) {
		t.Fatalf("MCP tools = %v, want exactly the registered grant", inputs.MCPTools)
	}
	for _, grant := range [][]string{nil, {}} {
		request.Grant = grant
		if _, err := legacyLaunchMaterializer(t, agentinstructions.Operator{}, role.BuiltinPolicyCatalog()).Materialize(context.Background(), request); !errors.Is(err, turnexecution.ErrRuntimeBinding) {
			t.Fatalf("empty grant %#v: error = %v, want ErrRuntimeBinding", grant, err)
		}
	}
}

// Captured inputs are revalidated against the launching deployment's current
// Workflow Definition and Role Policy. Incompatible intent fails closed with
// the existing invalid-binding classification instead of being repaired.
func TestLaunchMaterializerRejectsIncompatibleCapturedInputsWithRuntimeBinding(t *testing.T) {
	builtin := role.BuiltinPolicyCatalog()
	policies := make([]role.Policy, 0, len(builtin.Roles()))
	for _, id := range builtin.Roles() {
		policy, _ := builtin.Lookup(id)
		if id == role.Developer {
			policy.AllowFileEdits = false
		}
		policies = append(policies, policy)
	}
	withoutFileEdits, err := role.NewPolicyCatalog(builtin.Roles(), policies)
	if err != nil {
		t.Fatal(err)
	}
	profile := func(mutate func(map[string]any)) func(*agentturn.LegacyLaunchMaterialization) {
		return func(request *agentturn.LegacyLaunchMaterialization) {
			var config map[string]any
			if err := json.Unmarshal(request.Execution.Turn.AgentProfileConfig, &config); err != nil {
				t.Fatal(err)
			}
			mutate(config)
			request.Execution.Turn.AgentProfileConfig, _ = json.Marshal(config)
		}
	}
	for _, tc := range []struct {
		name     string
		policies role.PolicyCatalog
		mutate   func(*agentturn.LegacyLaunchMaterialization)
	}{
		{name: "Stage unknown to the current Definition", mutate: func(request *agentturn.LegacyLaunchMaterialization) {
			request.Execution.Turn.Stage = workflow.StageID("retired-stage")
		}},
		{name: "Purpose not accepted by the current Stage", mutate: func(request *agentturn.LegacyLaunchMaterialization) {
			request.Execution.Turn.Purpose = workflow.TurnPurposeReview
		}},
		{name: "Stage of another Role", mutate: func(request *agentturn.LegacyLaunchMaterialization) {
			request.Execution.Turn.Stage, request.Execution.Turn.Purpose = workflow.StageReview, workflow.TurnPurposeReview
		}},
		{name: "Profile permissions exceed the current Role Policy", policies: withoutFileEdits},
		{name: "Profile differs from the Participant binding", mutate: func(request *agentturn.LegacyLaunchMaterialization) {
			request.Execution.Participant.AgentProfileName = "another-profile"
		}},
		{name: "Profile Role differs from the Participant", mutate: profile(func(config map[string]any) { config["role"] = "REVIEWER" })},
		{name: "Profile runtime differs from the Participant Runtime Profile", mutate: func(request *agentturn.LegacyLaunchMaterialization) {
			request.Execution.Participant.RuntimeProfileVersion = "v3"
		}},
		{name: "malformed captured Profile", mutate: func(request *agentturn.LegacyLaunchMaterialization) {
			request.Execution.Turn.AgentProfileConfig = json.RawMessage(`{}`)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := preparedDeveloperLaunch(t)
			if tc.mutate != nil {
				tc.mutate(&request)
			}
			policies := tc.policies
			if len(policies.Roles()) == 0 {
				policies = builtin
			}
			inputs, err := legacyLaunchMaterializer(t, agentinstructions.Operator{}, policies).Materialize(context.Background(), request)
			if !errors.Is(err, turnexecution.ErrRuntimeBinding) {
				t.Fatalf("Materialize() = (%#v, %v), want ErrRuntimeBinding", inputs, err)
			}
		})
	}
}

// recordingMaterializer stands in for the composition-injected application
// launch materializer to observe where the Launcher calls the port.
type recordingMaterializer struct {
	operations *[]string
	request    agentturn.LegacyLaunchMaterialization
	calls      int
	inputs     turnlaunch.Inputs
	err        error
}

func (materializer *recordingMaterializer) Materialize(_ context.Context, request agentturn.LegacyLaunchMaterialization) (turnlaunch.Inputs, error) {
	*materializer.operations = append(*materializer.operations, "materialize")
	materializer.calls++
	materializer.request = request
	if materializer.err != nil {
		return turnlaunch.Inputs{}, materializer.err
	}
	inputs := materializer.inputs
	inputs.MCPTools = slices.Clone(request.Grant)
	return inputs, nil
}

func launchWithMaterializer(t *testing.T, materializer *recordingMaterializer, operations *[]string) (*runtimeGateway, *runtimeTurnAdapter, *turnexecution.RuntimeHandle, error) {
	t.Helper()
	runtimeProfile := runtimeLauncherProfile(t)
	execution, lease := runtimeExecutionContext(t, runtimeProfile, workflow.RoleDeveloper, nil)
	gateway := &runtimeGateway{operations: operations, registration: mcp.Registration{Server: agent.MCPEndpoint{
		Name: "omnigrex", URL: "http://mcp:8080/mcp",
		Headers: []agent.Header{{Name: "Authorization", Value: "Bearer mcp-secret"}},
	}}}
	adapter := &runtimeTurnAdapter{operations: operations}
	launcher := runtimeLauncher(t, legacyLaunchConfig{
		Store:     &runtimeStore{operations: operations, execution: execution},
		Registry:  &runtimeRegistry{operations: operations, runtimeProfile: runtimeProfile},
		Workspace: &runtimeWorkspace{operations: operations}, Gateway: gateway, Execution: &runtimeEngineFactory{operations: operations},
		AgentAdapters: runtimeAdapters(adapter), Materializer: materializer,
	})
	handle, err := launcher.Launch(context.Background(), legacyLaunchRequest{
		Lease: lease, LeaseDuration: time.Minute, RepositoryURL: "https://github.example/acme/widgets.git",
		DefaultBranchName: "trunk", DefaultBranchSHA: runtimeTestDefaultSHA, InitialFeatureBranch: "omnigrex/issue-17",
		RepositoryCredential: runtimeTestCredential, ProviderCredentialJSON: json.RawMessage(`{"openai":{"apiKey":"provider-secret"}}`),
	})
	return gateway, adapter, handle, err
}

// The Launcher calls the launch materializer once per launch at the late
// session-configuration boundary: after the Runtime Process started and its
// fence was revalidated, before the agent adapter is configured. It passes
// the registered grant and hands the adapter exactly the checked inputs.
func TestLauncherMaterializesCheckedInputsBetweenProcessStartAndAgentConfiguration(t *testing.T) {
	operations := []string{}
	budget, _ := stepbudget.Parse("3")
	materializer := &recordingMaterializer{operations: &operations, inputs: turnlaunch.Inputs{
		StepBudget: &budget, Selection: agent.ModelSelection{Model: "openai/gpt-5"}, Instructions: "CHECKED_GUIDANCE",
	}}
	gateway, adapter, handle, err := launchWithMaterializer(t, materializer, &operations)
	if err != nil {
		t.Fatalf("Launch() error = %v", err)
	}
	t.Cleanup(func() { _ = handle.Cleanup(context.Background()) })
	if materializer.calls != 1 {
		t.Fatalf("Materialize() calls = %d, want once per launch", materializer.calls)
	}
	wantSuffix := []string{"process-start", "fence", "materialize", "session-prepare"}
	if len(operations) < len(wantSuffix) || !reflect.DeepEqual(operations[len(operations)-len(wantSuffix):], wantSuffix) {
		t.Fatalf("dependency operations = %v, want suffix %v", operations, wantSuffix)
	}
	if len(gateway.scope.AllowedTools) == 0 || !slices.Equal(materializer.request.Grant, gateway.scope.AllowedTools) {
		t.Fatalf("materialized grant = %v, want the registered grant %v", materializer.request.Grant, gateway.scope.AllowedTools)
	}
	if materializer.request.Execution.Turn.ID != runtimeTestTurn || materializer.request.Execution.Turn.ExecutionEpoch != 7 {
		t.Fatalf("materialized Turn = %#v", materializer.request.Execution.Turn)
	}
	want := materializer.inputs
	want.MCPTools = slices.Clone(gateway.scope.AllowedTools)
	if !reflect.DeepEqual(adapter.request.Inputs, want) {
		t.Fatalf("adapter inputs = %#v, want the checked inputs %#v", adapter.request.Inputs, want)
	}
	if adapter.request.Key != runtimeTestKey() {
		t.Fatalf("adapter key = %#v", adapter.request.Key)
	}
}

// A materializer rejection keeps its invalid-binding classification across
// the port, never configures the agent, and cleans up the started process.
func TestLauncherMaterializerRejectionFailsClosedWithRuntimeBinding(t *testing.T) {
	operations := []string{}
	materializer := &recordingMaterializer{operations: &operations, err: fmt.Errorf("%w: Stage purpose is no longer accepted", turnexecution.ErrRuntimeBinding)}
	_, adapter, handle, err := launchWithMaterializer(t, materializer, &operations)
	if handle != nil || !errors.Is(err, turnexecution.ErrRuntimeBinding) {
		t.Fatalf("Launch() returned handle %t, error %v; want ErrRuntimeBinding without a handle", handle != nil, err)
	}
	if slices.Contains(operations, "session-prepare") || adapter.request.Inputs.Instructions != "" {
		t.Fatalf("agent configured after materializer rejection: %v", operations)
	}
	if !slices.Contains(operations, "process-remove") {
		t.Fatalf("started process was not cleaned up after materializer rejection: %v", operations)
	}
}

// The platform parses the prepared Turn configuration once per launch: the
// frozen step budget reaches the agent adapter through the legacy
// materializer and the worker's budget observer through the runtime handle,
// and a malformed snapshot fails closed before any process is created.
func TestLauncherParsesPreparedTurnConfigurationOnce(t *testing.T) {
	operations := []string{}
	handle, resources, err := launchRuntimeForRoleCleanupFailureConfigured(t, &operations, workflow.RoleDeveloper, nil, nil, func(resources *runtimeLaunchResources) {
		resources.store.execution.Turn.TurnConfiguration = json.RawMessage(`{"step_budget":3,"directories":{},"environment":{}}`)
	})
	if err != nil {
		t.Fatalf("Launch() error = %v", err)
	}
	t.Cleanup(func() { _ = handle.Cleanup(context.Background()) })
	if budget := resources.adapter.request.Inputs.StepBudget; budget == nil || budget.String() != "3" {
		t.Fatalf("adapter step budget = %v, want the prepared budget 3", budget)
	}
	if budget := handle.PreparedStepBudget(); budget == nil || budget.String() != "3" {
		t.Fatalf("prepared step budget = %v, want 3", budget)
	}

	operations = []string{}
	handle, _, err = launchRuntimeForRoleCleanupFailureConfigured(t, &operations, workflow.RoleDeveloper, nil, nil, func(resources *runtimeLaunchResources) {
		resources.store.execution.Turn.TurnConfiguration = json.RawMessage(`{"step_budget":"three"}`)
	})
	if handle != nil || !errors.Is(err, turnexecution.ErrRuntimeBinding) {
		t.Fatalf("Launch() with malformed Turn configuration = (%t, %v), want ErrRuntimeBinding", handle != nil, err)
	}
	if slices.Contains(operations, "docker-create") || slices.Contains(operations, "mcp-register") {
		t.Fatalf("malformed Turn configuration reached process creation: %v", operations)
	}
}
