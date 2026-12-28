//go:build integration

package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/retention"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// TestParticipantRetentionRetainsOwnerHierarchyAndCollects covers one
// owner's retention generation end to end: scheduling retains every live
// Session of the owner and captures the immutable target set, the same token
// replays idempotently, another live generation conflicts, collection waits
// for the deadline, finalization requires every target confirmed absent, and
// another owner's Participants stay untouched.
func TestParticipantRetentionRetainsOwnerHierarchyAndCollects(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	fixture := seedAgentSession(t, pool, 2101)
	secondParticipantID, secondSessionID := addOwnerParticipant(t, pool, fixture, 2101)
	neighbor := seedAgentSession(t, pool, 2102)

	deadline := time.Now().UTC().Add(400 * time.Millisecond)
	scheduleRetention(t, database, ctx, fixture.owner, "retention-2101", deadline)
	if err := database.ScheduleParticipantRetention(ctx, fixture.owner, "retention-2101", deadline); err != nil {
		t.Fatalf("replayed ScheduleParticipantRetention() error = %v", err)
	}
	if err := database.ScheduleParticipantRetention(ctx, fixture.owner, "retention-2101", deadline.Add(time.Minute)); !errors.Is(err, store.ErrParticipantRetentionConflict) {
		t.Fatalf("ScheduleParticipantRetention() with another deadline error = %v, want ErrParticipantRetentionConflict", err)
	}
	if err := database.ScheduleParticipantRetention(ctx, fixture.owner, "another-generation", deadline); !errors.Is(err, store.ErrParticipantRetentionConflict) {
		t.Fatalf("second live generation error = %v, want ErrParticipantRetentionConflict", err)
	}
	for _, sessionID := range []string{fixture.sessionID, secondSessionID} {
		if status := sessionStatus(t, pool, ctx, sessionID); status != string(store.AgentSessionRetained) {
			t.Fatalf("Session %s after scheduling = %s, want RETAINED", sessionID, status)
		}
	}
	if status := sessionStatus(t, pool, ctx, neighbor.sessionID); status != string(store.AgentSessionActive) {
		t.Fatalf("neighbor Session after scheduling = %s, want ACTIVE", status)
	}
	if _, err := prepareFixtureAgentTurn(t, database, pool, ctx, fixture.turnSpec()); err == nil {
		t.Fatal("a retained Session admitted a Turn")
	}

	if job, claimed, err := database.ParticipantCollections().ClaimCollection(ctx, "early-collector", time.Minute); err != nil || claimed {
		t.Fatalf("ClaimCollection() before the deadline = (%v, %t, %v), want nothing due", job, claimed, err)
	}
	time.Sleep(time.Until(deadline) + 50*time.Millisecond)
	job := claimCollection(t, database, ctx, "collector")
	targets, err := job.Authorize(ctx)
	if err != nil {
		t.Fatalf("Authorize() error = %v", err)
	}
	want := map[string]bool{
		fixture.assignmentID + "/":                     true,
		fixture.assignmentID + "/" + fixture.sessionID: true,
		secondParticipantID + "/":                      true,
		secondParticipantID + "/" + secondSessionID:    true,
	}
	if len(targets) != len(want) {
		t.Fatalf("authorized targets = %#v, want %d", targets, len(want))
	}
	for _, target := range targets {
		if !want[target.AssignmentID+"/"+target.SessionID] || target.RuntimeStatePath != canonicalRuntimePath(target.AssignmentID) {
			t.Fatalf("authorized target = %#v", target)
		}
	}
	if err := job.Finalize(ctx, targets[:1]); !errors.Is(err, store.ErrParticipantCollectionIncomplete) {
		t.Fatalf("partial Finalize() error = %v, want ErrParticipantCollectionIncomplete", err)
	}
	if err := job.Finalize(ctx, targets); err != nil {
		t.Fatalf("Finalize() error = %v", err)
	}
	if err := job.Finalize(ctx, targets); err != nil {
		t.Fatalf("replayed Finalize() error = %v", err)
	}
	if status, jobStatus := retentionGenerationState(t, pool, ctx, fixture.owner); status != "COLLECTED" || jobStatus != string(store.JobSucceeded) {
		t.Fatalf("collected generation = %s, Job %s", status, jobStatus)
	}
	for _, participantID := range []string{fixture.assignmentID, secondParticipantID} {
		if !participantDeleted(t, pool, ctx, participantID) {
			t.Fatalf("Participant %s survived collection", participantID)
		}
	}
	for _, sessionID := range []string{fixture.sessionID, secondSessionID} {
		if status := sessionStatus(t, pool, ctx, sessionID); status != string(store.AgentSessionDeleted) {
			t.Fatalf("Session %s after collection = %s, want DELETED", sessionID, status)
		}
	}
	if participantDeleted(t, pool, ctx, neighbor.assignmentID) || sessionStatus(t, pool, ctx, neighbor.sessionID) != string(store.AgentSessionActive) {
		t.Fatal("collection touched another owner's Participant")
	}
	if err := database.CancelParticipantRetention(ctx, fixture.owner, "retention-2101"); err != nil {
		t.Fatalf("CancelParticipantRetention() after collection error = %v, want a no-op", err)
	}
}

