//go:build integration

package store_test

// Boundary scenarios for the durable live result protocol (phase-one plan
// sections 6.4, 7.3 to 7.5; delivery slice S6). They are written against the
// API the plan names or implies; the names below are the assumed contract.
//
// Package store:
//
//	type AgentTurnResultRoute string
//	const LegacyAgentTurnResultRoute AgentTurnResultRoute     // registered by composition, bound at admission
//	const AgentTurnResultQueue = "..."                        // queue of result-ready jobs
//	const ConsumeAgentTurnResultJobKind = "..."               // legacy route's result-ready job kind
//	var ErrAgentTurnResultConflict          // same Turn/epoch, different technical result
//	var ErrAgentTurnResultPending           // evidence protected by a pending result
//	var ErrAgentTurnResultRouteUnregistered // startup found a route without a registered consumer
//
//	// AgentTurnTechnicalResult carries technical completion facts only; it is
//	// not a Workflow outcome. Field meanings mirror agentturn.OutcomeReconciliation.
//	type AgentTurnTechnicalResult struct {
//		PromptResponse           *agent.Outcome
//		PromptError              string // turnexecution.PromptErrorClassification value
//		PromptDiagnostic         string
//		PromptProviderDiagnostic *agent.ProviderDiagnostic
//		Capture                  execution.CaptureRef
//	}
//
//	// AgentTurnResult is the immutable checkpoint; its identity is the Turn/epoch.
//	type AgentTurnResult struct {
//		AgentTurnID    string
//		ExecutionEpoch int64
//		WorkflowID     string
//		Route          AgentTurnResultRoute
//		ResultJobID    string
//		Digest         string
//		Technical      AgentTurnTechnicalResult
//		PublishedAt    time.Time
//	}
//
//	func (*Store) PublishAgentTurnResult(context.Context, AgentTurnLease, AgentTurnTechnicalResult) (AgentTurnResult, error)
//	func (*Store) GetAgentTurnResult(ctx context.Context, turnID string, epoch int64) (AgentTurnResult, error)
//	func (*Store) ConsumeAgentTurnResult(context.Context, JobLease, AgentTurnSettlementObservation) (AgentTurnSettlement, error)
//	func (*Store) HandAgentTurnResultToCorroboration(ctx context.Context, lease JobLease, sourceInvocationID, failureCode string) (TerminalCorroboration, error)
//	func (*Store) ValidateAgentTurnResultRoutes(ctx context.Context, registered ...AgentTurnResultRoute) error
//
// The result-ready job is an ordinary jobs row carrying the Turn identity in
// agent_turn_id and execution_epoch. Package agentturn (consumer worker) is
// described in live_result_delivery_integration_test.go.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/workflow"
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
	databases, pool := openPhaseFiveStores(t, 2)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	fixture, lease := prepareLiveResultTurn(t, database, pool, ctx, 1601)
	technical := failedLiveTechnicalResult("runtime transport failed")

	published, err := database.PublishAgentTurnResult(ctx, lease, technical)
	if err != nil {
		t.Fatalf("PublishAgentTurnResult() error = %v", err)
	}
	if published.AgentTurnID != lease.ID || published.ExecutionEpoch != lease.ExecutionEpoch ||
		published.WorkflowID != fixture.workflowID || published.Route != store.LegacyAgentTurnResultRoute ||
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
		stored.Route != store.LegacyAgentTurnResultRoute {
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

	// The pending result keeps Session and Workflow exclusion.
	session, err := database.GetAgentSessionForParticipant(ctx, lease.AgentParticipantID)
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
	t.Run("open mutation admission", func(t *testing.T) {
		databases, pool := openPhaseFiveStores(t, 1)
		database := databases[0]
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_, lease, _ := prepareOpenSettlementTurn(t, database, pool, ctx, 1611, workflow.RoleDeveloper, "")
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
		_, lease, _ := prepareOpenSettlementTurn(t, database, pool, ctx, 1612, workflow.RoleDeveloper, "")
		mutation, err := database.ReserveMutation(ctx, lease, store.MutationSpec{
			OperationID: "ambiguous-before-publication", ToolName: "comment_on_issue",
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

// TestLiveResultConsumptionAppliesLegacyPolicyOnceUnderDeliveryAuthority
// covers the legacy consumption transaction under the result-ready job lease:
// a forged delivery lease is refused, the first consumption applies the
// legacy settlement policy, budget, successor, and Turn finalization once and
// acknowledges delivery atomically, a lost acknowledgment replays the same
// receipt, and a consumer whose expired delivery lease was reclaimed cannot
// apply the result a second time.
func TestLiveResultConsumptionAppliesLegacyPolicyOnceUnderDeliveryAuthority(t *testing.T) {
	t.Run("exactly once with replay", func(t *testing.T) {
		databases, pool := openPhaseFiveStores(t, 1)
		database := databases[0]
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		fixture, lease := prepareLiveResultTurn(t, database, pool, ctx, 1621)
		published := publishLiveResult(t, database, ctx, lease, failedLiveTechnicalResult("runtime transport failed"))
		delivery := claimLiveResultDelivery(t, database, ctx, "consumer-1621")
		if delivery.ID != published.ResultJobID || delivery.AgentTurnID != lease.ID || delivery.ExecutionEpoch != lease.ExecutionEpoch {
			t.Fatalf("claimed delivery = %#v, want result Job %s for %s/%d", delivery, published.ResultJobID, lease.ID, lease.ExecutionEpoch)
		}
		observation := failedSettlementObservation("runtime transport failed")

		forged := delivery
		forged.LeaseToken = "16210000-0000-4000-8000-000000000001"
		if _, err := database.ConsumeAgentTurnResult(ctx, forged, observation); !errors.Is(err, store.ErrJobLeaseLost) {
			t.Fatalf("ConsumeAgentTurnResult() with a forged delivery lease error = %v, want ErrJobLeaseLost", err)
		}
		assertLiveResultPendingUnderDelivery(t, pool, ctx, lease, published)

		settled, err := database.ConsumeAgentTurnResult(ctx, delivery, observation)
		if err != nil {
			t.Fatalf("ConsumeAgentTurnResult() error = %v", err)
		}
		if settled.AgentTurnID != lease.ID || settled.ExecutionEpoch != lease.ExecutionEpoch ||
			settled.Reason != workflow.ReasonInfrastructureRetry || settled.State != workflow.StateDeveloping ||
			settled.SuccessorJobID == "" {
			t.Fatalf("consumed settlement = %#v", settled)
		}
		consumed := readLiveResultFootprint(t, pool, ctx, lease, published.ResultJobID)
		if consumed.ResultJobStatus != string(store.JobSucceeded) || consumed.TurnActive || !consumed.TurnCompleted ||
			consumed.TurnStatus != string(store.AgentTurnFailed) || consumed.Settlements != 1 || consumed.Successors != 1 ||
			consumed.InfrastructureFailures != 1 || consumed.Slots != 0 || consumed.RecoveryJobs != 0 {
			t.Fatalf("consumed result footprint = %+v", consumed)
		}

		replayed, err := database.ConsumeAgentTurnResult(ctx, delivery, observation)
		if err != nil || replayed.ID != settled.ID || replayed.SuccessorJobID != settled.SuccessorJobID {
			t.Fatalf("replayed ConsumeAgentTurnResult() = (%#v, %v), want %#v", replayed, err, settled)
		}
		conflicting := observation
		conflicting.Diagnostic = "a different interpretation"
		if _, err := database.ConsumeAgentTurnResult(ctx, delivery, conflicting); err == nil {
			t.Fatal("conflicting ConsumeAgentTurnResult() replay succeeded")
		}
		if after := readLiveResultFootprint(t, pool, ctx, lease, published.ResultJobID); after != consumed {
			t.Fatalf("replay changed the consumed result:\n before %+v\n after  %+v", consumed, after)
		}
		if again, err := database.ClaimJobKind(ctx, store.AgentTurnResultQueue, store.ConsumeAgentTurnResultJobKind, "consumer-1621-again", time.Minute); err != nil || again != nil {
			t.Fatalf("claim after consumption = (%#v, %v), want no delivery (Workflow %s)", again, err, fixture.workflowID)
		}
	})

	t.Run("reclaimed delivery lease", func(t *testing.T) {
		databases, pool := openPhaseFiveStores(t, 2)
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_, lease := prepareLiveResultTurn(t, databases[0], pool, ctx, 1622)
		published := publishLiveResult(t, databases[0], ctx, lease, failedLiveTechnicalResult("runtime transport failed"))
		first := claimLiveResultDelivery(t, databases[0], ctx, "consumer-1622-first")
		expirePhaseNineJob(t, pool, ctx, first)
		second := claimLiveResultDelivery(t, databases[1], ctx, "consumer-1622-second")
		if second.ID != first.ID || second.Attempt <= first.Attempt {
			t.Fatalf("reclaimed delivery = %#v after %#v", second, first)
		}
		observation := failedSettlementObservation("runtime transport failed")
		if _, err := databases[1].ConsumeAgentTurnResult(ctx, second, observation); err != nil {
			t.Fatalf("ConsumeAgentTurnResult() by the reclaiming consumer error = %v", err)
		}
		if _, err := databases[0].ConsumeAgentTurnResult(ctx, first, observation); !errors.Is(err, store.ErrJobLeaseLost) {
			t.Fatalf("ConsumeAgentTurnResult() by the expired consumer error = %v, want ErrJobLeaseLost", err)
		}
		footprint := readLiveResultFootprint(t, pool, ctx, lease, published.ResultJobID)
		if footprint.Settlements != 1 || footprint.Successors != 1 || footprint.InfrastructureFailures != 1 ||
			footprint.ResultJobStatus != string(store.JobSucceeded) {
			t.Fatalf("duplicate delivery footprint = %+v", footprint)
		}
	})
}

// TestLiveResultConsumptionRollbackLeavesResultPending forces the legacy
// consumption transaction to fail after interpretation (a conflicting live
// successor already exists). The rollback must leave the result pending with
// no settlement, budget charge, successor, or Turn finalization, and a later
// consumption must apply it exactly once.
func TestLiveResultConsumptionRollbackLeavesResultPending(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	fixture, lease := prepareLiveResultTurn(t, database, pool, ctx, 1631)
	published := publishLiveResult(t, database, ctx, lease, failedLiveTechnicalResult("runtime transport failed"))
	const forcedSuccessor = "16310000-0000-4000-8000-000000000001"
	if _, err := pool.Exec(ctx, `
INSERT INTO jobs (id, queue, kind, payload, status, max_attempts, idempotency_key,
                  workflow_id, workflow_attempt_id)
VALUES ($1, 'workflow', 'PREPARE_AGENT_TURN', '{}'::jsonb, 'AVAILABLE', 3, 'forced-live-successor-1631', $2, $3)`,
		forcedSuccessor, fixture.workflowID, fixture.attemptID); err != nil {
		t.Fatal(err)
	}
	delivery := claimLiveResultDelivery(t, database, ctx, "consumer-1631")
	observation := failedSettlementObservation("runtime transport failed")
	if _, err := database.ConsumeAgentTurnResult(ctx, delivery, observation); err == nil {
		t.Fatal("ConsumeAgentTurnResult() with a conflicting live successor succeeded")
	}
	rolledBack := readLiveResultFootprint(t, pool, ctx, lease, published.ResultJobID)
	if rolledBack.ResultJobStatus == string(store.JobSucceeded) || rolledBack.TurnStatus != string(store.AgentTurnSettling) ||
		!rolledBack.TurnActive || rolledBack.TurnCompleted || rolledBack.Settlements != 0 ||
		rolledBack.InfrastructureFailures != 0 || rolledBack.Successors != 0 || rolledBack.HandoffJobs != 0 {
		t.Fatalf("rolled-back consumption footprint = %+v", rolledBack)
	}
	if stored, err := database.GetAgentTurnResult(ctx, lease.ID, lease.ExecutionEpoch); err != nil || stored.ResultJobID != published.ResultJobID {
		t.Fatalf("checkpoint after rollback = (%#v, %v)", stored, err)
	}

	if _, err := pool.Exec(ctx, `DELETE FROM jobs WHERE id = $1`, forcedSuccessor); err != nil {
		t.Fatal(err)
	}
	settled, err := database.ConsumeAgentTurnResult(ctx, delivery, observation)
	if err != nil || settled.SuccessorJobID == "" {
		t.Fatalf("ConsumeAgentTurnResult() after rollback = (%#v, %v)", settled, err)
	}
	applied := readLiveResultFootprint(t, pool, ctx, lease, published.ResultJobID)
	if applied.ResultJobStatus != string(store.JobSucceeded) || applied.TurnActive || applied.Settlements != 1 ||
		applied.Successors != 1 || applied.InfrastructureFailures != 1 {
		t.Fatalf("consumption after rollback footprint = %+v", applied)
	}
}

// TestLiveResultCorroborationHandoffIsTheDeliveryReceipt covers a consumer
// whose fresh evidence is temporarily unavailable. Under result-job authority
// alone, with no execution owner token, it hands the result to bounded
// terminal corroboration keyed by the same Turn/epoch; inserting that record
// acknowledges delivery in the same transaction. The verifier then settles the
// original Turn under its own Job authority, re-anchored away from the old
// execution owner.
func TestLiveResultCorroborationHandoffIsTheDeliveryReceipt(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	const number = 1641
	lease, mutation, proposal := prepareCompletedReviewRequestTurn(t, database, pool, ctx, number)
	published := publishLiveResult(t, database, ctx, lease, completedLiveTechnicalResult())
	delivery := claimLiveResultDelivery(t, database, ctx, "consumer-1641")

	pending, err := database.HandAgentTurnResultToCorroboration(ctx, delivery, mutation.ID, "transient_transport")
	if err != nil {
		t.Fatalf("HandAgentTurnResultToCorroboration() error = %v", err)
	}
	if pending.TurnID != lease.ID || pending.ExecutionEpoch != lease.ExecutionEpoch ||
		pending.SourceInvocationID != mutation.ID || pending.VerificationJobID == "" {
		t.Fatalf("corroboration hand-off = %#v", pending)
	}
	assertLiveResultCorroborating(t, pool, ctx, lease, published.ResultJobID, pending.VerificationJobID)

	again, err := database.HandAgentTurnResultToCorroboration(ctx, delivery, mutation.ID, "transient_transport")
	if err == nil && again.VerificationJobID != pending.VerificationJobID {
		t.Fatalf("replayed hand-off = %#v, want verifier %s", again, pending.VerificationJobID)
	}
	if err != nil && !errors.Is(err, store.ErrJobLeaseLost) {
		t.Fatalf("replayed hand-off error = %v, want the same receipt or ErrJobLeaseLost", err)
	}
	assertLiveResultCorroborating(t, pool, ctx, lease, published.ResultJobID, pending.VerificationJobID)
	if redelivered, err := database.ClaimJobKind(ctx, store.AgentTurnResultQueue, store.ConsumeAgentTurnResultJobKind, "consumer-1641-again", time.Minute); err != nil || redelivered != nil {
		t.Fatalf("claim after corroboration hand-off = (%#v, %v), want no delivery", redelivered, err)
	}

	verifier, err := database.ClaimJobKind(ctx, store.AgentTurnRecoveryQueue, store.VerifyTerminalIntentJobKind, "verifier-1641", time.Minute)
	if err != nil || verifier == nil || verifier.ID != pending.VerificationJobID {
		t.Fatalf("claim verifier = (%#v, %v), want %s", verifier, err, pending.VerificationJobID)
	}
	context, err := database.GetTerminalCorroborationContext(ctx, *verifier)
	if err != nil || context.Checkpoint.TurnID != lease.ID || context.Execution.Turn.ID != lease.ID ||
		len(context.Mutations) != 1 || context.Mutations[0].ID != mutation.ID {
		t.Fatalf("GetTerminalCorroborationContext() after hand-off = (%#v, %v)", context, err)
	}
	observation := successfulSettlementObservation(workflow.TurnOutcomeChangeProposalReady, proposal)
	observation.Completion.Outcome = json.RawMessage(`{"admitted":true,"status":"completed"}`)
	settled, err := database.SettleTerminalCorroboration(ctx, *verifier, observation)
	if err != nil || settled.AgentTurnID != lease.ID || settled.RecoveryJobID != verifier.ID || settled.State == "" {
		t.Fatalf("SettleTerminalCorroboration() after hand-off = (%#v, %v)", settled, err)
	}
	var turnStatus string
	var active bool
	var settlements int
	if err := pool.QueryRow(ctx, `
SELECT status, active, (SELECT count(*) FROM agent_turn_settlements WHERE agent_turn_id = turn.id)
FROM agent_turns AS turn WHERE id = $1`, lease.ID).Scan(&turnStatus, &active, &settlements); err != nil {
		t.Fatal(err)
	}
	if turnStatus != string(store.AgentTurnSucceeded) || active || settlements != 1 {
		t.Fatalf("verified Turn = %s active %t settlements %d", turnStatus, active, settlements)
	}
}

// TestPendingLiveResultsDoNotOccupyExecutionCapacity covers the capacity
// distinction: an executing Turn occupies the configured limit, a published
// pending result releases its slot in the publication transaction, and the
// pending result still excludes another writer from its own Workflow.
func TestPendingLiveResultsDoNotOccupyExecutionCapacity(t *testing.T) {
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

// TestAssignmentCollectionWaitsForPendingLiveResult covers collection
// authorization while a live result is pending. Collection must not be
// authorized and must not delete evidence; the collector's acknowledgment of
// that refusal is a wait that preserves the collection Job's failure budget.
func TestAssignmentCollectionWaitsForPendingLiveResult(t *testing.T) {
	const number = 1661
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	fixture, lease := prepareLiveResultTurn(t, database, pool, ctx, number)
	published := publishLiveResult(t, database, ctx, lease, failedLiveTechnicalResult("runtime transport failed"))
	settleClosureAroundPendingLiveResult(t, database, pool, ctx, number, lease, published)

	remainingAttempts := func() int {
		t.Helper()
		var remaining int
		if err := pool.QueryRow(ctx, `SELECT max_attempts - attempt_count FROM jobs WHERE workflow_id = $1 AND kind = $2`,
			fixture.workflowID, store.CollectAssignmentsJobKind).Scan(&remaining); err != nil {
			t.Fatal(err)
		}
		return remaining
	}
	budget := remainingAttempts()
	for attempt := 1; attempt <= budget+2; attempt++ {
		collection, err := database.ClaimJobKind(ctx, store.WorkflowActionQueue, store.CollectAssignmentsJobKind,
			fmt.Sprintf("pending-result-collector-%d", attempt), time.Minute)
		if err != nil || collection == nil {
			t.Fatalf("claim due Assignment collection attempt %d = (%#v, %v)", attempt, collection, err)
		}
		_, authorizeErr := database.AuthorizeAssignmentCollection(ctx, *collection)
		if !errors.Is(authorizeErr, store.ErrAgentTurnResultPending) {
			t.Fatalf("AuthorizeAssignmentCollection() attempt %d with a pending live result error = %v, want ErrAgentTurnResultPending", attempt, authorizeErr)
		}
		acknowledgement, err := database.AcknowledgeAssignmentCollectionFailure(ctx, *collection,
			fmt.Errorf("authorize Assignment collection: %w", authorizeErr), true, 0)
		if err != nil || !acknowledgement.RetryScheduled || acknowledgement.EscalationScheduled {
			t.Fatalf("AcknowledgeAssignmentCollectionFailure() attempt %d pending-result wait = (%#v, %v)", attempt, acknowledgement, err)
		}
		if remaining := remainingAttempts(); remaining != budget {
			t.Fatalf("pending-result wait attempt %d left %d collection attempts, want %d", attempt, remaining, budget)
		}
	}
	var collecting, deletedAssignments int
	if err := pool.QueryRow(ctx, `
SELECT (SELECT count(*) FROM assignment_retention_generations WHERE workflow_id = $1 AND status <> 'SCHEDULED'),
       (SELECT count(*) FROM agent_participants WHERE workflow_id = $1 AND state_deleted_at IS NOT NULL)`,
		fixture.workflowID).Scan(&collecting, &deletedAssignments); err != nil {
		t.Fatal(err)
	}
	if collecting != 0 || deletedAssignments != 0 {
		t.Fatalf("refused collection changed retention: %d generations past SCHEDULED, %d deleted Assignments", collecting, deletedAssignments)
	}
	if stored, err := database.GetAgentTurnResult(ctx, lease.ID, lease.ExecutionEpoch); err != nil || stored.ResultJobID != published.ResultJobID {
		t.Fatalf("checkpoint after refused collection = (%#v, %v)", stored, err)
	}
}

// TestStartupResultRouteValidationFailsClosed covers startup validation of
// result routes bound to admitted intents and pending results. An admitted or
// published route without a registered consumer fails closed and leaves the
// pending work unchanged; it is neither discarded nor mapped to the legacy
// consumer. Validation succeeds once nothing pending uses an unregistered route.
func TestStartupResultRouteValidationFailsClosed(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	_, lease := prepareLiveResultTurn(t, database, pool, ctx, 1671)

	if err := database.ValidateAgentTurnResultRoutes(ctx); !errors.Is(err, store.ErrAgentTurnResultRouteUnregistered) {
		t.Fatalf("ValidateAgentTurnResultRoutes() with an admitted legacy route and no consumer error = %v, want ErrAgentTurnResultRouteUnregistered", err)
	}
	if err := database.ValidateAgentTurnResultRoutes(ctx, store.LegacyAgentTurnResultRoute); err != nil {
		t.Fatalf("ValidateAgentTurnResultRoutes(legacy) with an admitted Turn error = %v", err)
	}

	published := publishLiveResult(t, database, ctx, lease, failedLiveTechnicalResult("runtime transport failed"))
	if err := database.ValidateAgentTurnResultRoutes(ctx, store.AgentTurnResultRoute("UNREGISTERED_CONSUMER")); !errors.Is(err, store.ErrAgentTurnResultRouteUnregistered) {
		t.Fatalf("ValidateAgentTurnResultRoutes() with a pending legacy result and another consumer error = %v, want ErrAgentTurnResultRouteUnregistered", err)
	}
	assertLiveResultPending(t, pool, ctx, lease, published)
	if stored, err := database.GetAgentTurnResult(ctx, lease.ID, lease.ExecutionEpoch); err != nil || stored.Route != store.LegacyAgentTurnResultRoute {
		t.Fatalf("checkpoint route after failed validation = (%#v, %v)", stored, err)
	}
	if err := database.ValidateAgentTurnResultRoutes(ctx, store.LegacyAgentTurnResultRoute); err != nil {
		t.Fatalf("ValidateAgentTurnResultRoutes(legacy) with a pending result error = %v", err)
	}

	delivery := claimLiveResultDelivery(t, database, ctx, "consumer-1671")
	if _, err := database.ConsumeAgentTurnResult(ctx, delivery, failedSettlementObservation("runtime transport failed")); err != nil {
		t.Fatal(err)
	}
	if err := database.ValidateAgentTurnResultRoutes(ctx); err != nil {
		t.Fatalf("ValidateAgentTurnResultRoutes() with nothing pending error = %v", err)
	}
}

// prepareLiveResultTurn returns a live Developer Turn whose prompt ended with a
// recorded transport failure and whose mutation admission is closed: the
// state in which the execution worker publishes its technical result.
func prepareLiveResultTurn(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, number int) (agentFixture, store.AgentTurnLease) {
	t.Helper()
	fixture, lease, _ := prepareOpenSettlementTurn(t, database, pool, ctx, number, workflow.RoleDeveloper, "")
	if err := database.CloseMutationAdmissionWithPromptEvidence(ctx, lease, "", "FAILURE"); err != nil {
		t.Fatalf("CloseMutationAdmissionWithPromptEvidence() error = %v", err)
	}
	return fixture, lease
}

// prepareCompletedReviewRequestTurn returns a live Developer Turn whose prompt
// completed after one successful request_review mutation, with mutation
// admission closed.
func prepareCompletedReviewRequestTurn(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, number int) (store.AgentTurnLease, store.MutationReservation, *store.AgentTurnSettlementChangeProposal) {
	t.Helper()
	_, lease, proposal := prepareOpenSettlementTurn(t, database, pool, ctx, number, workflow.RoleDeveloper, "review-head")
	mutation, err := database.ReserveMutation(ctx, lease, store.MutationSpec{
		OperationID: "live-result-review", ToolName: "request_review",
		Request:         json.RawMessage(`{"operation_id":"live-result-review","summary":"Ready"}`),
		ExternalService: "omnigrex", ExternalResourceID: fmt.Sprintf("%d:%s", proposal.RepositoryID, proposal.HeadRef),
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
	return lease, mutation, proposal
}

func failedLiveTechnicalResult(diagnostic string) store.AgentTurnTechnicalResult {
	return store.AgentTurnTechnicalResult{PromptError: "FAILURE", PromptDiagnostic: "Agent prompt failed: " + diagnostic}
}

func completedLiveTechnicalResult() store.AgentTurnTechnicalResult {
	return store.AgentTurnTechnicalResult{PromptResponse: &agent.Outcome{Admitted: true, Status: agent.Completed}}
}

func claimLiveResultDelivery(t *testing.T, database *store.Store, ctx context.Context, owner string) store.JobLease {
	t.Helper()
	delivery, err := database.ClaimJobKind(ctx, store.AgentTurnResultQueue, store.ConsumeAgentTurnResultJobKind, owner, time.Minute)
	if err != nil || delivery == nil {
		t.Fatalf("claim result delivery %s = (%#v, %v)", owner, delivery, err)
	}
	return *delivery
}

// liveResultFootprint is the durable state a publication, consumption, or
// retirement of one live result may change.
type liveResultFootprint struct {
	TurnStatus             string
	TurnActive             bool
	TurnCompleted          bool
	TurnOwned              bool
	ExecutionJobStatus     string
	ResultJobStatus        string
	ResultJobs             int
	Slots                  int
	Settlements            int
	Successors             int
	RecoveryJobs           int
	HandoffJobs            int
	InfrastructureFailures int
	WorkflowHandoff        bool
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
       (SELECT count(*) FROM agent_turn_settlements WHERE agent_turn_id = turn.id),
       (SELECT count(*) FROM jobs WHERE workflow_id = turn.workflow_id AND kind = 'PREPARE_AGENT_TURN'
            AND agent_turn_settlement_id IS NOT NULL),
       (SELECT count(*) FROM jobs WHERE agent_turn_id = turn.id AND execution_epoch = turn.execution_epoch AND queue = $5
            AND kind IN ($6, $7)),
       (SELECT count(*) FROM jobs WHERE workflow_id = turn.workflow_id
            AND kind IN ('PUBLISH_HUMAN_HANDOFF', 'ESCALATE_WORKFLOW_ACTION_FAILURE')),
       attempt.infrastructure_failures,
       workflow.human_handoff_reason IS NOT NULL
FROM agent_turns AS turn
JOIN jobs AS execution ON execution.agent_turn_id = turn.id AND execution.execution_epoch = turn.execution_epoch
 AND execution.kind = 'RUN_AGENT_TURN'
JOIN workflow_attempts AS attempt ON attempt.id = turn.workflow_attempt_id
JOIN workflows AS workflow ON workflow.id = turn.workflow_id
WHERE turn.id = $1 AND turn.execution_epoch = $2`,
		lease.ID, lease.ExecutionEpoch, nullableLiveResultJobID(resultJobID), store.ConsumeAgentTurnResultJobKind,
		store.AgentTurnRecoveryQueue, store.StopStaleRuntimeJobKind, store.ReconcileAgentTurnMutationsJobKind).Scan(
		&footprint.TurnStatus, &footprint.TurnActive, &footprint.TurnCompleted, &footprint.TurnOwned,
		&footprint.ExecutionJobStatus, &footprint.ResultJobStatus, &footprint.ResultJobs, &footprint.Slots,
		&footprint.Settlements, &footprint.Successors, &footprint.RecoveryJobs, &footprint.HandoffJobs,
		&footprint.InfrastructureFailures, &footprint.WorkflowHandoff); err != nil {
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
// the execution Job completed, its slot released, and no settlement,
// successor, recovery, or budget charge yet.
func assertLiveResultPending(t *testing.T, pool *pgxpool.Pool, ctx context.Context, lease store.AgentTurnLease, published store.AgentTurnResult) {
	t.Helper()
	assertLiveResultPendingWithDelivery(t, pool, ctx, lease, published, store.JobAvailable)
}

// assertLiveResultPendingUnderDelivery requires the same pending footprint
// while a consumer holds the result-ready job lease: a refused delivery
// attempt must neither apply the result nor release the claimed job.
func assertLiveResultPendingUnderDelivery(t *testing.T, pool *pgxpool.Pool, ctx context.Context, lease store.AgentTurnLease, published store.AgentTurnResult) {
	t.Helper()
	assertLiveResultPendingWithDelivery(t, pool, ctx, lease, published, store.JobLeased)
}

func assertLiveResultPendingWithDelivery(t *testing.T, pool *pgxpool.Pool, ctx context.Context, lease store.AgentTurnLease, published store.AgentTurnResult, deliveryStatus store.JobStatus) {
	t.Helper()
	footprint := readLiveResultFootprint(t, pool, ctx, lease, published.ResultJobID)
	if footprint.TurnStatus != string(store.AgentTurnSettling) || !footprint.TurnActive || footprint.TurnCompleted || footprint.TurnOwned ||
		footprint.ExecutionJobStatus != string(store.JobSucceeded) || footprint.ResultJobStatus != string(deliveryStatus) ||
		footprint.ResultJobs != 1 || footprint.Slots != 0 || footprint.Settlements != 0 || footprint.Successors != 0 ||
		footprint.RecoveryJobs != 0 || footprint.HandoffJobs != 0 || footprint.InfrastructureFailures != 0 {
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
	if footprint.ResultJobs != 0 || footprint.Settlements != 0 || footprint.Successors != 0 ||
		footprint.ExecutionJobStatus == string(store.JobSucceeded) {
		t.Fatalf("refused publication footprint = %+v", footprint)
	}
}

// assertLiveResultCorroborating requires the corroboration hand-off: delivery
// acknowledged, one pending corroboration for the Turn/epoch with an
// available verifier, the Turn still active and excluded, and no settlement.
func assertLiveResultCorroborating(t *testing.T, pool *pgxpool.Pool, ctx context.Context, lease store.AgentTurnLease, resultJobID, verificationJobID string) {
	t.Helper()
	footprint := readLiveResultFootprint(t, pool, ctx, lease, resultJobID)
	var corroborations int
	var state, verifierStatus string
	if err := pool.QueryRow(ctx, `
SELECT (SELECT count(*) FROM agent_turn_corroborations WHERE agent_turn_id = $1),
       checkpoint.state, verifier.status
FROM agent_turn_corroborations AS checkpoint
JOIN jobs AS verifier ON verifier.id = checkpoint.verification_job_id
WHERE checkpoint.agent_turn_id = $1 AND checkpoint.execution_epoch = $2`,
		lease.ID, lease.ExecutionEpoch).Scan(&corroborations, &state, &verifierStatus); err != nil {
		t.Fatalf("read corroboration hand-off: %v", err)
	}
	if footprint.ResultJobStatus != string(store.JobSucceeded) || footprint.TurnStatus != string(store.AgentTurnCorroborating) ||
		!footprint.TurnActive || footprint.TurnOwned || footprint.Slots != 0 || footprint.Settlements != 0 ||
		footprint.Successors != 0 || corroborations != 1 || state != "PENDING" || verifierStatus != string(store.JobAvailable) {
		t.Fatalf("corroboration hand-off footprint = %+v, corroborations %d %s, verifier %s (want %s)",
			footprint, corroborations, state, verifierStatus, verificationJobID)
	}
}

// settleClosureAroundPendingLiveResult produces a CLOSED Workflow with a due
// Assignment collection while its live result is pending. Closure retires a
// pending result, so no supported operation reaches this state; it is the
// defense-in-depth case for collection authorization. Following the plan's
// pending-result representation (section 7.3: SETTLING plus the checkpoint),
// the Turn and its result-ready job are masked as finished while the real
// closure transition and settlement run, then restored exactly.
func settleClosureAroundPendingLiveResult(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, number int, lease store.AgentTurnLease, published store.AgentTurnResult) {
	t.Helper()
	masks := []struct{ mask, restore, id string }{
		{
			`UPDATE agent_turns SET active = FALSE, status = 'INTERRUPTED', completed_at = clock_timestamp()
WHERE id = $1 AND active AND status = 'SETTLING' AND completed_at IS NULL`,
			`UPDATE agent_turns SET active = TRUE, status = 'SETTLING', completed_at = NULL
WHERE id = $1 AND NOT active AND status = 'INTERRUPTED'`,
			lease.ID,
		},
		{
			`UPDATE jobs SET status = 'CANCELLED', completed_at = clock_timestamp() WHERE id = $1 AND status = 'AVAILABLE'`,
			`UPDATE jobs SET status = 'AVAILABLE', completed_at = NULL WHERE id = $1 AND status = 'CANCELLED'`,
			published.ResultJobID,
		},
	}
	for _, mask := range masks {
		result, err := pool.Exec(ctx, mask.mask, mask.id)
		if err != nil || result.RowsAffected() != 1 {
			t.Fatalf("mask pending live result = (%d, %v)", result.RowsAffected(), err)
		}
	}
	observedAt := time.Now().UTC().Add(-2 * time.Hour)
	closeWorkflowDuringRecovery(t, database, pool, ctx, number, observedAt, observedAt.Add(time.Hour))
	settlement, claimErr := database.ClaimJobKind(ctx, store.WorkflowActionQueue, store.SettleClosureJobKind, "masked-closure-settler", time.Minute)
	var settlementErr error
	if claimErr == nil && settlement != nil {
		_, settlementErr = database.CompleteClosureSettlement(ctx, *settlement)
	}
	for _, mask := range masks {
		result, err := pool.Exec(ctx, mask.restore, mask.id)
		if err != nil || result.RowsAffected() != 1 {
			t.Fatalf("restore pending live result = (%d, %v)", result.RowsAffected(), err)
		}
	}
	if claimErr != nil || settlement == nil || settlementErr != nil {
		t.Fatalf("masked closure settlement = (job %#v, claim %v, settlement %v)", settlement, claimErr, settlementErr)
	}
	var state string
	var collections int
	if err := pool.QueryRow(ctx, `
SELECT workflow.status, (SELECT count(*) FROM jobs WHERE workflow_id = workflow.id AND kind = $2 AND status = 'AVAILABLE')
FROM workflows AS workflow WHERE workflow.id = $1`, published.WorkflowID, store.CollectAssignmentsJobKind).Scan(&state, &collections); err != nil {
		t.Fatal(err)
	}
	if state != string(workflow.StateClosed) || collections != 1 {
		t.Fatalf("masked closure left Workflow %s with %d collection Jobs, want CLOSED with one", state, collections)
	}
}

// assertNoLiveResultReduction requires that retiring a pending result during
// closure created no successor, budget charge, Human Handoff, or recovery,
// and neither reactivated nor completed the Turn as a business outcome.
func assertNoLiveResultReduction(t *testing.T, pool *pgxpool.Pool, ctx context.Context, lease store.AgentTurnLease, resultJobID string) liveResultFootprint {
	t.Helper()
	footprint := readLiveResultFootprint(t, pool, ctx, lease, resultJobID)
	if footprint.Successors != 0 || footprint.InfrastructureFailures != 0 || footprint.HandoffJobs != 0 ||
		footprint.WorkflowHandoff || footprint.RecoveryJobs != 0 || footprint.TurnOwned ||
		strings.Contains(" RUNNING QUEUED STARTING SUCCEEDED FAILED ", " "+footprint.TurnStatus+" ") {
		t.Fatalf("pending result retirement applied a business reduction: %+v", footprint)
	}
	return footprint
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
