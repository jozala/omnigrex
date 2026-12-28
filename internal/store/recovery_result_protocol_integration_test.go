//go:build integration

package store_test

// Boundary scenarios for recovery publication through the result protocol
// (phase-one plan sections 6.5, 7.3 to 7.6 and 9). The acknowledgment that
// closes the last recovery barrier - the stop acknowledgment, the
// mutation-reconciliation completion, or the mutation-reconciliation
// exhaustion acknowledgment - publishes one immutable technical result for
// the recovered Turn/epoch on the Turn's registered route and one
// result-ready job in the same transaction. The Turn stays inactive with its
// recovery barrier pending until its owner consumes the result, which
// settles the recovery and frees the Session.

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/store"
)

// TestRecoveryStopAcknowledgmentPublishesRecoveredResult covers an expired
// execution without mutations: the stop acknowledgment closes the last
// barrier and publishes one recovered result and result-ready job. A lost
// acknowledgment replays without a second checkpoint, job, or recovery, and
// a late stop-failure acknowledgment does not reopen the barrier.
// Consumption settles the recovery exactly once.
func TestRecoveryStopAcknowledgmentPublishesRecoveredResult(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 2)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	lease, _ := fenceExpiredTurn(t, database, pool, ctx, 1801, false)
	stop := claimRecoveryJob(t, database, ctx, store.StopStaleRuntimeJobKind, "publishing-stop")
	if _, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, stop); err != nil {
		t.Fatalf("AcknowledgeRecoveredRuntimeStopped() error = %v", err)
	}
	published := assertRecoveredResultPending(t, database, pool, ctx, lease)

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
	replayed := assertRecoveredResultPending(t, database, pool, ctx, lease)
	if replayed.ResultJobID != published.ResultJobID || replayed.Digest != published.Digest {
		t.Fatalf("replayed recovered result = %#v, want the original checkpoint %#v", replayed, published)
	}
	assertRecoveryStopJobSucceededOnce(t, pool, ctx, lease)
	if published.Technical.Recovery.RuntimeOOM || published.Technical.Recovery.MutationReconciliationExhausted {
		t.Fatalf("recovered ending = %#v, want a plain interruption", published.Technical.Recovery)
	}
	consumeRecoveredResult(t, databases[1], pool, ctx, lease.ID, lease.ExecutionEpoch)
	assertRecoverySettled(t, pool, ctx, lease)
}

// TestRecoveredOOMResultKeepsRuntimeEvidence covers a controlled recovery
// whose stop worker confirmed an OOM kill: the published result carries the
// evidence.
func TestRecoveredOOMResultKeepsRuntimeEvidence(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	lease := openLiveTurn(t, database, pool, ctx, 1802)
	if err := database.CloseMutationAdmission(ctx, lease); err != nil {
		t.Fatal(err)
	}
	if _, err := database.BeginAgentTurnRecovery(ctx, lease); err != nil {
		t.Fatal(err)
	}
	stop := claimRecoveryJob(t, database, ctx, store.StopStaleRuntimeJobKind, "oom-stop")
	if err := database.RecordRecoveredRuntimeOOM(ctx, stop, "container-1802", 137); err != nil {
		t.Fatal(err)
	}
	if _, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, stop); err != nil {
		t.Fatalf("AcknowledgeRecoveredRuntimeStopped() error = %v", err)
	}
	published := assertRecoveredResultPending(t, database, pool, ctx, lease)
	if !published.Technical.Recovery.RuntimeOOM {
		t.Fatalf("recovered ending = %#v, want the confirmed OOM evidence", published.Technical.Recovery)
	}
	consumeRecoveredResult(t, database, pool, ctx, lease.ID, lease.ExecutionEpoch)
	assertRecoverySettled(t, pool, ctx, lease)
}