// TestParticipantRetentionRefusesOwnerWithUnfinishedTurn covers scheduling
// while a Turn of the owner is active, published but unconsumed, or under
// unsettled recovery.
func TestParticipantRetentionRefusesOwnerWithUnfinishedTurn(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// The recovering Turn is fenced first: its expired execution frees the
	// single fixture Turn slot that the active Turn then acquires.
	recovering, _ := fenceExpiredTurn(t, database, pool, ctx, 2112, false)
	active := openLiveTurn(t, database, pool, ctx, 2111)
	for _, lease := range []store.AgentTurnLease{active, recovering} {
		owner := turnOwner(t, pool, ctx, lease)
		if err := database.ScheduleParticipantRetention(ctx, owner, "busy", time.Now()); !errors.Is(err, store.ErrParticipantRetentionBusy) {
			t.Fatalf("ScheduleParticipantRetention() for %s error = %v, want ErrParticipantRetentionBusy", owner.ID, err)
		}
	}
	stop := claimRecoveryJob(t, database, ctx, store.StopStaleRuntimeJobKind, "busy-stop")
	if _, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, stop); err != nil {
		t.Fatal(err)
	}
	owner := turnOwner(t, pool, ctx, recovering)
	if err := database.ScheduleParticipantRetention(ctx, owner, "busy", time.Now()); !errors.Is(err, store.ErrParticipantRetentionBusy) {
		t.Fatalf("ScheduleParticipantRetention() with an unconsumed recovered result error = %v, want ErrParticipantRetentionBusy", err)
	}
	consumeRecoveredResult(t, database, pool, ctx, recovering.ID, recovering.ExecutionEpoch)
	scheduleRetention(t, database, ctx, owner, "after-consumption", time.Now())
}

// TestCancelledRetentionReturnsCreatingSessionWithoutRuntimeIdentity covers
// a Session that never bound a runtime: retention captures it, cancellation
// returns it to CREATING rather than fabricating a runtime identity, and a
// later generation collects it.
func TestCancelledRetentionReturnsCreatingSessionWithoutRuntimeIdentity(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	fixture := seedCreatingAgentSession(t, pool, 2121)

	scheduleRetention(t, database, ctx, fixture.owner, "first", time.Now().Add(time.Hour))
	if status := sessionStatus(t, pool, ctx, fixture.sessionID); status != string(store.AgentSessionRetained) {
		t.Fatalf("CREATING Session after scheduling = %s, want RETAINED", status)
	}
	if err := database.CancelParticipantRetention(ctx, fixture.owner, "first"); err != nil {
		t.Fatalf("CancelParticipantRetention() error = %v", err)
	}
	var status string
	var runtimeAbsent bool
	if err := pool.QueryRow(ctx, `SELECT status, runtime_session_id IS NULL AND runtime_capabilities IS NULL FROM agent_sessions WHERE id = $1`,
		fixture.sessionID).Scan(&status, &runtimeAbsent); err != nil {
		t.Fatal(err)
	}
	if status != string(store.AgentSessionCreating) || !runtimeAbsent {
		t.Fatalf("cancelled CREATING Session = %s (runtime absent %t), want CREATING without runtime identity", status, runtimeAbsent)
	}
	if generation, jobStatus := retentionGenerationState(t, pool, ctx, fixture.owner); generation != "CANCELLED" || jobStatus != string(store.JobCancelled) {
		t.Fatalf("cancelled generation = %s, Job %s", generation, jobStatus)
	}

	scheduleRetention(t, database, ctx, fixture.owner, "second", time.Now())
	collectOwnerParticipants(t, database, ctx, "creating-collector")
	if !participantDeleted(t, pool, ctx, fixture.assignmentID) || sessionStatus(t, pool, ctx, fixture.sessionID) != string(store.AgentSessionDeleted) {
		t.Fatal("second generation did not collect the CREATING Session")
	}
}

