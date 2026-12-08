//go:build integration

package store_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/legacycoordinator/assignmentcollection"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/retention"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/workflow"
	"github.com/jozala/omnigrex/internal/workflowaction"
)

func TestPhaseNineProductionWiringRecoversBeforeExecutionAndConsumesClosureRetention(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	profile, err := runtimeprofile.NewPiV2(
		"registry.example/omnigrex/pi@sha256:"+strings.Repeat("a", 64),
		runtimeprofile.Platform{OS: "linux", Arch: "amd64"},
	)
	if err != nil {
		t.Fatal(err)
	}
	binding := profile.Binding()

	expiredFixture := seedAgentSessionWithRuntimeBindings(t, pool, 91, workflow.RoleDeveloper, binding, binding)
	expiredSpec := expiredFixture.turnSpec()
	expiredSpec.AgentProfileConfig = agentProfileConfig("developer", workflow.RoleDeveloper,
		binding.Name+"/"+binding.Version, "provider/test", "", 10, "Test instructions.", nil)
	expiredTurn, err := prepareFixtureAgentTurn(t, database, pool, ctx, expiredSpec)
	if err != nil {
		t.Fatal(err)
	}
	expiredJob := agentTurnExecutionJob(t, pool, ctx, expiredTurn)
	if _, err := acquireFixtureAgentTurn(t, database, pool, ctx, expiredJob, expiredTurn.ControlRevision, "expired-runtime", time.Second, 2); err != nil {
		t.Fatal(err)
	}
	expireAgentTurnExecution(t, pool, ctx, expiredJob.ID, expiredTurn.ID)

	queuedFixture := seedAgentSessionWithRuntimeBindings(t, pool, 92, workflow.RoleDeveloper, binding, binding)
	queuedSpec := queuedFixture.turnSpec()
	queuedSpec.AgentProfileConfig = agentProfileConfig("developer", workflow.RoleDeveloper,
		binding.Name+"/"+binding.Version, "provider/test", "", 10, "Test instructions.", nil)
	queuedTurn, err := prepareFixtureAgentTurn(t, database, pool, ctx, queuedSpec)
	if err != nil {
		t.Fatal(err)
	}

	runtimes := emptyStartupRuntimes{}
	startupReconciler, err := turnexecution.NewReconciler(database.ExecutionRecovery(), runtimes, runtimes, runtimes, turnexecution.ReconcilerOptions{
		MaxPasses: 10, MaxRuntimeProcesses: 100, MaxRecoveries: 100,
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := startupReconciler.Reconcile(ctx)
	if err != nil || result.RecoveredAgentTurns != 1 {
		t.Fatalf("startup Reconcile() = (%#v, %v)", result, err)
	}
	expiredIdentity := store.AgentTurnRuntimeIdentity{
		AssignmentID: expiredFixture.assignmentID, AgentSessionID: expiredFixture.sessionID,
		AgentTurnID: expiredTurn.ID, ExecutionEpoch: expiredTurn.ExecutionEpoch,
		RuntimeProfileName: binding.Name, RuntimeProfileVersion: binding.Version,
	}
	assertRuntimeDisposition(t, database, ctx, expiredIdentity, store.AgentTurnRuntimeRecovery)
	executionLease, acquired, err := database.ClaimAndAcquireAgentTurn(ctx, "ordinary-execution", time.Second, 2)
	if err != nil || !acquired || executionLease.ID != queuedTurn.ID {
		t.Fatalf("execution claim after startup recovery = (%#v, %t, %v), want queued Turn %s", executionLease, acquired, err, queuedTurn.ID)
	}

	closureFixture := seedAgentSessionWithRuntimeBindings(t, pool, 93, workflow.RoleDeveloper, binding, binding)
	prepareClosableFixture(t, pool, closureFixture)
	closureSpec := closureFixture.turnSpec()
	closureSpec.AgentProfileConfig = agentProfileConfig("developer", workflow.RoleDeveloper,
		binding.Name+"/"+binding.Version, "provider/test", "", 10, "Test instructions.", nil)
	closureTurn, err := prepareFixtureAgentTurn(t, database, pool, ctx, closureSpec)
	if err != nil {
		t.Fatal(err)
	}
	closureJob := agentTurnExecutionJob(t, pool, ctx, closureTurn)
	if _, err := acquireFixtureAgentTurn(t, database, pool, ctx, closureJob, closureTurn.ControlRevision, "closure-runtime", time.Second, 2); err != nil {
		t.Fatal(err)
	}

	delivery := workflowDelivery("7a000000-0000-4000-8000-000000000001")
	delivery.RepositoryID, delivery.IssueID, delivery.IssueNumber = 93, 93, 93
	delivery.RepositoryOwner, delivery.RepositoryName = "owner", "repo"
	claim := claimWorkflowDelivery(t, database, ctx, delivery)
	closedAt := time.Now().UTC().Add(-2 * time.Hour)
	if _, err := pool.Exec(ctx, `UPDATE webhook_deliveries SET received_at = $2 WHERE delivery_id = $1`, claim.DeliveryID, closedAt); err != nil {
		t.Fatal(err)
	}
	application, err := database.CompleteWebhookTransition(ctx, claim.DeliveryID, claim.ClaimToken,
		normalizedPayload(claim.DeliveryID, "closed"),
		store.WorkflowLocator{RepositoryID: 93, IssueID: 93, IssueNumber: 93},
		func(context store.WorkflowEventContext) (workflow.Event, error) {
			return workflow.IssueClosedEvent{EventMetadata: context.Metadata,
				ClosureID: "production-wiring-closure", RetainUntil: closedAt.Add(time.Hour), RetentionToken: "production-wiring-retention"}, nil
		})
	if err != nil || application.State != workflow.StateClosing {
		t.Fatalf("close Workflow = (%#v, %v)", application, err)
	}

	closureCleaner := &wiringClosureCleaner{}
	workerConfig := workflowaction.ClosureWorkerConfig{
		LeaseDuration: time.Second, HeartbeatInterval: 100 * time.Millisecond,
		IdlePollInterval: time.Millisecond, RetryDelay: time.Millisecond,
	}
	workerConfig.ClaimOwner = "production-closure-stop"
	stopWorker, err := workflowaction.NewClosureStopWorker(database, closureCleaner, workerConfig)
	if err != nil {
		t.Fatal(err)
	}
	workerConfig.ClaimOwner = "production-closure-settlement"
	settlementWorker, err := workflowaction.NewClosureSettlementWorker(database, noMutationReconciler{}, workerConfig)
	if err != nil {
		t.Fatal(err)
	}
	if processed, err := stopWorker.ProcessNext(ctx); err != nil || !processed {
		t.Fatalf("closure stop ProcessNext() = (%t, %v)", processed, err)
	}
	if processed, err := settlementWorker.ProcessNext(ctx); err != nil || !processed {
		t.Fatalf("closure settlement ProcessNext() = (%t, %v)", processed, err)
	}
	if closureCleaner.calls != 1 {
		t.Fatalf("closure exact cleanup calls = %d, want 1", closureCleaner.calls)
	}

	catalog, err := runtimeprofile.NewCatalog([]runtimeprofile.Profile{profile}, nil)
	if err != nil {
		t.Fatal(err)
	}
	images := &wiringImageAvailability{err: errors.New("exact image absent")}
	availability, err := runtimeprofile.NewAvailabilityChecker(database, catalog, images)
	if err != nil {
		t.Fatal(err)
	}
	if err := availability.Check(ctx); !errors.Is(err, runtimeprofile.ErrProtectedImageUnavailable) {
		t.Fatalf("protected image readiness Check() error = %v", err)
	}
	if images.calls != 1 {
		t.Fatalf("protected image readiness calls = %d, want one distinct image/platform", images.calls)
	}

	retentionCleaner := &wiringRetentionCleaner{}
	retentionWorker, err := retention.NewWorker(assignmentcollection.Bind(database), retentionCleaner, retention.WorkerConfig{
		ClaimOwner: "production-retention", LeaseDuration: time.Second, HeartbeatInterval: 100 * time.Millisecond,
		IdlePollInterval: time.Millisecond, RetryDelay: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if processed, err := retentionWorker.ProcessNext(ctx); err != nil || !processed {
		t.Fatalf("retention ProcessNext() = (%t, %v)", processed, err)
	}
	if retentionCleaner.assignmentID != closureFixture.assignmentID || retentionCleaner.path != canonicalRuntimePath(closureFixture.assignmentID) {
		t.Fatalf("retention cleanup = (%q, %q)", retentionCleaner.assignmentID, retentionCleaner.path)
	}
	var runtimeState string
	if err := pool.QueryRow(ctx, `SELECT desired_runtime_state FROM workflows WHERE id = $1`, closureFixture.workflowID).Scan(&runtimeState); err != nil {
		t.Fatal(err)
	}
	if runtimeState != "COLLECTED" {
		t.Fatalf("collected Workflow runtime state = %q, want COLLECTED", runtimeState)
	}
}

type emptyStartupRuntimes struct{}

func (emptyStartupRuntimes) List(context.Context) (execution.Snapshot, error) {
	return execution.Snapshot{}, nil
}

func (emptyStartupRuntimes) EnsureAbsent(context.Context, store.AgentTurnRuntimeIdentity) error {
	return nil
}
func (emptyStartupRuntimes) EnsureOrphansAbsent(context.Context, store.AgentTurnRuntimeIdentity, []string) error {
	return nil
}

func (emptyStartupRuntimes) EnsureMalformedAbsent(context.Context, execution.MalformedProcess) error {
	return nil
}

type wiringClosureCleaner struct {
	calls int
}

func (cleaner *wiringClosureCleaner) EnsureKeyAbsent(context.Context, store.AgentTurnRuntimeIdentity) error {
	cleaner.calls++
	return nil
}

type noMutationReconciler struct{}

func (noMutationReconciler) Reconcile(context.Context, store.AgentTurnMutationReconciliationContext, store.MutationReservation) (mcpgithub.MutationReconciliationResult, error) {
	return mcpgithub.MutationReconciliationResult{}, errors.New("unexpected mutation reconciliation")
}

type wiringImageAvailability struct {
	calls int
	err   error
}

func (images *wiringImageAvailability) Available(context.Context, string, runtimeprofile.Platform) error {
	images.calls++
	return images.err
}

type wiringRetentionCleaner struct {
	assignmentID string
	path         string
}

func (cleaner *wiringRetentionCleaner) CollectParticipant(_ context.Context, assignmentID string) error {
	path := "assignment-" + assignmentID + "/runtime-state"
	cleaner.assignmentID = assignmentID
	cleaner.path = path
	return nil
}
