//go:build integration

package store_test

// Helpers for scenarios that settle a live Agent Turn. The execution worker no
// longer settles: it publishes an immutable technical result, and the legacy
// result consumer applies the settlement policy under the result-ready job's
// own delivery lease. These helpers drive exactly that production path for a
// Turn whose stop and mutation barriers the scenario already closed.

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/store"
)

// liveDeliveries remembers the delivery lease that claimed each result-ready
// job, so a replayed settlement replays the same consumption, as a lost
// acknowledgment would in production. Result Job IDs are random, so entries
// from separate test databases never collide.
var liveDeliveries sync.Map

// technicalResultForObservation derives the technical prompt ending an
// observation's completion describes.
func technicalResultForObservation(observation store.AgentTurnSettlementObservation) store.AgentTurnTechnicalResult {
	var evidence agent.OutcomeEvidence
	if json.Unmarshal(observation.Completion.Outcome, &evidence) == nil && evidence.Status != "" {
		return store.AgentTurnTechnicalResult{PromptResponse: &agent.Outcome{
			Admitted: evidence.Admitted, Status: evidence.Status, LimitReached: evidence.LimitReached, StepBudget: evidence.StepBudget,
		}}
	}
	switch observation.Completion.Status {
	case store.AgentTurnSucceeded:
		return store.AgentTurnTechnicalResult{PromptResponse: &agent.Outcome{Admitted: true, Status: agent.Completed}}
	case store.AgentTurnTimedOut:
		return store.AgentTurnTechnicalResult{PromptError: "DEADLINE", PromptDiagnostic: observation.Diagnostic}
	case store.AgentTurnInterrupted:
		return store.AgentTurnTechnicalResult{PromptError: "CANCELLATION", PromptDiagnostic: observation.Diagnostic}
	default:
		return store.AgentTurnTechnicalResult{PromptError: "FAILURE", PromptDiagnostic: observation.Diagnostic}
	}
}

// technicalResultForPrompt derives the technical prompt ending a terminal
// corroboration hand-off preserves.
func technicalResultForPrompt(promptOutcome json.RawMessage, promptError string) store.AgentTurnTechnicalResult {
	if promptError != "" {
		return store.AgentTurnTechnicalResult{PromptError: promptError, PromptDiagnostic: "the agent response was unavailable"}
	}
	var evidence agent.OutcomeEvidence
	if json.Unmarshal(promptOutcome, &evidence) != nil || evidence.Status == "" {
		return store.AgentTurnTechnicalResult{PromptResponse: &agent.Outcome{Admitted: true, Status: agent.Completed}}
	}
	return store.AgentTurnTechnicalResult{PromptResponse: &agent.Outcome{
		Admitted: evidence.Admitted, Status: evidence.Status, LimitReached: evidence.LimitReached, StepBudget: evidence.StepBudget,
	}}
}

// publishAndClaimLiveResult publishes the Turn's technical result under its
// execution lease, or replays the publication already recorded for it, and
// returns the delivery lease of its result-ready job.
func publishAndClaimLiveResult(t *testing.T, database *store.Store, ctx context.Context, lease store.AgentTurnLease, technical store.AgentTurnTechnicalResult) (store.JobLease, error) {
	t.Helper()
	if existing, err := database.GetAgentTurnResult(ctx, lease.ID, lease.ExecutionEpoch); err == nil {
		technical = existing.Technical
	} else if !errors.Is(err, store.ErrAgentTurnResultNotFound) {
		return store.JobLease{}, err
	}
	result, err := database.PublishAgentTurnResult(ctx, lease, technical)
	if err != nil {
		return store.JobLease{}, err
	}
	if delivery, claimed := liveDeliveries.Load(result.ResultJobID); claimed {
		return delivery.(store.JobLease), nil
	}
	delivery, err := database.ClaimJobKind(ctx, store.AgentTurnResultQueue, store.ConsumeAgentTurnResultJobKind, "live-result-consumer", 10*time.Minute)
	if err != nil {
		return store.JobLease{}, err
	}
	if delivery == nil || delivery.ID != result.ResultJobID {
		t.Fatalf("claimed result delivery = %#v, want result Job %s of Turn %s/%d", delivery, result.ResultJobID, lease.ID, lease.ExecutionEpoch)
	}
	liveDeliveries.Store(result.ResultJobID, *delivery)
	return *delivery, nil
}

