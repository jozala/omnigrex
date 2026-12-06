//go:build integration

package store_test

// Boundary scenarios for recovery publication through the result protocol
// (phase-one plan sections 6.5, 7.3 to 7.6 and 9; delivery slice S7). They
// extend the live result protocol of decision 0074 and S6 to already-fenced
// recovery. The store API is the S6 API plus the existing recovery
// acknowledgments, whose names and signatures are kept; the assumed contract
// is:
//
//	// The final recovery barrier acknowledgment - the stop acknowledgment, the
//	// mutation-reconciliation completion, or the mutation-reconciliation
//	// exhaustion acknowledgment, whichever closes the last barrier - publishes
//	// one immutable technical result for the recovered Turn/epoch on the Turn's
//	// registered route (LegacyAgentTurnResultRoute) and one result-ready job
//	// (ConsumeAgentTurnResultJobKind in AgentTurnResultQueue) in the same
//	// transaction. It applies no business reduction: no settlement, successor,
//	// infrastructure-budget charge, Human Handoff, corroboration, or Workflow
//	// revision. The Turn stays inactive with its recovery barrier pending
//	// (recovery_settled_at NULL) until the result is consumed or transferred.
//	func (*Store) AcknowledgeRecoveredRuntimeStopped(context.Context, JobLease) (AgentTurnRecovery, error)
//	func (*Store) CompleteAgentTurnMutationReconciliation(context.Context, JobLease) (AgentTurnRecovery, error)
//	// Exhaustion records the technical failure fact (unknowable mutations
//	// FAILED) and publishes; the legacy consumer keeps the Human Handoff policy.
//	func (*Store) AcknowledgeAgentTurnMutationReconciliationFailure(context.Context, JobLease, error, time.Duration) (AgentTurnMutationReconciliationAcknowledgement, error)
//
//	// The recovered checkpoint is read with the S6 accessor.
//	func (*Store) GetAgentTurnResult(ctx context.Context, turnID string, epoch int64) (AgentTurnResult, error)
//
// The legacy result consumer (agentturn.ResultConsumer, unchanged API)
// delivers a recovered result under its own job lease and applies the legacy
// recovery mapping from durable evidence, not a fresh business reading: an
// INFRASTRUCTURE_RETRY or budget-exhausted infrastructure reduction recorded
// as a RECOVERY settlement that keeps the original execution provenance and
// the acknowledging recovery job, and is bound to the result-ready job
// (agent_turn_settlements.result_job_id); a Human Handoff for mutation
// exhaustion; a corroboration hand-off bound to the result-ready job
// (agent_turn_corroborations.result_job_id) for an eligible recorded terminal
// intent; and closure-cancelled retirement while Issue closure owns the Turn.
//
// A definition-incompatible Human Handoff that finds a pending live result
// retires that result the way closure does (sections 7.4 and 7.5: control
// transfer racing consumption is decided by the locked current state): the
// event applies, the Turn becomes INTERRUPTED and inactive, delivery is no
// longer pending, the checkpoint is kept, and nothing is reduced.

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/agentturn"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/workflow"
)

// TestRecoveryStopAcknowledgmentPublishesRecoveredResult covers an expired
// execution without mutations: the stop acknowledgment closes the last
// barrier, publishes one recovered result and result-ready job without any
// reduction, and the legacy consumer applies the recovery policy exactly once.
// A lost acknowledgment replays without a second checkpoint, job, or recovery,
// and a late stop-failure acknowledgment neither reopens the barrier nor
// schedules a safety Human Handoff.
func TestRecoveryStopAcknowledgmentPublishesRecoveredResult(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 2)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	fixture, lease, _ := fenceExpiredDeveloperTurn(t, database, pool, ctx, 1801, false, false)
	before := readRecoveryReductionFootprint(t, pool, ctx, fixture.workflowID)
	stop := claimRecoveryJob(t, database, ctx, store.StopStaleRuntimeJobKind, "publishing-stop")
	if _, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, stop); err != nil {
		t.Fatalf("AcknowledgeRecoveredRuntimeStopped() error = %v", err)
	}
	published := assertRecoveredResultPending(t, database, pool, ctx, lease, before)

	// The acknowledgment's response is lost: the stop worker replays it, and
	// may then report a failure for the same lease; a restarted process scans
	// for expired executions. None of them duplicates or reopens anything.
	if _, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, stop); err != nil &&
		!errors.Is(err, store.ErrAgentTurnRecoveryFenceLost) && !errors.Is(err, store.ErrJobLeaseLost) {
		t.Fatalf("replayed AcknowledgeRecoveredRuntimeStopped() error = %v, want success or a stale fence", err)
	}
	if _, err := database.AcknowledgeRecoveredRuntimeStopFailure(ctx, stop, errors.New("response lost"), 0); err != nil &&
		!errors.Is(err, store.ErrAgentTurnRecoveryFenceLost) && !errors.Is(err, store.ErrJobLeaseLost) {
		t.Fatalf("late AcknowledgeRecoveredRuntimeStopFailure() error = %v, want success or a stale fence", err)
	}
	if _, err := database.RecoverExpiredAgentTurn(ctx, lease.ID, lease.ExecutionEpoch); err != nil {
		t.Fatalf("RecoverExpiredAgentTurn() replay after publication error = %v", err)
	}
	if recovery, found, err := databases[1].ClaimAndRecoverExpiredAgentTurn(ctx); err != nil || found {
		t.Fatalf("startup recovery after publication = (%#v, %t, %v), want nothing to recover", recovery, found, err)
	}
	replayed := assertRecoveredResultPending(t, database, pool, ctx, lease, before)
	if replayed.ResultJobID != published.ResultJobID || replayed.Digest != published.Digest {
		t.Fatalf("replayed recovered result = %#v, want the original checkpoint %#v", replayed, published)
	}
	assertRecoveryStopJobSucceededOnce(t, pool, ctx, lease)

	consumer := newLiveResultConsumer(t, databases[1], &liveResultReconciler{}, "recovered-result-consumer")
	drainLiveResultConsumer(t, consumer, pool, ctx, published.ResultJobID)
	assertRecoveredResultConsumed(t, pool, ctx, lease, published, stop, workflow.ReasonInfrastructureRetry, 1, recoveredInterruptionDiagnostic)
	if processed, err := consumer.ProcessNext(ctx); err != nil || processed {
		t.Fatalf("consumer ProcessNext() after recovered consumption = (%t, %v), want idle", processed, err)
	}
}