// TestMutationReconciliationCompletionPublishesRecoveredResult covers a
// controlled recovery with an ambiguous mutation: the stop acknowledgment
// leaves the mutation barrier pending and publishes nothing; the
// reconciliation completion closes the last barrier and publishes once.
func TestMutationReconciliationCompletionPublishesRecoveredResult(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	lease, mutation, _, stop, reconcile := beginControlledRecovery(t, database, pool, ctx, 1803,
		"recovered-comment", "post_message", json.RawMessage(`{"body":"ambiguous"}`))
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
	published := assertRecoveredResultPending(t, database, pool, ctx, lease)
	if _, err := database.CompleteAgentTurnMutationReconciliation(ctx, reconcile); err != nil &&
		!errors.Is(err, store.ErrAgentTurnRecoveryFenceLost) && !errors.Is(err, store.ErrJobLeaseLost) {
		t.Fatalf("replayed CompleteAgentTurnMutationReconciliation() error = %v, want success or a stale fence", err)
	}
	if replayed := assertRecoveredResultPending(t, database, pool, ctx, lease); replayed.ResultJobID != published.ResultJobID {
		t.Fatalf("replayed reconciliation completion published %s, want %s", replayed.ResultJobID, published.ResultJobID)
	}
	consumeRecoveredResult(t, database, pool, ctx, lease.ID, lease.ExecutionEpoch)
	assertRecoverySettled(t, pool, ctx, lease)
}

// TestAReconciledPublicationIsAPublishedHead: the outcome of a publication was
// unknown, and recovery found the pushed head on the branch. A later Turn of the
// Work Item knows it as published.
func TestAReconciledPublicationIsAPublishedHead(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	lease, mutation, _, stop, reconcile := beginControlledRecovery(t, database, pool, ctx, 1806,
		"recovered-publication", "publish_changes", json.RawMessage(`{}`))
	if _, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, stop); err != nil {
		t.Fatal(err)
	}
	head := strings.Repeat("d", 40)
	if _, err := database.ReconcileRecoveredMutation(ctx, reconcile, mutation.ID, store.RecoveredMutationOutcome{
		State: store.MutationSucceeded, Result: json.RawMessage(`{"head":"` + head + `","branch":"omnigrex/w-1806","changed":true}`),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := database.CompleteAgentTurnMutationReconciliation(ctx, reconcile); err != nil {
		t.Fatal(err)
	}
	consumeRecoveredResult(t, database, pool, ctx, lease.ID, lease.ExecutionEpoch)
	turn, err := prepareFixtureAgentTurn(t, database, pool, ctx, fixtureTurnSpec{SessionID: lease.AgentSessionID})
	if err != nil {
		t.Fatal(err)
	}
	later, err := claimAndAcquireFixtureAgentTurn(t, database, pool, ctx, turn, "later-runtime", time.Minute, 1)
	if err != nil {
		t.Fatal(err)
	}
	if published, err := database.HasOwnerPublishedHead(ctx, later, head); err != nil || !published {
		t.Errorf("HasOwnerPublishedHead() = %t, %v, want the reconciled head published", published, err)
	}
	if _, err := database.HasOwnerPublishedHead(ctx, lease, head); !errors.Is(err, store.ErrAgentTurnFenceLost) {
		t.Errorf("HasOwnerPublishedHead() of the ended execution error = %v, want ErrAgentTurnFenceLost", err)
	}
}

// TestMutationReconciliationExhaustionPublishesFailureFact covers the final
// failed reconciliation attempt: it records the unknowable mutation FAILED as
// a technical fact and publishes the exhaustion with its diagnostic for the
// owner to act on.
func TestMutationReconciliationExhaustionPublishesFailureFact(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 2)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	lease, mutation := fenceExpiredTurn(t, database, pool, ctx, 1804, true)
	stop := claimRecoveryJob(t, database, ctx, store.StopStaleRuntimeJobKind, "stop-before-exhaustion")
	if _, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, stop); err != nil {
		t.Fatal(err)
	}
	exhaustMutationReconciliation(t, database, ctx)
	var mutationState string
	if err := pool.QueryRow(ctx, `SELECT state FROM tool_invocations WHERE id = $1`, mutation.ID).Scan(&mutationState); err != nil {
		t.Fatal(err)
	}
	if mutationState != string(store.MutationFailed) {
		t.Fatalf("exhausted mutation = %s, want the FAILED technical fact", mutationState)
	}
	published := assertRecoveredResultPending(t, database, pool, ctx, lease)
	if ending := published.Technical.Recovery; !ending.MutationReconciliationExhausted || ending.MutationReconciliationDiagnostic == "" {
		t.Fatalf("recovered ending = %#v, want the exhaustion with its diagnostic", ending)
	}
	consumeRecoveredResult(t, databases[1], pool, ctx, lease.ID, lease.ExecutionEpoch)
	assertRecoverySettled(t, pool, ctx, lease)
}

