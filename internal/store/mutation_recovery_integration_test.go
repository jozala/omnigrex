//go:build integration

package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

func TestAgentTurnMutationReconciliationWorkerSeams(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	fixture := seedAgentSession(t, pool, 21)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	turn, err := prepareFixtureAgentTurn(t, database, pool, ctx, fixture.turnSpec())
	if err != nil {
		t.Fatalf("prepare Agent Turn: %v", err)
	}
	executionJob := agentTurnExecutionJob(t, pool, ctx, turn)
	turnLease, err := acquireFixtureAgentTurn(t, database, pool, ctx, executionJob, turn.ControlRevision, "runtime", time.Minute, 1)
	if err != nil {
		t.Fatalf("ClaimAndAcquireAgentTurn() error = %v", err)
	}
	if err := database.OpenMutationAdmission(ctx, turnLease); err != nil {
		t.Fatalf("OpenMutationAdmission() error = %v", err)
	}
	unknown, err := database.ReserveMutation(ctx, turnLease, store.MutationSpec{
		OperationID: "github:pull-request:create:recovery-context", ToolName: "create_pull_request",
		Request: json.RawMessage(`{"head":"feature"}`), ExternalService: "github",
	})
	if err != nil {
		t.Fatalf("ReserveMutation() UNKNOWN candidate error = %v", err)
	}
	if _, err := database.StartMutation(ctx, turnLease, unknown.ID); err != nil {
		t.Fatalf("StartMutation() UNKNOWN candidate error = %v", err)
	}
	reconciling, err := database.ReserveMutation(ctx, turnLease, store.MutationSpec{
		OperationID: "github:issue-comment:recovery-context", ToolName: "post_message",
		Request: json.RawMessage(`{"body":"status"}`), ExternalService: "github",
	})
	if err != nil {
		t.Fatalf("ReserveMutation() RECONCILING candidate error = %v", err)
	}
	if _, err := database.StartMutation(ctx, turnLease, reconciling.ID); err != nil {
		t.Fatalf("StartMutation() RECONCILING candidate error = %v", err)
	}
	if err := database.MarkMutationUnknown(ctx, turnLease, reconciling.ID, errors.New("request timed out")); err != nil {
		t.Fatalf("MarkMutationUnknown() error = %v", err)
	}
	if err := database.BeginMutationReconciliation(ctx, turnLease, reconciling.ID); err != nil {
		t.Fatalf("BeginMutationReconciliation() error = %v", err)
	}

	expireAgentTurnExecution(t, pool, ctx, executionJob.ID, turn.ID)
	recovery, err := database.RecoverExpiredAgentTurn(ctx, turn.ID, turn.ExecutionEpoch)
	if err != nil {
		t.Fatalf("RecoverExpiredAgentTurn() error = %v", err)
	}
	stopLease, err := database.ClaimJobKind(ctx, store.AgentTurnRecoveryQueue, store.StopStaleRuntimeJobKind, "stop-worker", time.Minute)
	if err != nil || stopLease == nil {
		t.Fatalf("ClaimJobKind() stop = (%#v, %v), want lease", stopLease, err)
	}
	reconcileLease, err := database.ClaimJobKind(ctx, store.AgentTurnRecoveryQueue, store.ReconcileAgentTurnMutationsJobKind, "reconcile-worker", time.Minute)
	if err != nil || reconcileLease == nil {
		t.Fatalf("ClaimJobKind() reconciliation = (%#v, %v), want lease", reconcileLease, err)
	}

	if _, err := database.GetRecoveredExecution(ctx, *reconcileLease); !errors.Is(err, store.ErrAgentTurnRecoveryUnsettled) {
		t.Errorf("GetRecoveredExecution() before stop error = %v, want ErrAgentTurnRecoveryUnsettled", err)
	}
	if _, err := database.ListAgentTurnMutationsForReconciliation(ctx, *reconcileLease); !errors.Is(err, store.ErrAgentTurnRecoveryUnsettled) {
		t.Errorf("ListAgentTurnMutationsForReconciliation() before stop error = %v, want ErrAgentTurnRecoveryUnsettled", err)
	}
	if _, err := database.ReconcileRecoveredMutation(ctx, *reconcileLease, unknown.ID, store.RecoveredMutationOutcome{
		State: store.MutationSucceeded, Result: json.RawMessage(`{"pull_request_id":8121}`),
	}); !errors.Is(err, store.ErrAgentTurnRecoveryUnsettled) {
		t.Errorf("ReconcileRecoveredMutation() before stop error = %v, want ErrAgentTurnRecoveryUnsettled", err)
	}
	if _, err := database.AcknowledgeAgentTurnMutationReconciliationFailure(ctx, *reconcileLease, errors.New("premature reconciliation"), 0); !errors.Is(err, store.ErrAgentTurnRecoveryUnsettled) {
		t.Errorf("AcknowledgeAgentTurnMutationReconciliationFailure() before stop error = %v, want ErrAgentTurnRecoveryUnsettled", err)
	}
	if err := database.HeartbeatJob(ctx, *reconcileLease, time.Minute); err != nil {
		t.Fatalf("HeartbeatJob() while waiting for runtime stop error = %v", err)
	}
	stale := *reconcileLease
	stale.LeaseToken = "30000000-0000-4000-8000-000000000097"
	if _, err := database.GetRecoveredExecution(ctx, stale); !errors.Is(err, store.ErrAgentTurnRecoveryFenceLost) {
		t.Errorf("GetRecoveredExecution() stale lease error = %v, want ErrAgentTurnRecoveryFenceLost", err)
	}
	staleStop := *stopLease
	staleStop.LeaseToken = "30000000-0000-4000-8000-000000000096"
	if _, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, staleStop); !errors.Is(err, store.ErrAgentTurnRecoveryFenceLost) {
		t.Errorf("AcknowledgeRecoveredRuntimeStopped() stale lease error = %v, want ErrAgentTurnRecoveryFenceLost", err)
	}
	stopJob := store.StaleRuntimeStopForTest(database, *stopLease)
	if err := stopJob.Heartbeat(ctx, time.Minute); err != nil {
		t.Fatalf("Heartbeat() of the live stop job error = %v", err)
	}
	requireAuthorityLostError(t, "Heartbeat() with a stale lease", store.StaleRuntimeStopForTest(database, staleStop).Heartbeat(ctx, time.Minute))
	if _, err := database.GetRecoveredExecution(ctx, *reconcileLease); !errors.Is(err, store.ErrAgentTurnRecoveryUnsettled) {
		t.Errorf("GetRecoveredExecution() after stale stop acknowledgement error = %v, want ErrAgentTurnRecoveryUnsettled", err)
	}
	if _, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, *stopLease); err != nil {
		t.Fatalf("AcknowledgeRecoveredRuntimeStopped() error = %v", err)
	}
	requireAuthorityLostError(t, "Heartbeat() after the stop is acknowledged", stopJob.Heartbeat(ctx, time.Minute))

	recovered, err := database.GetRecoveredExecution(ctx, *reconcileLease)
	if err != nil {
		t.Fatalf("GetRecoveredExecution() error = %v", err)
	}
	if recovered.Owner != fixture.owner || recovered.Key != turnLease.ExecutionKey() ||
		recovered.Request.SessionID != fixture.sessionID || recovered.Request.Route != conformanceRoute {
		t.Errorf("recovered execution = %#v", recovered)
	}
	mutations, err := database.ListAgentTurnMutationsForReconciliation(ctx, *reconcileLease)
	if err != nil {
		t.Fatalf("ListAgentTurnMutationsForReconciliation() error = %v", err)
	}
	if len(mutations) != 2 || mutations[0].ID != unknown.ID || mutations[0].State != store.MutationUnknown ||
		mutations[1].ID != reconciling.ID || mutations[1].State != store.MutationReconciling {
		t.Fatalf("mutations for reconciliation = %#v, want ordered UNKNOWN and RECONCILING", mutations)
	}

	retryDelay := 15 * time.Millisecond
	firstFailureAt := time.Now()
	acknowledgement, err := database.AcknowledgeAgentTurnMutationReconciliationFailure(ctx, *reconcileLease, errors.New("GitHub search inconclusive"), retryDelay)
	if err != nil {
		t.Fatalf("first AcknowledgeAgentTurnMutationReconciliationFailure() error = %v", err)
	}
	if !acknowledgement.RetryScheduled || acknowledgement.Escalated || acknowledgement.Attempt != 1 || acknowledgement.UnresolvedMutationCount != 2 || acknowledgement.SuccessfulVerificationCount != 0 || acknowledgement.VerificationCandidateCount != 2 {
		t.Errorf("first acknowledgement = %#v, want delayed retry", acknowledgement)
	}
	retriedJob := readStoredJob(t, pool, ctx, recovery.ReconcileMutationsJobID)
	if retriedJob.Status != store.JobAvailable || retriedJob.AvailableAt.Before(firstFailureAt.Add(retryDelay-time.Millisecond)) {
		t.Errorf("first retried job = %#v, want delayed AVAILABLE", retriedJob)
	}
	if _, err := database.AcknowledgeAgentTurnMutationReconciliationFailure(ctx, *reconcileLease, errors.New("stale retry"), 0); !errors.Is(err, store.ErrAgentTurnRecoveryFenceLost) {
		t.Errorf("failure acknowledgement with stale lease error = %v, want ErrAgentTurnRecoveryFenceLost", err)
	}

	time.Sleep(25 * time.Millisecond)
	second, err := database.ClaimJobKind(ctx, store.AgentTurnRecoveryQueue, store.ReconcileAgentTurnMutationsJobKind, "reconcile-worker", time.Minute)
	if err != nil || second == nil {
		t.Fatalf("ClaimJobKind() second reconciliation = (%#v, %v), want lease", second, err)
	}
	acknowledgement, err = database.AcknowledgeAgentTurnMutationReconciliationFailure(ctx, *second, errors.New("GitHub search still inconclusive"), retryDelay)
	if err != nil || !acknowledgement.RetryScheduled || acknowledgement.Attempt != 2 {
		t.Fatalf("second acknowledgement = (%#v, %v), want retry", acknowledgement, err)
	}

	time.Sleep(25 * time.Millisecond)
	finalLease, err := database.ClaimJobKind(ctx, store.AgentTurnRecoveryQueue, store.ReconcileAgentTurnMutationsJobKind, "reconcile-worker", time.Minute)
	if err != nil || finalLease == nil {
		t.Fatalf("ClaimJobKind() final reconciliation = (%#v, %v), want lease", finalLease, err)
	}
	finalCause := errors.New("GitHub search remained inconclusive")
	acknowledgement, err = database.AcknowledgeAgentTurnMutationReconciliationFailure(ctx, *finalLease, finalCause, retryDelay)
	if err != nil {
		t.Fatalf("final AcknowledgeAgentTurnMutationReconciliationFailure() error = %v", err)
	}
	if acknowledgement.RetryScheduled || !acknowledgement.Escalated || acknowledgement.Attempt != 3 ||
		acknowledgement.UnresolvedMutationCount != 2 ||
		!strings.Contains(acknowledgement.Diagnostic, "mutation verification inconclusive") ||
		!strings.Contains(acknowledgement.Diagnostic, finalCause.Error()) {
		t.Errorf("final acknowledgement = %#v, want terminal escalation", acknowledgement)
	}
	if _, err := database.ListAgentTurnMutationsForReconciliation(ctx, *finalLease); !errors.Is(err, store.ErrAgentTurnRecoveryFenceLost) {
		t.Errorf("list with completed reconciliation lease error = %v, want ErrAgentTurnRecoveryFenceLost", err)
	}
	// The final acknowledgment publishes the exhaustion fact for the owner.
	published, err := database.CompleteAgentTurnRecovery(ctx, turn.ID, turn.ExecutionEpoch)
	if err != nil || published.RecoverySettledAt != nil || published.ResultJobID == "" {
		t.Fatalf("CompleteAgentTurnRecovery() after final escalation = (%#v, %v), want a published recovered result", published, err)
	}
	result := consumeRecoveredResult(t, database, pool, ctx, turn.ID, turn.ExecutionEpoch)
	if ending := result.Technical.Recovery; !ending.MutationReconciliationExhausted || ending.MutationReconciliationDiagnostic != acknowledgement.Diagnostic {
		t.Errorf("published exhaustion = %#v, want the final diagnostic", ending)
	}
	settled, err := database.CompleteAgentTurnRecovery(ctx, turn.ID, turn.ExecutionEpoch)
	if err != nil {
		t.Fatalf("CompleteAgentTurnRecovery() after consumption error = %v", err)
	}
	if !settled.SuccessorAllowed || settled.RecoverySettledAt == nil || settled.MutationsUnsettled || settled.Continuation != "RESULT_CONSUMED" {
		t.Errorf("recovery after consumption = %#v, want settled on the consumed result", settled)
	}

	for _, mutationID := range []string{unknown.ID, reconciling.ID} {
		var state, diagnostic string
		if err := pool.QueryRow(ctx, `SELECT state, last_error FROM tool_invocations WHERE id = $1`, mutationID).Scan(&state, &diagnostic); err != nil {
			t.Fatalf("read escalated mutation %s: %v", mutationID, err)
		}
		if state != string(store.MutationFailed) || diagnostic != acknowledgement.Diagnostic {
			t.Errorf("escalated mutation %s = (%s, %q), want FAILED with %q", mutationID, state, diagnostic, acknowledgement.Diagnostic)
		}
	}
	reconciliationJob := readStoredJob(t, pool, ctx, recovery.ReconcileMutationsJobID)
	if reconciliationJob.Status != store.JobSucceeded ||
		!strings.Contains(string(reconciliationJob.Result), `"escalated": true`) {
		t.Errorf("completed reconciliation job = %#v, want escalated SUCCEEDED", reconciliationJob)
	}
}

