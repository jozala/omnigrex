package agentturn_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/agentturn"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/workflow"
)

// The legacy prompt preparer binds a renderer to the refreshed application
// context and the deployment's current Workflow Definition and Role Policy.
// It renders the same event envelope the worker rendered before the port.
func TestLegacyPromptPreparerRendersTheEnvelopeOfTheRefreshedContext(t *testing.T) {
	definition := builtinDefinition(t)
	policies := role.BuiltinPolicyCatalog()
	preparer, err := agentturn.NewLegacyPromptPreparer(definition, policies)
	if err != nil {
		t.Fatalf("NewLegacyPromptPreparer() error = %v", err)
	}
	proposal := &store.AgentTurnChangeProposal{
		ID: "60000000-0000-4000-8000-000000000001", PullRequestID: 61, PullRequestNumber: 23,
		BaseRef: "trunk", BaseSHA: runtimeTestDefaultSHA, HeadRef: "omnigrex/issue-17", HeadSHA: runtimeTestPRHeadSHA,
	}
	const publishedHead = "3333333333333333333333333333333333333333"
	for _, tc := range []struct {
		name     string
		role     workflow.Role
		proposal *store.AgentTurnChangeProposal
		publish  bool
		head     string
	}{
		{name: "initial Developer at the default branch", role: workflow.RoleDeveloper, head: runtimeTestDefaultSHA},
		{name: "recovered Developer at the published head", role: workflow.RoleDeveloper, publish: true, head: publishedHead},
		{name: "Reviewer at the Change Proposal head", role: workflow.RoleReviewer, proposal: proposal, head: runtimeTestPRHeadSHA},
	} {
		t.Run(tc.name, func(t *testing.T) {
			execution, _ := runtimeExecutionContext(t, runtimeLauncherProfile(t), tc.role, tc.proposal)
			if tc.publish {
				execution.Publication = &store.AgentTurnPublication{HeadRef: "omnigrex/issue-17", HeadSHA: publishedHead, BaseRef: "trunk"}
			}
			renderer, err := preparer.Refresh(context.Background(), agentturn.LegacyPromptRefresh{Execution: execution, DefaultBranchSHA: runtimeTestDefaultSHA})
			if err != nil {
				t.Fatalf("Refresh() error = %v", err)
			}
			content, err := renderer.Render()
			if err != nil {
				t.Fatalf("Render() error = %v", err)
			}
			want, err := agentturn.BuildEventEnvelope(execution, tc.head, definition, policies)
			if err != nil {
				t.Fatal(err)
			}
			if content != want {
				t.Fatalf("rendered prompt = %s, want %s", content, want)
			}
		})
	}
}

// Intent the current Workflow Definition no longer accepts is never rendered
// into a prompt.
func TestLegacyPromptPreparerRejectsIntentTheCurrentDefinitionNoLongerAccepts(t *testing.T) {
	preparer, err := agentturn.NewLegacyPromptPreparer(builtinDefinition(t), role.BuiltinPolicyCatalog())
	if err != nil {
		t.Fatalf("NewLegacyPromptPreparer() error = %v", err)
	}
	execution, _ := runtimeExecutionContext(t, runtimeLauncherProfile(t), workflow.RoleDeveloper, nil)
	execution.Turn.Stage = workflow.StageID("retired-stage")
	renderer, err := preparer.Refresh(context.Background(), agentturn.LegacyPromptRefresh{Execution: execution, DefaultBranchSHA: runtimeTestDefaultSHA})
	if err == nil {
		var content string
		content, err = renderer.Render()
		if err == nil {
			t.Fatalf("rendered prompt for a retired Stage: %s", content)
		}
	}
}

// recordingPromptPreparer stands in for the composition-injected application
// prompt preparer to observe where the execution worker calls the port.
type recordingPromptPreparer struct {
	operations *executionOperations
	requests   []agentturn.LegacyPromptRefresh
	refreshErr error
	renderErr  error
	content    string
}

func (preparer *recordingPromptPreparer) Refresh(_ context.Context, request agentturn.LegacyPromptRefresh) (turnexecution.PromptRenderer, error) {
	preparer.operations.add("prompt-refresh")
	preparer.requests = append(preparer.requests, request)
	if preparer.refreshErr != nil {
		return nil, preparer.refreshErr
	}
	return recordingPromptRenderer{preparer: preparer}, nil
}

type recordingPromptRenderer struct{ preparer *recordingPromptPreparer }

func (renderer recordingPromptRenderer) Render() (string, error) {
	renderer.preparer.operations.add("prompt-render")
	return renderer.preparer.content, renderer.preparer.renderErr
}

// refreshingExecutionStore returns a changed application context once the
// Runtime Process is ready, as a concurrent collaboration update would.
type refreshingExecutionStore struct {
	*executionStore
	refreshed store.AgentTurnExecutionContext
	reads     int
}

