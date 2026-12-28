//go:build integration

package store_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/retention"
	"github.com/jozala/omnigrex/internal/store"
)

func TestParticipantRetentionWorkerWaitsForDeadlineAndLeavesNeighboringAssignmentUntouched(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	fixture := seedAgentSession(t, pool, 61)
	neighbor := seedAgentSession(t, pool, 62)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	observedAt := time.Now().UTC()
	retainUntil := observedAt.Add(time.Hour)
	scheduleRetention(t, databases[0], ctx, fixture.owner, "worker-deadline-retention", retainUntil)
	cleaner := &integrationRetentionCleaner{}
	worker := newIntegrationRetentionWorker(t, databases[0], cleaner, "deadline-worker")

	processed, err := worker.ProcessNext(ctx)
	if err != nil || processed {
		t.Fatalf("ProcessNext() before deadline = (%t, %v), want idle", processed, err)
	}
	if len(cleaner.callsSnapshot()) != 0 {
		t.Fatalf("cleanup before deadline = %#v", cleaner.callsSnapshot())
	}
	passTime(t, pool, ctx, time.Hour)
	processed, err = worker.ProcessNext(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessNext() after deadline = (%t, %v), want collection", processed, err)
	}
	want := []integrationCleanupCall{{assignmentID: fixture.assignmentID, path: canonicalRuntimePath(fixture.assignmentID)}}
	if calls := cleaner.callsSnapshot(); fmt.Sprint(calls) != fmt.Sprint(want) {
		t.Fatalf("cleanup calls = %#v, want %#v", calls, want)
	}

	var collectedGeneration, sessionStatus string
	var assignmentDeletedAt, sessionDeletedAt, neighborDeletedAt *time.Time
	collectedGeneration, _ = retentionGenerationState(t, pool, ctx, fixture.owner)
	if err := pool.QueryRow(ctx, `SELECT state_deleted_at FROM agent_participants WHERE id = $1`, fixture.assignmentID).Scan(&assignmentDeletedAt); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT status, state_deleted_at FROM agent_sessions WHERE id = $1`, fixture.sessionID).Scan(&sessionStatus, &sessionDeletedAt); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT state_deleted_at FROM agent_participants WHERE id = $1`, neighbor.assignmentID).Scan(&neighborDeletedAt); err != nil {
		t.Fatal(err)
	}
	if collectedGeneration != "COLLECTED" || assignmentDeletedAt == nil ||
		sessionStatus != "DELETED" || sessionDeletedAt == nil || neighborDeletedAt != nil {
		t.Errorf("collection = generation %s, Participant %v, Session %s/%v, neighbor deleted %v",
			collectedGeneration, assignmentDeletedAt, sessionStatus, sessionDeletedAt, neighborDeletedAt)
	}
}

func TestParticipantRetentionWorkerTerminallyFailsNonCanonicalTargets(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	fixture := seedAgentSessionWithRuntimeStatePaths(t, pool, 66, "legacy/assignment-state", "legacy/session-state")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	observedAt := time.Now().UTC().Add(-time.Hour)
	scheduleRetention(t, databases[0], ctx, fixture.owner, "worker-invalid-retention", observedAt.Add(time.Minute))
	cleaner := &integrationRetentionCleaner{}
	worker := newIntegrationRetentionWorker(t, databases[0], cleaner, "invalid-target-worker")

	processed, err := worker.ProcessNext(ctx)
	if !processed || !errors.Is(err, retention.ErrInvalidCleanupTargets) {
		t.Fatalf("ProcessNext() = (%t, %v), want terminal invalid targets", processed, err)
	}
	if calls := cleaner.callsSnapshot(); len(calls) != 0 {
		t.Fatalf("cleanup calls = %#v, want none", calls)
	}
	processed, err = worker.ProcessNext(ctx)
	if err != nil || processed {
		t.Fatalf("second ProcessNext() = (%t, %v), want no retry", processed, err)
	}

	var generationStatus, jobStatus, attemptStatus string
	var attemptRetryable, authorizationAbsent bool
	if err := pool.QueryRow(ctx, `
SELECT generation.status, job.status, attempt.status, attempt.retryable,
       generation.authorized_attempt_number IS NULL
           AND generation.authorized_lease_owner IS NULL
           AND generation.authorized_lease_token IS NULL
           AND generation.authorized_at IS NULL
FROM participant_retention_generations AS generation
JOIN jobs AS job ON job.id = generation.collection_job_id
JOIN job_attempts AS attempt ON attempt.job_id = job.id
	WHERE generation.owner_id = $1`, fixture.owner.ID).Scan(
		&generationStatus, &jobStatus, &attemptStatus, &attemptRetryable, &authorizationAbsent); err != nil {
		t.Fatal(err)
	}
	if generationStatus != "SCHEDULED" || jobStatus != string(store.JobFailed) ||
		attemptStatus != "FAILED" || attemptRetryable || !authorizationAbsent {
		t.Fatalf("invalid target outcome = generation %s authorized %t, Job %s, attempt %s retryable %t",
			generationStatus, !authorizationAbsent, jobStatus, attemptStatus, attemptRetryable)
	}
}

