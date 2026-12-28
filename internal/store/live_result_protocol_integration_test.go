//go:build integration

package store_test

// Boundary scenarios for the durable live result protocol (phase-one plan
// sections 6.4, 7.3 to 7.5): publication of the immutable technical result
// under the execution lease, its result-ready job, and startup validation of
// the routes bound to admitted and pending work.

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// TestLiveResultPublicationTransfersOwnershipAndReplaysByTurnEpoch covers the
// publication transaction: one checkpoint and one result-ready job keyed by
// the Turn/epoch, the Turn kept pending (SETTLING, active, not completed)
// without execution lease fields, the execution Job completed, the execution
// slot released, and the execution authority revoked. Replay of the same
// technical result returns the same checkpoint and job; a different result
// for the same identity is rejected. Expired-execution recovery must not
// treat the published Turn as an uncompleted prompt.
func TestLiveResultPublicationTransfersOwnershipAndReplaysByTurnEpoch(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 2)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	_, lease := prepareLiveResultTurn(t, database, pool, ctx, 1601)
	technical := failedLiveTechnicalResult("runtime transport failed")

	published, err := database.PublishAgentTurnResult(ctx, lease, technical)
	if err != nil {
		t.Fatalf("PublishAgentTurnResult() error = %v", err)
	}
	if published.AgentTurnID != lease.ID || published.ExecutionEpoch != lease.ExecutionEpoch ||
		published.Route != store.AgentTurnResultRoute(conformanceRoute) ||
		published.ResultJobID == "" || published.Digest == "" || published.PublishedAt.IsZero() {
		t.Fatalf("published checkpoint = %#v", published)
	}
	if published.Technical.PromptError != technical.PromptError || published.Technical.PromptDiagnostic != technical.PromptDiagnostic {
		t.Fatalf("checkpoint technical facts = %#v, want %#v", published.Technical, technical)
	}
	assertLiveResultPending(t, pool, ctx, lease, published)

	replayed, err := database.PublishAgentTurnResult(ctx, lease, technical)
	if err != nil {
		t.Fatalf("replayed PublishAgentTurnResult() error = %v", err)
	}
	if replayed.ResultJobID != published.ResultJobID || replayed.Digest != published.Digest ||
		!replayed.PublishedAt.Equal(published.PublishedAt) {
		t.Fatalf("replayed checkpoint = %#v, want %#v", replayed, published)
	}
	stored, err := databases[1].GetAgentTurnResult(ctx, lease.ID, lease.ExecutionEpoch)
	if err != nil || stored.ResultJobID != published.ResultJobID || stored.Digest != published.Digest ||
		stored.Route != store.AgentTurnResultRoute(conformanceRoute) {
		t.Fatalf("GetAgentTurnResult() = (%#v, %v), want %#v", stored, err, published)
	}
	if _, err := database.PublishAgentTurnResult(ctx, lease, failedLiveTechnicalResult("a different ending")); !errors.Is(err, store.ErrAgentTurnResultConflict) {
		t.Fatalf("conflicting PublishAgentTurnResult() error = %v, want ErrAgentTurnResultConflict", err)
	}
	assertLiveResultPending(t, pool, ctx, lease, published)

	// Ownership left the execution worker: its fence and heartbeat are gone,
	// and losing them does not start infrastructure recovery.
	if err := database.ValidateTurnFence(ctx, lease); !errors.Is(err, store.ErrAgentTurnFenceLost) {
		t.Errorf("ValidateTurnFence() after publication error = %v, want ErrAgentTurnFenceLost", err)
	}
	if _, err := database.RefreshAgentTurnLease(ctx, lease, time.Second); !errors.Is(err, store.ErrAgentTurnFenceLost) {
		t.Errorf("RefreshAgentTurnLease() after publication error = %v, want ErrAgentTurnFenceLost", err)
	}
	if _, recovered, err := databases[1].ClaimAndRecoverExpiredAgentTurn(ctx); err != nil || recovered {
		t.Errorf("ClaimAndRecoverExpiredAgentTurn() over a published result = (recovered %t, %v)", recovered, err)
	}
	_, _ = databases[1].RecoverExpiredAgentTurn(ctx, lease.ID, lease.ExecutionEpoch)
	assertLiveResultPending(t, pool, ctx, lease, published)

	// The pending result keeps Session exclusion.
	session, err := database.GetAgentSession(ctx, lease.AgentSessionID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.TransferAgentSessionControl(ctx, session.ID, session.ControlRevision, store.SessionControlHuman, "human-1601"); err == nil {
		t.Error("TransferAgentSessionControl() while the live result is pending succeeded")
	}
	if current, err := database.GetAgentSession(ctx, session.ID); err != nil || current.ControlOwner != store.SessionControlAutomation ||
		current.ControlRevision != session.ControlRevision {
		t.Errorf("Session control after refused transfer = (%#v, %v)", current, err)
	}
}

