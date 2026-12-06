//go:build integration

package store_test

// A definition-incompatible Human Handoff that meets a Turn whose result was
// already handed to terminal corroboration, for a live and for a recovered
// result (phase-one plan sections 7.4 and 7.5, WP4 step 4; delivery slice
// S8). The corroboration record is the result's delivery receipt and its
// active verification transfer; the handoff takes control from it like Issue
// closure does.
//
// The event must apply instead of failing event intake with a fence loss: the
// Workflow moves to NEEDS_HUMAN with the definition-incompatible reason and
// exactly one Human Handoff, and the pending verification is retired the way
// closure retires it. The verifier Job is no longer claimable, the
// corroboration is no longer PENDING, the Turn is interrupted and inactive,
// a recovered Turn's recovery barrier is settled, and no settlement,
// successor, or infrastructure-budget charge is created. The checkpoint stays
// as evidence. No new API is assumed.

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/agentturn"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/workflow"
)

func TestDefinitionIncompatibleHandoffRetiresTerminalCorroboration(t *testing.T) {
	t.Run("live result handed to corroboration", func(t *testing.T) {
		databases, pool := openPhaseFiveStores(t, 1)
		database := databases[0]
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		const number = 1981
		lease, mutation, _ := prepareCompletedReviewRequestTurn(t, database, pool, ctx, number)
		published := publishLiveResult(t, database, ctx, lease, completedLiveTechnicalResult())
		reconciler := &liveResultReconciler{reconcile: func(_ context.Context, request agentturn.OutcomeReconciliation) (store.AgentTurnSettlementObservation, error) {
			if request.OnCorroborationFailure == nil {
				return store.AgentTurnSettlementObservation{}, errors.New("consumer offered no corroboration hand-off")
			}
			request.OnCorroborationFailure(agentturn.TerminalCorroborationFailure{
				SourceInvocationID: mutation.ID, Code: "transient_transport", Retryable: true,
			})
			return liveResultObservation(request), nil
		}}
		if processed, err := newLiveResultConsumer(t, database, reconciler, "corroborating-before-definition").ProcessNext(ctx); err != nil || !processed {
			t.Fatalf("consumer ProcessNext() with unavailable evidence = (%t, %v)", processed, err)
		}
		var verifierID string
		if err := pool.QueryRow(ctx, `SELECT verification_job_id::text FROM agent_turn_corroborations WHERE agent_turn_id = $1 AND execution_epoch = $2`,
			lease.ID, lease.ExecutionEpoch).Scan(&verifierID); err != nil {
			t.Fatalf("read corroboration hand-off: %v", err)
		}
		assertLiveResultCorroborating(t, pool, ctx, lease, published.ResultJobID, verifierID)

		fixture := agentFixture{workflowID: lease.JobLease.WorkflowID, attemptID: lease.WorkflowAttemptID}
		application := applyIncompatibleDefinitionEdit(t, database, pool, ctx, fixture, number)
		assertCorroborationRetiredByDefinitionHandoff(t, database, pool, ctx, application, fixture.workflowID, lease, published)
	})

	t.Run("recovered result handed to corroboration", func(t *testing.T) {
		databases, pool := openPhaseFiveStores(t, 1)
		database := databases[0]
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		const number = 1982
		recovered := recoverCompletedReviewRequestThroughResult(t, database, pool, ctx, number)
		drainLiveResultConsumer(t, newLiveResultConsumer(t, database, &liveResultReconciler{}, "recovered-corroborating-before-definition"),
			pool, ctx, recovered.published.ResultJobID)
		assertRecoveredResultCorroborating(t, pool, ctx, recovered.lease, recovered.published)

		application := applyIncompatibleDefinitionEdit(t, database, pool, ctx, recovered.fixture, number)
		assertCorroborationRetiredByDefinitionHandoff(t, database, pool, ctx, application, recovered.fixture.workflowID, recovered.lease, recovered.published)
	})
}

func assertCorroborationRetiredByDefinitionHandoff(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, application store.WorkflowApplication, workflowID string, lease store.AgentTurnLease, published store.AgentTurnResult) {
	t.Helper()
	var state, reason, turnStatus, corroborationState, verifierStatus string
	var active, recoveryOpen bool
	var settlements, successors, failures, handoffs int
	if err := pool.QueryRow(ctx, `
SELECT workflow.status, COALESCE(workflow.human_handoff_reason, ''),
       turn.status, turn.active, turn.recovery_started_at IS NOT NULL AND turn.recovery_settled_at IS NULL,
       checkpoint.state, verifier.status,
       (SELECT count(*) FROM agent_turn_settlements WHERE agent_turn_id = turn.id),
       (SELECT count(*) FROM jobs WHERE workflow_id = workflow.id AND kind = 'PREPARE_AGENT_TURN'
            AND status IN ('AVAILABLE', 'LEASED')),
       (SELECT COALESCE(sum(infrastructure_failures), 0) FROM workflow_attempts WHERE workflow_id = workflow.id),
       (SELECT count(*) FROM jobs WHERE workflow_id = workflow.id AND kind = 'PUBLISH_HUMAN_HANDOFF')
FROM agent_turns AS turn
JOIN workflows AS workflow ON workflow.id = turn.workflow_id
JOIN agent_turn_corroborations AS checkpoint ON checkpoint.agent_turn_id = turn.id AND checkpoint.execution_epoch = turn.execution_epoch
JOIN jobs AS verifier ON verifier.id = checkpoint.verification_job_id
WHERE turn.id = $1 AND turn.execution_epoch = $2 AND workflow.id = $3`, lease.ID, lease.ExecutionEpoch, workflowID).Scan(
		&state, &reason, &turnStatus, &active, &recoveryOpen, &corroborationState, &verifierStatus,
		&settlements, &successors, &failures, &handoffs); err != nil {
		t.Fatal(err)
	}
	if application.State != workflow.StateNeedsHuman || state != string(workflow.StateNeedsHuman) ||
		reason != string(workflow.ReasonWorkflowDefinitionIncompatible) || handoffs != 1 {
		t.Errorf("definition-incompatible handoff during corroboration = application %#v, Workflow %s reason %q, %d Human Handoff Jobs; want NEEDS_HUMAN %s with one Human Handoff",
			application, state, reason, handoffs, workflow.ReasonWorkflowDefinitionIncompatible)
	}
	if corroborationState == "PENDING" || verifierStatus == string(store.JobAvailable) || verifierStatus == string(store.JobLeased) {
		t.Errorf("corroboration after the definition handoff = %s with verifier %s, want the verification retired", corroborationState, verifierStatus)
	}
	if turnStatus != string(store.AgentTurnInterrupted) || active || recoveryOpen {
		t.Errorf("corroborating Turn after the definition handoff = %s active %t recovery open %t, want INTERRUPTED, inactive, no open recovery barrier",
			turnStatus, active, recoveryOpen)
	}
	if settlements != 0 || successors != 0 || failures != 0 {
		t.Errorf("definition handoff during corroboration reduced the result: %d settlements, %d successors, infrastructure budget %d",
			settlements, successors, failures)
	}
	if stored, err := database.GetAgentTurnResult(ctx, lease.ID, lease.ExecutionEpoch); err != nil || stored.ResultJobID != published.ResultJobID {
		t.Errorf("checkpoint after the definition handoff = (%#v, %v), want it kept", stored, err)
	}
}