// TestRecoveryPublicationReplayRequiresTheSameDigest covers the final
// recovery acknowledgment finding a recovered checkpoint already recorded for
// its Turn/epoch. Only the identical recovered result is accepted as a
// replay; a checkpoint with another digest is a conflict that rolls the
// acknowledgment back and is never replaced.
func TestRecoveryPublicationReplayRequiresTheSameDigest(t *testing.T) {
	t.Parallel()
	for index, test := range []struct {
		name     string
		digest   func(turnID string, epoch int64) []byte
		conflict bool
	}{
		{name: "identical recovered result", digest: recoveredResultDigest},
		{name: "different digest", digest: func(string, int64) []byte {
			other := sha256.Sum256([]byte("another recovered result"))
			return other[:]
		}, conflict: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			databases, pool := openPhaseFiveStores(t, 1)
			database := databases[0]
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			lease, _ := fenceExpiredTurn(t, database, pool, ctx, 1861+index, false)
			stop := claimRecoveryJob(t, database, ctx, store.StopStaleRuntimeJobKind, "replayed-publication-stop")
			ownerHash := sha256.Sum256([]byte(lease.OwnerToken))
			// The checkpoint a lost commit acknowledgment of this final
			// acknowledgment would have left, bound to an existing Job.
			if _, err := pool.Exec(ctx, `
INSERT INTO agent_turn_results (
    agent_turn_id, execution_epoch, route, result_job_id,
    execution_job_id, execution_job_attempt_number, execution_job_lease_owner,
    execution_job_lease_token, execution_owner_id, execution_owner_token_sha256,
    technical, digest, recovery_job_id, recovery_job_kind, recovery_job_attempt_number,
    recovery_job_lease_owner, recovery_job_lease_token)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, '{"recovery":{}}', $11, $4, $12, $13, $14, $15)`,
				lease.ID, lease.ExecutionEpoch, string(conformanceRoute), stop.ID,
				lease.JobLease.ID, lease.JobLease.Attempt, lease.JobLease.LeaseOwner, lease.JobLease.LeaseToken,
				lease.OwnerID, ownerHash[:], test.digest(lease.ID, lease.ExecutionEpoch),
				stop.Kind, stop.Attempt, stop.LeaseOwner, stop.LeaseToken); err != nil {
				t.Fatal(err)
			}
			_, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, stop)
			var stopStatus string
			var stopped bool
			var resultJobs int
			if scanErr := pool.QueryRow(ctx, `
SELECT stop.status, turn.runtime_stopped_at IS NOT NULL,
       (SELECT count(*) FROM jobs WHERE agent_turn_id = turn.id AND kind = $3)
FROM agent_turns AS turn JOIN jobs AS stop ON stop.id = $4
WHERE turn.id = $1 AND turn.execution_epoch = $2`, lease.ID, lease.ExecutionEpoch,
				store.ConsumeAgentTurnResultJobKind, stop.ID).Scan(&stopStatus, &stopped, &resultJobs); scanErr != nil {
				t.Fatal(scanErr)
			}
			if resultJobs != 0 {
				t.Errorf("replayed recovery publication enqueued %d more result-ready Jobs, want none", resultJobs)
			}
			if test.conflict {
				if !errors.Is(err, store.ErrAgentTurnResultConflict) || stopStatus != string(store.JobLeased) || stopped {
					t.Fatalf("acknowledgment over a different recovered checkpoint = %v, stop Job %s, stopped %t; want a rolled-back conflict",
						err, stopStatus, stopped)
				}
				return
			}
			if err != nil || stopStatus != string(store.JobSucceeded) || !stopped {
				t.Fatalf("acknowledgment over the identical recovered checkpoint = %v, stop Job %s, stopped %t; want an idempotent success",
					err, stopStatus, stopped)
			}
		})
	}
}

