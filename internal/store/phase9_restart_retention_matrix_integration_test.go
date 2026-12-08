//go:build integration

package store_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/agentturn"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/legacycoordinator/assignmentcollection"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/legacyworkflow"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
	"github.com/jozala/omnigrex/internal/retention"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	dockerruntime "github.com/jozala/omnigrex/internal/runtime/docker"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/runtime/session"
	"github.com/jozala/omnigrex/internal/stepbudget"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/workflow"
	"github.com/jozala/omnigrex/internal/workflowaction"
	"github.com/jozala/omnigrex/internal/workspace"
)

func TestPhaseNinePreparationRestartBeforeAndAfterCommit(t *testing.T) {
	t.Run("before commit", func(t *testing.T) {
		databases, pool := openPhaseFiveStores(t, 1)
		database := databases[0]
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		application := triggerPreparationWorkflow(t, database, ctx,
			"7b000000-0000-4000-8000-000000000001", "7b000000-0000-4000-8000-000000000002")

		claimed := make(chan store.JobLease, 1)
		processCtx, stopProcess := context.WithCancel(ctx)
		worker := newPhaseNinePreparationWorker(t, database, "preparation-before-loss",
			integrationTurnPreparerFunc(func(ctx context.Context, request agentturn.Request) (agentturn.Result, error) {
				claimed <- request.Lease
				<-ctx.Done()
				return agentturn.Result{}, ctx.Err()
			}))
		result := make(chan phaseNineProcessResult, 1)
		go func() {
			processed, err := worker.ProcessNext(processCtx)
			result <- phaseNineProcessResult{processed: processed, err: err}
		}()
		lease := receivePhaseNine(t, ctx, claimed, "preparation claim")
		stopProcess()
		lost := receivePhaseNine(t, ctx, result, "stopped preparation worker")
		if !lost.processed || lost.err == nil || !strings.Contains(lost.err.Error(), context.Canceled.Error()) {
			t.Fatalf("ProcessNext() before commit loss = (%t, %v)", lost.processed, lost.err)
		}
		expirePhaseNineJob(t, pool, ctx, lease)

		replacement := newPhaseNineCommittingPreparationWorker(t, database, "preparation-before-replacement", nil)
		if processed, err := replacement.ProcessNext(ctx); err != nil || !processed {
			t.Fatalf("replacement ProcessNext() = (%t, %v)", processed, err)
		}
		assertPhaseNinePreparedOnce(t, pool, ctx, application.WorkflowID)
	})

	t.Run("after commit", func(t *testing.T) {
		databases, pool := openPhaseFiveStores(t, 1)
		database := databases[0]
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		application := triggerPreparationWorkflow(t, database, ctx,
			"7b000000-0000-4000-8000-000000000011", "7b000000-0000-4000-8000-000000000012")

		processCtx, stopProcess := context.WithCancel(ctx)
		worker := newPhaseNineCommittingPreparationWorker(t, database, "preparation-after-loss", stopProcess)
		processed, err := worker.ProcessNext(processCtx)
		if !processed || err != nil {
			t.Fatalf("ProcessNext() after commit loss = (%t, %v)", processed, err)
		}
		replacement := newPhaseNineCommittingPreparationWorker(t, database, "preparation-after-replacement", nil)
		if processed, err := replacement.ProcessNext(ctx); err != nil || processed {
			t.Fatalf("replacement ProcessNext() = (%t, %v), want idle", processed, err)
		}
		assertPhaseNinePreparedOnce(t, pool, ctx, application.WorkflowID)
	})
}

func TestPhaseNineActivePromptLossRetriesSameSessionInFreshRuntimeProcess(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	application := triggerPreparationWorkflow(t, database, ctx,
		"7b100000-0000-4000-8000-000000000001", "7b100000-0000-4000-8000-000000000002")
	root := prepareTurn(t, database, ctx, claimPreparationJob(t, database, ctx), "restart-profile", "openai/restart")

	promptStarted := make(chan struct{})
	firstLauncher := &phaseNineExecutionLauncher{store: database}
	firstPrompter := &phaseNineExecutionPrompter{prompt: func(ctx context.Context) (agent.Outcome, error) {
		close(promptStarted)
		<-ctx.Done()
		return agent.Outcome{}, ctx.Err()
	}}
	firstWorker := newPhaseNineExecutionWorker(t, database, firstLauncher, firstPrompter)
	processCtx, stopProcess := context.WithCancel(ctx)
	result := make(chan phaseNineProcessResult, 1)
	go func() {
		processed, err := firstWorker.ProcessNext(processCtx)
		result <- phaseNineProcessResult{processed: processed, err: err}
	}()
	select {
	case <-promptStarted:
	case early := <-result:
		t.Fatalf("execution worker stopped before prompting = (%t, %v)", early.processed, early.err)
	case <-ctx.Done():
		t.Fatalf("timed out waiting for active prompt: %v", ctx.Err())
	}
	stopProcess()
	lost := receivePhaseNine(t, ctx, result, "lost prompt process")
	if !lost.processed || !errors.Is(lost.err, context.Canceled) {
		t.Fatalf("first ProcessNext() = (%t, %v)", lost.processed, lost.err)
	}
	// The interrupted prompt's technical result was published; the result
	// consumer settles it and schedules the retry.
	if processed, err := newPhaseNineResultConsumer(t, database, "phase-nine-lost-prompt-results").ProcessNext(ctx); err != nil || !processed {
		t.Fatalf("lost prompt result consumer ProcessNext() = (%t, %v)", processed, err)
	}

	retry := prepareTurn(t, database, ctx, claimPreparationJob(t, database, ctx), "restart-profile", "openai/restart")
	if retry.Session.ID != root.Session.ID || retry.Turn.RetryOfTurnID != root.Turn.ID {
		t.Fatalf("prepared retry = Session %s, retry of %s; want %s and %s",
			retry.Session.ID, retry.Turn.RetryOfTurnID, root.Session.ID, root.Turn.ID)
	}
	secondLauncher := &phaseNineExecutionLauncher{store: database}
	secondWorker := newPhaseNineExecutionWorker(t, database, secondLauncher, &phaseNineExecutionPrompter{
		prompt: func(context.Context) (agent.Outcome, error) {
			return agent.Outcome{Admitted: true, Status: agent.Completed}, nil
		},
	})
	if processed, err := secondWorker.ProcessNext(ctx); err != nil || !processed {
		t.Fatalf("fresh ProcessNext() = (%t, %v)", processed, err)
	}
	if processed, err := newPhaseNineResultConsumer(t, database, "phase-nine-results").ProcessNext(ctx); err != nil || !processed {
		t.Fatalf("fresh result consumer ProcessNext() = (%t, %v)", processed, err)
	}
	var runtimeSessionID string
	var turns, settlements int
	if err := pool.QueryRow(ctx, `SELECT runtime_session_id FROM agent_sessions WHERE id = $1`, root.Session.ID).Scan(&runtimeSessionID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `
SELECT (SELECT count(*) FROM agent_turns WHERE workflow_id = $1),
       (SELECT count(*) FROM agent_turn_settlements WHERE workflow_id = $1)`, application.WorkflowID).Scan(&turns, &settlements); err != nil {
		t.Fatal(err)
	}
	if firstLauncher.calls != 1 || secondLauncher.calls != 1 || runtimeSessionID != root.Session.ID || turns != 2 || settlements != 2 {
		t.Fatalf("restart result = launches %d/%d, runtime identity %q, Turns %d, settlements %d",
			firstLauncher.calls, secondLauncher.calls, runtimeSessionID, turns, settlements)
	}
}