// TestRecoveredOOMResultKeepsRuntimeEvidence covers a controlled recovery
// whose stop worker confirmed an OOM kill: the published result carries the
// evidence through consumption, which keeps the normal single retry.
func TestRecoveredOOMResultKeepsRuntimeEvidence(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	fixture, lease, _ := prepareOpenSettlementTurn(t, database, pool, ctx, 1802, workflow.RoleDeveloper, "")
	if err := database.CloseMutationAdmission(ctx, lease); err != nil {
		t.Fatal(err)
	}
	if _, err := database.BeginAgentTurnRecovery(ctx, lease); err != nil {
		t.Fatal(err)
	}
	before := readRecoveryReductionFootprint(t, pool, ctx, fixture.workflowID)
	stop := claimRecoveryJob(t, database, ctx, store.StopStaleRuntimeJobKind, "oom-stop")
	if err := database.RecordRecoveredRuntimeOOM(ctx, stop, "container-1802", 137); err != nil {
		t.Fatal(err)
	}
	if _, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, stop); err != nil {
		t.Fatalf("AcknowledgeRecoveredRuntimeStopped() error = %v", err)
	}
	published := assertRecoveredResultPending(t, database, pool, ctx, lease, before)
	drainLiveResultConsumer(t, newLiveResultConsumer(t, database, &liveResultReconciler{}, "oom-consumer"), pool, ctx, published.ResultJobID)
	assertRecoveredResultConsumed(t, pool, ctx, lease, published, stop, workflow.ReasonInfrastructureRetry, 1, turnexecution.RuntimeOOMDiagnostic)
}

// TestMutationReconciliationCompletionPublishesRecoveredResult covers a
// controlled recovery with an ambiguous mutation: the stop acknowledgment
// leaves the mutation barrier pending and publishes nothing; the
// reconciliation completion closes the last barrier and publishes; consumption
// applies the recovery policy under the reconciliation job's provenance.
func TestMutationReconciliationCompletionPublishesRecoveredResult(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	lease, mutation, _, stop, reconcile := beginControlledRecovery(t, database, pool, ctx, 1803,
		"recovered-comment", "comment_on_issue", json.RawMessage(`{"body":"ambiguous"}`))
	before := readRecoveryReductionFootprint(t, pool, ctx, lease.JobLease.WorkflowID)
	if _, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, stop); err != nil {
		t.Fatal(err)
	}
	if result, err := database.GetAgentTurnResult(ctx, lease.ID, lease.ExecutionEpoch); !errors.Is(err, store.ErrAgentTurnResultNotFound) {
		t.Fatalf("GetAgentTurnResult() with the mutation barrier pending = (%#v, %v), want ErrAgentTurnResultNotFound", result, err)
	}
	assertAgentTurnRecoveryUnsettled(t, pool, ctx, lease)
	if _, err := database.ReconcileRecoveredMutation(ctx, reconcile, mutation.ID, store.RecoveredMutationOutcome{
		State: store.MutationSucceeded, Result: json.RawMessage(`{"comment_id":1803}`),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := database.CompleteAgentTurnMutationReconciliation(ctx, reconcile); err != nil {
		t.Fatalf("CompleteAgentTurnMutationReconciliation() error = %v", err)
	}
	published := assertRecoveredResultPending(t, database, pool, ctx, lease, before)
	if _, err := database.CompleteAgentTurnMutationReconciliation(ctx, reconcile); err != nil &&
		!errors.Is(err, store.ErrAgentTurnRecoveryFenceLost) && !errors.Is(err, store.ErrJobLeaseLost) {
		t.Fatalf("replayed CompleteAgentTurnMutationReconciliation() error = %v, want success or a stale fence", err)
	}
	if replayed := assertRecoveredResultPending(t, database, pool, ctx, lease, before); replayed.ResultJobID != published.ResultJobID {
		t.Fatalf("replayed reconciliation completion published %s, want %s", replayed.ResultJobID, published.ResultJobID)
	}
	drainLiveResultConsumer(t, newLiveResultConsumer(t, database, &liveResultReconciler{}, "reconciled-consumer"), pool, ctx, published.ResultJobID)
	assertRecoveredResultConsumed(t, pool, ctx, lease, published, reconcile, workflow.ReasonInfrastructureRetry, 1, recoveredInterruptionDiagnostic)
}

// TestMutationReconciliationExhaustionPublishesFailureFact covers the final
// failed reconciliation attempt: it records the unknowable mutation FAILED as
// a technical fact and publishes, but neither reduces the exhaustion nor
// schedules a Human Handoff. The legacy consumer keeps that policy and hands
// off exactly once, without a retry or an infrastructure-budget charge.
func TestMutationReconciliationExhaustionPublishesFailureFact(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 2)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	fixture, lease, mutation := fenceExpiredDeveloperTurn(t, database, pool, ctx, 1804, true, true)
	before := readRecoveryReductionFootprint(t, pool, ctx, fixture.workflowID)
	exhaustMutationReconciliation(t, database, ctx)
	var mutationState string
	if err := pool.QueryRow(ctx, `SELECT state FROM tool_invocations WHERE id = $1`, mutation.ID).Scan(&mutationState); err != nil {
		t.Fatal(err)
	}
	if mutationState != string(store.MutationFailed) {
		t.Fatalf("exhausted mutation = %s, want the FAILED technical fact", mutationState)
	}
	published := assertRecoveredResultPending(t, database, pool, ctx, lease, before)

	consumer := newLiveResultConsumer(t, databases[1], &liveResultReconciler{}, "exhaustion-consumer")
	drainLiveResultConsumer(t, consumer, pool, ctx, published.ResultJobID)
	drainLiveResultConsumer(t, consumer, pool, ctx, published.ResultJobID)
	assertRecoveredHandoffConsumed(t, pool, ctx, lease, published, workflow.ReasonAgentTurnMutationReconciliationExhausted,
		"MUTATION_RECONCILIATION_HANDOFF_APPLIED")
}

