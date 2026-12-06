//go:build integration

package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/runtime/session"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/workflow"
)

// A request cancelled before its claim never launched, so its Session is
// still CREATING: its cancelled result must still be consumable, and the
// Session must then admit the next request.
func TestCancelledRequestOfANeverLaunchedSessionIsConsumable(t *testing.T) {
	harness := newPostgresPlatformHarness(t).(*postgresPlatformHarness)
	ctx := context.Background()
	fixture := seedCreatingAgentSession(t, harness.pool, 1)
	if _, err := harness.pool.Exec(ctx, `
UPDATE workflows SET status = $2, state_revision = GREATEST(state_revision, 1),
    desired_assignment_status = 'ACTIVE', desired_runtime_state = 'ACTIVE'
WHERE id = $1`, fixture.workflowID, string(workflow.StateDeveloping)); err != nil {
		t.Fatal(err)
	}
	if _, err := harness.pool.Exec(ctx, `UPDATE workflow_attempts SET current_stage = $2 WHERE id = $1`, fixture.attemptID, workflow.StageImplementation); err != nil {
		t.Fatal(err)
	}
	session := platformSession{ID: fixture.sessionID, Requests: harness.database.TurnRequests(fixture.turnSpec())}
	request := platformRequest(session, "request-"+uuid.NewString(), "count")
	acceptance := submitPlatform(t, session, request)
	if _, err := session.Requests.Cancel(ctx, request.ID); err != nil {
		t.Fatalf("Cancel() error = %v", err)
	}
	delivery := requireDelivery(t, harness, conformanceRoute, "consumer-1", time.Minute)
	if err := delivery.Acknowledge(ctx, turnexecution.ConsumptionReceipt{ID: "receipt-" + uuid.NewString()}); err != nil {
		t.Fatalf("Acknowledge() of a never-launched cancelled Turn error = %v", err)
	}
	var status string
	if err := harness.pool.QueryRow(ctx, `SELECT status FROM agent_turns WHERE id = $1`, acceptance.AgentTurnID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != string(store.AgentTurnInterrupted) {
		t.Fatalf("consumed cancelled Turn status = %s, want INTERRUPTED", status)
	}
	next := platformRequest(session, "request-"+uuid.NewString(), "next")
	if accepted := submitPlatform(t, session, next); accepted.Existing || accepted.AgentTurnID == acceptance.AgentTurnID {
		t.Fatalf("Submit() after consumption = %#v, want a new Turn", accepted)
	}
}

func TestPostgresConsumedDeliveryFencingConformance(t *testing.T) {
	runConsumedDeliveryFencingConformance(t, newPostgresPlatformHarness)
}

// requireCheckViolation requires that statement is rejected by the named
// SQL CHECK constraint.
func requireCheckViolation(t *testing.T, pool *pgxpool.Pool, constraint, statement string, args ...any) {
	t.Helper()
	_, err := pool.Exec(context.Background(), statement, args...)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23514" || pgErr.ConstraintName != constraint {
		t.Fatalf("%s error = %v, want CHECK violation of %s", statement, err, constraint)
	}
}

// A result without execution provenance is a neutral request cancelled
// before its claim; the legacy route never publishes one.
func TestPostgresLegacyRouteResultsKeepExecutionProvenance(t *testing.T) {
	harness := newPostgresPlatformHarness(t).(*postgresPlatformHarness)
	ctx := context.Background()
	session := harness.NewSession(t)
	request := platformRequest(session, "request-"+uuid.NewString(), "count")
	acceptance := submitPlatform(t, session, request)
	if _, err := session.Requests.Cancel(ctx, request.ID); err != nil {
		t.Fatalf("Cancel() error = %v", err)
	}
	var withoutProvenance bool
	if err := harness.pool.QueryRow(ctx, `
SELECT execution_job_id IS NULL AND execution_owner_id IS NULL FROM agent_turn_results
WHERE agent_turn_id = $1 AND route = $2`, acceptance.AgentTurnID, string(conformanceRoute)).Scan(&withoutProvenance); err != nil {
		t.Fatalf("read the cancelled non-legacy checkpoint: %v", err)
	}
	if !withoutProvenance {
		t.Fatal("cancelled-before-claim checkpoint has execution provenance, want none")
	}
	requireCheckViolation(t, harness.pool, "agent_turn_results_execution_shape_check",
		`UPDATE agent_turn_results SET route = $2 WHERE agent_turn_id = $1`,
		acceptance.AgentTurnID, string(store.LegacyAgentTurnResultRoute))
	requireCheckViolation(t, harness.pool, "agent_turn_results_execution_shape_check",
		`UPDATE agent_turn_results SET technical = technical || '{"prompt_error":"FAILURE"}' WHERE agent_turn_id = $1`,
		acceptance.AgentTurnID)
	requireCheckViolation(t, harness.pool, "agent_turn_results_execution_shape_check",
		`UPDATE agent_turn_results SET technical = technical - 'prompt_error' WHERE agent_turn_id = $1`,
		acceptance.AgentTurnID)
}