// liveResultDelivery publishes the live Turn's result and returns the
// delivery lease under which its result consumer reads business evidence.
func liveResultDelivery(t *testing.T, database *store.Store, ctx context.Context, lease store.AgentTurnLease) store.JobLease {
	t.Helper()
	delivery, err := publishAndClaimLiveResult(t, database, ctx, lease,
		store.AgentTurnTechnicalResult{PromptResponse: &agent.Outcome{Admitted: true, Status: agent.Completed}})
	if err != nil {
		t.Fatalf("publish and claim live result for %s/%d: %v", lease.ID, lease.ExecutionEpoch, err)
	}
	return delivery
}

// settleLiveTurn publishes the live Turn's technical result and consumes it
// with the given observation through the legacy result consumer transaction.
func settleLiveTurn(t *testing.T, database *store.Store, ctx context.Context, lease store.AgentTurnLease, observation store.AgentTurnSettlementObservation) (store.AgentTurnSettlement, error) {
	t.Helper()
	delivery, err := publishAndClaimLiveResult(t, database, ctx, lease, technicalResultForObservation(observation))
	if err != nil {
		return store.AgentTurnSettlement{}, err
	}
	return database.ConsumeAgentTurnResult(ctx, delivery, observation)
}

// handLiveTurnToCorroboration publishes the live Turn's technical result and
// hands it to bounded terminal corroboration under the delivery lease.
func handLiveTurnToCorroboration(t *testing.T, database *store.Store, ctx context.Context, lease store.AgentTurnLease, sourceInvocationID string, promptOutcome json.RawMessage, promptError, failureCode string) (store.TerminalCorroboration, error) {
	t.Helper()
	delivery, err := publishAndClaimLiveResult(t, database, ctx, lease, technicalResultForPrompt(promptOutcome, promptError))
	if err != nil {
		return store.TerminalCorroboration{}, err
	}
	return database.HandAgentTurnResultToCorroboration(ctx, delivery, sourceInvocationID, failureCode)
}

// listLiveTurnMutations reads the closed, settled mutation ledger of a live
// Turn the way its result consumer does: after publication, under the
// result-ready job's delivery lease.
func listLiveTurnMutations(t *testing.T, database *store.Store, ctx context.Context, lease store.AgentTurnLease) ([]store.MutationReservation, error) {
	t.Helper()
	delivery, err := publishAndClaimLiveResult(t, database, ctx, lease,
		store.AgentTurnTechnicalResult{PromptResponse: &agent.Outcome{Admitted: true, Status: agent.Completed}})
	if err != nil {
		return nil, err
	}
	return database.ListAgentTurnResultMutations(ctx, delivery)
}

// finishPublishedTurnForFixture ends a published Turn without interpreting
// its result, as FinalizeAgentTurn ended a live Turn before results were
// published: the pending delivery is cancelled and the Turn becomes terminal
// so the scenario can prepare its retry. The checkpoint is retained.
func finishPublishedTurnForFixture(t *testing.T, pool *pgxpool.Pool, ctx context.Context, lease store.AgentTurnLease, status store.AgentTurnStatus, lastError string) {
	t.Helper()
	if _, err := pool.Exec(ctx, `
WITH delivery AS (
    SELECT result_job_id FROM agent_turn_results WHERE agent_turn_id = $1 AND execution_epoch = $2
), attempts AS (
    UPDATE job_attempts SET status = 'FAILED', finished_at = clock_timestamp(), retryable = FALSE, last_error = $4
    WHERE job_id = (SELECT result_job_id FROM delivery) AND status = 'LEASED'
), jobs_done AS (
    UPDATE jobs SET status = 'CANCELLED', lease_owner = NULL, lease_token = NULL, leased_at = NULL,
        lease_expires_at = NULL, heartbeat_at = NULL, updated_at = clock_timestamp(),
        completed_at = clock_timestamp(), last_error = $4
    WHERE id = (SELECT result_job_id FROM delivery) AND status IN ('AVAILABLE', 'LEASED')
)
UPDATE agent_turns SET status = $3, active = FALSE, completed_at = clock_timestamp(), last_error = NULLIF($4, '')
WHERE id = $1 AND execution_epoch = $2 AND active AND status = 'SETTLING'
  AND EXISTS (SELECT 1 FROM delivery)`, lease.ID, lease.ExecutionEpoch, status, lastError); err != nil {
		t.Fatalf("finish published Turn %s/%d: %v", lease.ID, lease.ExecutionEpoch, err)
	}
}