func TestRecoveredSubmitReviewBindsReviewerActor(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	fixture := seedAgentSession(t, pool, 34)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	turn, err := prepareFixtureAgentTurn(t, database, pool, ctx, fixture.turnSpec())
	if err != nil {
		t.Fatalf("PrepareAgentTurn() error = %v", err)
	}
	executionJob := agentTurnExecutionJob(t, pool, ctx, turn)
	turnLease, err := acquireFixtureAgentTurn(t, database, pool, ctx, executionJob, turn.ControlRevision, "review-runtime", time.Minute, 1)
	if err != nil {
		t.Fatalf("ClaimAndAcquireAgentTurn() error = %v", err)
	}
	if err := database.OpenMutationAdmission(ctx, turnLease); err != nil {
		t.Fatalf("OpenMutationAdmission() error = %v", err)
	}
	mutation, err := database.ReserveMutation(ctx, turnLease, store.MutationSpec{
		OperationID: "recovered-submit-review", ToolName: "submit_review", Request: json.RawMessage(`{"event":"REQUEST_CHANGES"}`),
	})
	if err != nil {
		t.Fatalf("ReserveMutation() error = %v", err)
	}
	if _, err := database.StartMutation(ctx, turnLease, mutation.ID); err != nil {
		t.Fatalf("StartMutation() error = %v", err)
	}
	conflicting, err := database.ReserveMutation(ctx, turnLease, store.MutationSpec{
		OperationID: "conflicting-recovered-submit-review", ToolName: "submit_review", Request: json.RawMessage(`{"event":"REQUEST_CHANGES"}`),
	})
	if err != nil {
		t.Fatalf("ReserveMutation() conflicting error = %v", err)
	}
	if _, err := database.StartMutation(ctx, turnLease, conflicting.ID); err != nil {
		t.Fatalf("StartMutation() conflicting error = %v", err)
	}

	expireAgentTurnExecution(t, pool, ctx, executionJob.ID, turn.ID)
	if _, err := database.RecoverExpiredAgentTurn(ctx, turn.ID, turn.ExecutionEpoch); err != nil {
		t.Fatalf("RecoverExpiredAgentTurn() error = %v", err)
	}
	stopLease, err := database.ClaimJobKind(ctx, store.AgentTurnRecoveryQueue, store.StopStaleRuntimeJobKind, "stop-worker", time.Minute)
	if err != nil || stopLease == nil {
		t.Fatalf("ClaimJobKind() stop = (%#v, %v), want lease", stopLease, err)
	}
	reconcileLease, err := database.ClaimJobKind(ctx, store.AgentTurnRecoveryQueue, store.ReconcileAgentTurnMutationsJobKind, "reconcile-worker", time.Minute)
	if err != nil || reconcileLease == nil {
		t.Fatalf("ClaimJobKind() reconciliation = (%#v, %v), want lease", reconcileLease, err)
	}
	cleanup, err := database.GetAgentTurnRuntimeCleanupContext(ctx, *stopLease)
	if err != nil {
		t.Fatalf("GetAgentTurnRuntimeCleanupContext() error = %v", err)
	}
	if cleanup.AssignmentID != fixture.assignmentID ||
		cleanup.RuntimeProfileName == "" || cleanup.RuntimeProfileVersion == "" {
		t.Errorf("runtime cleanup context = %#v, want the recovered Participant", cleanup)
	}
	staleStop := *stopLease
	staleStop.LeaseToken = "30000000-0000-4000-8000-000000000097"
	called := false
	if err := database.WithRecoveredRuntimeCleanupFence(ctx, *stopLease, func(context.Context) error {
		called = true
		return nil
	}); err != nil || !called {
		t.Fatalf("WithRecoveredRuntimeCleanupFence() = (%t, %v), want live stop Job", called, err)
	}
	called = false
	if err := database.WithRecoveredRuntimeCleanupFence(ctx, staleStop, func(context.Context) error {
		called = true
		return nil
	}); !errors.Is(err, store.ErrAgentTurnRecoveryFenceLost) || called {
		t.Fatalf("stale WithRecoveredRuntimeCleanupFence() = (%t, %v), want lost fence", called, err)
	}
	if _, err := database.GetAgentTurnRuntimeCleanupContext(ctx, staleStop); !errors.Is(err, store.ErrAgentTurnRecoveryFenceLost) {
		t.Errorf("GetAgentTurnRuntimeCleanupContext() with stale lease error = %v, want ErrAgentTurnRecoveryFenceLost", err)
	}
	if _, err := database.GetAgentTurnRuntimeCleanupContext(ctx, *reconcileLease); !errors.Is(err, store.ErrAgentTurnRecoveryFenceLost) {
		t.Errorf("GetAgentTurnRuntimeCleanupContext() with reconciliation lease error = %v, want ErrAgentTurnRecoveryFenceLost", err)
	}
	if _, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, *stopLease); err != nil {
		t.Fatalf("AcknowledgeRecoveredRuntimeStopped() error = %v", err)
	}
	if _, err := database.ReconcileRecoveredMutation(ctx, *reconcileLease, mutation.ID, store.RecoveredMutationOutcome{
		State: store.MutationSucceeded, Result: json.RawMessage(`{"review_id":2,"actor_id":9201}`),
	}); err != nil {
		t.Fatalf("ReconcileRecoveredMutation() error = %v", err)
	}
	var actorID int64
	if err := pool.QueryRow(ctx, `SELECT github_app_actor_id FROM agent_participants WHERE id = $1`, fixture.assignmentID).Scan(&actorID); err != nil {
		t.Fatalf("read recovered Reviewer actor: %v", err)
	}
	if actorID != 9201 {
		t.Errorf("recovered Reviewer actor = %d, want 9201", actorID)
	}
	if _, err := database.ReconcileRecoveredMutation(ctx, *reconcileLease, conflicting.ID, store.RecoveredMutationOutcome{
		State: store.MutationSucceeded, Result: json.RawMessage(`{"review_id":3,"actor_id":9202}`),
	}); !errors.Is(err, store.ErrReviewerActorConflict) {
		t.Fatalf("conflicting ReconcileRecoveredMutation() error = %v, want ErrReviewerActorConflict", err)
	}
	var mutationState string
	if err := pool.QueryRow(ctx, `SELECT github_app_actor_id FROM agent_participants WHERE id = $1`, fixture.assignmentID).Scan(&actorID); err != nil {
		t.Fatalf("read Reviewer actor after conflict: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT state FROM tool_invocations WHERE id = $1`, conflicting.ID).Scan(&mutationState); err != nil {
		t.Fatalf("read conflicting recovered mutation: %v", err)
	}
	if actorID != 9201 || mutationState != string(store.MutationUnknown) {
		t.Errorf("conflicting recovery CAS = actor %d, mutation %s; want actor 9201 and UNKNOWN rollback", actorID, mutationState)
	}
}