// TestRecoveredTerminalIntentHandsOffToCorroborationThroughResult covers a
// Turn whose prompt completed after a successful request_review before its
// execution lease expired. Recovery publishes instead of beginning
// corroboration; the consumer's corroboration hand-off is the delivery
// receipt and is bound to the result-ready job; the verifier then settles the
// original Turn under its own job authority.
func TestRecoveredTerminalIntentHandsOffToCorroborationThroughResult(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	const number = 1805
	recovered := recoverCompletedReviewRequestThroughResult(t, database, pool, ctx, number)
	drainLiveResultConsumer(t, newLiveResultConsumer(t, database, &liveResultReconciler{}, "corroborating-recovery-consumer"),
		pool, ctx, recovered.published.ResultJobID)
	assertRecoveredResultCorroborating(t, pool, ctx, recovered.lease, recovered.published)

	worker, api := newRecoveredCorroborationWorker(t, database, pool, recovered, "verify-recovered-result")
	if processed, err := worker.ProcessOne(ctx); err != nil || !processed || api.calls != 1 {
		t.Fatalf("verify recovered result = processed %t, error %v, fresh reads %d", processed, err, api.calls)
	}
	var workflowStatus, continuation string
	var settlements int
	if err := pool.QueryRow(ctx, `
SELECT workflow.status, turn.recovery_continuation,
       (SELECT count(*) FROM agent_turn_settlements WHERE agent_turn_id = turn.id)
FROM agent_turns AS turn JOIN workflows AS workflow ON workflow.id = turn.workflow_id
WHERE turn.id = $1`, recovered.lease.ID).Scan(&workflowStatus, &continuation, &settlements); err != nil {
		t.Fatal(err)
	}
	if workflowStatus != string(workflow.StateReviewing) || continuation != "TERMINAL_CORROBORATION_APPLIED" || settlements != 1 {
		t.Fatalf("verified recovered result = Workflow %s, continuation %s, settlements %d", workflowStatus, continuation, settlements)
	}
}

// TestRecoveredCorroborationRevalidatesAfterHandoff covers revalidation of a
// recovered terminal intent: after the corroboration bound to the recovered
// result exhausts into a Human Handoff, a human trigger revalidates it once,
// the corroboration stays bound to the same result-ready job, and the
// consumed result is never delivered again.
func TestRecoveredCorroborationRevalidatesAfterHandoff(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	const number = 1806
	recovered := recoverCompletedReviewRequestThroughResult(t, database, pool, ctx, number)
	consumer := newLiveResultConsumer(t, database, &liveResultReconciler{}, "revalidation-recovery-consumer")
	drainLiveResultConsumer(t, consumer, pool, ctx, recovered.published.ResultJobID)
	assertRecoveredResultCorroborating(t, pool, ctx, recovered.lease, recovered.published)

	verifier, err := database.ClaimJobKind(ctx, store.AgentTurnRecoveryQueue, store.VerifyTerminalIntentJobKind, "exhausting-verifier", time.Minute)
	if err != nil || verifier == nil {
		t.Fatalf("claim recovered verifier = (%#v, %v)", verifier, err)
	}
	handoff, err := database.CompleteTerminalCorroborationHandoff(ctx, *verifier,
		workflow.ReasonTerminalCorroborationExhausted, "transient_transport")
	if err != nil || handoff.State != workflow.StateNeedsHuman || handoff.SuccessorJobID != "" {
		t.Fatalf("recovered corroboration handoff = (%#v, %v)", handoff, err)
	}
	revalidationAttemptID := fmt.Sprintf("96000000-0000-4000-8000-%012d", number*10+2)
	application := applyRecoveredRevalidationTrigger(t, database, ctx, number, fmt.Sprintf("96000000-0000-4000-8000-%012d", number*10+1), revalidationAttemptID)
	if application.State != workflow.StateDeveloping {
		t.Fatalf("human trigger after recovered handoff = %#v, want DEVELOPING with revalidation", application)
	}
	worker, _ := newRecoveredCorroborationWorker(t, database, pool, recovered, "revalidate-recovered-result")
	if processed, err := worker.ProcessOne(ctx); err != nil || !processed {
		t.Fatalf("revalidate recovered terminal intent = (%t, %v)", processed, err)
	}
	var state, corroborationResultJobID string
	var revalidations, reviewerPreparations, resultJobs int
	if err := pool.QueryRow(ctx, `
SELECT workflow.status, COALESCE(checkpoint.result_job_id::text, ''),
       (SELECT count(*) FROM workflow_internal_events WHERE workflow_id = workflow.id
           AND kind = 'TERMINAL_INTENT_REVALIDATED' AND applied_at IS NOT NULL),
       (SELECT count(*) FROM jobs WHERE workflow_attempt_id = $3 AND kind = 'PREPARE_AGENT_TURN'),
       (SELECT count(*) FROM jobs WHERE agent_turn_id = checkpoint.agent_turn_id AND kind = $4)
FROM workflows AS workflow
JOIN agent_turn_corroborations AS checkpoint ON checkpoint.workflow_id = workflow.id AND checkpoint.agent_turn_id = $2
WHERE workflow.id = $1`, recovered.fixture.workflowID, recovered.lease.ID, revalidationAttemptID,
		store.ConsumeAgentTurnResultJobKind).Scan(&state, &corroborationResultJobID, &revalidations, &reviewerPreparations, &resultJobs); err != nil {
		t.Fatal(err)
	}
	if state != string(workflow.StateReviewing) || corroborationResultJobID != recovered.published.ResultJobID ||
		revalidations != 1 || reviewerPreparations != 1 || resultJobs != 1 {
		t.Fatalf("recovered revalidation = Workflow %s, corroboration result Job %q (want %s), revalidations %d, Reviewer preparations %d, result Jobs %d",
			state, corroborationResultJobID, recovered.published.ResultJobID, revalidations, reviewerPreparations, resultJobs)
	}
	if processed, err := consumer.ProcessNext(ctx); err != nil || processed {
		t.Fatalf("consumer ProcessNext() after revalidation = (%t, %v), want idle", processed, err)
	}
}