func TestParticipantRetentionWorkerTerminallyFailsDurablyInvalidTargets(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name   string
		mutate func(*testing.T, context.Context, *pgxpool.Pool, agentFixture, string, string)
	}{
		{name: "cross-Assignment Session target", mutate: func(t *testing.T, ctx context.Context, pool *pgxpool.Pool, fixture agentFixture, _ string, secondSessionID string) {
			if _, err := pool.Exec(ctx, `
UPDATE participant_retention_targets
SET agent_participant_id = $2, runtime_state_path = $3
WHERE session_id = $1`, secondSessionID, fixture.assignmentID, canonicalRuntimePath(fixture.assignmentID)); err != nil {
				t.Fatalf("cross-wire Session target: %v", err)
			}
		}},
		{name: "omitted Session target", mutate: func(t *testing.T, ctx context.Context, pool *pgxpool.Pool, fixture agentFixture, _, _ string) {
			if _, err := pool.Exec(ctx, `DELETE FROM participant_retention_targets WHERE session_id = $1`, fixture.sessionID); err != nil {
				t.Fatalf("omit Session target: %v", err)
			}
		}},
		{name: "omitted Assignment targets", mutate: func(t *testing.T, ctx context.Context, pool *pgxpool.Pool, _ agentFixture, secondAssignmentID, _ string) {
			if _, err := pool.Exec(ctx, `DELETE FROM participant_retention_targets WHERE agent_participant_id = $1`, secondAssignmentID); err != nil {
				t.Fatalf("omit Assignment targets: %v", err)
			}
		}},
		{name: "mismatched durable image binding", mutate: func(t *testing.T, ctx context.Context, pool *pgxpool.Pool, fixture agentFixture, _, _ string) {
			if _, err := pool.Exec(ctx, `UPDATE agent_sessions SET runtime_image_digest = 'sha256:durable-changed' WHERE id = $1`, fixture.sessionID); err != nil {
				t.Fatalf("change durable Session image binding: %v", err)
			}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			databases, pool := openPhaseFiveStores(t, 1)
			fixture := seedAgentSession(t, pool, 67)
			secondAssignmentID, secondSessionID := addOwnerParticipant(t, pool, fixture, 67)
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()

			observedAt := time.Now().UTC().Add(-time.Hour)
			scheduleRetention(t, databases[0], ctx, fixture.owner, "worker-durable-invalid-retention", observedAt.Add(time.Minute))
			test.mutate(t, ctx, pool, fixture, secondAssignmentID, secondSessionID)
			cleaner := &integrationRetentionCleaner{}
			worker := newIntegrationRetentionWorker(t, databases[0], cleaner, "durable-invalid-target-worker")

			processed, err := worker.ProcessNext(ctx)
			if !processed || !errors.Is(err, retention.ErrInvalidCleanupTargets) {
				t.Fatalf("ProcessNext() = (%t, %v), want terminal invalid targets", processed, err)
			}
			if calls := cleaner.callsSnapshot(); len(calls) != 0 {
				t.Fatalf("cleanup calls = %#v, want none", calls)
			}
			if processed, err = worker.ProcessNext(ctx); err != nil || processed {
				t.Fatalf("second ProcessNext() = (%t, %v), want no retry", processed, err)
			}

			var generationStatus, jobStatus string
			var authorizationAbsent bool
			if err := pool.QueryRow(ctx, `
SELECT generation.status, job.status,
       generation.authorized_attempt_number IS NULL
           AND generation.authorized_lease_owner IS NULL
           AND generation.authorized_lease_token IS NULL
           AND generation.authorized_at IS NULL
FROM participant_retention_generations AS generation
JOIN jobs AS job ON job.id = generation.collection_job_id
WHERE generation.owner_id = $1`, fixture.owner.ID).Scan(
				&generationStatus, &jobStatus, &authorizationAbsent); err != nil {
				t.Fatal(err)
			}
			if generationStatus != "SCHEDULED" || jobStatus != string(store.JobFailed) || !authorizationAbsent {
				t.Fatalf("invalid durable target outcome = generation %s authorized %t, Job %s",
					generationStatus, !authorizationAbsent, jobStatus)
			}
		})
	}
}

