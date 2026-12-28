package turnexecution_test

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/runtime/session"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// cancellingTurns cancels the claimed Turn's request right after its claim,
// before the worker's first lease refresh, so the cancellation reaches the
// worker before or while it describes the Turn.
type cancellingTurns struct {
	turnexecution.TurnSource
	cancel func()
}

func (turns cancellingTurns) Claim(ctx context.Context, owner string, lease time.Duration, limit int) (turnexecution.Claim, bool, error) {
	claim, claimed, err := turns.TurnSource.Claim(ctx, owner, lease, limit)
	if err == nil && claimed {
		turns.cancel()
		claim.Application = contextBoundDescription{TurnApplication: claim.Application}
	}
	return claim, claimed, err
}

// contextBoundDescription reads the Turn's description as a durable binding
// does: a cancelled context fails the read.
type contextBoundDescription struct {
	turnexecution.TurnApplication
}

func (application contextBoundDescription) Describe(ctx context.Context) (turnexecution.Description, error) {
	if err := ctx.Err(); err != nil {
		return turnexecution.Description{}, err
	}
	return application.TurnApplication.Describe(ctx)
}

func TestCancellationBeforeTheTurnIsDescribedPublishesACancelledResultWithoutLaunch(t *testing.T) {
	fixture := newContractPlatform(t)
	request := fixture.request("request-1", "alpha", contractIntent{Task: "count", Actions: []contractAction{
		{Tool: contractIncrement, OperationID: "op-1", Amount: 1},
	}}, contractIncrement)
	acceptance := fixture.submit(request)
	worker := fixture.worker(contractOptions{Turns: func(turns turnexecution.TurnSource) turnexecution.TurnSource {
		return cancellingTurns{TurnSource: turns, cancel: func() {
			if _, err := fixture.platform.Cancel(context.Background(), request.ID); err != nil {
				t.Errorf("Cancel() error = %v", err)
			}
		}}
	}})

	// The cancelled execution reports its cancellation after publishing.
	awaitProcessed(t, fixture.background(context.Background(), worker), true)
	result := fixture.consume()
	if result.AgentTurnID != acceptance.AgentTurnID || result.Technical.PromptResponse != nil ||
		result.Technical.PromptError != turnexecution.PromptErrorCancellation {
		t.Fatalf("published result = %#v, want the cancelled ending without launch", result.Technical)
	}
	if operations := fixture.runtime.operationsOf(acceptance.AgentTurnID); len(operations) != 0 {
		t.Fatalf("runtime operations = %v, want no launch after cancellation", operations)
	}
	if prompts := fixture.runtime.promptRecords(); len(prompts) != 0 {
		t.Fatalf("prompts = %#v, want none", prompts)
	}
	fixture.idle(worker, "a cancelled Turn is never relaunched")
}

// A Turn ended by its deadline is not cancelled: the worker closes MCP,
// cancelling its admitted mutation, so a mutation that ignores cancellation
// ends unknown and the Turn goes to durable recovery instead of publishing.
// A drained mutation would instead complete and a cancelled result would be
// published, as TestPlatformDrainsAnAdmittedMutationBeforePublishingACancelledTurn
// requires for cancellation.
func TestDeadlineClosesAdmittedMutationsInsteadOfDrainingThem(t *testing.T) {
	fixture := newContractPlatform(t)
	release := fixture.counter.block("slow")
	acceptance := fixture.submit(fixture.request("request-1", "alpha", contractIntent{Task: "slow", Actions: []contractAction{
		{Tool: contractIncrement, OperationID: "slow", Amount: 5},
	}}, contractIncrement))
	worker, err := turnexecution.NewExecutionWorker(turnexecution.ExecutionWorkerDependencies{
		Turns: fixture.platform, Launcher: fixture.launcher, Workspace: fixture.runtime,
	}, turnexecution.ExecutionWorkerConfig{
		ClaimOwner: "deadline-worker", LeaseDuration: 10 * time.Second, HeartbeatInterval: time.Second,
		IdlePollInterval: 10 * time.Millisecond, TurnTimeout: time.Second, CleanupTimeout: 500 * time.Millisecond,
		ConcurrencyLimit: 1, ProviderCredentialJSON: json.RawMessage(contractProviderCredential),
	})
	if err != nil {
		t.Fatal(err)
	}

	running := fixture.background(context.Background(), worker)
	fixture.counter.awaitEntered(t, "slow")
	// The capability returns only after the deadline has passed and the close
	// has cancelled the admitted mutation.
	fixture.counter.awaitCancelled(t, "slow")
	close(release)
	awaitProcessed(t, running, true)
	fixture.noResult("a deadline hands an admitted mutation to recovery instead of publishing")
	if executed := fixture.counter.executed(); !slices.Equal(executed, []string{"slow"}) {
		t.Fatalf("counter executions = %v, want only the admitted mutation", executed)
	}
	if prompts := fixture.runtime.promptsOf(acceptance.AgentTurnID); len(prompts) != 1 {
		t.Fatalf("prompts = %d, want exactly one", len(prompts))
	}
}

