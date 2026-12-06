package turnexecution_test

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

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
	// Let the deadline pass and the close cancel the admitted mutation
	// before the capability returns.
	time.Sleep(2 * time.Second)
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