func TestParticipantRetentionWorkerRetriesPartialCleanupIdempotentlyAcrossLeaseAttempts(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 2)
	fixture := seedAgentSession(t, pool, 63)
	secondAssignmentID, secondSessionID := addOwnerParticipant(t, pool, fixture, 63)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	observedAt := time.Now().UTC().Add(-time.Hour)
	scheduleRetention(t, databases[0], ctx, fixture.owner, "worker-partial-retention", observedAt.Add(time.Minute))
	cleanupFailure := errors.New("runtime-state volume temporarily unavailable")
	cleaner := &integrationRetentionCleaner{results: []error{nil, cleanupFailure}}
	firstWorker := newIntegrationRetentionWorker(t, databases[0], cleaner, "partial-worker-one")

	processed, err := firstWorker.ProcessNext(ctx)
	if !processed || !errors.Is(err, cleanupFailure) {
		t.Fatalf("first ProcessNext() = (%t, %v), want partial cleanup failure", processed, err)
	}
	var jobStatus, generationStatus string
	var firstDeletedAt, secondDeletedAt *time.Time
	if err := pool.QueryRow(ctx, `SELECT job.status FROM participant_retention_generations AS generation JOIN jobs AS job ON job.id = generation.collection_job_id WHERE generation.owner_id = $1`, fixture.owner.ID).Scan(&jobStatus); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT status FROM participant_retention_generations WHERE owner_id = $1`, fixture.owner.ID).Scan(&generationStatus); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT state_deleted_at FROM agent_participants WHERE id = $1`, fixture.assignmentID).Scan(&firstDeletedAt); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT state_deleted_at FROM agent_participants WHERE id = $1`, secondAssignmentID).Scan(&secondDeletedAt); err != nil {
		t.Fatal(err)
	}
	if jobStatus != "AVAILABLE" || generationStatus != "COLLECTING" || firstDeletedAt != nil || secondDeletedAt != nil {
		t.Fatalf("partial durable state = Job %s, generation %s, deleted (%v, %v)", jobStatus, generationStatus, firstDeletedAt, secondDeletedAt)
	}

	passTime(t, pool, ctx, 5*time.Millisecond)
	secondWorker := newIntegrationRetentionWorker(t, databases[1], cleaner, "partial-worker-two")
	processed, err = secondWorker.ProcessNext(ctx)
	if err != nil || !processed {
		t.Fatalf("retry ProcessNext() = (%t, %v), want collection", processed, err)
	}
	wantCalls := []integrationCleanupCall{
		{assignmentID: fixture.assignmentID, path: canonicalRuntimePath(fixture.assignmentID)},
		{assignmentID: secondAssignmentID, path: canonicalRuntimePath(secondAssignmentID)},
		{assignmentID: fixture.assignmentID, path: canonicalRuntimePath(fixture.assignmentID)},
		{assignmentID: secondAssignmentID, path: canonicalRuntimePath(secondAssignmentID)},
	}
	if calls := cleaner.callsSnapshot(); fmt.Sprint(calls) != fmt.Sprint(wantCalls) {
		t.Fatalf("cleanup calls across attempts = %#v, want %#v", calls, wantCalls)
	}
	var attempts, assignments, sessions int
	if err := pool.QueryRow(ctx, `