// TestCancelledRetentionReturnsReservedUnboundSessionToCreating covers a
// Session whose first launch reserved its runtime identity and then failed
// before the runtime was bound: it keeps runtime_session_id without runtime
// capabilities. Retention captures it, and cancellation returns it to
// CREATING, never to ACTIVE, because no runtime was ever bound. The owner
// can then launch it again: the next Turn reserves the same identity and
// binds the runtime, which activates the Session.
func TestCancelledRetentionReturnsReservedUnboundSessionToCreating(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	fixture := seedCreatingAgentSession(t, pool, 2126)

	turn, err := prepareFixtureAgentTurn(t, database, pool, ctx, fixture.turnSpec())
	if err != nil {
		t.Fatal(err)
	}
	lease, err := acquireFixtureAgentTurn(t, database, pool, ctx, agentTurnExecutionJob(t, pool, ctx, turn), turn.ControlRevision, "reserving-launch", time.Minute, 1)
	if err != nil {
		t.Fatal(err)
	}
	reserved, err := database.ReserveAgentSessionRuntime(ctx, lease)
	if err != nil {
		t.Fatalf("ReserveAgentSessionRuntime() error = %v", err)
	}
	// The launch fails before Bind: the execution closes admission and
	// publishes its pre-launch failure, and the owner consumes it.
	if err := database.CloseMutationAdmission(ctx, lease); err != nil {
		t.Fatalf("pre-launch CloseMutationAdmission() error = %v", err)
	}
	consumeLiveTurn(t, database, ctx, lease, failedTechnicalResult("the Runtime Process exited before it was ready"))
	requireReservedUnboundSession(t, pool, ctx, fixture.sessionID, reserved.RuntimeSessionID, store.AgentSessionCreating)

	scheduleRetention(t, database, ctx, fixture.owner, "reserved-unbound", time.Now().Add(time.Hour))
	if status := sessionStatus(t, pool, ctx, fixture.sessionID); status != string(store.AgentSessionRetained) {
		t.Fatalf("reserved unbound Session after scheduling = %s, want RETAINED", status)
	}
	if err := database.CancelParticipantRetention(ctx, fixture.owner, "reserved-unbound"); err != nil {
		t.Fatalf("CancelParticipantRetention() of a reserved unbound Session error = %v", err)
	}
	requireReservedUnboundSession(t, pool, ctx, fixture.sessionID, reserved.RuntimeSessionID, store.AgentSessionCreating)
	if generation, jobStatus := retentionGenerationState(t, pool, ctx, fixture.owner); generation != "CANCELLED" || jobStatus != string(store.JobCancelled) {
		t.Fatalf("cancelled generation = %s, Job %s", generation, jobStatus)
	}

	// The owner launches the Session again: the same runtime identity is
	// reserved and the bound runtime activates the Session.
	next, err := prepareFixtureAgentTurn(t, database, pool, ctx, fixture.turnSpec())
	if err != nil {
		t.Fatalf("the Session returned to service refused a Turn: %v", err)
	}
	relaunch, err := acquireFixtureAgentTurn(t, database, pool, ctx, agentTurnExecutionJob(t, pool, ctx, next), next.ControlRevision, "relaunch", time.Minute, 1)
	if err != nil {
		t.Fatal(err)
	}
	again, err := database.ReserveAgentSessionRuntime(ctx, relaunch)
	if err != nil || again.RuntimeSessionID != reserved.RuntimeSessionID {
		t.Fatalf("relaunch ReserveAgentSessionRuntime() = (%q, %v), want the reserved identity %q", again.RuntimeSessionID, err, reserved.RuntimeSessionID)
	}
	if _, err := database.BindAgentSessionRuntime(ctx, relaunch, agent.Ready{RuntimeSessionID: again.RuntimeSessionID, Capabilities: json.RawMessage(`{"history_replay":true,"session_continuation":true,"state_format":"pi-session/v3"}`)}); err != nil {
		t.Fatalf("relaunch BindAgentSessionRuntime() error = %v", err)
	}
	if status := sessionStatus(t, pool, ctx, fixture.sessionID); status != string(store.AgentSessionActive) {
		t.Fatalf("Session after the relaunch bound its runtime = %s, want ACTIVE", status)
	}
}

// requireReservedUnboundSession requires the Session to hold the reserved
// runtime identity, no runtime capabilities, and status.
func requireReservedUnboundSession(t *testing.T, pool *pgxpool.Pool, ctx context.Context, sessionID, runtimeSessionID string, status store.AgentSessionStatus) {
	t.Helper()
	var current, runtimeID string
	var unbound bool
	if err := pool.QueryRow(ctx, `SELECT status, COALESCE(runtime_session_id, ''), runtime_capabilities IS NULL FROM agent_sessions WHERE id = $1`,
		sessionID).Scan(&current, &runtimeID, &unbound); err != nil {
		t.Fatal(err)
	}
	if current != string(status) || runtimeID != runtimeSessionID || !unbound {
		t.Fatalf("Session = (%s, runtime %q, unbound %t), want (%s, runtime %q, unbound)", current, runtimeID, unbound, status, runtimeSessionID)
	}
}