// recoveredResultDigest is the checkpoint digest of a recovered result
// without runtime OOM or reconciliation exhaustion for the Turn/epoch.
func recoveredResultDigest(turnID string, epoch int64) []byte {
	encoded, err := json.Marshal(struct {
		AgentTurnID    string          `json:"agent_turn_id"`
		ExecutionEpoch int64           `json:"execution_epoch"`
		Technical      json.RawMessage `json:"technical"`
	}{turnID, epoch, json.RawMessage(`{"recovery":{}}`)})
	if err != nil {
		panic(err)
	}
	digest := sha256.Sum256(encoded)
	return digest[:]
}

// fenceExpiredTurn expires a live Turn, optionally with an ambiguous
// mutation, and runs expired-execution recovery.
func fenceExpiredTurn(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, number int, unresolvedMutation bool) (store.AgentTurnLease, store.MutationReservation) {
	t.Helper()
	lease := openLiveTurn(t, database, pool, ctx, number)
	var mutation store.MutationReservation
	if unresolvedMutation {
		var err error
		mutation, err = database.ReserveMutation(ctx, lease, store.MutationSpec{
			OperationID: "pending-recovery", ToolName: "post_message",
			Request: json.RawMessage(`{"body":"ambiguous"}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := database.StartMutation(ctx, lease, mutation.ID); err != nil {
			t.Fatal(err)
		}
		if err := database.MarkMutationUnknown(ctx, lease, mutation.ID, errors.New("response lost")); err != nil {
			t.Fatal(err)
		}
	} else if err := database.CloseMutationAdmission(ctx, lease); err != nil {
		t.Fatal(err)
	}
	expireAgentTurnExecution(t, pool, ctx, lease.JobLease.ID, lease.ID)
	recovery, err := database.RecoverExpiredAgentTurn(ctx, lease.ID, lease.ExecutionEpoch)
	if err != nil {
		t.Fatal(err)
	}
	if recovery.SuccessorAllowed || recovery.RecoverySettledAt != nil || recovery.StopRuntimeJobID == "" ||
		(recovery.ReconcileMutationsJobID != "") != unresolvedMutation {
		t.Fatalf("expired recovery = %#v", recovery)
	}
	return lease, mutation
}

// beginControlledRecovery hands a live Turn with one ambiguous mutation to
// controlled recovery and claims both of its barrier jobs.
func beginControlledRecovery(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, number int, operationID, toolName string, request json.RawMessage) (store.AgentTurnLease, store.MutationReservation, store.AgentTurnRecovery, store.JobLease, store.JobLease) {
	t.Helper()
	lease := openLiveTurn(t, database, pool, ctx, number)
	mutation, err := database.ReserveMutation(ctx, lease, store.MutationSpec{OperationID: operationID, ToolName: toolName, Request: request})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.StartMutation(ctx, lease, mutation.ID); err != nil {
		t.Fatal(err)
	}
	if err := database.MarkMutationUnknown(ctx, lease, mutation.ID, errors.New("response lost")); err != nil {
		t.Fatal(err)
	}
	if err := database.CloseMutationAdmission(ctx, lease); err != nil {
		t.Fatal(err)
	}
	recovery, err := database.BeginAgentTurnRecovery(ctx, lease)
	if err != nil {
		t.Fatal(err)
	}
	stopLease := claimRecoveryJob(t, database, ctx, store.StopStaleRuntimeJobKind, "controlled-stop")
	mutationLease := claimRecoveryJob(t, database, ctx, store.ReconcileAgentTurnMutationsJobKind, "controlled-mutation")
	return lease, mutation, recovery, stopLease, mutationLease
}

func assertAgentTurnRecoveryUnsettled(t *testing.T, pool *pgxpool.Pool, ctx context.Context, lease store.AgentTurnLease) {
	t.Helper()
	var unsettled bool
	if err := pool.QueryRow(ctx, `
SELECT recovery_started_at IS NOT NULL AND recovery_settled_at IS NULL
FROM agent_turns WHERE id = $1 AND execution_epoch = $2`, lease.ID, lease.ExecutionEpoch).Scan(&unsettled); err != nil {
		t.Fatal(err)
	}
	if !unsettled {
		t.Fatal("Agent Turn recovery barrier settled unexpectedly")
	}
}

// assertRecoveredResultPending requires the recovered pending-result shape:
// one recovered checkpoint on the Turn's route and one available
// result-ready job for the Turn/epoch; the Turn inactive and stopped with its
// recovery barrier pending, and no pending recovery Job.
func assertRecoveredResultPending(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, lease store.AgentTurnLease) store.AgentTurnResult {
	t.Helper()
	published, err := database.GetAgentTurnResult(ctx, lease.ID, lease.ExecutionEpoch)
	if err != nil {
		t.Fatalf("GetAgentTurnResult() after the final recovery acknowledgment error = %v, want a published recovered result", err)
	}
	if published.AgentTurnID != lease.ID || published.ExecutionEpoch != lease.ExecutionEpoch ||
		published.Route != store.AgentTurnResultRoute(conformanceRoute) || published.ResultJobID == "" || published.Digest == "" ||
		published.Technical.Recovery == nil {
		t.Fatalf("recovered result = %#v", published)
	}
	var jobStatus, jobQueue string
	var resultJobs, pendingRecoveryJobs int
	var active, stopped, settled bool
	if err := pool.QueryRow(ctx, `
SELECT result.status, result.queue,
       (SELECT count(*) FROM jobs WHERE agent_turn_id = turn.id AND execution_epoch = turn.execution_epoch AND kind = $4),
       turn.active, turn.runtime_stopped_at IS NOT NULL, turn.recovery_settled_at IS NOT NULL,
       (SELECT count(*) FROM jobs WHERE agent_turn_id = turn.id AND execution_epoch = turn.execution_epoch
            AND queue = $5 AND status IN ('AVAILABLE', 'LEASED'))
FROM agent_turns AS turn JOIN jobs AS result ON result.id = $3
WHERE turn.id = $1 AND turn.execution_epoch = $2`, lease.ID, lease.ExecutionEpoch, published.ResultJobID,
		store.ConsumeAgentTurnResultJobKind, store.AgentTurnRecoveryQueue).Scan(
		&jobStatus, &jobQueue, &resultJobs, &active, &stopped, &settled, &pendingRecoveryJobs); err != nil {
		t.Fatalf("read recovered pending result: %v", err)
	}
	if jobStatus != string(store.JobAvailable) || jobQueue != store.AgentTurnResultQueue || resultJobs != 1 ||
		active || !stopped || settled || pendingRecoveryJobs != 0 {
		t.Fatalf("recovered pending result: result Job %s in %s (%d), Turn active %t stopped %t recovery settled %t, pending recovery Jobs %d",
			jobStatus, jobQueue, resultJobs, active, stopped, settled, pendingRecoveryJobs)
	}
	return published
}

// assertRecoveryStopJobSucceededOnce requires the Turn's single stop barrier
// to stay acknowledged.
func assertRecoveryStopJobSucceededOnce(t *testing.T, pool *pgxpool.Pool, ctx context.Context, lease store.AgentTurnLease) {
	t.Helper()
	var stops, succeeded int
	if err := pool.QueryRow(ctx, `
SELECT count(*), count(*) FILTER (WHERE status = 'SUCCEEDED')
FROM jobs WHERE agent_turn_id = $1 AND execution_epoch = $2 AND kind = $3`,
		lease.ID, lease.ExecutionEpoch, store.StopStaleRuntimeJobKind).Scan(&stops, &succeeded); err != nil {
		t.Fatal(err)
	}
	if stops != 1 || succeeded != 1 {
		t.Fatalf("stop barrier after replay = %d Jobs (%d succeeded)", stops, succeeded)
	}
}

// assertRecoverySettled requires consumption to have settled the recovery
// barrier on the consumed continuation and left the Turn inactive.
func assertRecoverySettled(t *testing.T, pool *pgxpool.Pool, ctx context.Context, lease store.AgentTurnLease) {
	t.Helper()
	var continuation string
	var settled, active bool
	if err := pool.QueryRow(ctx, `
SELECT COALESCE(recovery_continuation, ''), recovery_settled_at IS NOT NULL, active
FROM agent_turns WHERE id = $1 AND execution_epoch = $2`, lease.ID, lease.ExecutionEpoch).Scan(&continuation, &settled, &active); err != nil {
		t.Fatal(err)
	}
	if continuation != "RESULT_CONSUMED" || !settled || active {
		t.Fatalf("recovery after consumption = (continuation %s, settled %t, active %t), want RESULT_CONSUMED settled", continuation, settled, active)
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