// TestRecoveredResultDuplicateDeliveryAppliesOnce covers duplicate delivery of
// a recovered result: a delivery lease that expired before it applied, and
// two consumers racing for the reclaimed job. Only one consumption applies;
// the stale lease is refused and changes nothing.
func TestRecoveredResultDuplicateDeliveryAppliesOnce(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 2)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	fixture, lease, _ := fenceExpiredDeveloperTurn(t, databases[0], pool, ctx, 1807, false, false)
	before := readRecoveryReductionFootprint(t, pool, ctx, fixture.workflowID)
	stop := claimRecoveryJob(t, databases[0], ctx, store.StopStaleRuntimeJobKind, "duplicate-delivery-stop")
	if _, err := databases[0].AcknowledgeRecoveredRuntimeStopped(ctx, stop); err != nil {
		t.Fatal(err)
	}
	published := assertRecoveredResultPending(t, databases[0], pool, ctx, lease, before)
	stale := claimLiveResultDelivery(t, databases[0], ctx, "stale-recovered-delivery")
	expirePhaseNineJob(t, pool, ctx, stale)
	makeLiveResultDeliveryDue(t, pool, ctx, published.ResultJobID)

	results := make(chan phaseNineProcessResult, 2)
	start := make(chan struct{})
	for index, database := range databases {
		consumer := newLiveResultConsumer(t, database, &liveResultReconciler{}, fmt.Sprintf("racing-recovered-consumer-%d", index))
		go func() {
			<-start
			processed, err := consumer.ProcessNext(ctx)
			results <- phaseNineProcessResult{processed: processed, err: err}
		}()
	}
	close(start)
	for range databases {
		if result := receivePhaseNine(t, ctx, results, "racing recovered consumer"); result.err != nil {
			t.Fatalf("racing recovered consumer ProcessNext() error = %v", result.err)
		}
	}
	drainLiveResultConsumer(t, newLiveResultConsumer(t, databases[1], &liveResultReconciler{}, "recovered-drain"), pool, ctx, published.ResultJobID)
	if _, err := databases[0].ConsumeAgentTurnResult(ctx, stale, failedSettlementObservation("runtime transport failed")); err == nil {
		t.Fatal("ConsumeAgentTurnResult() under an expired recovered delivery lease succeeded")
	}
	assertRecoveredResultConsumed(t, pool, ctx, lease, published, stop, workflow.ReasonInfrastructureRetry, 1, recoveredInterruptionDiagnostic)
}

// TestClosureRetiresRecoveredResultWithoutReduction preserves S1b semantics
// around recovery publication. Closure owns the Workflow either before the
// final barrier acknowledgment (CLOSING, or CLOSED in the old order) or after
// the recovered result was published. In every order the recovery is retired
// as closure-cancelled with its stop proof, the checkpoint (when one was
// published) is kept and no longer pending, no business reduction happens,
// and closure settlement completes.
func TestClosureRetiresRecoveredResultWithoutReduction(t *testing.T) {
	for _, test := range []struct {
		name               string
		number             int
		closeBeforeAck     bool
		oldOrder           bool
		unresolvedMutation bool
	}{
		{name: "closing before stop acknowledgment", number: 1811, closeBeforeAck: true},
		{name: "closed in old order before stop acknowledgment", number: 1812, closeBeforeAck: true, oldOrder: true},
		{name: "closing before reconciliation completion", number: 1813, closeBeforeAck: true, unresolvedMutation: true},
		{name: "closing after stop publication", number: 1814},
		{name: "closing after reconciliation publication", number: 1815, unresolvedMutation: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			databases, pool := openPhaseFiveStores(t, 1)
			database := databases[0]
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			fixture, lease, mutation := fenceExpiredDeveloperTurn(t, database, pool, ctx, test.number, test.unresolvedMutation, false)
			closeWorkflow := func() {
				closeWorkflowDuringRecovery(t, database, pool, ctx, test.number, time.Time{}, time.Now().UTC().Add(24*time.Hour))
				if test.oldOrder {
					settleClosureInOldOrder(t, database, pool, ctx, lease)
				}
			}
			var before recoveryReductionFootprint
			if test.closeBeforeAck {
				closeWorkflow()
				before = readRecoveryReductionFootprint(t, pool, ctx, fixture.workflowID)
				acknowledgeClosureRecoveryBarriers(t, database, pool, ctx, lease, mutation, test.unresolvedMutation, false, nil)
			} else {
				beforeAck := readRecoveryReductionFootprint(t, pool, ctx, fixture.workflowID)
				acknowledgeClosureRecoveryBarriers(t, database, pool, ctx, lease, mutation, test.unresolvedMutation, false, nil)
				assertRecoveredResultPending(t, database, pool, ctx, lease, beforeAck)
				closeWorkflow()
				before = readRecoveryReductionFootprint(t, pool, ctx, fixture.workflowID)
			}

			consumer := newLiveResultConsumer(t, database, &liveResultReconciler{}, "closure-recovered-consumer")
			if processed, err := consumer.ProcessNext(ctx); err != nil {
				t.Logf("consumer ProcessNext() under closure = (%t, %v)", processed, err)
			}
			if !test.oldOrder {
				completeClosureWithPendingLiveResult(t, database, pool, ctx, fixture.workflowID)
				before = readRecoveryReductionFootprint(t, pool, ctx, fixture.workflowID)
			}
			if processed, err := consumer.ProcessNext(ctx); err != nil || processed {
				t.Fatalf("consumer ProcessNext() after closure retirement = (%t, %v), want idle", processed, err)
			}
			assertRecoveryRetiredWithoutReduction(t, database, pool, ctx, lease, before)
			assertRecoveredResultRetired(t, database, pool, ctx, lease, !test.closeBeforeAck)
		})
	}
}

// TestDefinitionHandoffRecoveryPublishesThroughResult covers recovery begun
// by a definition-incompatible Human Handoff of a leased runtime: the event
// already applied the handoff, and the stop acknowledgment keeps that
// continuation through publication. The consumer finalizes the Turn without a
// second Human Handoff, a successor, or an infrastructure-budget charge.
func TestDefinitionHandoffRecoveryPublishesThroughResult(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	const number = 1821
	fixture, lease, _ := prepareOpenSettlementTurn(t, database, pool, ctx, number, workflow.RoleDeveloper, "")
	application := applyIncompatibleDefinitionEdit(t, database, pool, ctx, fixture, number)
	if application.State != workflow.StateNeedsHuman {
		t.Fatalf("incompatible definition edit = %#v, want NEEDS_HUMAN", application)
	}
	before := readRecoveryReductionFootprint(t, pool, ctx, fixture.workflowID)
	if before.HandoffJobs != 1 {
		t.Fatalf("definition-incompatible handoff scheduled %d Human Handoff Jobs, want 1", before.HandoffJobs)
	}
	stop := claimRecoveryJob(t, database, ctx, store.StopStaleRuntimeJobKind, "definition-stop")
	if _, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, stop); err != nil {
		t.Fatalf("AcknowledgeRecoveredRuntimeStopped() error = %v", err)
	}
	published := assertRecoveredResultPending(t, database, pool, ctx, lease, before)
	consumer := newLiveResultConsumer(t, database, &liveResultReconciler{}, "definition-consumer")
	drainLiveResultConsumer(t, consumer, pool, ctx, published.ResultJobID)
	assertRecoveredHandoffConsumed(t, pool, ctx, lease, published, workflow.ReasonWorkflowDefinitionIncompatible,
		"WORKFLOW_DEFINITION_HANDOFF_APPLIED")
}

