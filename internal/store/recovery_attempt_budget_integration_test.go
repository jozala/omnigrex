//go:build integration

package store_test

// Recovery jobs past their attempt budget. Stopping a stale Runtime Process
// and reconciling its mutations are irreversible recovery barriers: an
// exhausted stop or mutation-reconciliation job keeps retrying with its
// authority while the recovery is unsettled, never fails terminally, and the
// recovery settles only once the barrier is acknowledged and the recovered
// result is consumed.

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/store"
)

func TestStopRecoveryLeaseExpiryBeyondAttemptBudgetRetainsAuthorityAndEventuallySettles(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	original := openLiveTurn(t, database, pool, ctx, 838)
	if err := database.CloseMutationAdmission(ctx, original); err != nil {
		t.Fatal(err)
	}
	recovery, err := database.BeginAgentTurnRecovery(ctx, original)
	if err != nil {
		t.Fatal(err)
	}

	lease := claimRecoveryJob(t, database, ctx, store.StopStaleRuntimeJobKind, "crashing-stop")
	for attempt := 1; attempt <= 4; attempt++ {
		if lease.Attempt != attempt {
			t.Fatalf("stop recovery attempt = %d, want %d", lease.Attempt, attempt)
		}
		lease = expireAndClaimRecoveryLease(t, database, pool, ctx, lease, "crashing-stop")
		if _, err := database.CompleteAgentTurnRecovery(ctx, original.ID, original.ExecutionEpoch); !errors.Is(err, store.ErrAgentTurnRecoveryUnsettled) {
			t.Fatalf("CompleteAgentTurnRecovery() after expired stop attempt %d error = %v, want ErrAgentTurnRecoveryUnsettled", attempt, err)
		}
		assertAgentTurnRecoveryUnsettled(t, pool, ctx, original)
	}

	if lease.Attempt != 5 {
		t.Fatalf("restored stop attempt = %d, want 5", lease.Attempt)
	}
	if _, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, lease); err != nil {
		t.Fatal(err)
	}
	completed, err := completeConsumedRecovery(t, database, pool, ctx, original.ID, original.ExecutionEpoch)
	if err != nil {
		t.Fatal(err)
	}
	assertRecoveredResultSettlement(t, pool, ctx, original, recovery, completed, lease)
}

func TestStopRecoveryFailuresBeyondAttemptBudgetRetainAuthorityAndEventuallySettle(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	original := openLiveTurn(t, database, pool, ctx, 840)
	if err := database.CloseMutationAdmission(ctx, original); err != nil {
		t.Fatal(err)
	}
	recovery, err := database.BeginAgentTurnRecovery(ctx, original)
	if err != nil {
		t.Fatal(err)
	}

	var firstLease store.JobLease
	for attempt := 1; attempt <= 4; attempt++ {
		lease := claimRecoveryJob(t, database, ctx, store.StopStaleRuntimeJobKind, "failing-stop")
		if attempt == 1 {
			firstLease = lease
		}
		failure := errors.New("stale Runtime Process cleanup unavailable")
		acknowledgement, err := database.AcknowledgeRecoveredRuntimeStopFailure(ctx, lease, failure, 0)
		if err != nil || acknowledgement.Attempt != attempt || acknowledgement.JobID != lease.ID ||
			acknowledgement.AgentTurnID != original.ID {
			t.Fatalf("stop failure acknowledgement %d = (%#v, %v)", attempt, acknowledgement, err)
		}
		if attempt == 1 {
			if _, err := database.AcknowledgeRecoveredRuntimeStopFailure(ctx, firstLease, failure, 0); !errors.Is(err, store.ErrAgentTurnRecoveryFenceLost) {
				t.Fatalf("stale stop failure acknowledgement error = %v, want ErrAgentTurnRecoveryFenceLost", err)
			}
		}
		// The scheduled retry is the job's live retry authority: available
		// again, not completed, and with an attempt still claimable.
		job := readStoredJob(t, pool, ctx, lease.ID)
		if job.Status != store.JobAvailable || job.CompletedAt != nil ||
			job.MaxAttempts <= job.AttemptCount || job.LastError != failure.Error() {
			t.Fatalf("failed stop recovery attempt %d = %#v, want delayed live retry authority", attempt, job)
		}
		if _, err := database.CompleteAgentTurnRecovery(ctx, original.ID, original.ExecutionEpoch); !errors.Is(err, store.ErrAgentTurnRecoveryUnsettled) {
			t.Fatalf("CompleteAgentTurnRecovery() after failed stop attempt %d error = %v, want ErrAgentTurnRecoveryUnsettled", attempt, err)
		}
		assertAgentTurnRecoveryUnsettled(t, pool, ctx, original)
		var runtimeStopped bool
		if err := pool.QueryRow(ctx, `SELECT runtime_stopped_at IS NOT NULL FROM agent_turns WHERE id = $1`, original.ID).Scan(&runtimeStopped); err != nil {
			t.Fatal(err)
		}
		if runtimeStopped {
			t.Fatalf("failed stop attempt %d recorded the Runtime Process as stopped", attempt)
		}
	}

	finalLease := claimRecoveryJob(t, database, ctx, store.StopStaleRuntimeJobKind, "restored-stop")
	if finalLease.Attempt != 5 {
		t.Fatalf("restored stop attempt = %d, want 5", finalLease.Attempt)
	}
	if _, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, finalLease); err != nil {
		t.Fatal(err)
	}
	completed, err := completeConsumedRecovery(t, database, pool, ctx, original.ID, original.ExecutionEpoch)
	if err != nil {
		t.Fatal(err)
	}
	assertRecoveredResultSettlement(t, pool, ctx, original, recovery, completed, finalLease)
}