func (database *refreshingExecutionStore) GetAgentTurnExecutionContext(ctx context.Context, lease store.AgentTurnLease) (store.AgentTurnExecutionContext, error) {
	execution, err := database.executionStore.GetAgentTurnExecutionContext(ctx, lease)
	database.reads++
	if database.reads > 1 {
		return database.refreshed, err
	}
	return execution, err
}

func promptPreparerWorker(t *testing.T, preparer *recordingPromptPreparer) (*executionWorkerFixture, *refreshingExecutionStore, *turnexecution.ExecutionWorker) {
	t.Helper()
	fixture := newExecutionWorkerFixture(t, workflow.RoleDeveloper)
	preparer.operations = fixture.operations
	refreshed := fixture.store.execution
	refreshed.Turn.TurnConfiguration = json.RawMessage(`{"collaboration_projection":{"marker":"REFRESHED_AFTER_READINESS"}}`)
	database := &refreshingExecutionStore{executionStore: fixture.store, refreshed: refreshed}
	dependencies := fixture.dependencies()
	dependencies.Store = database
	dependencies.Prompts = preparer
	worker, err := newLegacyExecutionWorker(dependencies, fixture.config)
	if err != nil {
		t.Fatalf("NewExecutionWorker() error = %v", err)
	}
	return fixture, database, worker
}

// After runtime readiness the worker refreshes the fenced application context,
// refreshes the prompt preparer with it, opens mutation admission, and only
// then renders and submits exactly the rendered prompt.
func TestExecutionWorkerRefreshesPromptAfterReadinessBeforeAdmission(t *testing.T) {
	preparer := &recordingPromptPreparer{content: "RENDERED_FROM_REFRESHED_CONTEXT"}
	fixture, database, worker := promptPreparerWorker(t, preparer)
	processed, err := worker.ProcessNext(context.Background())
	if err != nil || !processed {
		t.Fatalf("ProcessNext() = (%t, %v), want processed success", processed, err)
	}
	operations := fixture.operations.values()
	launch := slices.Index(operations, "launch")
	refresh := slices.Index(operations, "prompt-refresh")
	admission := slices.Index(operations, "open-admission")
	render := slices.Index(operations, "prompt-render")
	prompt := slices.Index(operations, "prompt")
	if launch < 0 || refresh < 0 || admission < 0 || render < 0 || prompt < 0 ||
		!(launch < refresh && refresh < admission && admission < render && render < prompt) ||
		operations[refresh-1] != "execution" {
		t.Fatalf("operations = %v, want launch, fenced context refresh, prompt refresh, admission, render, prompt", operations)
	}
	if len(preparer.requests) != 1 {
		t.Fatalf("Refresh() calls = %d, want one per launch", len(preparer.requests))
	}
	request := preparer.requests[0]
	if string(request.Execution.Turn.TurnConfiguration) != string(database.refreshed.Turn.TurnConfiguration) || request.DefaultBranchSHA != runtimeTestDefaultSHA {
		t.Fatalf("prompt refreshed from %#v, want the context refreshed after readiness", request)
	}
	if fixture.prompter.request.Text != preparer.content {
		t.Fatalf("prompt text = %q, want exactly the rendered prompt", fixture.prompter.request.Text)
	}
}

// A failed refresh never opens prompt admission or submits a prompt; a failed
// render after admission never submits a prompt.
func TestExecutionWorkerPromptPreparerFailureDoesNotSubmitPrompt(t *testing.T) {
	for _, tc := range []struct {
		name          string
		preparer      *recordingPromptPreparer
		wantAdmission bool
	}{
		{name: "refresh", preparer: &recordingPromptPreparer{refreshErr: errors.New("application context unavailable")}},
		{name: "render", preparer: &recordingPromptPreparer{renderErr: errors.New("envelope unavailable")}, wantAdmission: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture, _, worker := promptPreparerWorker(t, tc.preparer)
			processed, _ := worker.ProcessNext(context.Background())
			if !processed {
				t.Fatal("ProcessNext() did not process the claimed Turn")
			}
			operations := fixture.operations.values()
			if slices.Contains(operations, "prompt") || fixture.prompter.request.Text != "" {
				t.Fatalf("prompt submitted after %s failure: %v", tc.name, operations)
			}
			if slices.Contains(operations, "open-admission") != tc.wantAdmission {
				t.Fatalf("mutation admission opened = %t after %s failure, want %t: %v", !tc.wantAdmission, tc.name, tc.wantAdmission, operations)
			}
			if !slices.Contains(operations, "cleanup") {
				t.Fatalf("runtime was not cleaned up after %s failure: %v", tc.name, operations)
			}
		})
	}
}