// newPostgresNeutralRecoveredResult submits a neutral request, lets its
// claimed execution expire, and runs expired-execution recovery and the real
// stop worker until the recovered result is published.
func newPostgresNeutralRecoveredResult(t *testing.T, harness *postgresPlatformHarness, session platformSession) turnexecution.TurnAcceptance {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	acceptance := submitPlatform(t, session, platformRequest(session, "request-"+uuid.NewString(), "count"))
	turn, claimed := claimWithLease(t, harness, "expiring-worker", time.Second, 8)
	if !claimed || turn.Authority().Key.AgentTurnID != acceptance.AgentTurnID {
		t.Fatalf("Claim() = (%v, %t), want the submitted Turn", turn, claimed)
	}
	time.Sleep(1500 * time.Millisecond)
	if _, recovered, err := harness.database.ClaimAndRecoverExpiredAgentTurn(ctx); err != nil || !recovered {
		t.Fatalf("ClaimAndRecoverExpiredAgentTurn() = (%t, %v), want the expired Turn recovered", recovered, err)
	}
	stopWorker, err := turnexecution.NewStopWorker(harness.database, &phaseNineExactCleaner{}, phaseNineWorkspaceDiscarder{}, turnexecution.StopWorkerConfig{
		ClaimOwner: "neutral-stop", LeaseDuration: 5 * time.Second, HeartbeatInterval: 500 * time.Millisecond,
		IdlePollInterval: time.Millisecond, CleanupRetryInterval: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if processed, err := stopWorker.ProcessNext(ctx); err != nil || !processed {
		t.Fatalf("stop worker ProcessNext() = (%t, %v)", processed, err)
	}
	return acceptance
}

// A recovered result consumed on a non-legacy route settles its recovery
// without Workflow policy and frees the Session; the legacy route can never
// settle that way.
func TestPostgresNonLegacyRecoveredResultIsConsumedThroughAcknowledge(t *testing.T) {
	harness := newPostgresPlatformHarness(t).(*postgresPlatformHarness)
	ctx := context.Background()
	session := harness.NewSession(t)
	acceptance := newPostgresNeutralRecoveredResult(t, harness, session)
	next := platformRequest(session, "request-"+uuid.NewString(), "next")
	requireSessionBusy(t, session, next, "the recovered result is pending consumption")

	delivery := requireDelivery(t, harness, conformanceRoute, "consumer-1", time.Minute)
	if result := delivery.Result(); result.AgentTurnID != acceptance.AgentTurnID || result.Technical.Recovery == nil {
		t.Fatalf("delivered result = %#v, want the recovered result", result)
	}
	receipt := turnexecution.ConsumptionReceipt{ID: "receipt-" + uuid.NewString()}
	if err := delivery.Acknowledge(ctx, receipt); err != nil {
		t.Fatalf("Acknowledge() of the recovered result error = %v", err)
	}
	if err := delivery.Acknowledge(ctx, receipt); err != nil {
		t.Fatalf("replayed Acknowledge() error = %v, want the recorded receipt", err)
	}
	var continuation string
	var settled, active bool
	var epoch int64
	if err := harness.pool.QueryRow(ctx, `
SELECT recovery_continuation, recovery_settled_at IS NOT NULL, active, execution_epoch
FROM agent_turns WHERE id = $1`, acceptance.AgentTurnID).Scan(&continuation, &settled, &active, &epoch); err != nil {
		t.Fatal(err)
	}
	if continuation != "RESULT_CONSUMED" || !settled || active {
		t.Fatalf("consumed recovered Turn = (continuation %s, settled %t, active %t), want RESULT_CONSUMED settled", continuation, settled, active)
	}
	requireNoDelivery(t, harness, conformanceRoute, "a consumed recovered result is never delivered again")
	nextTurn := requireNextTurn(t, harness, session, next)
	if nextEpoch := nextTurn.Authority().Key.ExecutionEpoch; nextEpoch <= epoch {
		t.Fatalf("next Turn epoch = %d, want newer than %d", nextEpoch, epoch)
	}
	requireCheckViolation(t, harness.pool, "agent_turns_result_consumed_route_check",
		`UPDATE agent_turns SET result_route = $2 WHERE id = $1`, acceptance.AgentTurnID, string(store.LegacyAgentTurnResultRoute))
}

// neutralTurnSource claims PostgreSQL Turn executions for the real execution
// worker with a minimal neutral application, outside any legacy Turn source.
type neutralTurnSource struct{ database *store.Store }

func (source neutralTurnSource) Claim(ctx context.Context, owner string, leaseDuration time.Duration, limit int) (turnexecution.Claim, bool, error) {
	lease, acquired, err := source.database.ClaimAndAcquireAgentTurn(ctx, owner, leaseDuration, limit)
	if err != nil || !acquired {
		return turnexecution.Claim{}, false, err
	}
	turn, err := source.database.AgentTurnExecution(lease)
	if err != nil {
		return turnexecution.Claim{}, false, err
	}
	return turnexecution.Claim{
		Turn:        phaseNineTurn{Turn: turn, lease: lease},
		Application: &neutralTurnApplication{database: source.database, lease: lease},
	}, true, nil
}

type neutralTurnApplication struct {
	database *store.Store
	lease    store.AgentTurnLease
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
	current, err := application.database.GetAgentTurnExecutionContext(ctx, application.lease)
	if err != nil {
		return session.Record{}, store.TurnExecutionError(err)
	}
	return current.Session.SessionRecord(), nil
}

func (*neutralTurnApplication) Refresh(context.Context, turnexecution.PromptRefresh) (turnexecution.PromptRenderer, error) {
	return neutralPrompt{}, nil
}

type neutralPrompt struct{}

func (neutralPrompt) Render() (string, error) { return "count", nil }

// drainRecordingLauncher records how the worker closed MCP authority.
type drainRecordingLauncher struct {
	*phaseNineExecutionLauncher
	mutex          sync.Mutex
	drains, closes int
}

func (launcher *drainRecordingLauncher) LaunchExecution(ctx context.Context, request turnexecution.LaunchRequest) (turnexecution.ExecutionRuntime, error) {
	runtime, err := launcher.phaseNineExecutionLauncher.LaunchExecution(ctx, request)
	if err != nil {
		return nil, err
	}
	return drainRecordingRuntime{ExecutionRuntime: runtime, launcher: launcher}, nil
}

type drainRecordingRuntime struct {
	turnexecution.ExecutionRuntime
	launcher *drainRecordingLauncher
}

func (runtime drainRecordingRuntime) DrainMCP(ctx context.Context) error {
	runtime.launcher.mutex.Lock()
	runtime.launcher.drains++
	runtime.launcher.mutex.Unlock()
	return runtime.ExecutionRuntime.DrainMCP(ctx)
}

func (runtime drainRecordingRuntime) CloseMCP(ctx context.Context) error {
	runtime.launcher.mutex.Lock()
	runtime.launcher.closes++
	runtime.launcher.mutex.Unlock()
	return runtime.ExecutionRuntime.CloseMCP(ctx)
}

// A cancellation request reaches a running PostgreSQL execution through its
// lease refresh, which keeps its authority.
func TestPostgresRefreshReportsCancellationAndKeepsAuthority(t *testing.T) {
	harness := newPostgresPlatformHarness(t).(*postgresPlatformHarness)
	ctx := context.Background()
	session := harness.NewSession(t)
	request := platformRequest(session, "request-"+uuid.NewString(), "count")
	submitPlatform(t, session, request)
	turn := claimPlatform(t, harness, "worker-1", 8)
	if _, err := turn.Refresh(ctx, time.Minute); err != nil {
		t.Fatalf("Refresh() before cancellation error = %v", err)
	}
	if _, err := session.Requests.Cancel(ctx, request.ID); err != nil {
		t.Fatalf("Cancel() error = %v", err)
	}
	for attempt := 1; attempt <= 2; attempt++ {
		expiresAt, err := turn.Refresh(ctx, time.Minute)
		if !errors.Is(err, turnexecution.ErrCancellationRequested) || errors.Is(err, execution.ErrAuthorityLost) ||
			time.Until(expiresAt) < 30*time.Second {
			t.Fatalf("Refresh() %d after cancellation = (%s, %v), want an extended lease with ErrCancellationRequested", attempt, expiresAt, err)
		}
	}
	if err := turn.Validate(ctx); err != nil {
		t.Fatalf("Validate() after cancellation error = %v, want the execution's authority kept", err)
	}
	finishPrompt(t, turn)
	if err := turn.PublishResult(ctx, turnexecution.TechnicalResult{PromptError: turnexecution.PromptErrorCancellation, PromptDiagnostic: "cancelled"}); err != nil {
		t.Fatalf("PublishResult() of the cancelled Turn error = %v", err)
	}
	if result := requireDelivery(t, harness, conformanceRoute, "consumer-1", time.Minute).Result(); result.Technical.PromptError != turnexecution.PromptErrorCancellation {
		t.Fatalf("published result = %#v, want the cancelled ending", result.Technical)
	}
}

// The real execution worker over PostgreSQL drains MCP authority after a
// cancellation request and publishes one cancelled result after one prompt.
func TestPostgresExecutionWorkerDrainsAndPublishesACancelledTurn(t *testing.T) {
	harness := newPostgresPlatformHarness(t).(*postgresPlatformHarness)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	session := harness.NewSession(t)
	request := platformRequest(session, "request-"+uuid.NewString(), "count")
	acceptance := submitPlatform(t, session, request)

	var prompts atomic.Int32
	started := make(chan struct{})
	launcher := &drainRecordingLauncher{phaseNineExecutionLauncher: &phaseNineExecutionLauncher{store: harness.database}}
	launcher.client = &phaseNineExecutionPrompter{prompt: func(promptCtx context.Context) (agent.Outcome, error) {
		if prompts.Add(1) == 1 {
			close(started)
		}
		<-promptCtx.Done()
		return agent.Outcome{}, promptCtx.Err()
	}}
	worker, err := turnexecution.NewExecutionWorker(turnexecution.ExecutionWorkerDependencies{
		Turns: neutralTurnSource{database: harness.database}, Launcher: launcher, Workspace: phaseNineWorkspace{},
	}, turnexecution.ExecutionWorkerConfig{
		ClaimOwner: "neutral-execution", LeaseDuration: 5 * time.Second, HeartbeatInterval: 100 * time.Millisecond,
		IdlePollInterval: time.Millisecond, TurnTimeout: 30 * time.Second, CleanupTimeout: time.Second,
		ConcurrencyLimit: 1, ProviderCredentialJSON: json.RawMessage(`{"token":"provider"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		processed, err := worker.ProcessNext(ctx)
		if err == nil && !processed {
			err = errors.New("no Turn was claimed")
		}
		done <- err
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("ProcessNext() returned %v before prompting", err)
	case <-ctx.Done():
		t.Fatal("the Turn was never prompted")
	}
	if _, err := session.Requests.Cancel(ctx, request.ID); err != nil {
		t.Fatalf("Cancel() error = %v", err)
	}
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, turnexecution.ErrCancellationRequested) && !errors.Is(err, context.Canceled) {
			t.Fatalf("ProcessNext() of the cancelled Turn error = %v", err)
		}
	case <-ctx.Done():
		t.Fatal("the cancelled Turn did not finish")
	}

	result := requireDelivery(t, harness, conformanceRoute, "consumer-1", time.Minute).Result()
	if result.AgentTurnID != acceptance.AgentTurnID || result.RequestID != request.ID || result.Technical.PromptResponse != nil ||
		result.Technical.PromptError != turnexecution.PromptErrorCancellation {
		t.Fatalf("published result = %#v, want the cancelled ending", result)
	}
	launcher.mutex.Lock()
	drains, closes := launcher.drains, launcher.closes
	launcher.mutex.Unlock()
	if prompts.Load() != 1 || drains != 1 || closes != 0 {
		t.Fatalf("prompts %d, MCP drains %d, closes %d, want one prompt drained without cancelling admitted work", prompts.Load(), drains, closes)
	}
}