// TestActiveAgentTurnRequiresResultRoute backstops startup route validation:
// once migrated, no active Turn can exist without the route bound at admission.
func TestActiveAgentTurnRequiresResultRoute(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	_, lease := prepareLiveResultTurn(t, databases[0], pool, ctx, 1691)
	_, err := pool.Exec(ctx, `UPDATE agent_turns SET result_route = NULL WHERE id = $1`, lease.ID)
	var violation *pgconn.PgError
	if !errors.As(err, &violation) || violation.Code != "23514" || violation.ConstraintName != "agent_turns_active_result_route_check" {
		t.Fatalf("active Turn without a result route error = %v, want agent_turns_active_result_route_check", err)
	}
}

// TestResultDeliveryWaitsForClosureWithoutConsumingAttempts covers a delivery
// that fails while Issue closure owns the pending result: even on its final
// attempt the failure is a durable wait, not a consumed attempt or an
// escalation, because closure retires the result itself.
func TestResultDeliveryWaitsForClosureWithoutConsumingAttempts(t *testing.T) {
	const number = 1692
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	_, lease := prepareLiveResultTurn(t, database, pool, ctx, number)
	published := publishLiveResult(t, database, ctx, lease, failedLiveTechnicalResult("runtime transport failed"))
	delivery := claimLiveResultDelivery(t, database, ctx, "closing-consumer")
	if _, err := pool.Exec(ctx, `UPDATE jobs SET max_attempts = attempt_count WHERE id = $1`, published.ResultJobID); err != nil {
		t.Fatal(err)
	}
	closeWorkflowDuringRecovery(t, database, pool, ctx, number, time.Time{}, time.Now().UTC().Add(24*time.Hour))
	var turnStatus string
	if err := pool.QueryRow(ctx, `SELECT status FROM agent_turns WHERE id = $1`, lease.ID).Scan(&turnStatus); err != nil || turnStatus != string(store.AgentTurnCancelling) {
		t.Fatalf("Turn under closure = %s, %v; want CANCELLING", turnStatus, err)
	}

	acknowledgement, err := database.AcknowledgeAgentTurnResultDeliveryFailure(ctx, delivery, errors.New("evidence unavailable"), time.Millisecond)
	if err != nil || !acknowledgement.Waiting || acknowledgement.EscalationScheduled {
		t.Fatalf("AcknowledgeAgentTurnResultDeliveryFailure() under closure = (%#v, %v), want a wait", acknowledgement, err)
	}
	var status string
	var attempts, maxAttempts, handoffs int
	if err := pool.QueryRow(ctx, `
SELECT job.status, job.attempt_count, job.max_attempts,
       (SELECT count(*) FROM jobs WHERE workflow_id = job.workflow_id
            AND kind IN ('PUBLISH_HUMAN_HANDOFF', 'ESCALATE_WORKFLOW_ACTION_FAILURE'))
FROM jobs AS job WHERE job.id = $1`, published.ResultJobID).Scan(&status, &attempts, &maxAttempts, &handoffs); err != nil {
		t.Fatal(err)
	}
	if status != string(store.JobAvailable) || attempts != delivery.Attempt || maxAttempts != attempts+1 || handoffs != 0 {
		t.Fatalf("closure wait = Job %s, attempts %d of %d, handoffs %d; want an available retry with its attempt restored",
			status, attempts, maxAttempts, handoffs)
	}
}