// TestCancelBeforeAuthorizationCancelsLeasedGeneration covers cancellation
// racing a collector that claimed but had not authorized: the leased job is
// cancelled, the Sessions return to service, and the stale collector cannot
// authorize.
func TestCancelBeforeAuthorizationCancelsLeasedGeneration(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	fixture := seedAgentSession(t, pool, 2131)
	scheduleRetention(t, database, ctx, fixture.owner, "leased", time.Now())
	job := claimCollection(t, database, ctx, "leased-collector")

	if err := database.CancelParticipantRetention(ctx, fixture.owner, "leased"); err != nil {
		t.Fatalf("CancelParticipantRetention() error = %v", err)
	}
	if _, err := job.Authorize(ctx); !errors.Is(err, retention.ErrCollectionFenceLost) {
		t.Fatalf("Authorize() after cancellation error = %v, want a lost fence", err)
	}
	if status := sessionStatus(t, pool, ctx, fixture.sessionID); status != string(store.AgentSessionActive) {
		t.Fatalf("Session after cancellation = %s, want ACTIVE", status)
	}
	if generation, jobStatus := retentionGenerationState(t, pool, ctx, fixture.owner); generation != "CANCELLED" || jobStatus != string(store.JobCancelled) {
		t.Fatalf("cancelled generation = %s, Job %s", generation, jobStatus)
	}
	if participantDeleted(t, pool, ctx, fixture.assignmentID) {
		t.Fatal("cancelled generation deleted its Participant")
	}
	if _, err := prepareFixtureAgentTurn(t, database, pool, ctx, fixture.turnSpec()); err != nil {
		t.Fatalf("Session returned to service refused a Turn: %v", err)
	}
}

// TestParticipantCollectionAuthorizationIsIrrevocableAndRecoversAfterCollectorCrash
// covers a collector that crashes after authorization: cancellation is
// refused, a replacement reclaims the same immutable targets and finalizes,
// and the crashed collector's lease is fenced.
func TestParticipantCollectionAuthorizationIsIrrevocableAndRecoversAfterCollectorCrash(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 2)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	fixture := seedAgentSession(t, pool, 2141)
	scheduleRetention(t, databases[0], ctx, fixture.owner, "irrevocable", time.Now())
	crashed := claimCollection(t, databases[0], ctx, "crashed-collector")
	authorized, err := crashed.Authorize(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := databases[1].CancelParticipantRetention(ctx, fixture.owner, "irrevocable"); !errors.Is(err, store.ErrParticipantCollectionIrrevocable) {
		t.Fatalf("CancelParticipantRetention() after authorization error = %v, want ErrParticipantCollectionIrrevocable", err)
	}
	expireCollectionLease(t, pool, ctx, fixture.owner)
	replacement := claimCollection(t, databases[1], ctx, "replacement-collector")
	reauthorized, err := replacement.Authorize(ctx)
	if err != nil {
		t.Fatalf("replacement Authorize() error = %v", err)
	}
	if fmt.Sprint(reauthorized) != fmt.Sprint(authorized) {
		t.Fatalf("replacement targets = %#v, want the immutable %#v", reauthorized, authorized)
	}
	if err := crashed.Finalize(ctx, authorized); !errors.Is(err, retention.ErrCollectionFenceLost) {
		t.Fatalf("crashed Finalize() error = %v, want a lost fence", err)
	}
	if err := replacement.Finalize(ctx, reauthorized); err != nil {
		t.Fatalf("replacement Finalize() error = %v", err)
	}
	if generation, jobStatus := retentionGenerationState(t, pool, ctx, fixture.owner); generation != "COLLECTED" || jobStatus != string(store.JobSucceeded) {
		t.Fatalf("recovered collection = %s, Job %s", generation, jobStatus)
	}
}

// TestParticipantCollectionFailureDoesNotTrustCallerClaimOfInvalidTargets
// covers a collector that reports invalid targets the durable state does not
// confirm: the acknowledgment is refused and the job stays leased.
func TestParticipantCollectionFailureDoesNotTrustCallerClaimOfInvalidTargets(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	fixture := seedAgentSession(t, pool, 2151)
	scheduleRetention(t, databases[0], ctx, fixture.owner, "trusted", time.Now())
	job := claimCollection(t, databases[0], ctx, "untrusted-collector")
	if _, err := job.AcknowledgeFailure(ctx, fmt.Errorf("claimed: %w", retention.ErrInvalidCleanupTargets), false, 0); !errors.Is(err, retention.ErrCollectionFenceLost) {
		t.Fatalf("AcknowledgeFailure() with valid targets error = %v, want a refused claim", err)
	}
	if generation, jobStatus := retentionGenerationState(t, pool, ctx, fixture.owner); generation != "SCHEDULED" || jobStatus != string(store.JobLeased) {
		t.Fatalf("generation after an untrusted claim = %s, Job %s", generation, jobStatus)
	}
	if _, err := job.Authorize(ctx); err != nil {
		t.Fatalf("Authorize() after an untrusted claim error = %v", err)
	}
}