// TestDefinitionIncompatibleHandoffRetiresPendingLiveResult covers a
// definition-incompatible Human Handoff that finds a published live result
// still pending. The event applies instead of losing the fence, and it
// retires the pending result the way closure does: the Turn is interrupted
// and inactive, delivery is no longer pending, the checkpoint is kept, and no
// settlement, successor, recovery, or budget charge is created.
func TestDefinitionIncompatibleHandoffRetiresPendingLiveResult(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	const number = 1822
	fixture, lease := prepareLiveResultTurn(t, database, pool, ctx, number)
	published := publishLiveResult(t, database, ctx, lease, failedLiveTechnicalResult("runtime transport failed"))
	application := applyIncompatibleDefinitionEdit(t, database, pool, ctx, fixture, number)
	var reason string
	if err := pool.QueryRow(ctx, `SELECT COALESCE(human_handoff_reason, '') FROM workflows WHERE id = $1`, fixture.workflowID).Scan(&reason); err != nil {
		t.Fatal(err)
	}
	if application.State != workflow.StateNeedsHuman || reason != string(workflow.ReasonWorkflowDefinitionIncompatible) {
		t.Fatalf("incompatible definition with a pending live result = %#v, handoff reason %q", application, reason)
	}
	footprint := readLiveResultFootprint(t, pool, ctx, lease, published.ResultJobID)
	if footprint.TurnActive || !footprint.TurnCompleted || footprint.TurnOwned || footprint.TurnStatus != string(store.AgentTurnInterrupted) ||
		footprint.ResultJobStatus == string(store.JobAvailable) || footprint.ResultJobStatus == string(store.JobLeased) ||
		footprint.Settlements != 0 || footprint.Successors != 0 || footprint.InfrastructureFailures != 0 ||
		footprint.RecoveryJobs != 0 || footprint.HandoffJobs != 1 {
		t.Fatalf("definition handoff did not retire the pending live result: %+v", footprint)
	}
	if stored, err := database.GetAgentTurnResult(ctx, lease.ID, lease.ExecutionEpoch); err != nil || stored.ResultJobID != published.ResultJobID {
		t.Fatalf("checkpoint after definition handoff = (%#v, %v)", stored, err)
	}
	reconciler := &liveResultReconciler{}
	if processed, err := newLiveResultConsumer(t, database, reconciler, "definition-live-consumer").ProcessNext(ctx); err != nil || processed {
		t.Fatalf("consumer ProcessNext() after definition handoff = (%t, %v), want idle", processed, err)
	}
	if calls, _ := reconciler.snapshot(); calls != 0 {
		t.Fatalf("consumer reconciled a retired live result %d times", calls)
	}
}

// recoveredInterruptionDiagnostic is the legacy recovery mapping's terminal
// diagnostic for an interrupted execution without runtime OOM evidence.
const recoveredInterruptionDiagnostic = "Agent Turn execution was interrupted during recovery"

// assertRecoveredResultPending requires the recovered pending-result shape:
// one checkpoint on the legacy route and one available result-ready job for
// the Turn/epoch; the Turn inactive and stopped with its recovery barrier
// pending, no pending recovery Job, no corroboration or settlement; and the
// Workflow reduction footprint unchanged since before the acknowledgment.
func assertRecoveredResultPending(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, lease store.AgentTurnLease, before recoveryReductionFootprint) store.AgentTurnResult {
	t.Helper()
	published, err := database.GetAgentTurnResult(ctx, lease.ID, lease.ExecutionEpoch)
	if err != nil {
		t.Fatalf("GetAgentTurnResult() after the final recovery acknowledgment error = %v, want a published recovered result", err)
	}
	if published.AgentTurnID != lease.ID || published.ExecutionEpoch != lease.ExecutionEpoch ||
		published.WorkflowID != lease.JobLease.WorkflowID || published.Route != store.LegacyAgentTurnResultRoute ||
		published.ResultJobID == "" || published.Digest == "" {
		t.Fatalf("recovered result = %#v", published)
	}
	var jobStatus, jobQueue, turnStatus string
	var resultJobs, pendingRecoveryJobs, corroborations, settlements int
	var active, stopped, settled bool
	if err := pool.QueryRow(ctx, `
SELECT result.status, result.queue,
       (SELECT count(*) FROM jobs WHERE agent_turn_id = turn.id AND execution_epoch = turn.execution_epoch AND kind = $4),
       turn.status, turn.active, turn.runtime_stopped_at IS NOT NULL, turn.recovery_settled_at IS NOT NULL,
       (SELECT count(*) FROM jobs WHERE agent_turn_id = turn.id AND execution_epoch = turn.execution_epoch
            AND queue = $5 AND status IN ('AVAILABLE', 'LEASED')),
       (SELECT count(*) FROM agent_turn_corroborations WHERE agent_turn_id = turn.id),
       (SELECT count(*) FROM agent_turn_settlements WHERE agent_turn_id = turn.id)
FROM agent_turns AS turn JOIN jobs AS result ON result.id = $3
WHERE turn.id = $1 AND turn.execution_epoch = $2`, lease.ID, lease.ExecutionEpoch, published.ResultJobID,
		store.ConsumeAgentTurnResultJobKind, store.AgentTurnRecoveryQueue).Scan(
		&jobStatus, &jobQueue, &resultJobs, &turnStatus, &active, &stopped, &settled,
		&pendingRecoveryJobs, &corroborations, &settlements); err != nil {
		t.Fatalf("read recovered pending result: %v", err)
	}
	if jobStatus != string(store.JobAvailable) || jobQueue != store.AgentTurnResultQueue || resultJobs != 1 ||
		active || !stopped || settled || turnStatus == string(store.AgentTurnCorroborating) ||
		pendingRecoveryJobs != 0 || corroborations != 0 || settlements != 0 {
		t.Fatalf("recovered pending result: result Job %s in %s (%d), Turn %s active %t stopped %t recovery settled %t, pending recovery Jobs %d, corroborations %d, settlements %d",
			jobStatus, jobQueue, resultJobs, turnStatus, active, stopped, settled, pendingRecoveryJobs, corroborations, settlements)
	}
	if after := readRecoveryReductionFootprint(t, pool, ctx, lease.JobLease.WorkflowID); after != before {
		t.Fatalf("recovery acknowledgment reduced business state inline:\n before %+v\n after  %+v", before, after)
	}
	return published
}