SELECT (SELECT count(*) FROM job_attempts AS attempt JOIN jobs AS job ON job.id = attempt.job_id
        WHERE job.retention_generation_id IN (SELECT id FROM participant_retention_generations WHERE owner_id = $1)),
       (SELECT count(*) FROM agent_participants WHERE owner_id = $1),
       (SELECT count(*) FROM agent_sessions WHERE agent_participant_id IN ($2, $3))`,
		fixture.owner.ID, fixture.assignmentID, secondAssignmentID).Scan(&attempts, &assignments, &sessions); err != nil {
		t.Fatal(err)
	}
	var firstSessionDeletedAt, secondSessionDeletedAt *time.Time
	if err := pool.QueryRow(ctx, `SELECT state_deleted_at FROM agent_sessions WHERE id = $1`, fixture.sessionID).Scan(&firstSessionDeletedAt); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT state_deleted_at FROM agent_sessions WHERE id = $1`, secondSessionID).Scan(&secondSessionDeletedAt); err != nil {
		t.Fatal(err)
	}
	if attempts != 2 || assignments != 2 || sessions != 2 || firstSessionDeletedAt == nil || secondSessionDeletedAt == nil {
		t.Errorf("retained history = attempts %d, Assignments %d, Sessions %d, deleted (%v, %v)",
			attempts, assignments, sessions, firstSessionDeletedAt, secondSessionDeletedAt)
	}
}

func TestParticipantRetentionWorkerContinuesAuthorizedCollectionAfterExhaustion(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	fixture := seedAgentSession(t, pool, 64)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	observedAt := time.Now().UTC().Add(-time.Hour)
	scheduleRetention(t, databases[0], ctx, fixture.owner, "worker-exhaustion-retention", observedAt.Add(time.Minute))
	cleanupFailure := errors.New("runtime-state cleanup unavailable")
	cleaner := &integrationRetentionCleaner{results: []error{cleanupFailure, cleanupFailure, cleanupFailure}}
	worker := newIntegrationRetentionWorker(t, databases[0], cleaner, "exhaustion-worker")
	for attempt := 1; attempt <= 3; attempt++ {
		processed, err := worker.ProcessNext(ctx)
		if !processed || !errors.Is(err, cleanupFailure) {
			t.Fatalf("ProcessNext() attempt %d = (%t, %v)", attempt, processed, err)
		}
		passTime(t, pool, ctx, 5*time.Millisecond)
	}
	processed, err := worker.ProcessNext(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessNext() after exhaustion = (%t, %v), want successful continuation", processed, err)
	}

	var jobStatus, generationStatus, sessionStatus string
	var assignmentDeletedAt, sessionDeletedAt *time.Time
	var attempts int
	if err := pool.QueryRow(ctx, `SELECT job.status FROM participant_retention_generations AS generation JOIN jobs AS job ON job.id = generation.collection_job_id WHERE generation.owner_id = $1`, fixture.owner.ID).Scan(&jobStatus); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT status FROM participant_retention_generations WHERE owner_id = $1`, fixture.owner.ID).Scan(&generationStatus); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT state_deleted_at FROM agent_participants WHERE id = $1`, fixture.assignmentID).Scan(&assignmentDeletedAt); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT status, state_deleted_at FROM agent_sessions WHERE id = $1`, fixture.sessionID).Scan(&sessionStatus, &sessionDeletedAt); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM job_attempts AS attempt JOIN jobs AS job ON job.id = attempt.job_id WHERE job.retention_generation_id IN (SELECT id FROM participant_retention_generations WHERE owner_id = $1)`, fixture.owner.ID).Scan(&attempts); err != nil {
		t.Fatal(err)
	}
	if jobStatus != "SUCCEEDED" || generationStatus != "COLLECTED" || attempts != 4 ||
		sessionStatus != "DELETED" || assignmentDeletedAt == nil || sessionDeletedAt == nil {
		t.Errorf("continued collection = Job %s, generation %s, attempts %d, Participant %v, Session %s/%v",
			jobStatus, generationStatus, attempts, assignmentDeletedAt, sessionStatus, sessionDeletedAt)
	}
}