// TestParticipantCollectionFinalizationSurvivesWallClockRollbackAfterAuthorization
// covers a database clock that moves backwards between authorization and
// finalization: the recorded deletion time never precedes the authorization
// or the deadline.
func TestParticipantCollectionFinalizationSurvivesWallClockRollbackAfterAuthorization(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	fixture := seedAgentSession(t, pool, 2161)
	scheduleRetention(t, databases[0], ctx, fixture.owner, "rollback", time.Now())
	job := claimCollection(t, databases[0], ctx, "rollback-collector")
	targets, err := job.Authorize(ctx)
	if err != nil {
		t.Fatal(err)
	}
	future := time.Now().UTC().Add(time.Hour).Truncate(time.Microsecond)
	if _, err := pool.Exec(ctx, `
UPDATE participant_retention_generations SET authorized_at = $3
WHERE owner_kind = $1 AND owner_id = $2`, fixture.owner.Kind, fixture.owner.ID, future); err != nil {
		t.Fatal(err)
	}
	if err := job.Finalize(ctx, targets); err != nil {
		t.Fatalf("Finalize() after clock rollback error = %v", err)
	}
	var collectedAt, participantDeletedAt, sessionDeletedAt time.Time
	if err := pool.QueryRow(ctx, `
SELECT generation.collected_at, participant.state_deleted_at, session.state_deleted_at
FROM participant_retention_generations AS generation
JOIN agent_participants AS participant ON participant.owner_kind = generation.owner_kind AND participant.owner_id = generation.owner_id
JOIN agent_sessions AS session ON session.agent_participant_id = participant.id
WHERE generation.owner_kind = $1 AND generation.owner_id = $2`, fixture.owner.Kind, fixture.owner.ID).Scan(
		&collectedAt, &participantDeletedAt, &sessionDeletedAt); err != nil {
		t.Fatal(err)
	}
	if collectedAt.Before(future) || !participantDeletedAt.Equal(collectedAt) || !sessionDeletedAt.Equal(collectedAt) {
		t.Fatalf("collection times = generation %s, Participant %s, Session %s; want not before authorization %s",
			collectedAt, participantDeletedAt, sessionDeletedAt, future)
	}
}

// TestConcurrentParticipantCollectionAuthorizationAndCancelHasOneWinner
// races authorization against cancellation: exactly one of them wins.
func TestConcurrentParticipantCollectionAuthorizationAndCancelHasOneWinner(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 2)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	fixture := seedAgentSession(t, pool, 2171)
	scheduleRetention(t, databases[0], ctx, fixture.owner, "race", time.Now())
	job := claimCollection(t, databases[0], ctx, "racing-collector")

	start := make(chan struct{})
	var wait sync.WaitGroup
	var authorizeErr, cancelErr error
	wait.Add(2)
	go func() {
		defer wait.Done()
		<-start
		_, authorizeErr = job.Authorize(ctx)
	}()
	go func() {
		defer wait.Done()
		<-start
		cancelErr = databases[1].CancelParticipantRetention(ctx, fixture.owner, "race")
	}()
	close(start)
	wait.Wait()
	generation, _ := retentionGenerationState(t, pool, ctx, fixture.owner)
	switch {
	case authorizeErr == nil && errors.Is(cancelErr, store.ErrParticipantCollectionIrrevocable) && generation == "COLLECTING":
	case cancelErr == nil && errors.Is(authorizeErr, retention.ErrCollectionFenceLost) && generation == "CANCELLED":
	default:
		t.Fatalf("race = authorize %v, cancel %v, generation %s; want exactly one winner", authorizeErr, cancelErr, generation)
	}
}