// assertRecoveryStopJobSucceededOnce requires the Turn's single stop barrier
// to stay acknowledged and no safety Human Handoff to be scheduled for it.
func assertRecoveryStopJobSucceededOnce(t *testing.T, pool *pgxpool.Pool, ctx context.Context, lease store.AgentTurnLease) {
	t.Helper()
	var stops, succeeded, safetyHandoffs int
	if err := pool.QueryRow(ctx, `
SELECT count(*), count(*) FILTER (WHERE status = 'SUCCEEDED'),
       (SELECT count(*) FROM jobs WHERE workflow_id = $3 AND kind = 'PUBLISH_HUMAN_HANDOFF')
FROM jobs WHERE agent_turn_id = $1 AND execution_epoch = $2 AND kind = $4`,
		lease.ID, lease.ExecutionEpoch, lease.JobLease.WorkflowID, store.StopStaleRuntimeJobKind).Scan(&stops, &succeeded, &safetyHandoffs); err != nil {
		t.Fatal(err)
	}
	if stops != 1 || succeeded != 1 || safetyHandoffs != 0 {
		t.Fatalf("stop barrier after replay = %d Jobs (%d succeeded), %d Human Handoffs", stops, succeeded, safetyHandoffs)
	}
}

// assertRecoveredResultConsumed requires the legacy recovery mapping applied
// exactly once under the result-ready job: the delivery acknowledged; one
// RECOVERY settlement keeping the original execution provenance and the
// acknowledging recovery job and bound to the result-ready job; the
// interrupted terminal status and diagnostic; one budget charge; the
// expected successors; and the recovery barrier settled onto that settlement.
func assertRecoveredResultConsumed(t *testing.T, pool *pgxpool.Pool, ctx context.Context, lease store.AgentTurnLease, published store.AgentTurnResult, authority store.JobLease, reason workflow.Reason, successors int, diagnostic string) {
	t.Helper()
	wantOwnerHash := sha256.Sum256([]byte(lease.OwnerToken))
	var resultStatus, settlementAuthority, resultJobID, executionJobID, ownerID, recoveryJobID, recoveryJobKind string
	var terminalStatus, storedReason, terminalError, continuation, recoverySettlementID, settlementID string
	var ownerHash []byte
	var recoveryAttempt, settlements, failures, preparations int
	var recoverySettled bool
	if err := pool.QueryRow(ctx, `
SELECT result.status, settlement.id::text, settlement.authority, COALESCE(settlement.result_job_id::text, ''),
       settlement.execution_job_id::text, settlement.owner_id, settlement.owner_token_sha256,
       COALESCE(settlement.recovery_job_id::text, ''), COALESCE(settlement.recovery_job_kind, ''),
       COALESCE(settlement.recovery_job_attempt_number, 0), settlement.terminal_turn_status, settlement.reason,
       settlement.terminal_last_error,
       (SELECT count(*) FROM agent_turn_settlements WHERE agent_turn_id = turn.id),
       attempt.infrastructure_failures,
       (SELECT count(*) FROM jobs WHERE agent_turn_settlement_id = settlement.id AND kind = 'PREPARE_AGENT_TURN'),
       turn.recovery_settled_at IS NOT NULL, COALESCE(turn.recovery_continuation, ''),
       COALESCE(turn.recovery_settlement_id::text, '')
FROM agent_turns AS turn
JOIN agent_turn_settlements AS settlement ON settlement.agent_turn_id = turn.id AND settlement.execution_epoch = turn.execution_epoch
JOIN workflow_attempts AS attempt ON attempt.id = turn.workflow_attempt_id
JOIN jobs AS result ON result.id = $3
WHERE turn.id = $1 AND turn.execution_epoch = $2`, lease.ID, lease.ExecutionEpoch, published.ResultJobID).Scan(
		&resultStatus, &settlementID, &settlementAuthority, &resultJobID, &executionJobID, &ownerID, &ownerHash,
		&recoveryJobID, &recoveryJobKind, &recoveryAttempt, &terminalStatus, &storedReason, &terminalError,
		&settlements, &failures, &preparations, &recoverySettled, &continuation, &recoverySettlementID); err != nil {
		t.Fatalf("read recovered result consumption: %v", err)
	}
	if resultStatus != string(store.JobSucceeded) || settlements != 1 || resultJobID != published.ResultJobID ||
		settlementAuthority != string(store.AgentTurnSettlementRecovery) {
		t.Errorf("recovered delivery = result Job %s, %d settlements, settlement %s bound to result Job %q (want %s)",
			resultStatus, settlements, settlementAuthority, resultJobID, published.ResultJobID)
	}
	if executionJobID != lease.JobLease.ID || ownerID != lease.OwnerID || string(ownerHash) != string(wantOwnerHash[:]) ||
		recoveryJobID != authority.ID || recoveryJobKind != authority.Kind || recoveryAttempt != authority.Attempt {
		t.Errorf("recovered settlement provenance = execution %s owner %s, recovery %s/%s/%d; want %s/%s, %s/%s/%d",
			executionJobID, ownerID, recoveryJobID, recoveryJobKind, recoveryAttempt,
			lease.JobLease.ID, lease.OwnerID, authority.ID, authority.Kind, authority.Attempt)
	}
	if terminalStatus != string(store.AgentTurnInterrupted) || storedReason != string(reason) || terminalError != diagnostic ||
		failures != 1 || preparations != successors {
		t.Errorf("recovered legacy mapping = status %s reason %s diagnostic %q, budget %d, successors %d",
			terminalStatus, storedReason, terminalError, failures, preparations)
	}
	if !recoverySettled || continuation != "INFRASTRUCTURE_FAILURE_APPLIED" || recoverySettlementID != settlementID {
		t.Errorf("recovery barrier after consumption = settled %t, continuation %s, settlement %s (want %s)",
			recoverySettled, continuation, recoverySettlementID, settlementID)
	}
}