func TestPhaseNineInFlightMCPMutationRecoversAndReplaysWithoutSecondSideEffect(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	triggerPreparationWorkflow(t, database, ctx,
		"7b200000-0000-4000-8000-000000000001", "7b200000-0000-4000-8000-000000000002")
	root := prepareTurn(t, database, ctx, claimPreparationJob(t, database, ctx), "mutation-profile", "openai/mutation")
	rootLease := acquireAndBindTurn(t, database, pool, ctx, root, "mutation-session")
	if err := phaseNineMainExecution(ctx, database, rootLease); err != nil {
		t.Fatal(err)
	}
	if err := database.OpenMutationAdmission(ctx, rootLease); err != nil {
		t.Fatal(err)
	}
	execution, err := database.GetAgentTurnExecutionContext(ctx, rootLease)
	if err != nil {
		t.Fatal(err)
	}
	backend := &phaseNineAmbiguousComment{}
	rootGateway, rootRegistration := openPhaseNineGateway(t, database, backend, phaseNineGatewayScope(rootLease, execution))
	arguments := map[string]any{"operation_id": "restart-comment", "body": "durable once"}
	callReplayGatewayTool(t, rootGateway, rootRegistration, mcp.ToolCommentOnIssue, arguments, true)
	if err := rootGateway.CloseAndDrain(ctx, rootRegistration); err != nil {
		t.Fatal(err)
	}
	if err := database.CloseMutationAdmission(ctx, rootLease); err != nil {
		t.Fatal(err)
	}
	expireAgentTurnExecution(t, pool, ctx, rootLease.JobLease.ID, rootLease.ID)
	if _, err := database.RecoverExpiredAgentTurn(ctx, rootLease.ID, rootLease.ExecutionEpoch); err != nil {
		t.Fatal(err)
	}

	stopWorker, err := turnexecution.NewStopWorker(database, &phaseNineExactCleaner{}, phaseNineWorkspaceDiscarder{}, turnexecution.StopWorkerConfig{
		ClaimOwner: "phase-nine-stop", LeaseDuration: time.Second, HeartbeatInterval: 100 * time.Millisecond,
		IdlePollInterval: time.Millisecond, CleanupRetryInterval: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if processed, err := stopWorker.ProcessNext(ctx); err != nil || !processed {
		t.Fatalf("stop ProcessNext() = (%t, %v)", processed, err)
	}
	recoveryWorker, err := mcptest.NewRecoveryWorker(database, phaseNineFoundReconciler{}, turnexecution.MutationRecoveryWorkerConfig{
		ClaimOwner: "phase-nine-mutation-recovery", LeaseDuration: time.Second, HeartbeatInterval: 100 * time.Millisecond,
		IdlePollInterval: time.Millisecond, RetryDelay: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if processed, err := recoveryWorker.ProcessNext(ctx); err != nil || !processed {
		t.Fatalf("recovery ProcessNext() = (%t, %v)", processed, err)
	}
	// The final recovery acknowledgment published the recovered result; the
	// legacy result consumer schedules the retry.
	if processed, err := newPhaseNineResultConsumer(t, database, "phase-nine-recovered-result").ProcessNext(ctx); err != nil || !processed {
		t.Fatalf("recovered result consumer ProcessNext() = (%t, %v)", processed, err)
	}

	var retry store.AgentTurnPreparationCommit
	preparationWorkerWithResult := newPhaseNinePreparationWorker(t, database, "mutation-retry-preparation-result",
		integrationTurnPreparerFunc(func(ctx context.Context, request agentturn.Request) (agentturn.Result, error) {
			commit, err := database.PrepareAgentTurn(ctx, request.Lease, preparationSpec("mutation-profile", "openai/mutation"))
			retry = commit
			return agentturn.Result{Commit: commit}, err
		}))
	if processed, err := preparationWorkerWithResult.ProcessNext(ctx); err != nil || !processed {
		t.Fatalf("retry preparation ProcessNext() = (%t, %v)", processed, err)
	}
	if retry.Session.ID != root.Session.ID || retry.Turn.RetryOfTurnID != root.Turn.ID {
		t.Fatalf("mutation retry = Session %s, retry of %s", retry.Session.ID, retry.Turn.RetryOfTurnID)
	}
	retryLease := acquireAndBindTurn(t, database, pool, ctx, retry, "mutation-session")
	if err := database.OpenMutationAdmission(ctx, retryLease); err != nil {
		t.Fatal(err)
	}
	retryExecution, err := database.GetAgentTurnExecutionContext(ctx, retryLease)
	if err != nil {
		t.Fatal(err)
	}
	retryGateway, retryRegistration := openPhaseNineGateway(t, database, backend, phaseNineGatewayScope(retryLease, retryExecution))
	callReplayGatewayTool(t, retryGateway, retryRegistration, mcp.ToolCommentOnIssue, arguments, false)
	if backend.executeCalls != 1 || backend.restoreCalls != 1 {
		t.Fatalf("backend calls after replay = execute %d, restore %d; want 1/1", backend.executeCalls, backend.restoreCalls)
	}
}

func TestPhaseNineSettlementCommitResponseLossDoesNotRecoverOrDuplicateSuccessor(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	application := triggerPreparationWorkflow(t, database, ctx,
		"7b300000-0000-4000-8000-000000000001", "7b300000-0000-4000-8000-000000000002")
	prepareTurn(t, database, ctx, claimPreparationJob(t, database, ctx), "settlement-profile", "openai/settlement")
	worker := newPhaseNineExecutionWorker(t, database,
		&phaseNineExecutionLauncher{store: database},
		&phaseNineExecutionPrompter{prompt: func(context.Context) (agent.Outcome, error) {
			return agent.Outcome{}, errors.New("runtime transport failed")
		}})
	// The worker reports the prompt failure after publishing it.
	if processed, err := worker.ProcessNext(ctx); !processed || err == nil || errors.Is(err, store.ErrAgentTurnFenceLost) {
		t.Fatalf("execution ProcessNext() = (%t, %v), want the published prompt failure", processed, err)
	}
	// The settlement now commits in the result consumer, whose response is
	// lost after the commit.
	lossStore := &phaseNineSettlementResponseLossStore{Store: database}
	processed, err := newPhaseNineResultConsumer(t, lossStore, "phase-nine-lossy-results").ProcessNext(ctx)
	if !processed || !errors.Is(err, store.ErrAgentTurnFenceLost) {
		t.Fatalf("result consumer ProcessNext() with lost settlement response = (%t, %v)", processed, err)
	}

	replacement := newPhaseNineExecutionWorker(t, database,
		&phaseNineExecutionLauncher{store: database},
		&phaseNineExecutionPrompter{})
	if processed, err := replacement.ProcessNext(ctx); err != nil || processed {
		t.Fatalf("replacement ProcessNext() = (%t, %v), want idle", processed, err)
	}
	if processed, err := newPhaseNineResultConsumer(t, database, "phase-nine-replacement-results").ProcessNext(ctx); err != nil || processed {
		t.Fatalf("replacement result consumer ProcessNext() = (%t, %v), want idle", processed, err)
	}
	var settlements, successors, recoveries int
	if err := pool.QueryRow(ctx, `
SELECT (SELECT count(*) FROM agent_turn_settlements WHERE workflow_id = $1),
       (SELECT count(*) FROM jobs WHERE workflow_id = $1 AND kind = 'PREPARE_AGENT_TURN' AND agent_turn_settlement_id IS NOT NULL),
	       (SELECT count(*) FROM jobs WHERE workflow_id = $1 AND queue = 'agent-turn-recovery')`,
		application.WorkflowID).Scan(&settlements, &successors, &recoveries); err != nil {
		t.Fatal(err)
	}
	if settlements != 1 || successors != 1 || recoveries != 0 {
		t.Fatalf("lost response durability = settlements %d, successors %d, recoveries %d", settlements, successors, recoveries)
	}
}

func TestPhaseNineCloseActiveTurnSurvivesStopAndSettlementProcessLoss(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	fixture := seedAgentSession(t, pool, 704)
	prepareClosableFixture(t, pool, fixture)
	turn, err := prepareFixtureAgentTurn(t, database, pool, ctx, fixture.turnSpec())
	if err != nil {
		t.Fatal(err)
	}
	job := agentTurnExecutionJob(t, pool, ctx, turn)
	if _, err := acquireFixtureAgentTurn(t, database, pool, ctx, job, turn.ControlRevision, "closing-runtime", time.Second, 1); err != nil {
		t.Fatal(err)
	}
	phaseNineCloseWorkflow(t, database, ctx, fixture, 704,
		"7b400000-0000-4000-8000-000000000001", "phase-nine-close", "phase-nine-retain", time.Now().UTC().Add(time.Hour))

	cleaner := &phaseNineExactCleaner{}
	stopConfig := phaseNineClosureWorkerConfig("closure-stop-loss")
	stopWorker, err := workflowaction.NewClosureStopWorker(&phaseNineClosureStopResponseLossStore{Store: database}, cleaner, stopConfig)
	if err != nil {
		t.Fatal(err)
	}
	if processed, err := stopWorker.ProcessNext(ctx); !processed || !errors.Is(err, store.ErrClosureSettlementFenceLost) {
		t.Fatalf("stop ProcessNext() with response loss = (%t, %v)", processed, err)
	}
	stopConfig.ClaimOwner = "closure-stop-replacement"
	replacementStop, err := workflowaction.NewClosureStopWorker(database, cleaner, stopConfig)
	if err != nil {
		t.Fatal(err)
	}
	if processed, err := replacementStop.ProcessNext(ctx); err != nil || processed {
		t.Fatalf("replacement stop ProcessNext() = (%t, %v), want idle", processed, err)
	}

	settlementConfig := phaseNineClosureWorkerConfig("closure-settlement-loss")
	settlementWorker, err := workflowaction.NewClosureSettlementWorker(
		&phaseNineClosureSettlementResponseLossStore{Store: database}, noMutationReconciler{}, settlementConfig)
	if err != nil {
		t.Fatal(err)
	}
	if processed, err := settlementWorker.ProcessNext(ctx); !processed || !errors.Is(err, store.ErrClosureSettlementFenceLost) {
		t.Fatalf("settlement ProcessNext() with response loss = (%t, %v)", processed, err)
	}
	settlementConfig.ClaimOwner = "closure-settlement-replacement"
	replacementSettlement, err := workflowaction.NewClosureSettlementWorker(database, noMutationReconciler{}, settlementConfig)
	if err != nil {
		t.Fatal(err)
	}
	if processed, err := replacementSettlement.ProcessNext(ctx); err != nil || processed {
		t.Fatalf("replacement settlement ProcessNext() = (%t, %v), want idle", processed, err)
	}
	var workflowState string
	var stopJobs, settlementJobs, collectionJobs int
	if err := pool.QueryRow(ctx, `SELECT status FROM workflows WHERE id = $1`, fixture.workflowID).Scan(&workflowState); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `
SELECT count(*) FILTER (WHERE kind = 'STOP_AGENT_TURN' AND status = 'SUCCEEDED'),
       count(*) FILTER (WHERE kind = 'SETTLE_CLOSURE' AND status = 'SUCCEEDED'),
       count(*) FILTER (WHERE kind = 'COLLECT_ASSIGNMENTS')
FROM jobs WHERE workflow_id = $1`, fixture.workflowID).Scan(&stopJobs, &settlementJobs, &collectionJobs); err != nil {
		t.Fatal(err)
	}
	if cleaner.calls != 1 || workflowState != string(workflow.StateClosed) || stopJobs != 1 || settlementJobs != 1 || collectionJobs != 1 {
		t.Fatalf("closure restart result = cleanup %d, Workflow %s, Jobs %d/%d/%d",
			cleaner.calls, workflowState, stopJobs, settlementJobs, collectionJobs)
	}
}

func TestPhaseNineRetentionFinalizationResponseLossIsResolvedAsCollected(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	fixture := seedAgentSession(t, pool, 705)
	makeFixtureRuntimePathCanonical(t, pool, fixture)
	prepareClosableFixture(t, pool, fixture)
	observedAt := time.Now().UTC().Add(-2 * time.Hour)
	closeAndSettleWithoutTurn(t, database, pool, ctx, fixture, 705,
		"7b500000-0000-4000-8000-000000000001", "retention-loss-close", "retention-loss-token",
		observedAt, observedAt.Add(time.Hour))
	cleaner := &integrationRetentionCleaner{}
	worker := newPhaseNineRetentionWorker(t, &phaseNineRetentionResponseLossStore{Store: database}, cleaner, "retention-loss")
	if processed, err := worker.ProcessNext(ctx); !processed || !errors.Is(err, store.ErrAssignmentCollectionFenceLost) {
		t.Fatalf("ProcessNext() with finalization response loss = (%t, %v)", processed, err)
	}
	replacement := newPhaseNineRetentionWorker(t, database, cleaner, "retention-loss-replacement")
	if processed, err := replacement.ProcessNext(ctx); err != nil || processed {
		t.Fatalf("replacement ProcessNext() = (%t, %v), want idle", processed, err)
	}
	var runtimeState, generationState, jobState string
	if err := pool.QueryRow(ctx, `SELECT desired_runtime_state FROM workflows WHERE id = $1`, fixture.workflowID).Scan(&runtimeState); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `
SELECT generation.status, job.status
FROM assignment_retention_generations AS generation
JOIN jobs AS job ON job.id = generation.collection_job_id
WHERE generation.workflow_id = $1`, fixture.workflowID).Scan(&generationState, &jobState); err != nil {
		t.Fatal(err)
	}
	if runtimeState != string(workflow.RuntimeStateCollected) || generationState != "COLLECTED" || jobState != string(store.JobSucceeded) || len(cleaner.callsSnapshot()) != 1 {
		t.Fatalf("resolved collection = runtime %s, generation %s, Job %s, cleanup calls %d",
			runtimeState, generationState, jobState, len(cleaner.callsSnapshot()))
	}
}

func TestPhaseNineCollectionRetainsPostgreSQLHistoryAndProductionPreparationCreatesFreshGeneration(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	preparationBinding := preparationBindings()[workflow.RoleDeveloper]
	pinnedBinding := runtimeprofile.Binding{
		Name: preparationBinding.RuntimeProfileName, Version: preparationBinding.RuntimeProfileVersion,
		ContentSHA256: preparationBinding.RuntimeProfileContentSHA256, Image: preparationBinding.RuntimeImageDigest,
	}
	fixture := seedAgentSessionWithRuntimeBindings(t, pool, 706, workflow.RoleDeveloper, pinnedBinding, pinnedBinding)
	prepareClosableFixture(t, pool, fixture)
	turnSpec := fixture.turnSpec()
	turnSpec.AgentProfileConfig = agentProfileConfig("developer", workflow.RoleDeveloper,
		pinnedBinding.Name+"/"+pinnedBinding.Version, "provider/test", "", 10, "Test instructions.", nil)
	turn, err := prepareFixtureAgentTurn(t, database, pool, ctx, turnSpec)
	if err != nil {
		t.Fatal(err)
	}
	executionJob := agentTurnExecutionJob(t, pool, ctx, turn)
	lease, err := acquireFixtureAgentTurn(t, database, pool, ctx, executionJob, turn.ControlRevision, "history-runtime", time.Second, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.OpenMutationAdmission(ctx, lease); err != nil {
		t.Fatal(err)
	}
	mutation, err := database.ReserveMutation(ctx, lease, store.MutationSpec{
		OperationID: "history-comment", ToolName: mcp.ToolCommentOnIssue,
		Request: json.RawMessage(`{"operation_id":"history-comment","body":"retained"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.StartMutation(ctx, lease, mutation.ID); err != nil {
		t.Fatal(err)
	}
	if err := database.CompleteMutation(ctx, lease, mutation.ID, json.RawMessage(`{"comment_id":706}`)); err != nil {
		t.Fatal(err)
	}
	if err := database.CloseMutationAdmission(ctx, lease); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishLiveAgentTurnForTest(ctx, database, lease, store.AgentTurnCompletion{Status: store.AgentTurnFailed, LastError: "test terminal"}); err != nil {
		t.Fatal(err)
	}
	observedAt := time.Now().UTC().Add(-2 * time.Hour)
	closeAndSettleWithoutTurn(t, database, pool, ctx, fixture, 706,
		"7b600000-0000-4000-8000-000000000001", "history-close", "history-retention",
		observedAt, observedAt.Add(time.Hour))
	collector := newPhaseNineRetentionWorker(t, database, &integrationRetentionCleaner{}, "history-collector")
	if processed, err := collector.ProcessNext(ctx); err != nil || !processed {
		t.Fatalf("collection ProcessNext() = (%t, %v)", processed, err)
	}

	applyReopen(t, database, ctx, 706, "7b600000-0000-4000-8000-000000000002")
	applyTrigger(t, database, ctx, fixture, 706,
		"7b600000-0000-4000-8000-000000000003", "7b600000-0000-4000-8000-000000000004")
	var fresh store.AgentTurnPreparationCommit
	preparer := newPhaseNinePreparationWorker(t, database, "history-preparer",
		integrationTurnPreparerFunc(func(ctx context.Context, request agentturn.Request) (agentturn.Result, error) {
			commit, err := database.PrepareAgentTurn(ctx, request.Lease, preparationSpec("history-fresh", "openai/fresh"))
			fresh = commit
			return agentturn.Result{Commit: commit}, err
		}))
	if processed, err := preparer.ProcessNext(ctx); err != nil || !processed {
		t.Fatalf("fresh preparation ProcessNext() = (%t, %v)", processed, err)
	}
	var assignments, sessions, turns, mutations, executionJobs, executionAttempts int
	if err := pool.QueryRow(ctx, `
SELECT (SELECT count(*) FROM agent_participants WHERE id = $1),
       (SELECT count(*) FROM agent_sessions WHERE id = $2),
       (SELECT count(*) FROM agent_turns WHERE id = $3),
       (SELECT count(*) FROM tool_invocations WHERE id = $4),
       (SELECT count(*) FROM jobs WHERE id = $5),
       (SELECT count(*) FROM job_attempts WHERE job_id = $5)`,
		fixture.assignmentID, fixture.sessionID, turn.ID, mutation.ID, executionJob.ID).Scan(
		&assignments, &sessions, &turns, &mutations, &executionJobs, &executionAttempts); err != nil {
		t.Fatal(err)
	}
	if assignments != 1 || sessions != 1 || turns != 1 || mutations != 1 || executionJobs != 1 || executionAttempts != 1 ||
		fresh.Participant.ID == fixture.assignmentID || fresh.Participant.Generation != 2 || fresh.Session.ID == fixture.sessionID {
		t.Fatalf("retained history = rows %d/%d/%d/%d/%d/%d, fresh Assignment %s generation %d Session %s",
			assignments, sessions, turns, mutations, executionJobs, executionAttempts,
			fresh.Participant.ID, fresh.Participant.Generation, fresh.Session.ID)
	}
}

func TestPhaseNineHistoricalImageRemainsProtectedUntilCollectionFinalization(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	profile, err := runtimeprofile.NewPiV2(
		"registry.example/omnigrex/pi@sha256:"+strings.Repeat("7", 64),
		runtimeprofile.Platform{OS: "linux", Arch: "amd64"},
	)
	if err != nil {
		t.Fatal(err)
	}
	binding := profile.Binding()
	fixture := seedAgentSessionWithRuntimeBindings(t, pool, 707, workflow.RoleDeveloper, binding, binding)
	prepareClosableFixture(t, pool, fixture)
	observedAt := time.Now().UTC().Add(-2 * time.Hour)
	closeAndSettleWithoutTurn(t, database, pool, ctx, fixture, 707,
		"7b700000-0000-4000-8000-000000000001", "image-close", "image-retention",
		observedAt, observedAt.Add(time.Hour))

	cleaner := newPhaseNineBlockingRetentionCleaner()
	worker := newPhaseNineRetentionWorker(t, database, cleaner, "image-collector")
	result := make(chan phaseNineProcessResult, 1)
	go func() {
		processed, err := worker.ProcessNext(ctx)
		result <- phaseNineProcessResult{processed: processed, err: err}
	}()
	receivePhaseNine(t, ctx, cleaner.deleted, "physical runtime-state deletion")
	catalog, err := runtimeprofile.NewCatalog([]runtimeprofile.Profile{profile}, nil)
	if err != nil {
		t.Fatal(err)
	}
	images := &phaseNineImageAvailability{}
	checker, err := runtimeprofile.NewAvailabilityChecker(database, catalog, images)
	if err != nil {
		t.Fatal(err)
	}
	if err := checker.Check(ctx); err != nil {
		t.Fatalf("Check() before collection finalization error = %v", err)
	}
	if images.calls != 1 {
		t.Fatalf("protected image checks before finalization = %d, want 1", images.calls)
	}
	close(cleaner.release)
	completed := receivePhaseNine(t, ctx, result, "collection finalization")
	if completed.err != nil || !completed.processed {
		t.Fatalf("collection ProcessNext() = (%t, %v)", completed.processed, completed.err)
	}
	if err := checker.Check(ctx); err != nil {
		t.Fatalf("Check() after collection finalization error = %v", err)
	}
	if images.calls != 1 {
		t.Fatalf("protected image checks after finalization = %d, want no additional check", images.calls)
	}
}

type phaseNineProcessResult struct {
	processed bool
	err       error
}

func receivePhaseNine[T any](t *testing.T, ctx context.Context, values <-chan T, description string) T {
	t.Helper()
	select {
	case value := <-values:
		return value
	case <-ctx.Done():
		var zero T
		t.Fatalf("timed out waiting for %s: %v", description, ctx.Err())
		return zero
	}
}

func newPhaseNinePreparationWorker(t *testing.T, workerStore agentturn.WorkerStore, owner string, preparer agentturn.TurnPreparer) *agentturn.Worker {
	t.Helper()
	worker, err := agentturn.NewWorker(workerStore,
		&integrationCredentialProvider{credential: "developer-token"},
		preparer,
		agentturn.WorkerConfig{
			ClaimOwner: owner, LeaseDuration: time.Second, HeartbeatInterval: 100 * time.Millisecond,
			IdlePollInterval: time.Millisecond, RetryDelay: time.Millisecond,
		})
	if err != nil {
		t.Fatal(err)
	}
	return worker
}

func newPhaseNineCommittingPreparationWorker(t *testing.T, database *store.Store, owner string, afterCommit func()) *agentturn.Worker {
	t.Helper()
	return newPhaseNinePreparationWorker(t, database, owner,
		integrationTurnPreparerFunc(func(ctx context.Context, request agentturn.Request) (agentturn.Result, error) {
			commit, err := database.PrepareAgentTurn(ctx, request.Lease, preparationSpec("restart-profile", "openai/restart"))
			if err != nil {
				return agentturn.Result{}, err
			}
			if afterCommit != nil {
				afterCommit()
			}
			return agentturn.Result{Commit: commit}, nil
		}))
}

func expirePhaseNineJob(t *testing.T, pool *pgxpool.Pool, ctx context.Context, lease store.JobLease) {
	t.Helper()
	for _, query := range []string{
		`UPDATE jobs SET lease_expires_at = clock_timestamp() - interval '1 second' WHERE id = $1`,
		`UPDATE job_attempts SET lease_expires_at = clock_timestamp() - interval '1 second' WHERE job_id = $1 AND attempt_number = $2`,
	} {
		args := []any{lease.ID}
		if strings.Contains(query, "attempt_number") {
			args = append(args, lease.Attempt)
		}
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatalf("expire phase-nine Job: %v", err)
		}
	}
}

func assertPhaseNinePreparedOnce(t *testing.T, pool *pgxpool.Pool, ctx context.Context, workflowID string) {
	t.Helper()
	var assignments, sessions, turns, executionJobs int
	if err := pool.QueryRow(ctx, `
SELECT (SELECT count(*) FROM agent_participants WHERE workflow_id = $1),
       (SELECT count(*) FROM agent_sessions AS session JOIN agent_participants AS assignment ON assignment.id = session.agent_participant_id WHERE assignment.workflow_id = $1),
       (SELECT count(*) FROM agent_turns WHERE workflow_id = $1),
       (SELECT count(*) FROM jobs WHERE workflow_id = $1 AND kind = 'RUN_AGENT_TURN')`, workflowID).Scan(
		&assignments, &sessions, &turns, &executionJobs); err != nil {
		t.Fatal(err)
	}
	if assignments != 1 || sessions != 1 || turns != 1 || executionJobs != 1 {
		t.Fatalf("durable preparation rows = Assignments %d, Sessions %d, Turns %d, execution Jobs %d",
			assignments, sessions, turns, executionJobs)
	}
}

type phaseNineExecutionLauncher struct {
	store    *store.Store
	client   turnexecution.TurnConnection
	launched store.AgentTurnLease
	calls    int
}

func (launcher *phaseNineExecutionLauncher) LaunchExecution(ctx context.Context, request turnexecution.LaunchRequest) (turnexecution.ExecutionRuntime, error) {
	turn, ok := request.Turn.(phaseNineTurn)
	if !ok {
		return nil, fmt.Errorf("launch request Turn %T is not bound by the phase nine Turn source", request.Turn)
	}
	lease := turn.lease
	if err := phaseNineMainExecution(ctx, launcher.store, lease); err != nil {
		return nil, err
	}
	reserved, err := launcher.store.ReserveAgentSessionRuntime(ctx, lease)
	if err != nil {
		return nil, err
	}
	if _, err := launcher.store.BindAgentSessionRuntime(ctx, lease, agent.Ready{RuntimeSessionID: reserved.ID, Capabilities: json.RawMessage(`{"history_replay":true,"session_continuation":true,"state_format":"pi-session/v3"}`)}); err != nil {
		return nil, err
	}
	launcher.calls++
	launcher.launched = lease
	return &phaseNineExecutionRuntime{client: launcher.client}, nil
}

// phaseNineTurnStore binds each claimed lease to the Turn the phase nine
// launcher launches, so the launcher can drive the lease's durable launch
// facts directly.
type phaseNineTurnStore struct {
	agentturn.LegacyTurnStore
}

func (turns phaseNineTurnStore) AgentTurnExecution(lease store.AgentTurnLease) (turnexecution.Turn, error) {
	turn, err := turns.LegacyTurnStore.AgentTurnExecution(lease)
	if err != nil {
		return nil, err
	}
	return phaseNineTurn{Turn: turn, lease: lease}, nil
}

type phaseNineTurn struct {
	turnexecution.Turn
	lease store.AgentTurnLease
}

func phaseNineMainExecution(ctx context.Context, database *store.Store, lease store.AgentTurnLease) error {
	current, err := database.GetAgentTurnExecutionContext(ctx, lease)
	if err != nil {
		return err
	}
	key := execution.Key{AssignmentID: lease.AgentParticipantID, AgentSessionID: lease.AgentSessionID,
		AgentTurnID: lease.ID, ExecutionEpoch: lease.ExecutionEpoch,
		RuntimeProfileName: current.Participant.RuntimeProfileName, RuntimeProfileVersion: current.Participant.RuntimeProfileVersion}
	ledger := database.ExecutionLedger(lease)
	if _, _, err := ledger.ReserveExecution(ctx, key, strings.Repeat("a", 64)); err != nil {
		return err
	}
	if err := ledger.BeginExecutionPhase(ctx, key, execution.Main); err != nil {
		return err
	}
	return ledger.BindExecution(ctx, key, "phase-nine-"+lease.ID)
}

type phaseNineExecutionRuntime struct {
	client turnexecution.TurnConnection
}

func (*phaseNineExecutionRuntime) PreparedStepBudget() *stepbudget.Limit { return nil }
func (*phaseNineExecutionRuntime) ConfirmedOOM() bool                    { return false }
func (runtime *phaseNineExecutionRuntime) AgentConnection() turnexecution.TurnConnection {
	return runtime.client
}
func (*phaseNineExecutionRuntime) RenewMCP(time.Time) bool        { return true }
func (*phaseNineExecutionRuntime) CloseMCP(context.Context) error { return nil }
func (*phaseNineExecutionRuntime) DrainMCP(context.Context) error { return nil }
func (*phaseNineExecutionRuntime) Cleanup(context.Context) error  { return nil }

type phaseNineExecutionPrompter struct {
	prompt func(context.Context) (agent.Outcome, error)
}

func (prompter *phaseNineExecutionPrompter) Prompt(ctx context.Context, _ session.Record, _ string, _ agentevent.Sink) (agent.Outcome, error) {
	if prompter.prompt == nil {
		return agent.Outcome{}, errors.New("unexpected prompt")
	}
	return prompter.prompt(ctx)
}

func (*phaseNineExecutionPrompter) Close() error { return nil }

type phaseNineDefaultBranch struct{}

func (phaseNineDefaultBranch) ResolveDefaultBranch(context.Context, string, string, string) (githubapi.DefaultBranch, error) {
	return githubapi.DefaultBranch{Name: "main", CommitSHA: strings.Repeat("1", 40)}, nil
}

type phaseNineWorkspace struct{}

func (phaseNineWorkspace) TerminalCapture(_ context.Context, key execution.Key) (execution.CaptureRef, error) {
	return execution.CaptureRef{Request: execution.CaptureRequest{
		Workspace: execution.WorkspaceRef{Key: key}, OperationID: key.AgentTurnID, Purpose: execution.TerminalCapture,
	}, SHA256: strings.Repeat("a", 64)}, nil
}

type phaseNineOutcomeReconciler struct{}

func (phaseNineOutcomeReconciler) Reconcile(_ context.Context, request agentturn.OutcomeReconciliation) (store.AgentTurnSettlementObservation, error) {
	if request.PromptResponse == nil {
		return failedSettlementObservation("orchestrator process lost"), nil
	}
	return successfulSettlementObservation(workflow.TurnOutcomeBlocked, nil), nil
}

func newPhaseNineExecutionWorker(t *testing.T, workerStore agentturn.LegacyTurnStore, launcher *phaseNineExecutionLauncher, prompter *phaseNineExecutionPrompter) *turnexecution.ExecutionWorker {
	t.Helper()
	launcher.client = prompter
	credential := &integrationCredentialProvider{credential: "repository-token"}
	worker, err := turnexecution.NewExecutionWorker(turnexecution.ExecutionWorkerDependencies{
		Turns: newPhaseNineLegacyTurns(t, workerStore, credential, credential), Launcher: launcher, Workspace: phaseNineWorkspace{},
	}, turnexecution.ExecutionWorkerConfig{
		ClaimOwner: "phase-nine-execution", LeaseDuration: 2 * time.Second, HeartbeatInterval: 200 * time.Millisecond,
		IdlePollInterval: time.Millisecond, TurnTimeout: 5 * time.Second, CleanupTimeout: 100 * time.Millisecond,
		ConcurrencyLimit: 1, ProviderCredentialJSON: json.RawMessage(`{"token":"provider"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	return worker
}

// newPhaseNineLegacyTurns is the legacy Turn source whose leases the phase
// nine launcher launches.
func newPhaseNineLegacyTurns(t *testing.T, workerStore agentturn.LegacyTurnStore, developer, reviewer agentturn.RepositoryCredentialProvider) *agentturn.LegacyTurns {
	t.Helper()
	workflowConfig := builtinStoreConfig(t)
	turns, err := agentturn.NewLegacyTurns(agentturn.LegacyTurnsConfig{
		Store: phaseNineTurnStore{workerStore}, DeveloperCredentials: developer, ReviewerCredentials: reviewer,
		DefaultBranch: phaseNineDefaultBranch{},
		PublicationRecovery: phaseNinePublicationRecoveryFunc(func(context.Context, store.AgentTurnLease, store.AgentTurnExecutionContext, string, string, string) error {
			return nil
		}),
		Registrar: phaseNineUnusedRegistrar{}, Policies: workflowConfig.Policies,
		Materializer: integrationLaunchMaterializer(t, workflowConfig), Prompts: integrationPromptPreparer(t, workflowConfig),
		GitRemoteBaseURL: "https://github.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	return turns
}

// phaseNineUnusedRegistrar stands in for MCP authority, which the phase nine
// launcher never issues.
type phaseNineUnusedRegistrar struct{}

func (phaseNineUnusedRegistrar) Register(legacyworkflow.Scope) (mcp.Registration, error) {
	return mcp.Registration{}, errors.New("the phase nine launcher issues no MCP authority")
}

func newPhaseNineResultConsumer(t *testing.T, consumerStore agentturn.ResultConsumerStore, owner string) *agentturn.ResultConsumer {
	t.Helper()
	consumer, err := agentturn.NewResultConsumer(agentturn.ResultConsumerDependencies{
		Store: consumerStore, Outcomes: phaseNineOutcomeReconciler{},
	}, agentturn.ResultConsumerConfig{
		ClaimOwner: owner, LeaseDuration: 2 * time.Second, HeartbeatInterval: 200 * time.Millisecond,
		IdlePollInterval: time.Millisecond, RetryDelay: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	return consumer
}

type phaseNinePublicationRecoveryFunc func(context.Context, store.AgentTurnLease, store.AgentTurnExecutionContext, string, string, string) error

func (recover phaseNinePublicationRecoveryFunc) Recover(ctx context.Context, lease store.AgentTurnLease, execution store.AgentTurnExecutionContext, url, credential, base string) error {
	return recover(ctx, lease, execution, url, credential, base)
}

type phaseNineSettlementResponseLossStore struct {
	*store.Store
	mutex sync.Mutex
	lost  bool
}

func (database *phaseNineSettlementResponseLossStore) ConsumeAgentTurnResult(ctx context.Context, lease store.JobLease, observation store.AgentTurnSettlementObservation) (store.AgentTurnSettlement, error) {
	settlement, err := database.Store.ConsumeAgentTurnResult(ctx, lease, observation)
	if err != nil {
		return settlement, err
	}
	database.mutex.Lock()
	defer database.mutex.Unlock()
	if !database.lost {
		database.lost = true
		return store.AgentTurnSettlement{}, store.ErrAgentTurnFenceLost
	}
	return settlement, nil
}

// phaseNineAmbiguousComment keeps the composed comment tool's definition and
// hooks but loses every response after the side effect, and accepts any
// replay source that the bound ledger returned, as a fake GitHub effect.
type phaseNineAmbiguousComment struct {
	mcp.Capability
	executeCalls int
	restoreCalls int
}

func (tool *phaseNineAmbiguousComment) AuthorizeCall(invocation mcp.Invocation) error {
	return tool.Capability.(mcp.CallAuthorizer).AuthorizeCall(invocation)
}

func (tool *phaseNineAmbiguousComment) PrepareArguments(invocation mcp.Invocation) (json.RawMessage, error) {
	return tool.Capability.(mcp.ArgumentPreparer).PrepareArguments(invocation)
}

func (tool *phaseNineAmbiguousComment) PlanMutation(ctx context.Context, invocation mcp.Invocation) (mcp.MutationMetadata, error) {
	return tool.Capability.(mcp.MutationPlanner).PlanMutation(ctx, invocation)
}

func (tool *phaseNineAmbiguousComment) ReservedArguments(invocation mcp.Invocation, reserved json.RawMessage) json.RawMessage {
	return tool.Capability.(mcp.ReservedArgumentsRestorer).ReservedArguments(invocation, reserved)
}

func (tool *phaseNineAmbiguousComment) FailureRecordMessage(record string) (string, bool) {
	return tool.Capability.(mcp.FailureRecordRenderer).FailureRecordMessage(record)
}

func (tool *phaseNineAmbiguousComment) Execute(context.Context, mcp.Invocation) (json.RawMessage, error) {
	tool.executeCalls++
	return nil, mcp.OutcomeUnknown(errors.New("response lost after side effect"))
}

func (tool *phaseNineAmbiguousComment) RestoreMutationReplay(_ context.Context, invocation mcp.Invocation, source mcp.MutationReservation) error {
	ports, ok := invocation.Ports.(mcpgithub.ReplaySourcePorts)
	if !ok {
		return mcp.ErrToolDependency
	}
	record, found := ports.ReplaySource(source.ID)
	if !found || record.ID != source.ID || record.Provenance.AgentTurnID != source.Provenance.AgentTurnID ||
		record.Provenance.ExecutionEpoch != source.Provenance.ExecutionEpoch || record.ToolName != source.ToolName ||
		record.OperationID != source.OperationID || record.State != source.State {
		return mcp.ErrToolPrecondition
	}
	tool.restoreCalls++
	return nil
}

// openPhaseNineGateway composes the legacy Workflow tools of a GitHub provider
// whose dependencies are never used, with comment_on_issue replaced by tool.
func openPhaseNineGateway(t *testing.T, database legacyworkflow.Store, tool *phaseNineAmbiguousComment, scope legacyworkflow.Scope) (*mcp.Gateway, mcp.Registration) {
	t.Helper()
	provider, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		GitHub: phaseNineUnusedGitHub{}, Credentials: phaseNineUnusedCredentials{}, Publisher: phaseNineUnusedPublisher{},
		Workflow:     mcpgithub.LedgerWorkflowMutations{},
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatal(err)
	}
	capabilities, err := legacyworkflow.Capabilities(legacyworkflow.CompositionConfig{GitHub: provider, Channel: provider})
	if err != nil {
		t.Fatal(err)
	}
	for index, capability := range capabilities {
		if capability.Definition().Name == mcp.ToolCommentOnIssue {
			if tool.Capability == nil {
				tool.Capability = capability
			}
			capabilities[index] = tool
		}
	}
	return openLegacyGateway(t, database, capabilities, mcp.Config{
		Now:                        func() time.Time { return scope.Lease.CreatedAt.Add(time.Millisecond) },
		MutationFenceCheckInterval: time.Hour, Random: bytes.NewReader(bytes.Repeat([]byte{42}, 64)),
	}, scope)
}

type (
	phaseNineUnusedGitHub      struct{ mcpgithub.GitHubAPI }
	phaseNineUnusedCredentials struct {
		mcpgithub.RepositoryCredentials
	}
	phaseNineUnusedPublisher struct{ mcpgithub.WorkspacePublisher }
)

func phaseNineGatewayScope(lease store.AgentTurnLease, execution store.AgentTurnExecutionContext) legacyworkflow.Scope {
	return legacyworkflow.Scope{
		Lease: lease, WorkflowID: execution.WorkflowID, Role: execution.Participant.Role,
		Repository: mcpgithub.RepositoryScope{ID: execution.Repository.ID, Owner: execution.Repository.Owner, Name: execution.Repository.Name},
		Issue:      mcpgithub.IssueScope{ID: execution.Issue.ID, Number: execution.Issue.Number},
		Branch:     "omnigrex/issue-12", DefaultBranch: "main", HeadSHA: strings.Repeat("1", 40),
		ExpiresAt: lease.LeaseExpiresAt.Add(-time.Millisecond),
	}
}

type phaseNineFoundReconciler struct{}

func (phaseNineFoundReconciler) Reconcile(context.Context, store.AgentTurnMutationReconciliationContext, store.MutationReservation) (legacyworkflow.Reconciliation, error) {
	return legacyworkflow.Reconciliation{
		Disposition: mcp.ReconciliationFound,
		Outcome:     store.RecoveredMutationOutcome{State: store.MutationSucceeded, Result: json.RawMessage(`{"comment_id":720}`)},
	}, nil
}

type phaseNineExactCleaner struct {
	calls int
}

func (*phaseNineExactCleaner) EnsureKeyStopped(context.Context, execution.Key) error { return nil }

func (*phaseNineExactCleaner) ObserveKeyExit(context.Context, execution.Key) (dockerruntime.ExitObservation, error) {
	return dockerruntime.ExitObservation{}, nil
}

func (cleaner *phaseNineExactCleaner) EnsureKeyAbsent(context.Context, execution.Key) error {
	cleaner.calls++
	return nil
}

type phaseNineWorkspaceDiscarder struct {
	captureErr error
	captures   *int
}

func (workspace phaseNineWorkspaceDiscarder) Capture(_ context.Context, request execution.CaptureRequest) (execution.CaptureRef, error) {
	if workspace.captures != nil {
		*workspace.captures++
	}
	if workspace.captureErr != nil {
		return execution.CaptureRef{}, workspace.captureErr
	}
	return execution.CaptureRef{Request: request, SHA256: strings.Repeat("a", 64)}, nil
}

func (phaseNineWorkspaceDiscarder) Discard(ctx context.Context, _ execution.WorkspaceRef, fence workspace.WorkspaceFence) error {
	return fence(ctx, func(context.Context) error { return nil })
}

func (phaseNineWorkspaceDiscarder) CleanupTurnPaths(ctx context.Context, _, _ string, fence workspace.WorkspaceFence) error {
	return fence(ctx, func(context.Context) error { return nil })
}

type phaseNineClosureStopResponseLossStore struct {
	*store.Store
}

func (database *phaseNineClosureStopResponseLossStore) AcknowledgeClosureTurnStopped(ctx context.Context, lease store.JobLease) (store.ClosureSettlement, error) {
	settlement, err := database.Store.AcknowledgeClosureTurnStopped(ctx, lease)
	if err != nil {
		return settlement, err
	}
	return store.ClosureSettlement{}, store.ErrClosureSettlementFenceLost
}

type phaseNineClosureSettlementResponseLossStore struct {
	*store.Store
}

func (database *phaseNineClosureSettlementResponseLossStore) CompleteClosureSettlement(ctx context.Context, lease store.JobLease) (store.ClosureSettlement, error) {
	settlement, err := database.Store.CompleteClosureSettlement(ctx, lease)
	if err != nil {
		return settlement, err
	}
	return store.ClosureSettlement{}, store.ErrClosureSettlementFenceLost
}

func phaseNineClosureWorkerConfig(owner string) workflowaction.ClosureWorkerConfig {
	return workflowaction.ClosureWorkerConfig{
		ClaimOwner: owner, LeaseDuration: time.Second, HeartbeatInterval: 100 * time.Millisecond,
		IdlePollInterval: time.Millisecond, RetryDelay: time.Millisecond,
	}
}

func phaseNineCloseWorkflow(t *testing.T, database *store.Store, ctx context.Context, fixture agentFixture, number int, deliveryID, closureID, retentionToken string, retainUntil time.Time) {
	t.Helper()
	delivery := workflowDelivery(deliveryID)
	delivery.RepositoryID, delivery.IssueID, delivery.IssueNumber = int64(number), int64(number), int64(number)
	delivery.RepositoryOwner, delivery.RepositoryName = "owner", "repo"
	claim := claimWorkflowDelivery(t, database, ctx, delivery)
	application, err := database.CompleteWebhookTransition(ctx, claim.DeliveryID, claim.ClaimToken,
		normalizedPayload(claim.DeliveryID, "closed"),
		store.WorkflowLocator{RepositoryID: int64(number), IssueID: int64(number), IssueNumber: int64(number)},
		func(context store.WorkflowEventContext) (workflow.Event, error) {
			return workflow.IssueClosedEvent{EventMetadata: context.Metadata,
				ClosureID: closureID, RetainUntil: retainUntil, RetentionToken: retentionToken}, nil
		})
	if err != nil || application.State != workflow.StateClosing {
		t.Fatalf("close Workflow = (%#v, %v)", application, err)
	}
}

type phaseNineRetentionResponseLossStore struct {
	*store.Store
}

func (database *phaseNineRetentionResponseLossStore) FinalizeAssignmentCollection(ctx context.Context, lease store.JobLease, targets []store.AssignmentCleanupTarget) (store.AssignmentCollection, error) {
	collection, err := database.Store.FinalizeAssignmentCollection(ctx, lease, targets)
	if err != nil {
		return collection, err
	}
	return store.AssignmentCollection{}, store.ErrAssignmentCollectionFenceLost
}

func newPhaseNineRetentionWorker(t *testing.T, workerStore assignmentcollection.Store, cleaner retention.Cleaner, owner string) *retention.Worker {
	t.Helper()
	worker, err := retention.NewWorker(assignmentcollection.Bind(workerStore), cleaner, retention.WorkerConfig{
		ClaimOwner: owner, LeaseDuration: time.Second, HeartbeatInterval: 100 * time.Millisecond,
		IdlePollInterval: time.Millisecond, RetryDelay: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	return worker
}

type phaseNineBlockingRetentionCleaner struct {
	deleted chan struct{}
	release chan struct{}
	once    sync.Once
}

func newPhaseNineBlockingRetentionCleaner() *phaseNineBlockingRetentionCleaner {
	return &phaseNineBlockingRetentionCleaner{deleted: make(chan struct{}), release: make(chan struct{})}
}

func (cleaner *phaseNineBlockingRetentionCleaner) CollectParticipant(ctx context.Context, _ string) error {
	cleaner.once.Do(func() { close(cleaner.deleted) })
	select {
	case <-cleaner.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type phaseNineImageAvailability struct {
	calls int
}

func (images *phaseNineImageAvailability) Available(context.Context, string, runtimeprofile.Platform) error {
	images.calls++
	return nil
}