// TestParticipantCollectionRecoveryWaitPreservesFailureBudget covers an
// owner whose Turn recovery is unsettled when collection runs: authorization
// waits, and each confirmed wait leaves the attempt budget intact; a claimed
// wait that durable state does not confirm consumes an attempt.
func TestParticipantCollectionRecoveryWaitPreservesFailureBudget(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	fixture := seedAgentSession(t, pool, 2181)
	scheduleRetention(t, database, ctx, fixture.owner, "recovery-wait", time.Now())
	// Scheduling refuses an owner with unsettled recovery and a retained
	// Session admits no Turn, so the wait is staged by corrupting the
	// immutable owner of a Participant with one.
	recovering, _ := fenceExpiredTurn(t, database, pool, ctx, 2182, false)
	recoveringOwner := turnOwner(t, pool, ctx, recovering)
	movedParticipant := reassignParticipantOwner(t, pool, ctx, recoveringOwner, fixture.owner)

	remainingAttempts := func() int {
		t.Helper()
		var remaining int
		if err := pool.QueryRow(ctx, `
SELECT job.max_attempts - job.attempt_count
FROM participant_retention_generations AS generation JOIN jobs AS job ON job.id = generation.collection_job_id
WHERE generation.owner_kind = $1 AND generation.owner_id = $2`, fixture.owner.Kind, fixture.owner.ID).Scan(&remaining); err != nil {
			t.Fatal(err)
		}
		return remaining
	}
	budget := remainingAttempts()
	for attempt := 1; attempt <= budget+2; attempt++ {
		job := claimCollection(t, database, ctx, fmt.Sprintf("recovery-wait-collector-%d", attempt))
		_, authorizeErr := job.Authorize(ctx)
		if !errors.Is(authorizeErr, store.ErrAgentTurnRecoveryUnsettled) || !errors.Is(authorizeErr, retention.ErrCollectionDeferred) {
			t.Fatalf("Authorize() attempt %d during pending recovery error = %v", attempt, authorizeErr)
		}
		if retry, err := job.AcknowledgeFailure(ctx, authorizeErr, true, 0); err != nil || !retry {
			t.Fatalf("AcknowledgeFailure() attempt %d recovery wait = (%t, %v)", attempt, retry, err)
		}
		if remaining := remainingAttempts(); remaining != budget {
			t.Fatalf("recovery wait attempt %d left %d collection attempts, want %d", attempt, remaining, budget)
		}
	}

	stop := claimRecoveryJob(t, database, ctx, store.StopStaleRuntimeJobKind, "collection-wait-stop")
	if _, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, stop); err != nil {
		t.Fatal(err)
	}
	consumeRecoveredResult(t, database, pool, ctx, recovering.ID, recovering.ExecutionEpoch)
	if moved := reassignParticipantOwner(t, pool, ctx, fixture.owner, recoveringOwner, movedParticipant); moved != movedParticipant {
		t.Fatalf("restored Participant %s, want %s", moved, movedParticipant)
	}
	claimed := claimCollection(t, database, ctx, "recovery-wait-after-settlement")
	if retry, err := claimed.AcknowledgeFailure(ctx, fmt.Errorf("authorize: %w", store.ErrAgentTurnRecoveryUnsettled), true, 0); err != nil || !retry {
		t.Fatalf("AcknowledgeFailure() after settlement = (%t, %v)", retry, err)
	}
	if remaining := remainingAttempts(); remaining != budget-1 {
		t.Fatalf("unconfirmed recovery wait left %d collection attempts, want %d", remaining, budget-1)
	}
	if targets, err := claimCollection(t, database, ctx, "collector-after-settlement").Authorize(ctx); err != nil || len(targets) == 0 {
		t.Fatalf("Authorize() after settled recovery = (%#v, %v)", targets, err)
	}
}

