//go:build integration

package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	dockerruntime "github.com/jozala/omnigrex/internal/runtime/docker"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/runtime/session"
	"github.com/jozala/omnigrex/internal/stepbudget"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/workspace"
)

// neutralApplications binds every claimed execution to a minimal neutral
// application, as a coordinator binds its trusted hooks.
type neutralApplications struct{}

func (neutralApplications) Bind(claimed store.TurnExecution) (turnexecution.TurnApplication, error) {
	return &neutralTurnApplication{execution: claimed}, nil
}

type neutralTurnApplication struct {
	execution store.TurnExecution
}

func (*neutralTurnApplication) Describe(context.Context) (turnexecution.Description, error) {
	return turnexecution.Description{Role: "neutral-participant"}, nil
}

func (*neutralTurnApplication) Prerequisites(context.Context, func(string)) (turnexecution.Repository, error) {
	return turnexecution.Repository{}, nil
}

func (*neutralTurnApplication) Launch(context.Context) (turnexecution.LaunchIntent, error) {
	return turnexecution.LaunchIntent{}, errors.New("the neutral test launcher does not use launch intents")
}

func (application *neutralTurnApplication) CurrentSession(ctx context.Context) (session.Record, error) {
	return application.execution.Session(ctx)
}

func (*neutralTurnApplication) Refresh(context.Context, turnexecution.PromptRefresh) (turnexecution.PromptRenderer, error) {
	return neutralPrompt{}, nil
}

type neutralPrompt struct{}

func (neutralPrompt) Render() (string, error) { return "count", nil }

// fakeExecutionLauncher records the durable launch facts of a Runtime
// Process through the claimed Turn's own authority, without a backend.
type fakeExecutionLauncher struct {
	client turnexecution.TurnConnection

	mutex    sync.Mutex
	launched execution.Key
	calls    int
}

func (launcher *fakeExecutionLauncher) LaunchExecution(ctx context.Context, request turnexecution.LaunchRequest) (turnexecution.ExecutionRuntime, error) {
	key := request.Turn.Authority().Key
	if err := bindFakeMainExecution(ctx, request.Turn.Ledger(), key); err != nil {
		return nil, err
	}
	turnSession, err := request.Turn.Session(key)
	if err != nil {
		return nil, err
	}
	reserved, err := turnSession.ReserveRuntime(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := turnSession.BindRuntime(ctx, agent.Ready{RuntimeSessionID: reserved.ID, Capabilities: json.RawMessage(`{"history_replay":true,"session_continuation":true,"state_format":"pi-session/v3"}`)}); err != nil {
		return nil, err
	}
	launcher.mutex.Lock()
	launcher.calls++
	launcher.launched = key
	launcher.mutex.Unlock()
	return &fakeExecutionRuntime{client: launcher.client}, nil
}

// bindFakeMainExecution reserves the exact execution and binds its main
// resource, as a backend does before the Runtime Process starts.
func bindFakeMainExecution(ctx context.Context, ledger execution.Ledger, key execution.Key) error {
	if _, _, err := ledger.ReserveExecution(ctx, key, strings.Repeat("a", 64)); err != nil {
		return err
	}
	if err := ledger.BeginExecutionPhase(ctx, key, execution.Main); err != nil {
		return err
	}
	return ledger.BindExecution(ctx, key, execution.Ref("fake-"+key.AgentTurnID))
}

type fakeExecutionRuntime struct {
	client turnexecution.TurnConnection
}

func (*fakeExecutionRuntime) PreparedStepBudget() *stepbudget.Limit { return nil }
func (*fakeExecutionRuntime) ConfirmedOOM() bool                    { return false }
func (runtime *fakeExecutionRuntime) AgentConnection() turnexecution.TurnConnection {
	return runtime.client
}
func (*fakeExecutionRuntime) RenewMCP(time.Time) bool        { return true }
func (*fakeExecutionRuntime) CloseMCP(context.Context) error { return nil }
func (*fakeExecutionRuntime) DrainMCP(context.Context) error { return nil }
func (*fakeExecutionRuntime) Cleanup(context.Context) error  { return nil }

type fakeExecutionPrompter struct {
	prompt func(context.Context) (agent.Outcome, error)
}

func (prompter *fakeExecutionPrompter) Prompt(ctx context.Context, _ session.Record, _ string, _ agentevent.Sink) (agent.Outcome, error) {
	if prompter.prompt == nil {
		return agent.Outcome{}, errors.New("unexpected prompt")
	}
	return prompter.prompt(ctx)
}

func (*fakeExecutionPrompter) Close() error { return nil }

type fakeExecutionWorkspace struct{}

func (fakeExecutionWorkspace) TerminalCapture(_ context.Context, key execution.Key) (execution.CaptureRef, error) {
	return execution.CaptureRef{Request: execution.CaptureRequest{
		Workspace: execution.WorkspaceRef{Key: key}, OperationID: key.AgentTurnID, Purpose: execution.TerminalCapture,
	}, SHA256: strings.Repeat("a", 64)}, nil
}

type fakeExactCleaner struct {
	calls int
}

func (*fakeExactCleaner) EnsureKeyStopped(context.Context, execution.Key) error { return nil }

func (*fakeExactCleaner) ObserveKeyExit(context.Context, execution.Key) (dockerruntime.ExitObservation, error) {
	return dockerruntime.ExitObservation{}, nil
}

func (cleaner *fakeExactCleaner) EnsureKeyAbsent(context.Context, execution.Key) error {
	cleaner.calls++
	return nil
}

type fakeWorkspaceDiscarder struct {
	captureErr error
	captures   *int
}

func (discarder fakeWorkspaceDiscarder) Capture(_ context.Context, request execution.CaptureRequest) (execution.CaptureRef, error) {
	if discarder.captures != nil {
		*discarder.captures++
	}
	if discarder.captureErr != nil {
		return execution.CaptureRef{}, discarder.captureErr
	}
	return execution.CaptureRef{Request: request, SHA256: strings.Repeat("a", 64)}, nil
}

func (fakeWorkspaceDiscarder) Discard(ctx context.Context, _ execution.WorkspaceRef, fence workspace.WorkspaceFence) error {
	return fence(ctx, func(context.Context) error { return nil })
}

func (fakeWorkspaceDiscarder) CleanupTurnPaths(ctx context.Context, _, _ string, fence workspace.WorkspaceFence) error {
	return fence(ctx, func(context.Context) error { return nil })
}