// TestLiveResultPublicationRequiresClosedBarriersAndCurrentAuthority covers
// the barriers checked by the publication transaction. An open mutation
// admission, an unresolved mutation, a stale owner token, and an execution
// already fenced by expired-execution recovery must each leave no checkpoint
// and no result-ready job.
func TestLiveResultPublicationRequiresClosedBarriersAndCurrentAuthority(t *testing.T) {
	t.Parallel()
	t.Run("open mutation admission", func(t *testing.T) {
		databases, pool := openPhaseFiveStores(t, 1)
		database := databases[0]
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		lease := openLiveTurn(t, database, pool, ctx, 1611)
		if _, err := database.PublishAgentTurnResult(ctx, lease, failedLiveTechnicalResult("admission open")); err == nil {
			t.Fatal("PublishAgentTurnResult() with open mutation admission succeeded")
		}
		assertNoLiveResult(t, pool, ctx, lease)
	})

	t.Run("unresolved mutation", func(t *testing.T) {
		databases, pool := openPhaseFiveStores(t, 1)
		database := databases[0]
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		lease := openLiveTurn(t, database, pool, ctx, 1612)
		mutation, err := database.ReserveMutation(ctx, lease, store.MutationSpec{
			OperationID: "ambiguous-before-publication", ToolName: "post_message",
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
		if err := database.CloseMutationAdmissionWithPromptEvidence(ctx, lease, "", "FAILURE"); err != nil {
			t.Fatal(err)
		}
		if _, err := database.PublishAgentTurnResult(ctx, lease, failedLiveTechnicalResult("mutation unresolved")); !errors.Is(err, store.ErrAgentTurnMutationsUnsettled) {
			t.Fatalf("PublishAgentTurnResult() with an unresolved mutation error = %v, want ErrAgentTurnMutationsUnsettled", err)
		}
		assertNoLiveResult(t, pool, ctx, lease)
	})

	t.Run("stale owner token", func(t *testing.T) {
		databases, pool := openPhaseFiveStores(t, 1)
		database := databases[0]
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_, lease := prepareLiveResultTurn(t, database, pool, ctx, 1613)
		stale := lease
		stale.OwnerToken = "16130000-0000-4000-8000-000000000001"
		if _, err := database.PublishAgentTurnResult(ctx, stale, failedLiveTechnicalResult("stale owner")); !errors.Is(err, store.ErrAgentTurnFenceLost) {
			t.Fatalf("PublishAgentTurnResult() with a stale owner token error = %v, want ErrAgentTurnFenceLost", err)
		}
		assertNoLiveResult(t, pool, ctx, lease)
	})

	t.Run("expired-execution recovery published first", func(t *testing.T) {
		databases, pool := openPhaseFiveStores(t, 1)
		database := databases[0]
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_, lease := prepareLiveResultTurn(t, database, pool, ctx, 1614)
		expireAgentTurnExecution(t, pool, ctx, lease.JobLease.ID, lease.ID)
		recovery, err := database.RecoverExpiredAgentTurn(ctx, lease.ID, lease.ExecutionEpoch)
		if err != nil || recovery.StopRuntimeJobID == "" {
			t.Fatalf("RecoverExpiredAgentTurn() = (%#v, %v)", recovery, err)
		}
		if _, err := database.PublishAgentTurnResult(ctx, lease, failedLiveTechnicalResult("late live publication")); !errors.Is(err, store.ErrAgentTurnFenceLost) {
			t.Fatalf("PublishAgentTurnResult() after expired recovery error = %v, want ErrAgentTurnFenceLost", err)
		}
		assertNoLiveResult(t, pool, ctx, lease)
		var stopJobs int
		if err := pool.QueryRow(ctx, `
SELECT count(*) FROM jobs WHERE agent_turn_id = $1 AND execution_epoch = $2 AND kind = $3 AND status = 'AVAILABLE'`,
			lease.ID, lease.ExecutionEpoch, store.StopStaleRuntimeJobKind).Scan(&stopJobs); err != nil {
			t.Fatal(err)
		}
		if stopJobs != 1 {
			t.Fatalf("recovery stop Jobs after refused publication = %d, want 1", stopJobs)
		}
	})
}

// TestPendingLiveResultsDoNotOccupyExecutionCapacity covers the capacity
// distinction: an executing Turn occupies the configured limit, a published
// pending result releases its slot in the publication transaction, and the
// pending result still excludes another Turn from its own Session.
func TestPendingLiveResultsDoNotOccupyExecutionCapacity(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	_, executing := prepareLiveResultTurn(t, database, pool, ctx, 1651)
	other := seedAgentSession(t, pool, 1652)
	queued, err := prepareFixtureAgentTurn(t, database, pool, ctx, other.turnSpec())
	if err != nil {
		t.Fatal(err)
	}
	queuedJob := agentTurnExecutionJob(t, pool, ctx, queued)
	if err := prioritizeFixtureJob(pool, ctx, queuedJob.ID, store.AgentTurnQueue, store.RunAgentTurnJobKind); err != nil {
		t.Fatal(err)
	}
	if _, acquired, err := database.ClaimAndAcquireAgentTurn(ctx, "capacity-1652", 20*time.Second, 1); err != nil || acquired {
		t.Fatalf("ClaimAndAcquireAgentTurn() while another Turn executes = (acquired %t, %v), want capacity-limited", acquired, err)
	}

	published := publishLiveResult(t, database, ctx, executing, failedLiveTechnicalResult("runtime transport failed"))
	assertLiveResultPending(t, pool, ctx, executing, published)
	acquired, ok, err := database.ClaimAndAcquireAgentTurn(ctx, "capacity-1652", 20*time.Second, 1)
	if err != nil || !ok || acquired.ID != queued.ID {
		t.Fatalf("ClaimAndAcquireAgentTurn() with only a pending result = (%#v, %t, %v), want Turn %s", acquired.AgentTurn, ok, err, queued.ID)
	}
	var slots, pendingSlots int
	if err := pool.QueryRow(ctx, `
SELECT count(*), count(*) FILTER (WHERE agent_turn_id = $1) FROM agent_turn_slots`, executing.ID).Scan(&slots, &pendingSlots); err != nil {
		t.Fatal(err)
	}
	if slots != 1 || pendingSlots != 0 {
		t.Fatalf("execution slots = %d (pending result %d), want only the executing Turn", slots, pendingSlots)
	}
}

// TestStartupResultRouteValidationFailsClosed covers startup validation of
// result routes bound to admitted intents and pending results. An admitted or
// published route without a registered consumer fails closed and leaves the
// pending work unchanged. Validation succeeds once nothing pending uses an
// unregistered route.
func TestStartupResultRouteValidationFailsClosed(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	_, lease := prepareLiveResultTurn(t, database, pool, ctx, 1671)
	route := store.AgentTurnResultRoute(conformanceRoute)

	if err := database.ValidateAgentTurnResultRoutes(ctx); !errors.Is(err, store.ErrAgentTurnResultRouteUnregistered) {
		t.Fatalf("ValidateAgentTurnResultRoutes() with an admitted route and no consumer error = %v, want ErrAgentTurnResultRouteUnregistered", err)
	}
	if err := database.ValidateAgentTurnResultRoutes(ctx, route); err != nil {
		t.Fatalf("ValidateAgentTurnResultRoutes(route) with an admitted Turn error = %v", err)
	}

	published := publishLiveResult(t, database, ctx, lease, failedLiveTechnicalResult("runtime transport failed"))
	if err := database.ValidateAgentTurnResultRoutes(ctx, store.AgentTurnResultRoute("UNREGISTERED_CONSUMER")); !errors.Is(err, store.ErrAgentTurnResultRouteUnregistered) {
		t.Fatalf("ValidateAgentTurnResultRoutes() with a pending result and another consumer error = %v, want ErrAgentTurnResultRouteUnregistered", err)
	}
	assertLiveResultPending(t, pool, ctx, lease, published)
	if stored, err := database.GetAgentTurnResult(ctx, lease.ID, lease.ExecutionEpoch); err != nil || stored.Route != route {
		t.Fatalf("checkpoint route after failed validation = (%#v, %v)", stored, err)
	}
	if err := database.ValidateAgentTurnResultRoutes(ctx, route); err != nil {
		t.Fatalf("ValidateAgentTurnResultRoutes(route) with a pending result error = %v", err)
	}

	delivery, claimed, err := database.ResultDeliveries().ClaimResult(ctx, conformanceRoute, "consumer-1671", time.Minute)
	if err != nil || !claimed {
		t.Fatalf("ClaimResult() = (%v, %t, %v)", delivery, claimed, err)
	}
	if err := delivery.Acknowledge(ctx, turnexecution.ConsumptionReceipt{ID: "receipt-1671"}); err != nil {
		t.Fatal(err)
	}
	if err := database.ValidateAgentTurnResultRoutes(ctx); err != nil {
		t.Fatalf("ValidateAgentTurnResultRoutes() with nothing pending error = %v", err)
	}
}

// openLiveTurn returns a live Turn with mutation admission open.
func openLiveTurn(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, number int) store.AgentTurnLease {
	t.Helper()
	return acquireGatewayTurn(t, database, pool, seedAgentSession(t, pool, number), "live-result-runtime").Lease
}

// prepareLiveResultTurn returns a live Turn whose prompt ended with a
// recorded transport failure and whose mutation admission is closed: the
// state in which the execution worker publishes its technical result.
func prepareLiveResultTurn(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, number int) (agentFixture, store.AgentTurnLease) {
	t.Helper()
	fixture := seedAgentSession(t, pool, number)
	lease := acquireGatewayTurn(t, database, pool, fixture, "live-result-runtime").Lease
	if err := database.CloseMutationAdmissionWithPromptEvidence(ctx, lease, "", "FAILURE"); err != nil {
		t.Fatalf("CloseMutationAdmissionWithPromptEvidence() error = %v", err)
	}
	return fixture, lease
}

func failedLiveTechnicalResult(diagnostic string) store.AgentTurnTechnicalResult {
	return store.AgentTurnTechnicalResult{PromptError: "FAILURE", PromptDiagnostic: "Agent prompt failed: " + diagnostic}
}

func completedLiveTechnicalResult() store.AgentTurnTechnicalResult {
	return store.AgentTurnTechnicalResult{PromptResponse: &agent.Outcome{Admitted: true, Status: agent.Completed}}
}

// liveResultFootprint is the durable state a publication or consumption of
// one live result may change.
type liveResultFootprint struct {
	TurnStatus         string
	TurnActive         bool
	TurnCompleted      bool
	TurnOwned          bool
	ExecutionJobStatus string
	ResultJobStatus    string
	ResultJobs         int
	Slots              int
	RecoveryJobs       int
}

func readLiveResultFootprint(t *testing.T, pool *pgxpool.Pool, ctx context.Context, lease store.AgentTurnLease, resultJobID string) liveResultFootprint {
	t.Helper()
	var footprint liveResultFootprint
	if err := pool.QueryRow(ctx, `
SELECT turn.status, turn.active, turn.completed_at IS NOT NULL,
       turn.owner_id IS NOT NULL OR turn.owner_token IS NOT NULL OR turn.lease_expires_at IS NOT NULL,
       execution.status,
       COALESCE((SELECT status FROM jobs WHERE id = $3::uuid), ''),
       (SELECT count(*) FROM jobs WHERE agent_turn_id = turn.id AND execution_epoch = turn.execution_epoch AND kind = $4),
       (SELECT count(*) FROM agent_turn_slots WHERE agent_turn_id = turn.id),
       (SELECT count(*) FROM jobs WHERE agent_turn_id = turn.id AND execution_epoch = turn.execution_epoch AND queue = $5
            AND kind IN ($6, $7))
FROM agent_turns AS turn
JOIN jobs AS execution ON execution.agent_turn_id = turn.id AND execution.execution_epoch = turn.execution_epoch
 AND execution.kind = 'RUN_AGENT_TURN'
WHERE turn.id = $1 AND turn.execution_epoch = $2`,
		lease.ID, lease.ExecutionEpoch, nullableLiveResultJobID(resultJobID), store.ConsumeAgentTurnResultJobKind,
		store.AgentTurnRecoveryQueue, store.StopStaleRuntimeJobKind, store.ReconcileAgentTurnMutationsJobKind).Scan(
		&footprint.TurnStatus, &footprint.TurnActive, &footprint.TurnCompleted, &footprint.TurnOwned,
		&footprint.ExecutionJobStatus, &footprint.ResultJobStatus, &footprint.ResultJobs, &footprint.Slots,
		&footprint.RecoveryJobs); err != nil {
		t.Fatalf("read live result footprint: %v", err)
	}
	return footprint
}

func nullableLiveResultJobID(id string) any {
	if id == "" {
		return nil
	}
	return id
}

// assertLiveResultPending requires the normal pending-result representation:
// one checkpoint and one available result-ready job for the Turn/epoch, the
// Turn SETTLING, active, and not completed without execution lease fields,
// the execution Job completed, its slot released, and no recovery.
func assertLiveResultPending(t *testing.T, pool *pgxpool.Pool, ctx context.Context, lease store.AgentTurnLease, published store.AgentTurnResult) {
	t.Helper()
	assertLiveResultPendingWithDelivery(t, pool, ctx, lease, published, store.JobAvailable)
}

func assertLiveResultPendingWithDelivery(t *testing.T, pool *pgxpool.Pool, ctx context.Context, lease store.AgentTurnLease, published store.AgentTurnResult, deliveryStatus store.JobStatus) {
	t.Helper()
	footprint := readLiveResultFootprint(t, pool, ctx, lease, published.ResultJobID)
	if footprint.TurnStatus != string(store.AgentTurnSettling) || !footprint.TurnActive || footprint.TurnCompleted || footprint.TurnOwned ||
		footprint.ExecutionJobStatus != string(store.JobSucceeded) || footprint.ResultJobStatus != string(deliveryStatus) ||
		footprint.ResultJobs != 1 || footprint.Slots != 0 || footprint.RecoveryJobs != 0 {
		t.Fatalf("pending live result footprint = %+v", footprint)
	}
	var queue string
	if err := pool.QueryRow(ctx, `SELECT queue FROM jobs WHERE id = $1`, published.ResultJobID).Scan(&queue); err != nil {
		t.Fatal(err)
	}
	if queue != store.AgentTurnResultQueue {
		t.Fatalf("result-ready Job queue = %s, want %s", queue, store.AgentTurnResultQueue)
	}
}

// assertNoLiveResult requires that a refused publication left no result-ready
// job and did not transfer execution ownership.
func assertNoLiveResult(t *testing.T, pool *pgxpool.Pool, ctx context.Context, lease store.AgentTurnLease) {
	t.Helper()
	footprint := readLiveResultFootprint(t, pool, ctx, lease, "")
	if footprint.ResultJobs != 0 || footprint.ExecutionJobStatus == string(store.JobSucceeded) {
		t.Fatalf("refused publication footprint = %+v", footprint)
	}
}

// publishLiveResult publishes a technical result as scenario setup and
// requires the checkpoint to carry its Turn/epoch and result-ready job identity.
func publishLiveResult(t *testing.T, database *store.Store, ctx context.Context, lease store.AgentTurnLease, technical store.AgentTurnTechnicalResult) store.AgentTurnResult {
	t.Helper()
	published, err := database.PublishAgentTurnResult(ctx, lease, technical)
	if err != nil || published.AgentTurnID != lease.ID || published.ExecutionEpoch != lease.ExecutionEpoch || published.ResultJobID == "" {
		t.Fatalf("PublishAgentTurnResult() = (%#v, %v), want the result for %s/%d with its result-ready job", published, err, lease.ID, lease.ExecutionEpoch)
	}
	return published
}