// TestParticipantRetentionWaitsForPendingLiveResult covers a live result
// that was published and is not yet consumed: it still protects the owner's
// retained state and evidence. Scheduling refuses the owner while the result
// is pending; a collection that reaches the owner is not authorized, deletes
// nothing, and each confirmed wait leaves the collection attempt budget
// intact; once the result is consumed, retention proceeds.
func TestParticipantRetentionWaitsForPendingLiveResult(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, lease := prepareLiveResultTurn(t, database, pool, ctx, 2191)
	published := publishLiveResult(t, database, ctx, lease, failedLiveTechnicalResult("runtime transport failed"))
	assertLiveResultPending(t, pool, ctx, lease, published)
	publishedOwner := turnOwner(t, pool, ctx, lease)
	if err := database.ScheduleParticipantRetention(ctx, publishedOwner, "pending-result", time.Now()); !errors.Is(err, store.ErrParticipantRetentionBusy) {
		t.Fatalf("ScheduleParticipantRetention() with a pending live result error = %v, want ErrParticipantRetentionBusy", err)
	}

	// Scheduling refuses an owner with a pending result and a retained
	// Session admits no Turn, so the collection wait is staged by moving the
	// published Turn's Participant to an owner already scheduled.
	fixture := seedAgentSession(t, pool, 2192)
	scheduleRetention(t, database, ctx, fixture.owner, "pending-result-wait", time.Now())
	movedParticipant := reassignParticipantOwner(t, pool, ctx, publishedOwner, fixture.owner)
	remainingAttempts := func() int {
		t.Helper()
		var remaining int
		if err := pool.QueryRow(ctx, `
SELECT job.max_attempts - job.attempt_count
FROM participant_retention_generations AS generation JOIN jobs AS job ON job.id = generation.collection_job_id
WHERE generation.owner_kind = $1 AND generation.owner_id = $2`, fixture.owner.Kind, fixture.owner.ID).Scan(&remaining); err != nil {
			t.Fatal(err)
		}
		return remaining
	}
	budget := remainingAttempts()
	for attempt := 1; attempt <= budget+2; attempt++ {
		job := claimCollection(t, database, ctx, fmt.Sprintf("pending-result-collector-%d", attempt))
		targets, authorizeErr := job.Authorize(ctx)
		if !errors.Is(authorizeErr, store.ErrAgentTurnResultPending) || !errors.Is(authorizeErr, retention.ErrCollectionDeferred) {
			t.Fatalf("Authorize() attempt %d with a pending live result = (%#v, %v), want a deferred ErrAgentTurnResultPending", attempt, targets, authorizeErr)
		}
		if retry, err := job.AcknowledgeFailure(ctx, authorizeErr, true, 0); err != nil || !retry {
			t.Fatalf("AcknowledgeFailure() attempt %d pending-result wait = (%t, %v)", attempt, retry, err)
		}
		if remaining := remainingAttempts(); remaining != budget {
			t.Fatalf("pending-result wait attempt %d left %d collection attempts, want %d", attempt, remaining, budget)
		}
	}
	if generation, _ := retentionGenerationState(t, pool, ctx, fixture.owner); generation != "SCHEDULED" {
		t.Fatalf("generation after refused collection = %s, want SCHEDULED", generation)
	}
	for _, participantID := range []string{fixture.assignmentID, movedParticipant} {
		if participantDeleted(t, pool, ctx, participantID) {
			t.Fatalf("refused collection deleted Participant %s", participantID)
		}
	}
	if stored, err := database.GetAgentTurnResult(ctx, lease.ID, lease.ExecutionEpoch); err != nil || stored.ResultJobID != published.ResultJobID {
		t.Fatalf("checkpoint after refused collection = (%#v, %v), want the pending result", stored, err)
	}
	assertLiveResultPending(t, pool, ctx, lease, published)

	// Consumption ends the protection.
	if moved := reassignParticipantOwner(t, pool, ctx, fixture.owner, publishedOwner, movedParticipant); moved != movedParticipant {
		t.Fatalf("restored Participant %s, want %s", moved, movedParticipant)
	}
	delivery, claimed, err := database.ResultDeliveries().ClaimResult(ctx, conformanceRoute, "pending-result-consumer", time.Minute)
	if err != nil || !claimed || delivery.Result().AgentTurnID != lease.ID {
		t.Fatalf("ClaimResult() = (%v, %t, %v), want the pending live result of %s", delivery, claimed, err, lease.ID)
	}
	if err := delivery.Acknowledge(ctx, turnexecution.ConsumptionReceipt{ID: "receipt-pending-result"}); err != nil {
		t.Fatalf("Acknowledge() error = %v", err)
	}
	scheduleRetention(t, database, ctx, publishedOwner, "after-consumption", time.Now())
}

// reassignParticipantOwner moves the from-owner's Participant (only the one
// named, when given) to the to-owner past the immutability trigger and
// returns its identity. Only a test staging an unreachable state uses it.
func reassignParticipantOwner(t *testing.T, pool *pgxpool.Pool, ctx context.Context, from, to store.Owner, only ...string) string {
	t.Helper()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	filter := ""
	if len(only) == 1 {
		filter = only[0]
	}
	var moved string
	if _, err := tx.Exec(ctx, `ALTER TABLE agent_participants DISABLE TRIGGER agent_participants_binding_immutable`); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, `
UPDATE agent_participants SET owner_kind = $3, owner_id = $4
WHERE owner_kind = $1 AND owner_id = $2 AND ($5 = '' OR id::text = $5) RETURNING id::text`,
		from.Kind, from.ID, to.Kind, to.ID, filter).Scan(&moved); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `ALTER TABLE agent_participants ENABLE TRIGGER agent_participants_binding_immutable`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return moved
}

// scheduleRetention schedules the owner's retention generation.
func scheduleRetention(t *testing.T, database *store.Store, ctx context.Context, owner store.Owner, token string, deadline time.Time) {
	t.Helper()
	if err := database.ScheduleParticipantRetention(ctx, owner, token, deadline); err != nil {
		t.Fatalf("ScheduleParticipantRetention(%s) error = %v", token, err)
	}
}

// claimCollection claims the next due collection job.
func claimCollection(t *testing.T, database *store.Store, ctx context.Context, claimOwner string) retention.CollectionJob {
	t.Helper()
	job, claimed, err := database.ParticipantCollections().ClaimCollection(ctx, claimOwner, time.Minute)
	if err != nil || !claimed {
		t.Fatalf("ClaimCollection(%s) = (%v, %t, %v), want a due collection", claimOwner, job, claimed, err)
	}
	return job
}

// collectOwnerParticipants authorizes and finalizes the next due collection
// and returns its targets.
func collectOwnerParticipants(t *testing.T, database *store.Store, ctx context.Context, claimOwner string) []retention.CleanupTarget {
	t.Helper()
	job := claimCollection(t, database, ctx, claimOwner)
	targets, err := job.Authorize(ctx)
	if err != nil {
		t.Fatalf("Authorize() error = %v", err)
	}
	if err := job.Finalize(ctx, targets); err != nil {
		t.Fatalf("Finalize() error = %v", err)
	}
	return targets
}