// cancelledPromptLauncher wraps the real launcher: its connection's prompt
// waits for its context and then reports a bare context.Canceled, as an
// adapter or the MCP transport may, and its runtime records how the worker
// ended MCP authority.
type cancelledPromptLauncher struct {
	turnexecution.ExecutionLauncher
	mutex          sync.Mutex
	drains, closes int
}

func (launcher *cancelledPromptLauncher) LaunchExecution(ctx context.Context, request turnexecution.LaunchRequest) (turnexecution.ExecutionRuntime, error) {
	runtime, err := launcher.ExecutionLauncher.LaunchExecution(ctx, request)
	if err != nil {
		return nil, err
	}
	return cancelledPromptRuntime{ExecutionRuntime: runtime, launcher: launcher}, nil
}

type cancelledPromptRuntime struct {
	turnexecution.ExecutionRuntime
	launcher *cancelledPromptLauncher
}

func (runtime cancelledPromptRuntime) AgentConnection() turnexecution.TurnConnection {
	return cancelledPromptConnection{TurnConnection: runtime.ExecutionRuntime.AgentConnection()}
}

func (runtime cancelledPromptRuntime) DrainMCP(ctx context.Context) error {
	runtime.launcher.mutex.Lock()
	runtime.launcher.drains++
	runtime.launcher.mutex.Unlock()
	return runtime.ExecutionRuntime.DrainMCP(ctx)
}

func (runtime cancelledPromptRuntime) CloseMCP(ctx context.Context) error {
	runtime.launcher.mutex.Lock()
	runtime.launcher.closes++
	runtime.launcher.mutex.Unlock()
	return runtime.ExecutionRuntime.CloseMCP(ctx)
}

type cancelledPromptConnection struct {
	turnexecution.TurnConnection
}

func (cancelledPromptConnection) Prompt(ctx context.Context, _ session.Record, _ string, _ agentevent.Sink) (agent.Outcome, error) {
	<-ctx.Done()
	return agent.Outcome{}, context.Canceled
}

// The drain choice follows why the work ended, not the error the prompt
// reports: a Turn deadline closes MCP authority even when the prompt
// adapter reports context.Canceled.
func TestDeadlineClosesMCPEvenWhenThePromptReportsCancellation(t *testing.T) {
	fixture := newContractPlatform(t)
	fixture.submit(fixture.request("request-1", "alpha", contractIntent{Task: "count"}, contractIncrement))
	launcher := &cancelledPromptLauncher{ExecutionLauncher: fixture.launcher}
	worker, err := turnexecution.NewExecutionWorker(turnexecution.ExecutionWorkerDependencies{
		Turns: fixture.platform, Launcher: launcher, Workspace: fixture.runtime,
	}, turnexecution.ExecutionWorkerConfig{
		ClaimOwner: "deadline-worker", LeaseDuration: 10 * time.Second, HeartbeatInterval: time.Second,
		IdlePollInterval: 10 * time.Millisecond, TurnTimeout: 500 * time.Millisecond, CleanupTimeout: 500 * time.Millisecond,
		ConcurrencyLimit: 1, ProviderCredentialJSON: json.RawMessage(contractProviderCredential),
	})
	if err != nil {
		t.Fatal(err)
	}

	awaitProcessed(t, fixture.background(context.Background(), worker), true)
	launcher.mutex.Lock()
	drains, closes := launcher.drains, launcher.closes
	launcher.mutex.Unlock()
	if drains != 0 || closes != 1 {
		t.Fatalf("MCP drains %d, closes %d, want one close for a deadline", drains, closes)
	}
}