func TestSucceededMutationVerificationExhaustionKeepsTheSucceededLedger(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	lease := openLiveTurn(t, database, pool, ctx, 341)
	mutation, err := database.ReserveMutation(ctx, lease, store.MutationSpec{
		OperationID: "verify-succeeded-missing", ToolName: mcp.ToolPostMessage,
		Request:         json.RawMessage(`{"operation_id":"verify-succeeded-missing","body":"durable"}`),
		ExternalService: "github", ExternalResourceID: "341:341",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.StartMutation(ctx, lease, mutation.ID); err != nil {
		t.Fatal(err)
	}
	if err := database.CompleteMutation(ctx, lease, mutation.ID, json.RawMessage(`{"comment_id":341}`)); err != nil {
		t.Fatal(err)
	}
	var originalResult string
	var originalUpdatedAt, originalFinishedAt time.Time
	if err := pool.QueryRow(ctx, `SELECT result::text, updated_at, finished_at FROM tool_invocations WHERE id = $1`, mutation.ID).Scan(
		&originalResult, &originalUpdatedAt, &originalFinishedAt,
	); err != nil {
		t.Fatal(err)
	}
	if err := database.CloseMutationAdmission(ctx, lease); err != nil {
		t.Fatal(err)
	}
	expireAgentTurnExecution(t, pool, ctx, lease.JobLease.ID, lease.ID)
	recovery, err := database.RecoverExpiredAgentTurn(ctx, lease.ID, lease.ExecutionEpoch)
	if err != nil || recovery.ReconcileMutationsJobID == "" {
		t.Fatalf("RecoverExpiredAgentTurn() = (%#v, %v), want successful-mutation verification barrier", recovery, err)
	}
	stopLease := claimRecoveryJob(t, database, ctx, store.StopStaleRuntimeJobKind, "missing-verification-stop")
	if _, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, stopLease); err != nil {
		t.Fatal(err)
	}
	worker, err := turnexecution.NewMutationRecoveryWorker(database.MutationReconciliationJobs(fixtureRecoveries{}), unresolvedMutationReconciler{}, turnexecution.MutationRecoveryWorkerConfig{
		ClaimOwner: "missing-verification-worker", LeaseDuration: unattendedLease, HeartbeatInterval: unattendedLease / 2,
		IdlePollInterval: time.Millisecond, RetryDelay: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	for attempt := 1; attempt <= 3; attempt++ {
		processed, processErr := worker.ProcessNext(ctx)
		if !processed || !errors.Is(processErr, turnexecution.ErrMutationReconciliationUnresolved) {
			t.Fatalf("ProcessNext() attempt %d = (%t, %v)", attempt, processed, processErr)
		}
		if attempt < 3 {
			time.Sleep(3 * time.Millisecond)
		}
	}
	// The exhausted worker publishes the exhaustion fact for the owner.
	published := consumeRecoveredResult(t, database, pool, ctx, lease.ID, lease.ExecutionEpoch)

	var mutationState, verifiedResult string
	var verifiedUpdatedAt, verifiedFinishedAt time.Time
	if err := pool.QueryRow(ctx, `SELECT state, result::text, updated_at, finished_at FROM tool_invocations WHERE id = $1`, mutation.ID).Scan(
		&mutationState, &verifiedResult, &verifiedUpdatedAt, &verifiedFinishedAt,
	); err != nil {
		t.Fatal(err)
	}
	if !published.Technical.Recovery.MutationReconciliationExhausted || mutationState != string(store.MutationSucceeded) {
		t.Fatalf("exhausted verification = ending %#v, mutation %s", published.Technical.Recovery, mutationState)
	}
	if verifiedResult != originalResult || !verifiedUpdatedAt.Equal(originalUpdatedAt) || !verifiedFinishedAt.Equal(originalFinishedAt) {
		t.Fatal("successful mutation ledger evidence changed during failed verification")
	}
}

// A mutation reconciliation job is claimable only once the stop of its
// recovered execution's stale Runtime Process is durable (decision 0074,
// slice V11): no worker holds it, and no attempt of it is spent, while the
// stop keeps failing. This is what keeps the reconciliation from running
// before the stop, which the worker no longer waits for in-process.
func TestMutationReconciliationIsClaimableOnlyOnceTheRuntimeStopIsDurable(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, recovery := recoveredWithSucceededMutation(t, database, pool, ctx, 343)
	jobs := database.MutationReconciliationJobs(fixtureRecoveries{})
	unclaimable := func(when string) {
		t.Helper()
		job, claimed, err := jobs.ClaimMutationReconciliation(ctx, "reconcile-worker", time.Minute)
		if err != nil || claimed || job != nil {
			t.Fatalf("ClaimMutationReconciliation() %s = (%v, %t, %v), want nothing claimable", when, job, claimed, err)
		}
		if attempts := readStoredJob(t, pool, ctx, recovery.ReconcileMutationsJobID).AttemptCount; attempts != 0 {
			t.Fatalf("reconciliation attempts %s = %d, want none spent", when, attempts)
		}
	}
	unclaimable("before the stop")

	failedStop := claimRecoveryJob(t, database, ctx, store.StopStaleRuntimeJobKind, "stop-worker")
	if _, err := database.AcknowledgeRecoveredRuntimeStopFailure(ctx, failedStop, errors.New("runtime stop failed"), 0); err != nil {
		t.Fatalf("AcknowledgeRecoveredRuntimeStopFailure() error = %v", err)
	}
	unclaimable("after a failed stop")

	stop := claimRecoveryJob(t, database, ctx, store.StopStaleRuntimeJobKind, "stop-worker")
	if _, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, stop); err != nil {
		t.Fatalf("AcknowledgeRecoveredRuntimeStopped() error = %v", err)
	}
	job, claimed, err := jobs.ClaimMutationReconciliation(ctx, "reconcile-worker", time.Minute)
	if err != nil || !claimed {
		t.Fatalf("ClaimMutationReconciliation() after the stop = (%t, %v), want the job claimed", claimed, err)
	}
	if _, err := job.Prepare(ctx); err != nil {
		t.Fatalf("Prepare() after the stop error = %v, want the recovered execution read", err)
	}
}

// recoveredWithSucceededMutation recovers the expired execution of a live
// Turn of fixture number with one succeeded mutation, whose verification
// is the recovery's reconciliation barrier, and returns the Turn's lease
// and the recovery.
func recoveredWithSucceededMutation(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, number int) (store.AgentTurnLease, store.AgentTurnRecovery) {
	t.Helper()
	lease := openLiveTurn(t, database, pool, ctx, number)
	operation := fmt.Sprintf("reconcile-after-stop-%d", number)
	mutation, err := database.ReserveMutation(ctx, lease, store.MutationSpec{
		OperationID: operation, ToolName: mcp.ToolPostMessage,
		Request:         json.RawMessage(fmt.Sprintf(`{"operation_id":%q,"body":"durable"}`, operation)),
		ExternalService: "github", ExternalResourceID: fmt.Sprintf("%d:%d", number, number),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.StartMutation(ctx, lease, mutation.ID); err != nil {
		t.Fatal(err)
	}
	if err := database.CompleteMutation(ctx, lease, mutation.ID, json.RawMessage(fmt.Sprintf(`{"comment_id":%d}`, number))); err != nil {
		t.Fatal(err)
	}
	if err := database.CloseMutationAdmission(ctx, lease); err != nil {
		t.Fatal(err)
	}
	expireAgentTurnExecution(t, pool, ctx, lease.JobLease.ID, lease.ID)
	recovery, err := database.RecoverExpiredAgentTurn(ctx, lease.ID, lease.ExecutionEpoch)
	if err != nil || recovery.ReconcileMutationsJobID == "" {
		t.Fatalf("RecoverExpiredAgentTurn() = (%#v, %v), want a mutation reconciliation barrier", recovery, err)
	}
	return lease, recovery
}

// A reconciliation attempt that finds the stop of its recovered execution
// unsettled releases its lease (fix round 1, integrity N2): the job is
// available again at once and the attempt is not spent, so no lease expiry
// spends it and no misleading exhaustion follows. The claim gate makes the
// case unreachable today; the test makes the stop unsettled under the
// claimed lease, as a divergence of the gate and Prepare's guard would.
// The binding offers the release as Release(context.Context) error.
func TestAnUnsettledMutationReconciliationReleasesItsLease(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	lease, recovery := recoveredWithSucceededMutation(t, database, pool, ctx, 344)
	stop := claimRecoveryJob(t, database, ctx, store.StopStaleRuntimeJobKind, "stop-worker")
	if _, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, stop); err != nil {
		t.Fatalf("AcknowledgeRecoveredRuntimeStopped() error = %v", err)
	}
	jobs := database.MutationReconciliationJobs(fixtureRecoveries{})
	job, claimed, err := jobs.ClaimMutationReconciliation(ctx, "reconcile-worker", time.Minute)
	if err != nil || !claimed {
		t.Fatalf("ClaimMutationReconciliation() = (%t, %v), want the job claimed", claimed, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE agent_turns SET runtime_stopped_at = NULL WHERE id = $1`, lease.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := job.Prepare(ctx); !errors.Is(err, turnexecution.ErrRecoveryUnsettled) {
		t.Fatalf("Prepare() of an unsettled stop error = %v, want ErrRecoveryUnsettled", err)
	}
	releaser, ok := job.(interface{ Release(context.Context) error })
	if !ok {
		t.Fatalf("mutation reconciliation job %T offers no Release(context.Context) error", job)
	}
	if err := releaser.Release(ctx); err != nil {
		t.Fatalf("Release() error = %v", err)
	}
	released := readStoredJob(t, pool, ctx, recovery.ReconcileMutationsJobID)
	if released.Status != "AVAILABLE" || released.AttemptCount != 0 || released.LeaseToken != "" || released.AvailableAt.After(time.Now().Add(5*time.Second)) {
		t.Fatalf("released reconciliation job = %+v, want it AVAILABLE now, unleased, with no attempt spent", released)
	}

	if _, err := pool.Exec(ctx, `UPDATE agent_turns SET runtime_stopped_at = clock_timestamp() WHERE id = $1`, lease.ID); err != nil {
		t.Fatal(err)
	}
	again, claimed, err := jobs.ClaimMutationReconciliation(ctx, "reconcile-worker", time.Minute)
	if err != nil || !claimed {
		t.Fatalf("ClaimMutationReconciliation() after the release = (%t, %v), want the job claimed again", claimed, err)
	}
	if _, err := again.Prepare(ctx); err != nil {
		t.Fatalf("Prepare() after the release error = %v", err)
	}
	if attempts := readStoredJob(t, pool, ctx, recovery.ReconcileMutationsJobID).AttemptCount; attempts != 1 {
		t.Fatalf("reconciliation attempts after the claim that follows the release = %d, want one", attempts)
	}
}

func TestConcurrentSucceededMutationVerificationRunsOnce(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 4)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	lease := openLiveTurn(t, databases[0], pool, ctx, 342)
	mutation, err := databases[0].ReserveMutation(ctx, lease, store.MutationSpec{
		OperationID: "verify-succeeded-concurrently", ToolName: mcp.ToolPostMessage,
		Request:         json.RawMessage(`{"operation_id":"verify-succeeded-concurrently","body":"durable"}`),
		ExternalService: "github", ExternalResourceID: "342:342",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := databases[0].StartMutation(ctx, lease, mutation.ID); err != nil {
		t.Fatal(err)
	}
	if err := databases[0].CompleteMutation(ctx, lease, mutation.ID, json.RawMessage(`{"comment_id":342}`)); err != nil {
		t.Fatal(err)
	}
	if err := databases[0].CloseMutationAdmission(ctx, lease); err != nil {
		t.Fatal(err)
	}
	expireAgentTurnExecution(t, pool, ctx, lease.JobLease.ID, lease.ID)
	if _, err := databases[0].RecoverExpiredAgentTurn(ctx, lease.ID, lease.ExecutionEpoch); err != nil {
		t.Fatal(err)
	}
	stopLease := claimRecoveryJob(t, databases[0], ctx, store.StopStaleRuntimeJobKind, "concurrent-verification-stop")
	if _, err := databases[0].AcknowledgeRecoveredRuntimeStopped(ctx, stopLease); err != nil {
		t.Fatal(err)
	}

	reconciler := &concurrentFoundMutationReconciler{}
	start := make(chan struct{})
	results := make(chan bool, len(databases))
	errorsFound := make(chan error, len(databases))
	var wait sync.WaitGroup
	for index, database := range databases {
		worker, err := turnexecution.NewMutationRecoveryWorker(database.MutationReconciliationJobs(fixtureRecoveries{}), reconciler, turnexecution.MutationRecoveryWorkerConfig{
			ClaimOwner: fmt.Sprintf("concurrent-verifier-%d", index), LeaseDuration: unattendedLease, HeartbeatInterval: unattendedLease / 2,
			IdlePollInterval: time.Millisecond, RetryDelay: time.Millisecond,
		})
		if err != nil {
			t.Fatal(err)
		}
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			processed, err := worker.ProcessNext(ctx)
			results <- processed
			errorsFound <- err
		}()
	}
	close(start)
	wait.Wait()
	close(results)
	close(errorsFound)
	for err := range errorsFound {
		if err != nil {
			t.Fatal(err)
		}
	}
	processed := 0
	for result := range results {
		if result {
			processed++
		}
	}
	if processed != 1 || reconciler.callCount() != 1 {
		t.Fatalf("concurrent verification = %d workers, %d reconciler calls; want one each", processed, reconciler.callCount())
	}
}

func expireAgentTurnExecution(t *testing.T, pool interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, ctx context.Context, jobID, turnID string) {
	t.Helper()
	for _, update := range []struct {
		query string
		id    string
	}{
		{`UPDATE jobs SET lease_expires_at = clock_timestamp() - interval '1 second' WHERE id = $1`, jobID},
		{`UPDATE job_attempts SET lease_expires_at = clock_timestamp() - interval '1 second' WHERE job_id = $1 AND status = 'LEASED'`, jobID},
		{`UPDATE agent_turns SET lease_expires_at = clock_timestamp() - interval '1 second' WHERE id = $1`, turnID},
		{`UPDATE agent_turn_slots SET lease_expires_at = clock_timestamp() - interval '1 second' WHERE agent_turn_id = $1`, turnID},
	} {
		if _, err := pool.Exec(ctx, update.query, update.id); err != nil {
			t.Fatalf("expire Agent Turn execution: %v", err)
		}
	}
}

// fixtureRecoveries rebuilds an empty recovery scope: the fixture
// reconcilers never read it.
type fixtureRecoveries struct{}

func (fixtureRecoveries) Recovery(context.Context, store.RecoveredExecution, mcp.MutationReservation) (mcp.MutationRecovery, error) {
	return mcp.MutationRecovery{}, nil
}

type unresolvedMutationReconciler struct{}

func (unresolvedMutationReconciler) ReconcileMutation(context.Context, mcp.MutationRecovery, mcp.MutationReservation) (mcp.MutationReconciliation, error) {
	return mcp.MutationReconciliation{Disposition: mcp.ReconciliationUnresolved}, nil
}

type concurrentFoundMutationReconciler struct {
	mutex sync.Mutex
	calls int
}

func (reconciler *concurrentFoundMutationReconciler) ReconcileMutation(_ context.Context, _ mcp.MutationRecovery, mutation mcp.MutationReservation) (mcp.MutationReconciliation, error) {
	reconciler.mutex.Lock()
	reconciler.calls++
	reconciler.mutex.Unlock()
	return mcp.MutationReconciliation{Disposition: mcp.ReconciliationFound, Result: append(json.RawMessage(nil), mutation.Result...)}, nil
}

func (reconciler *concurrentFoundMutationReconciler) callCount() int {
	reconciler.mutex.Lock()
	defer reconciler.mutex.Unlock()
	return reconciler.calls
}