// expireCollectionLease expires the owner's leased collection job.
func expireCollectionLease(t *testing.T, pool *pgxpool.Pool, ctx context.Context, owner store.Owner) {
	t.Helper()
	for _, query := range []string{
		`UPDATE jobs SET lease_expires_at = clock_timestamp() - interval '1 second'
WHERE id IN (SELECT collection_job_id FROM participant_retention_generations WHERE owner_kind = $1 AND owner_id = $2)`,
		`UPDATE job_attempts SET lease_expires_at = clock_timestamp() - interval '1 second'
WHERE status = 'LEASED' AND job_id IN (SELECT collection_job_id FROM participant_retention_generations WHERE owner_kind = $1 AND owner_id = $2)`,
	} {
		if _, err := pool.Exec(ctx, query, owner.Kind, owner.ID); err != nil {
			t.Fatal(err)
		}
	}
}

// retentionGenerationState reads the owner's latest retention generation
// status and its collection job status.
func retentionGenerationState(t *testing.T, pool *pgxpool.Pool, ctx context.Context, owner store.Owner) (string, string) {
	t.Helper()
	var generation, job string
	if err := pool.QueryRow(ctx, `
SELECT generation.status, job.status
FROM participant_retention_generations AS generation JOIN jobs AS job ON job.id = generation.collection_job_id
WHERE generation.owner_kind = $1 AND generation.owner_id = $2
ORDER BY generation.created_at DESC LIMIT 1`, owner.Kind, owner.ID).Scan(&generation, &job); err != nil {
		t.Fatalf("read retention generation: %v", err)
	}
	return generation, job
}

func sessionStatus(t *testing.T, pool *pgxpool.Pool, ctx context.Context, sessionID string) string {
	t.Helper()
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM agent_sessions WHERE id = $1`, sessionID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	return status
}

func participantDeleted(t *testing.T, pool *pgxpool.Pool, ctx context.Context, participantID string) bool {
	t.Helper()
	var deleted bool
	if err := pool.QueryRow(ctx, `SELECT state_deleted_at IS NOT NULL FROM agent_participants WHERE id = $1`, participantID).Scan(&deleted); err != nil {
		t.Fatal(err)
	}
	return deleted
}

// turnOwner reads the owner of the Turn's Participant.
func turnOwner(t *testing.T, pool *pgxpool.Pool, ctx context.Context, lease store.AgentTurnLease) store.Owner {
	t.Helper()
	var owner store.Owner
	if err := pool.QueryRow(ctx, `
SELECT participant.owner_kind, participant.owner_id
FROM agent_turns AS turn
JOIN agent_sessions AS session ON session.id = turn.agent_session_id
JOIN agent_participants AS participant ON participant.id = session.agent_participant_id
WHERE turn.id = $1`, lease.ID).Scan(&owner.Kind, &owner.ID); err != nil {
		t.Fatal(err)
	}
	return owner
}

// addOwnerParticipant adds a second live Participant with one ACTIVE Session
// to the fixture's owner.
func addOwnerParticipant(t *testing.T, pool *pgxpool.Pool, fixture agentFixture, number int) (string, string) {
	t.Helper()
	participantID := fmt.Sprintf("49000000-0000-4000-8000-%012d", number*10+5)
	sessionID := fmt.Sprintf("49000000-0000-4000-8000-%012d", number*10+6)
	binding := fixtureRuntimeBinding()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := pool.Exec(ctx, `
INSERT INTO agent_participants (
    id, owner_kind, owner_id, runtime_profile_name, runtime_profile_version,
    runtime_profile_content_sha256, runtime_image_digest, runtime_state_path
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, participantID, fixture.owner.Kind, fixture.owner.ID,
		binding.Name, binding.Version, binding.ContentSHA256, binding.Image, canonicalRuntimePath(participantID)); err != nil {
		t.Fatalf("add owner Participant: %v", err)
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO agent_sessions (
    id, agent_participant_id, session_number, runtime_session_id, runtime_profile_name,
    runtime_profile_version, runtime_profile_content_sha256, runtime_image_digest, runtime_state_path, status, runtime_capabilities
)
VALUES ($1, $2, 1, $8, $3, $4, $5, $6, $7, 'ACTIVE', '{"history_replay":true,"session_continuation":true,"state_format":"pi-session/v3"}')`,
		sessionID, participantID, binding.Name, binding.Version, binding.ContentSHA256, binding.Image, canonicalRuntimePath(participantID), sessionID); err != nil {
		t.Fatalf("add owner Agent Session: %v", err)
	}
	return participantID, sessionID
}

func canonicalRuntimePath(participantID string) string {
	return "assignment-" + participantID + "/runtime-state"
}