func TestMutationRecoveryLeaseExpiryBeyondAttemptBudgetRetainsAuthorityAndEventuallySettles(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	original, mutation, recovery, stopLease, mutationLease := beginControlledRecovery(
		t, database, pool, ctx, 839, "crashing-mutation-recovery", "post_message", json.RawMessage(`{"body":"ambiguous"}`),
	)
	if _, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, stopLease); err != nil {
		t.Fatal(err)
	}

	lease := mutationLease
	for attempt := 1; attempt <= 4; attempt++ {
		if lease.Attempt != attempt {
			t.Fatalf("mutation recovery attempt = %d, want %d", lease.Attempt, attempt)
		}
		lease = expireAndClaimRecoveryLease(t, database, pool, ctx, lease, "crashing-mutation")
		if _, err := database.CompleteAgentTurnRecovery(ctx, original.ID, original.ExecutionEpoch); !errors.Is(err, store.ErrAgentTurnRecoveryUnsettled) {
			t.Fatalf("CompleteAgentTurnRecovery() after expired mutation attempt %d error = %v, want ErrAgentTurnRecoveryUnsettled", attempt, err)
		}
		assertAgentTurnRecoveryUnsettled(t, pool, ctx, original)
	}

	finalLease := lease
	if _, err := database.ReconcileRecoveredMutation(ctx, finalLease, mutation.ID, store.RecoveredMutationOutcome{
		State: store.MutationSucceeded, Result: json.RawMessage(`{"comment_id":839}`),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := database.CompleteAgentTurnMutationReconciliation(ctx, finalLease); err != nil {
		t.Fatal(err)
	}
	completed, err := completeConsumedRecovery(t, database, pool, ctx, original.ID, original.ExecutionEpoch)
	if err != nil {
		t.Fatal(err)
	}
	assertRecoveredResultSettlement(t, pool, ctx, original, recovery, completed, finalLease)
}

// expireAndClaimRecoveryLease expires the lease of a recovery job's current
// attempt and requires the next claim to reclaim the same job for its next
// attempt, making a delayed retry due when the reclamation scheduled one.
func expireAndClaimRecoveryLease(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, lease store.JobLease, owner string) store.JobLease {
	t.Helper()
	if _, err := pool.Exec(ctx, `UPDATE jobs SET lease_expires_at = clock_timestamp() - interval '1 second' WHERE id = $1`, lease.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE job_attempts SET lease_expires_at = clock_timestamp() - interval '1 second' WHERE job_id = $1 AND attempt_number = $2`, lease.ID, lease.Attempt); err != nil {
		t.Fatal(err)
	}
	next, err := database.ClaimJobKind(ctx, store.AgentTurnRecoveryQueue, lease.Kind, owner, 10*time.Second)
	if err != nil {
		t.Fatalf("reclaim expired %s Job: %v", lease.Kind, err)
	}
	if next == nil {
		makeRecoveryJobDue(t, pool, ctx, lease.ID)
		next, err = database.ClaimJobKind(ctx, store.AgentTurnRecoveryQueue, lease.Kind, owner, 10*time.Second)
		if err != nil {
			t.Fatalf("claim delayed %s retry: %v", lease.Kind, err)
		}
	}
	if next == nil || next.ID != lease.ID || next.Attempt != lease.Attempt+1 {
		t.Fatalf("replacement %s lease = %#v, want Job %s attempt %d", lease.Kind, next, lease.ID, lease.Attempt+1)
	}
	return *next
}

// makeRecoveryJobDue makes a delayed recovery retry claimable now, so retry
// delays chosen by the implementation do not slow the test.
func makeRecoveryJobDue(t *testing.T, pool *pgxpool.Pool, ctx context.Context, jobID string) {
	t.Helper()
	if _, err := pool.Exec(ctx, `UPDATE jobs SET available_at = clock_timestamp() WHERE id = $1 AND status = 'AVAILABLE'`, jobID); err != nil {
		t.Fatal(err)
	}
}

// assertRecoveredResultSettlement requires a settled recovery whose single
// recovered result checkpoint keeps the original execution authority and
// the exact acknowledging recovery job attempt as provenance, an interrupted
// Turn, and no authority credential in any diagnostic artifact.
func assertRecoveredResultSettlement(t *testing.T, pool *pgxpool.Pool, ctx context.Context, original store.AgentTurnLease, recovery, completed store.AgentTurnRecovery, authority store.JobLease) {
	t.Helper()
	if completed.Continuation != "RESULT_CONSUMED" || completed.RecoverySettledAt == nil || completed.ResultJobID == "" {
		t.Fatalf("recovery completion = %#v", completed)
	}
	wantOwnerHash := sha256.Sum256([]byte(original.OwnerToken))
	var executionJobID, executionLeaseOwner, executionLeaseToken string
	var recoveryJobID, recoveryJobKind, recoveryLeaseOwner, recoveryLeaseToken string
	var ownerID, terminalStatus, technical, outcome, terminalError, resultJobID string
	var ownerHash []byte
	var executionAttempt, recoveryAttempt, results int
	if err := pool.QueryRow(ctx, `
SELECT result.execution_job_id::text, result.execution_job_attempt_number, result.execution_job_lease_owner,
       result.execution_job_lease_token::text, result.execution_owner_id, result.execution_owner_token_sha256,
       result.recovery_job_id::text, result.recovery_job_kind, result.recovery_job_attempt_number,
       result.recovery_job_lease_owner, result.recovery_job_lease_token::text, turn.status,
       result.technical::text, COALESCE(turn.outcome::text, ''), COALESCE(turn.last_error, ''),
       result.result_job_id::text,
       (SELECT count(*) FROM agent_turn_results WHERE agent_turn_id = $1)
FROM agent_turn_results AS result
JOIN agent_turns AS turn ON turn.id = result.agent_turn_id AND turn.execution_epoch = result.execution_epoch
WHERE result.agent_turn_id = $1 AND result.execution_epoch = $2`, original.ID, original.ExecutionEpoch).Scan(
		&executionJobID, &executionAttempt, &executionLeaseOwner, &executionLeaseToken, &ownerID, &ownerHash,
		&recoveryJobID, &recoveryJobKind, &recoveryAttempt, &recoveryLeaseOwner, &recoveryLeaseToken, &terminalStatus,
		&technical, &outcome, &terminalError, &resultJobID, &results,
	); err != nil {
		t.Fatal(err)
	}
	if executionJobID != original.JobLease.ID || executionAttempt != original.JobLease.Attempt ||
		executionLeaseOwner != original.JobLease.LeaseOwner || executionLeaseToken != original.JobLease.LeaseToken ||
		ownerID != original.OwnerID || string(ownerHash) != string(wantOwnerHash[:]) ||
		recoveryJobID != authority.ID || recoveryJobKind != authority.Kind || recoveryAttempt != authority.Attempt ||
		recoveryLeaseOwner != authority.LeaseOwner || recoveryLeaseToken != authority.LeaseToken {
		t.Errorf("recovered result authority = execution %s/%d/%s/%s owner %s/%x recovery %s/%s/%d/%s/%s",
			executionJobID, executionAttempt, executionLeaseOwner, executionLeaseToken,
			ownerID, ownerHash, recoveryJobID, recoveryJobKind, recoveryAttempt, recoveryLeaseOwner, recoveryLeaseToken)
	}
	if resultJobID != completed.ResultJobID {
		t.Errorf("recovered result-ready Job = %q, want the published %q", resultJobID, completed.ResultJobID)
	}
	if terminalStatus != string(store.AgentTurnInterrupted) || results != 1 {
		t.Errorf("recovered result = Turn status %s, %d checkpoints", terminalStatus, results)
	}
	for _, secret := range []string{original.OwnerToken, authority.LeaseToken} {
		if strings.Contains(technical, secret) || strings.Contains(outcome, secret) || strings.Contains(terminalError, secret) {
			t.Errorf("recovered result diagnostic artifacts contain authority credential %q", secret)
		}
	}
	if recovery.JobID != original.JobLease.ID {
		t.Errorf("recovery execution job = %s, want %s", recovery.JobID, original.JobLease.ID)
	}
}