func TestParticipantRetentionFinalAttemptCrashAfterDeletionContinuesToFinalize(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	fixture := seedAgentSession(t, pool, 65)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	observedAt := time.Now().UTC().Add(-time.Hour)
	scheduleRetention(t, databases[0], ctx, fixture.owner, "worker-final-crash-retention", observedAt.Add(time.Minute))
	cleanupFailure := errors.New("runtime-state cleanup temporarily unavailable")
	cleaner := &integrationRetentionCleaner{results: []error{cleanupFailure, cleanupFailure}}
	worker := newIntegrationRetentionWorker(t, databases[0], cleaner, "final-crash-worker")
	for attempt := 1; attempt <= 2; attempt++ {
		processed, err := worker.ProcessNext(ctx)
		if !processed || !errors.Is(err, cleanupFailure) {
			t.Fatalf("cleanup attempt %d = (%t, %v)", attempt, processed, err)
		}
		passTime(t, pool, ctx, 2*time.Millisecond)
	}
	crashed, claimed, err := databases[0].ParticipantCollections().ClaimCollection(ctx, "crashed-final-attempt", time.Minute)
	if err != nil || !claimed {
		t.Fatalf("claim final attempt = (%v, %t, %v)", crashed, claimed, err)
	}
	authorized, err := crashed.Authorize(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := cleaner.CollectParticipant(ctx, fixture.assignmentID); err != nil {
		t.Fatalf("simulate final-attempt physical deletion: %v", err)
	}
	if len(authorized) == 0 {
		t.Fatal("final attempt had no authorized cleanup targets")
	}
	passTime(t, pool, ctx, time.Minute)
	replacement := newIntegrationRetentionWorker(t, databases[0], cleaner, "final-crash-replacement")
	if processed, err := replacement.ProcessNext(ctx); err != nil || processed {
		t.Fatalf("expired final-attempt reclaim = (%t, %v), want delayed continuation", processed, err)
	}
	passTime(t, pool, ctx, irrevocableRetryWait)
	if processed, err := replacement.ProcessNext(ctx); err != nil || !processed {
		t.Fatalf("post-crash continuation = (%t, %v)", processed, err)
	}

	var generationStatus, jobStatus string
	var attempts int
	if err := pool.QueryRow(ctx, `
SELECT generation.status, job.status
FROM participant_retention_generations AS generation
JOIN jobs AS job ON job.id = generation.collection_job_id
WHERE generation.owner_id = $1`, fixture.owner.ID).Scan(&generationStatus, &jobStatus); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM job_attempts AS attempt JOIN jobs AS job ON job.id = attempt.job_id WHERE job.retention_generation_id IN (SELECT id FROM participant_retention_generations WHERE owner_id = $1)`, fixture.owner.ID).Scan(&attempts); err != nil {
		t.Fatal(err)
	}
	if generationStatus != "COLLECTED" || jobStatus != string(store.JobSucceeded) || attempts != 4 || len(cleaner.callsSnapshot()) != 4 {
		t.Fatalf("post-crash collection = generation %s, Job %s, attempts %d, cleanup calls %d",
			generationStatus, jobStatus, attempts, len(cleaner.callsSnapshot()))
	}
}

func newIntegrationRetentionWorker(t *testing.T, database *store.Store, cleaner *integrationRetentionCleaner, owner string) *retention.Worker {
	t.Helper()
	worker, err := retention.NewWorker(database.ParticipantCollections(), cleaner, retention.WorkerConfig{
		ClaimOwner: owner, LeaseDuration: unattendedLease, HeartbeatInterval: unattendedLease / 2,
		IdlePollInterval: time.Millisecond, RetryDelay: time.Microsecond,
	})
	if err != nil {
		t.Fatalf("NewWorker() error = %v", err)
	}
	return worker
}

type integrationCleanupCall struct {
	assignmentID string
	path         string
}

type integrationRetentionCleaner struct {
	mutex     sync.Mutex
	calls     []integrationCleanupCall
	results   []error
	alwaysErr error
}

// irrevocableRetryWait is a little longer than the pause of one second before a collection
// that nothing may cancel any longer continues.
const irrevocableRetryWait = 1100 * time.Millisecond

func (cleaner *integrationRetentionCleaner) CollectParticipant(_ context.Context, assignmentID string) error {
	path := "assignment-" + assignmentID + "/runtime-state"
	cleaner.mutex.Lock()
	defer cleaner.mutex.Unlock()
	cleaner.calls = append(cleaner.calls, integrationCleanupCall{assignmentID: assignmentID, path: path})
	if len(cleaner.results) != 0 {
		result := cleaner.results[0]
		cleaner.results = cleaner.results[1:]
		return result
	}
	return cleaner.alwaysErr
}

func (cleaner *integrationRetentionCleaner) callsSnapshot() []integrationCleanupCall {
	cleaner.mutex.Lock()
	defer cleaner.mutex.Unlock()
	return append([]integrationCleanupCall(nil), cleaner.calls...)
}