// assertRecoveredHandoffConsumed requires the consumer to apply a recovered
// Human Handoff exactly once: the delivery acknowledged, the Workflow handed
// off for the reason, one Human Handoff Job, no successor or budget charge,
// and the Turn interrupted with its recovery settled on the continuation.
func assertRecoveredHandoffConsumed(t *testing.T, pool *pgxpool.Pool, ctx context.Context, lease store.AgentTurnLease, published store.AgentTurnResult, reason workflow.Reason, continuation string) {
	t.Helper()
	var resultStatus, state, handoffReason, turnStatus, storedContinuation string
	var handoffs, preparations, failures int
	var active, settled bool
	if err := pool.QueryRow(ctx, `
SELECT result.status, workflow.status, COALESCE(workflow.human_handoff_reason, ''),
       (SELECT count(*) FROM jobs WHERE workflow_id = workflow.id AND kind = 'PUBLISH_HUMAN_HANDOFF'),
       (SELECT count(*) FROM jobs WHERE workflow_id = workflow.id AND kind = 'PREPARE_AGENT_TURN' AND status IN ('AVAILABLE', 'LEASED')),
       attempt.infrastructure_failures, turn.status, turn.active, turn.recovery_settled_at IS NOT NULL,
       COALESCE(turn.recovery_continuation, '')
FROM agent_turns AS turn
JOIN workflows AS workflow ON workflow.id = turn.workflow_id
JOIN workflow_attempts AS attempt ON attempt.id = turn.workflow_attempt_id
JOIN jobs AS result ON result.id = $3
WHERE turn.id = $1 AND turn.execution_epoch = $2`, lease.ID, lease.ExecutionEpoch, published.ResultJobID).Scan(
		&resultStatus, &state, &handoffReason, &handoffs, &preparations, &failures,
		&turnStatus, &active, &settled, &storedContinuation); err != nil {
		t.Fatalf("read recovered handoff consumption: %v", err)
	}
	if resultStatus != string(store.JobSucceeded) || state != string(workflow.StateNeedsHuman) || handoffReason != string(reason) ||
		handoffs != 1 || preparations != 0 || failures != 0 || turnStatus != string(store.AgentTurnInterrupted) || active ||
		!settled || storedContinuation != continuation {
		t.Fatalf("recovered handoff = result Job %s, Workflow %s/%s, %d Human Handoffs, %d successors, budget %d, Turn %s active %t settled %t continuation %s",
			resultStatus, state, handoffReason, handoffs, preparations, failures, turnStatus, active, settled, storedContinuation)
	}
}

// assertRecoveredResultCorroborating requires the recovered corroboration
// hand-off: delivery acknowledged by one pending corroboration bound to the
// result-ready job with an available verifier, the Turn CORROBORATING and
// excluded, and no settlement.
func assertRecoveredResultCorroborating(t *testing.T, pool *pgxpool.Pool, ctx context.Context, lease store.AgentTurnLease, published store.AgentTurnResult) {
	t.Helper()
	var resultStatus, corroborationResultJobID, state, verifierStatus, turnStatus, continuation string
	var corroborations, settlements int
	var active bool
	if err := pool.QueryRow(ctx, `
SELECT result.status, COALESCE(checkpoint.result_job_id::text, ''), checkpoint.state, verifier.status,
       (SELECT count(*) FROM agent_turn_corroborations WHERE agent_turn_id = turn.id),
       (SELECT count(*) FROM agent_turn_settlements WHERE agent_turn_id = turn.id),
       turn.status, turn.active, COALESCE(turn.recovery_continuation, '')
FROM agent_turns AS turn
JOIN agent_turn_corroborations AS checkpoint ON checkpoint.agent_turn_id = turn.id AND checkpoint.execution_epoch = turn.execution_epoch
JOIN jobs AS verifier ON verifier.id = checkpoint.verification_job_id
JOIN jobs AS result ON result.id = $3
WHERE turn.id = $1 AND turn.execution_epoch = $2`, lease.ID, lease.ExecutionEpoch, published.ResultJobID).Scan(
		&resultStatus, &corroborationResultJobID, &state, &verifierStatus, &corroborations, &settlements,
		&turnStatus, &active, &continuation); err != nil {
		t.Fatalf("read recovered corroboration hand-off: %v", err)
	}
	if resultStatus != string(store.JobSucceeded) || corroborationResultJobID != published.ResultJobID || state != "PENDING" ||
		verifierStatus != string(store.JobAvailable) || corroborations != 1 || settlements != 0 ||
		turnStatus != string(store.AgentTurnCorroborating) || !active || continuation != "TERMINAL_CORROBORATION_PENDING" {
		t.Fatalf("recovered corroboration hand-off = result Job %s, corroboration bound to %q (want %s) %s, verifier %s, %d corroborations, %d settlements, Turn %s active %t continuation %s",
			resultStatus, corroborationResultJobID, published.ResultJobID, state, verifierStatus, corroborations, settlements,
			turnStatus, active, continuation)
	}
}

// assertRecoveredResultRetired requires a published recovered result, when
// expected, to be kept as evidence and no longer pending delivery.
func assertRecoveredResultRetired(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, lease store.AgentTurnLease, wantPublished bool) {
	t.Helper()
	stored, err := database.GetAgentTurnResult(ctx, lease.ID, lease.ExecutionEpoch)
	if errors.Is(err, store.ErrAgentTurnResultNotFound) && !wantPublished {
		return
	}
	if err != nil {
		t.Fatalf("checkpoint after closure retirement = (%#v, %v)", stored, err)
	}
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM jobs WHERE id = $1`, stored.ResultJobID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status == string(store.JobAvailable) || status == string(store.JobLeased) {
		t.Fatalf("recovered result-ready Job after closure retirement = %s, want no pending delivery", status)
	}
}

// exhaustMutationReconciliation fails the pending reconciliation job until
// its attempt budget is exhausted.
func exhaustMutationReconciliation(t *testing.T, database *store.Store, ctx context.Context) {
	t.Helper()
	for attempt := 1; ; attempt++ {
		if attempt > 50 {
			t.Fatal("mutation reconciliation did not exhaust its attempt budget")
		}
		reconcile := claimRecoveryJob(t, database, ctx, store.ReconcileAgentTurnMutationsJobKind, fmt.Sprintf("exhausting-recovered-%d", attempt))
		acknowledgement, err := database.AcknowledgeAgentTurnMutationReconciliationFailure(ctx, reconcile, errors.New("GitHub search inconclusive"), 0)
		if err != nil {
			t.Fatalf("AcknowledgeAgentTurnMutationReconciliationFailure() attempt %d error = %v", attempt, err)
		}
		if !acknowledgement.RetryScheduled {
			return
		}
	}
}

// recoveredReviewRequest is an expired Developer Turn whose prompt completed
// after a successful request_review, recovered through publication.
type recoveredReviewRequest struct {
	fixture   agentFixture
	lease     store.AgentTurnLease
	proposal  *store.AgentTurnSettlementChangeProposal
	published store.AgentTurnResult
}

func recoverCompletedReviewRequestThroughResult(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, number int) recoveredReviewRequest {
	t.Helper()
	fixture, lease, proposal := prepareOpenSettlementTurn(t, database, pool, ctx, number, workflow.RoleDeveloper, "")
	mutation, err := database.ReserveMutation(ctx, lease, store.MutationSpec{
		OperationID: "recovered-ready", ToolName: "request_review",
		Request:         json.RawMessage(`{"operation_id":"recovered-ready","summary":"Ready"}`),
		ExternalService: "omnigrex", ExternalResourceID: fmt.Sprintf("%d:%s", number, proposal.HeadRef),
		ExpectedSHA: proposal.HeadSHA,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.StartMutation(ctx, lease, mutation.ID); err != nil {
		t.Fatal(err)
	}
	if err := database.CompleteMutation(ctx, lease, mutation.ID, json.RawMessage(fmt.Sprintf(
		`{"outcome":"REVIEW_REQUESTED","pull_request_id":%d,"pull_request_number":%d,"head_sha":%q}`,
		proposal.PullRequestID, proposal.PullRequestNumber, proposal.HeadSHA))); err != nil {
		t.Fatal(err)
	}
	if err := database.CloseMutationAdmissionWithPromptEvidence(ctx, lease, "completed", ""); err != nil {
		t.Fatal(err)
	}
	expireAgentTurnExecution(t, pool, ctx, lease.JobLease.ID, lease.ID)
	if _, err := database.RecoverExpiredAgentTurn(ctx, lease.ID, lease.ExecutionEpoch); err != nil {
		t.Fatal(err)
	}
	before := readRecoveryReductionFootprint(t, pool, ctx, fixture.workflowID)
	stop := claimRecoveryJob(t, database, ctx, store.StopStaleRuntimeJobKind, "stop-recovered-ready")
	reconcile := claimRecoveryJob(t, database, ctx, store.ReconcileAgentTurnMutationsJobKind, "reconcile-recovered-ready")
	if _, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, stop); err != nil {
		t.Fatal(err)
	}
	if candidates, err := database.ListAgentTurnMutationsForReconciliation(ctx, reconcile); err != nil || len(candidates) != 0 {
		t.Fatalf("eligible recovered intent must defer artifact reads to the verifier: %#v, error %v", candidates, err)
	}
	if _, err := database.CompleteAgentTurnMutationReconciliation(ctx, reconcile); err != nil {
		t.Fatalf("CompleteAgentTurnMutationReconciliation() error = %v", err)
	}
	published := assertRecoveredResultPending(t, database, pool, ctx, lease, before)
	return recoveredReviewRequest{fixture: fixture, lease: lease, proposal: proposal, published: published}
}

func newRecoveredCorroborationWorker(t *testing.T, database *store.Store, pool *pgxpool.Pool, recovered recoveredReviewRequest, owner string) (*agentturn.TerminalCorroborationWorker, *replayOutcomeGitHub) {
	t.Helper()
	proposal := recovered.proposal
	api := &replayOutcomeGitHub{pullRequest: &githubapi.PullRequest{
		ID: proposal.PullRequestID, Number: int(proposal.PullRequestNumber), NodeID: proposal.PullRequestNodeID,
		State: "open", Head: githubapi.PullRequestBranch{Ref: proposal.HeadRef, SHA: proposal.HeadSHA, Label: "owner:" + proposal.HeadRef},
		Base: githubapi.PullRequestBranch{Ref: proposal.BaseRef, SHA: proposal.BaseSHA, Label: "owner:" + proposal.BaseRef},
	}}
	workspaces, _ := integrationTerminalWorkspace(t, pool, recovered.lease, committedPublicationPaths(t), proposal.HeadSHA, "installation-token")
	credential := &integrationCredentialProvider{credential: "installation-token"}
	outcomes, err := agentturn.NewOutcomeReconciler(agentturn.OutcomeReconcilerConfig{Store: database, GitHub: api, Workspace: workspaces, DeveloperCredentials: credential, ReviewerCredentials: credential})
	if err != nil {
		t.Fatal(err)
	}
	worker, err := agentturn.NewTerminalCorroborationWorker(database, outcomes, credential, credential, workspaces,
		agentturn.TerminalCorroborationWorkerConfig{ClaimOwner: owner, Window: 30 * time.Minute, PollInterval: time.Second, LeaseDuration: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	return worker, api
}

func applyRecoveredRevalidationTrigger(t *testing.T, database *store.Store, ctx context.Context, number int, deliveryID, attemptID string) store.WorkflowApplication {
	t.Helper()
	delivery := workflowDelivery(deliveryID)
	delivery.RepositoryID, delivery.IssueID, delivery.IssueNumber = int64(number), int64(number), int64(number)
	delivery.RepositoryOwner, delivery.RepositoryName = "owner", "repo"
	claim := claimWorkflowDelivery(t, database, ctx, delivery)
	application, err := database.CompleteWebhookTransition(ctx, claim.DeliveryID, claim.ClaimToken,
		normalizedPayload(claim.DeliveryID, "labeled"),
		store.WorkflowLocator{RepositoryID: int64(number), IssueID: int64(number), IssueNumber: int64(number)},
		func(eventContext store.WorkflowEventContext) (workflow.Event, error) {
			return workflow.TriggerEvent{EventMetadata: eventContext.Metadata,
				AttemptID: attemptID, AttemptNumber: eventContext.Snapshot.LastAttemptNumber + 1}, nil
		})
	if err != nil {
		t.Fatalf("human trigger after recovered handoff error = %v", err)
	}
	return application
}

// applyIncompatibleDefinitionEdit makes the Workflow's durable stage unknown
// to the deployed Workflow Definition and applies an Issue edit, which hands
// the Workflow off as definition-incompatible.
func applyIncompatibleDefinitionEdit(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, fixture agentFixture, number int) store.WorkflowApplication {
	t.Helper()
	if _, err := pool.Exec(ctx, `UPDATE workflow_attempts SET current_stage = 'removed-stage' WHERE id = $1`, fixture.attemptID); err != nil {
		t.Fatal(err)
	}
	delivery := workflowDelivery(fmt.Sprintf("97000000-0000-4000-8000-%012d", number))
	delivery.RepositoryID, delivery.IssueID, delivery.IssueNumber = int64(number), int64(number), int64(number)
	delivery.RepositoryOwner, delivery.RepositoryName = "owner", "repo"
	claim := claimWorkflowDelivery(t, database, ctx, delivery)
	application, err := database.CompleteWebhookTransition(ctx, claim.DeliveryID, claim.ClaimToken,
		normalizedPayload(claim.DeliveryID, "edited"),
		store.WorkflowLocator{RepositoryID: int64(number), IssueID: int64(number), IssueNumber: int64(number)},
		func(store.WorkflowEventContext) (workflow.Event, error) {
			t.Error("transition callback ran for an incompatible Workflow Definition")
			return nil, errors.New("incompatible Workflow Definition")
		})
	if err != nil {
		t.Fatalf("CompleteWebhookTransition() for an incompatible Workflow Definition error = %v", err)
	}
	return application
}
