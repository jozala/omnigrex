//go:build integration

package store_test

// Worker-driven boundary scenarios for the durable live result protocol
// (phase-one plan sections 7.3 to 7.5; delivery slice S6). The store API is
// described in live_result_protocol_integration_test.go. The assumed consumer
// API in package agentturn is:
//
//	// ResultConsumerStore is satisfied by *store.Store.
//	type ResultConsumerStore interface { ... }
//
//	type ResultConsumerDependencies struct {
//		Store    ResultConsumerStore
//		Outcomes ExecutionOutcomeReconciler // Reconcile(context.Context, OutcomeReconciliation)
//	}
//
//	type ResultConsumerConfig struct {
//		ClaimOwner        string
//		LeaseDuration     time.Duration
//		HeartbeatInterval time.Duration
//		IdlePollInterval  time.Duration
//		RetryDelay        time.Duration
//		OnError           func(error)
//	}
//
//	func NewResultConsumer(ResultConsumerDependencies, ResultConsumerConfig) (*ResultConsumer, error)
//	func (*ResultConsumer) ProcessNext(context.Context) (bool, error)
//	func (*ResultConsumer) Run(context.Context) error
//
// The consumer claims the legacy result-ready job, obtains fresh business
// evidence through Outcomes outside database transactions, and then either
// calls ConsumeAgentTurnResult or, when the reconciler reports a retryable or
// prerequisite corroboration failure for an infrastructure-failed outcome,
// HandAgentTurnResultToCorroboration. The OutcomeReconciliation it passes
// carries the checkpoint's PromptResponse, PromptError, PromptDiagnostic,
// PromptProviderDiagnostic, and Capture, plus an OnCorroborationFailure hook.
//
// The execution worker publishes its technical result with
// PublishAgentTurnResult and no longer calls SettleAgentTurn or
// BeginTerminalCorroboration; liveResultExecutionStore fails any test in which
// it still does.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/agentturn"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/workflow"
)

// TestExecutionWorkerPublishesLiveResultForDurableConsumption drives the real
// execution worker and the legacy result consumer. The worker prompts once,
// publishes the technical result and the result-ready job, and does not
// interpret it. A consumer on a different Store instance, with no live
// launcher or callback, applies the legacy policy exactly once from the
// checkpoint's prompt and capture evidence.
func TestExecutionWorkerPublishesLiveResultForDurableConsumption(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 2)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	triggerPreparationWorkflow(t, database, ctx, "7c000000-0000-4000-8000-000000000001", "7c000000-0000-4000-8000-000000000002")
	prepared := prepareTurn(t, database, ctx, claimPreparationJob(t, database, ctx), "live-result-profile", "openai/live-result")
	turn := store.AgentTurnLease{AgentTurn: prepared.Turn}

	var prompts atomic.Int32
	executionStore := &liveResultExecutionStore{Store: database, t: t}
	worker := newPhaseNineExecutionWorker(t, executionStore, &phaseNineExecutionLauncher{store: database},
		countingLivePrompter(&prompts, agent.Outcome{Admitted: true, Status: agent.Completed}, nil))
	if processed, err := worker.ProcessNext(ctx); err != nil || !processed {
		t.Fatalf("execution ProcessNext() = (%t, %v)", processed, err)
	}
	published, err := databases[1].GetAgentTurnResult(ctx, turn.ID, turn.ExecutionEpoch)
	if err != nil {
		t.Fatalf("GetAgentTurnResult() after live execution error = %v", err)
	}
	if published.Route != store.LegacyAgentTurnResultRoute || published.Technical.PromptResponse == nil ||
		published.Technical.PromptResponse.Status != agent.Completed || !published.Technical.PromptResponse.Admitted ||
		published.Technical.PromptError != "" || published.Technical.Capture.SHA256 != strings.Repeat("a", 64) {
		t.Fatalf("published technical result = %#v", published)
	}
	assertLiveResultPending(t, pool, ctx, turn, published)

	replacement := newPhaseNineExecutionWorker(t, database, &phaseNineExecutionLauncher{store: database},
		countingLivePrompter(&prompts, agent.Outcome{Admitted: true, Status: agent.Completed}, nil))
	if processed, err := replacement.ProcessNext(ctx); err != nil || processed {
		t.Fatalf("replacement execution ProcessNext() = (%t, %v), want idle", processed, err)
	}
	if _, recovered, err := databases[1].ClaimAndRecoverExpiredAgentTurn(ctx); err != nil || recovered {
		t.Fatalf("ClaimAndRecoverExpiredAgentTurn() over a published result = (recovered %t, %v)", recovered, err)
	}

	reconciler := &liveResultReconciler{}
	consumer := newLiveResultConsumer(t, databases[1], reconciler, "live-consumer")
	if processed, err := consumer.ProcessNext(ctx); err != nil || !processed {
		t.Fatalf("consumer ProcessNext() = (%t, %v)", processed, err)
	}
	calls, request := reconciler.snapshot()
	if calls != 1 || request.PromptResponse == nil || request.PromptResponse.Status != agent.Completed ||
		!request.PromptResponse.Admitted || request.PromptError != "" || request.Capture.SHA256 != strings.Repeat("a", 64) {
		t.Fatalf("consumer reconciliation = %d calls, last prompt %#v error %q capture %q",
			calls, request.PromptResponse, request.PromptError, request.Capture.SHA256)
	}
	applied := readLiveResultFootprint(t, pool, ctx, turn, published.ResultJobID)
	if applied.ResultJobStatus != string(store.JobSucceeded) || applied.TurnActive || !applied.TurnCompleted ||
		applied.Settlements != 1 || applied.Successors != 1 || applied.InfrastructureFailures != 1 || applied.RecoveryJobs != 0 {
		t.Fatalf("consumed live result footprint = %+v", applied)
	}
	if processed, err := consumer.ProcessNext(ctx); err != nil || processed {
		t.Fatalf("consumer ProcessNext() after consumption = (%t, %v), want idle", processed, err)
	}
	if prompts.Load() != 1 {
		t.Fatalf("prompts = %d, want exactly one", prompts.Load())
	}
}

// TestExecutionWorkerLossAroundPublicationLeavesOneDiscoverableResult covers
// the two publication failure points of section 7.5. When the worker process
// stops right after the publication commit, the durable result-ready job is
// discoverable without the worker, recovery does not adopt the Turn, and no
// second prompt runs. When only the publication acknowledgment is lost, a
// replay with the same execution authority returns the same checkpoint and
// job. In both cases the consumer applies the result exactly once.
func TestExecutionWorkerLossAroundPublicationLeavesOneDiscoverableResult(t *testing.T) {
	for _, test := range []struct {
		name         string
		number       string
		stopProcess  bool
		lostResponse bool
	}{
		{name: "process stops after publication commit", number: "1", stopProcess: true},
		{name: "publication acknowledgment lost", number: "2", lostResponse: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			databases, pool := openPhaseFiveStores(t, 2)
			database := databases[0]
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			triggerPreparationWorkflow(t, database, ctx,
				"7c100000-0000-4000-8000-00000000000"+test.number, "7c200000-0000-4000-8000-00000000000"+test.number)
			prepared := prepareTurn(t, database, ctx, claimPreparationJob(t, database, ctx), "loss-profile", "openai/loss")
			turn := store.AgentTurnLease{AgentTurn: prepared.Turn}

			processCtx, stopProcess := context.WithCancel(ctx)
			defer stopProcess()
			executionStore := &liveResultExecutionStore{Store: database, t: t}
			executionStore.afterPublish = func(calls int, result store.AgentTurnResult, err error) (store.AgentTurnResult, error) {
				if err != nil || calls != 1 {
					return result, err
				}
				if test.stopProcess {
					stopProcess()
					return store.AgentTurnResult{}, context.Canceled
				}
				return store.AgentTurnResult{}, errors.New("connection reset after publication commit")
			}
			var prompts atomic.Int32
			worker := newPhaseNineExecutionWorker(t, executionStore, &phaseNineExecutionLauncher{store: database},
				countingLivePrompter(&prompts, agent.Outcome{Admitted: true, Status: agent.Completed}, nil))
			if processed, _ := worker.ProcessNext(processCtx); !processed {
				t.Fatal("execution ProcessNext() around publication loss did not process the claimed Turn")
			}
			if executionStore.publicationCount() == 0 {
				t.Fatal("execution worker never published its technical result")
			}

			published, err := databases[1].GetAgentTurnResult(ctx, turn.ID, turn.ExecutionEpoch)
			if err != nil {
				t.Fatalf("GetAgentTurnResult() after publication loss error = %v", err)
			}
			assertLiveResultPending(t, pool, ctx, turn, published)
			if test.lostResponse {
				lease, technical := executionStore.lastPublication()
				replayed, err := database.PublishAgentTurnResult(ctx, lease, technical)
				if err != nil || replayed.ResultJobID != published.ResultJobID || replayed.Digest != published.Digest {
					t.Fatalf("replayed publication after lost acknowledgment = (%#v, %v), want %#v", replayed, err, published)
				}
				assertLiveResultPending(t, pool, ctx, turn, published)
			}

			replacement := newPhaseNineExecutionWorker(t, database, &phaseNineExecutionLauncher{store: database},
				countingLivePrompter(&prompts, agent.Outcome{Admitted: true, Status: agent.Completed}, nil))
			if processed, err := replacement.ProcessNext(ctx); err != nil || processed {
				t.Fatalf("replacement execution ProcessNext() = (%t, %v), want idle", processed, err)
			}
			if _, recovered, err := databases[1].ClaimAndRecoverExpiredAgentTurn(ctx); err != nil || recovered {
				t.Fatalf("ClaimAndRecoverExpiredAgentTurn() after publication loss = (recovered %t, %v)", recovered, err)
			}
			if prompts.Load() != 1 {
				t.Fatalf("prompts = %d, want exactly one", prompts.Load())
			}

			consumer := newLiveResultConsumer(t, databases[1], &liveResultReconciler{}, "loss-consumer")
			if processed, err := consumer.ProcessNext(ctx); err != nil || !processed {
				t.Fatalf("consumer ProcessNext() after publication loss = (%t, %v)", processed, err)
			}
			applied := readLiveResultFootprint(t, pool, ctx, turn, published.ResultJobID)
			if applied.ResultJobStatus != string(store.JobSucceeded) || applied.TurnActive || applied.Settlements != 1 ||
				applied.Successors != 1 || applied.InfrastructureFailures != 1 || applied.RecoveryJobs != 0 {
				t.Fatalf("consumed result after publication loss footprint = %+v", applied)
			}
		})
	}
}

// TestResultConsumerLostAcknowledgmentDoesNotDuplicateSuccessor commits the
// legacy consumption transaction and then loses its acknowledgment. The
// receipt and deterministic action identities must prevent a second
// application however the consumer retries.
func TestResultConsumerLostAcknowledgmentDoesNotDuplicateSuccessor(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	_, lease := prepareLiveResultTurn(t, database, pool, ctx, 1681)
	published := publishLiveResult(t, database, ctx, lease, failedLiveTechnicalResult("runtime transport failed"))
	lossStore := &liveResultConsumptionLossStore{Store: database}
	consumer := newLiveResultConsumer(t, lossStore, &liveResultReconciler{}, "lost-ack-consumer")
	drainLiveResultConsumer(t, consumer, pool, ctx, published.ResultJobID)
	if lossStore.consumptionCount() == 0 {
		t.Fatal("consumer never invoked the legacy consumption transaction")
	}
	applied := readLiveResultFootprint(t, pool, ctx, lease, published.ResultJobID)
	if applied.ResultJobStatus != string(store.JobSucceeded) || applied.TurnActive || applied.Settlements != 1 ||
		applied.Successors != 1 || applied.InfrastructureFailures != 1 || applied.HandoffJobs != 0 {
		t.Fatalf("lost consumption acknowledgment footprint = %+v", applied)
	}
}

// TestResultConsumerDuplicateDeliveryAppliesOnce covers duplicate delivery of
// the result-ready job: a consumer whose delivery lease expired while it read
// external evidence is superseded by another consumer that reclaims the same
// job. Only the current delivery lease can apply the result, and the stale
// consumer's later attempt creates no second receipt, charge, or successor.
func TestResultConsumerDuplicateDeliveryAppliesOnce(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 2)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	_, lease := prepareLiveResultTurn(t, databases[0], pool, ctx, 1691)
	published := publishLiveResult(t, databases[0], ctx, lease, failedLiveTechnicalResult("runtime transport failed"))

	entered := make(chan struct{})
	release := make(chan struct{})
	stale := &liveResultReconciler{reconcile: blockingLiveReconcile(entered, release)}
	staleConsumer := newLiveResultConsumer(t, databases[0], stale, "stale-consumer", func(config *agentturn.ResultConsumerConfig) {
		config.LeaseDuration, config.HeartbeatInterval = 30*time.Second, 10*time.Second
	})
	staleDone := make(chan phaseNineProcessResult, 1)
	go func() {
		processed, err := staleConsumer.ProcessNext(ctx)
		staleDone <- phaseNineProcessResult{processed: processed, err: err}
	}()
	awaitLiveReconcile(t, ctx, entered, staleDone, "stale consumer")
	var jobID string
	var attempt int
	if err := pool.QueryRow(ctx, `SELECT id::text, attempt_count FROM jobs WHERE id = $1 AND status = 'LEASED'`,
		published.ResultJobID).Scan(&jobID, &attempt); err != nil {
		t.Fatalf("read stale delivery lease: %v", err)
	}
	expirePhaseNineJob(t, pool, ctx, store.JobLease{Job: store.Job{ID: jobID}, Attempt: attempt})

	current := &liveResultReconciler{}
	currentConsumer := newLiveResultConsumer(t, databases[1], current, "current-consumer")
	if processed, err := currentConsumer.ProcessNext(ctx); err != nil || !processed {
		t.Fatalf("reclaiming consumer ProcessNext() = (%t, %v)", processed, err)
	}
	close(release)
	if result := receivePhaseNine(t, ctx, staleDone, "stale consumer"); !result.processed {
		t.Fatalf("stale consumer ProcessNext() = (%t, %v), want processed", result.processed, result.err)
	}
	if processed, err := currentConsumer.ProcessNext(ctx); err != nil || processed {
		t.Fatalf("consumer ProcessNext() after duplicate delivery = (%t, %v), want idle", processed, err)
	}
	applied := readLiveResultFootprint(t, pool, ctx, lease, published.ResultJobID)
	if applied.ResultJobStatus != string(store.JobSucceeded) || applied.TurnActive || applied.Settlements != 1 ||
		applied.Successors != 1 || applied.InfrastructureFailures != 1 || applied.HandoffJobs != 0 {
		t.Fatalf("duplicate delivery footprint = %+v", applied)
	}
	if staleCalls, _ := stale.snapshot(); staleCalls != 1 {
		t.Fatalf("stale consumer reconciliations = %d, want 1", staleCalls)
	}
	if currentCalls, _ := current.snapshot(); currentCalls != 1 {
		t.Fatalf("current consumer reconciliations = %d, want 1", currentCalls)
	}
}

// TestResultDeliveryExhaustionSurfacesLegacyEscalation keeps business
// evidence unavailable until delivery attempts are exhausted. Exhaustion must
// surface exactly one legacy escalation, keep the checkpoint and the pending
// Turn barrier, never mark the result consumed, and neither consume nor
// replenish the Workflow's autonomous-work budgets; once evidence returns, the
// same delivery completes.
func TestResultDeliveryExhaustionSurfacesLegacyEscalation(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	_, lease := prepareLiveResultTurn(t, database, pool, ctx, 1701)
	published := publishLiveResult(t, database, ctx, lease, failedLiveTechnicalResult("runtime transport failed"))
	reconciler := &liveResultReconciler{reconcile: func(context.Context, agentturn.OutcomeReconciliation) (store.AgentTurnSettlementObservation, error) {
		return store.AgentTurnSettlementObservation{}, agentturn.ErrOutcomeReconciliationUnavailable
	}}
	consumer := newLiveResultConsumer(t, database, reconciler, "exhausting-consumer")

	escalated := false
	for attempt := 1; attempt <= 50 && !escalated; attempt++ {
		_, _ = consumer.ProcessNext(ctx)
		makeLiveResultDeliveryDue(t, pool, ctx, published.ResultJobID)
		escalated = readLiveResultFootprint(t, pool, ctx, lease, published.ResultJobID).HandoffJobs != 0
	}
	if !escalated {
		t.Fatal("exhausted result delivery surfaced no legacy escalation")
	}
	for extra := 0; extra < 3; extra++ {
		_, _ = consumer.ProcessNext(ctx)
		makeLiveResultDeliveryDue(t, pool, ctx, published.ResultJobID)
	}
	exhausted := readLiveResultFootprint(t, pool, ctx, lease, published.ResultJobID)
	if exhausted.HandoffJobs != 1 || exhausted.ResultJobStatus == string(store.JobSucceeded) ||
		exhausted.ResultJobStatus == string(store.JobCancelled) || exhausted.TurnStatus != string(store.AgentTurnSettling) ||
		!exhausted.TurnActive || exhausted.TurnCompleted || exhausted.Settlements != 0 || exhausted.Successors != 0 ||
		exhausted.InfrastructureFailures != 0 || exhausted.RecoveryJobs != 0 {
		t.Fatalf("exhausted delivery footprint = %+v", exhausted)
	}
	if stored, err := database.GetAgentTurnResult(ctx, lease.ID, lease.ExecutionEpoch); err != nil || stored.ResultJobID != published.ResultJobID {
		t.Fatalf("checkpoint after delivery exhaustion = (%#v, %v)", stored, err)
	}

	reconciler.setReconcile(nil)
	drainLiveResultConsumer(t, consumer, pool, ctx, published.ResultJobID)
	healed := readLiveResultFootprint(t, pool, ctx, lease, published.ResultJobID)
	if healed.ResultJobStatus != string(store.JobSucceeded) || healed.TurnActive || healed.Settlements > 1 || healed.HandoffJobs != 1 {
		t.Fatalf("delivery after exhaustion footprint = %+v", healed)
	}
}

// TestIssueClosureRetiresPendingLiveResult covers Issue closure with a pending
// live result in both orders. Closure retires the pending result with its
// recorded technical proofs and cancels its delivery without reactivating the
// Turn or applying business policy; the checkpoint evidence survives, and
// retention proceeds only after the retirement. A consumer that read
// evidence before closure and finishes afterwards is governed by the locked
// current state: its stale interpretation creates no successor, charge, or
// Human Handoff.
func TestIssueClosureRetiresPendingLiveResult(t *testing.T) {
	t.Run("closure settles before delivery", func(t *testing.T) {
		const number = 1711
		databases, pool := openPhaseFiveStores(t, 1)
		database := databases[0]
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		fixture, lease := prepareLiveResultTurn(t, database, pool, ctx, number)
		published := publishLiveResult(t, database, ctx, lease, failedLiveTechnicalResult("runtime transport failed"))
		observedAt := time.Now().UTC().Add(-2 * time.Hour)
		closeWorkflowDuringRecovery(t, database, pool, ctx, number, observedAt, observedAt.Add(time.Hour))
		completeClosureWithPendingLiveResult(t, database, pool, ctx, fixture.workflowID)
		assertLiveResultRetiredByClosure(t, database, pool, ctx, lease, published)

		reconciler := &liveResultReconciler{}
		consumer := newLiveResultConsumer(t, database, reconciler, "consumer-after-closure")
		if processed, err := consumer.ProcessNext(ctx); err != nil || processed {
			t.Fatalf("consumer ProcessNext() after closure = (%t, %v), want idle", processed, err)
		}
		if calls, _ := reconciler.snapshot(); calls != 0 {
			t.Fatalf("consumer reconciled a retired result %d times", calls)
		}
		collection, err := database.ClaimJobKind(ctx, store.WorkflowActionQueue, store.CollectAssignmentsJobKind, "collector-after-retirement", time.Minute)
		if err != nil || collection == nil {
			t.Fatalf("claim due Assignment collection = (%#v, %v)", collection, err)
		}
		if authorization, err := database.AuthorizeAssignmentCollection(ctx, *collection); err != nil || len(authorization.Targets) == 0 {
			t.Fatalf("AuthorizeAssignmentCollection() after closure retired the result = (%#v, %v)", authorization, err)
		}
	})

	t.Run("consumption races closure", func(t *testing.T) {
		const number = 1712
		databases, pool := openPhaseFiveStores(t, 1)
		database := databases[0]
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		fixture, lease := prepareLiveResultTurn(t, database, pool, ctx, number)
		published := publishLiveResult(t, database, ctx, lease, failedLiveTechnicalResult("runtime transport failed"))
		entered := make(chan struct{})
		release := make(chan struct{})
		consumer := newLiveResultConsumer(t, database, &liveResultReconciler{reconcile: blockingLiveReconcile(entered, release)}, "racing-consumer")
		done := make(chan phaseNineProcessResult, 1)
		go func() {
			processed, err := consumer.ProcessNext(ctx)
			done <- phaseNineProcessResult{processed: processed, err: err}
		}()
		awaitLiveReconcile(t, ctx, entered, done, "racing consumer")
		closeWorkflowDuringRecovery(t, database, pool, ctx, number, time.Time{}, time.Now().UTC().Add(24*time.Hour))
		close(release)
		if result := receivePhaseNine(t, ctx, done, "racing consumer"); !result.processed {
			t.Fatalf("racing consumer ProcessNext() = (%t, %v), want processed", result.processed, result.err)
		}
		assertNoLiveResultReduction(t, pool, ctx, lease, published.ResultJobID)
		var state string
		if err := pool.QueryRow(ctx, `SELECT status FROM workflows WHERE id = $1`, fixture.workflowID).Scan(&state); err != nil {
			t.Fatal(err)
		}
		if state != string(workflow.StateClosing) {
			t.Fatalf("Workflow after racing consumption = %s, want CLOSING", state)
		}

		completeClosureWithPendingLiveResult(t, database, pool, ctx, fixture.workflowID)
		assertLiveResultRetiredByClosure(t, database, pool, ctx, lease, published)
		if processed, err := consumer.ProcessNext(ctx); err != nil || processed {
			t.Fatalf("consumer ProcessNext() after closure = (%t, %v), want idle", processed, err)
		}
	})
}

// TestResultConsumerHandsUnavailableEvidenceToCorroboration covers the
// consumer's routing: when the reconciler reports a retryable corroboration
// failure for a completed terminal intent, the consumer hands the result to
// terminal corroboration under its delivery authority instead of settling it.
func TestResultConsumerHandsUnavailableEvidenceToCorroboration(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	lease, mutation, _ := prepareCompletedReviewRequestTurn(t, database, pool, ctx, 1721)
	published := publishLiveResult(t, database, ctx, lease, completedLiveTechnicalResult())
	reconciler := &liveResultReconciler{reconcile: func(_ context.Context, request agentturn.OutcomeReconciliation) (store.AgentTurnSettlementObservation, error) {
		if request.OnCorroborationFailure == nil {
			return store.AgentTurnSettlementObservation{}, errors.New("consumer offered no corroboration hand-off")
		}
		request.OnCorroborationFailure(agentturn.TerminalCorroborationFailure{
			SourceInvocationID: mutation.ID, Code: "transient_transport", Retryable: true,
		})
		return liveResultObservation(request), nil
	}}
	consumer := newLiveResultConsumer(t, database, reconciler, "corroborating-consumer")
	if processed, err := consumer.ProcessNext(ctx); err != nil || !processed {
		t.Fatalf("consumer ProcessNext() with unavailable evidence = (%t, %v)", processed, err)
	}
	var verifierID string
	if err := pool.QueryRow(ctx, `SELECT verification_job_id::text FROM agent_turn_corroborations WHERE agent_turn_id = $1 AND execution_epoch = $2`,
		lease.ID, lease.ExecutionEpoch).Scan(&verifierID); err != nil {
		t.Fatalf("read corroboration hand-off: %v", err)
	}
	assertLiveResultCorroborating(t, pool, ctx, lease, published.ResultJobID, verifierID)
	if processed, err := consumer.ProcessNext(ctx); err != nil || processed {
		t.Fatalf("consumer ProcessNext() after hand-off = (%t, %v), want idle", processed, err)
	}
}

// liveResultExecutionStore is the execution worker's Store. It records
// publications, can replace their acknowledgment, and fails the test if the
// worker still settles or corroborates a live Turn itself.
type liveResultExecutionStore struct {
	*store.Store
	t            *testing.T
	mutex        sync.Mutex
	publications int
	lease        store.AgentTurnLease
	technical    store.AgentTurnTechnicalResult
	afterPublish func(calls int, result store.AgentTurnResult, err error) (store.AgentTurnResult, error)
}

func (database *liveResultExecutionStore) PublishAgentTurnResult(ctx context.Context, lease store.AgentTurnLease, technical store.AgentTurnTechnicalResult) (store.AgentTurnResult, error) {
	result, err := database.Store.PublishAgentTurnResult(ctx, lease, technical)
	database.mutex.Lock()
	database.publications++
	calls := database.publications
	database.lease, database.technical = lease, technical
	afterPublish := database.afterPublish
	database.mutex.Unlock()
	if afterPublish != nil {
		return afterPublish(calls, result, err)
	}
	return result, err
}

func (database *liveResultExecutionStore) SettleAgentTurn(context.Context, store.AgentTurnLease, store.AgentTurnSettlementObservation) (store.AgentTurnSettlement, error) {
	database.t.Error("the execution worker settled a live Turn instead of publishing its technical result")
	return store.AgentTurnSettlement{}, errors.New("live settlement belongs to the result consumer")
}

func (database *liveResultExecutionStore) BeginTerminalCorroboration(context.Context, store.AgentTurnLease, string, json.RawMessage, string, string) (store.TerminalCorroboration, error) {
	database.t.Error("the execution worker began terminal corroboration instead of publishing its technical result")
	return store.TerminalCorroboration{}, errors.New("live corroboration hand-off belongs to the result consumer")
}

func (database *liveResultExecutionStore) publicationCount() int {
	database.mutex.Lock()
	defer database.mutex.Unlock()
	return database.publications
}

func (database *liveResultExecutionStore) lastPublication() (store.AgentTurnLease, store.AgentTurnTechnicalResult) {
	database.mutex.Lock()
	defer database.mutex.Unlock()
	return database.lease, database.technical
}

// liveResultConsumptionLossStore commits the first consumption and then
// reports a lost acknowledgment.
type liveResultConsumptionLossStore struct {
	*store.Store
	mutex        sync.Mutex
	consumptions int
}

func (database *liveResultConsumptionLossStore) ConsumeAgentTurnResult(ctx context.Context, lease store.JobLease, observation store.AgentTurnSettlementObservation) (store.AgentTurnSettlement, error) {
	settlement, err := database.Store.ConsumeAgentTurnResult(ctx, lease, observation)
	database.mutex.Lock()
	defer database.mutex.Unlock()
	database.consumptions++
	if err == nil && database.consumptions == 1 {
		return store.AgentTurnSettlement{}, errors.New("connection reset after consumption commit")
	}
	return settlement, err
}

func (database *liveResultConsumptionLossStore) consumptionCount() int {
	database.mutex.Lock()
	defer database.mutex.Unlock()
	return database.consumptions
}

// liveResultReconciler is the consumer's business-evidence reader. By default
// it interprets the checkpoint's prompt evidence as an infrastructure failure.
type liveResultReconciler struct {
	mutex     sync.Mutex
	calls     int
	last      agentturn.OutcomeReconciliation
	reconcile func(context.Context, agentturn.OutcomeReconciliation) (store.AgentTurnSettlementObservation, error)
}

func (reconciler *liveResultReconciler) Reconcile(ctx context.Context, request agentturn.OutcomeReconciliation) (store.AgentTurnSettlementObservation, error) {
	reconciler.mutex.Lock()
	reconciler.calls++
	reconciler.last = request
	reconcile := reconciler.reconcile
	reconciler.mutex.Unlock()
	if reconcile != nil {
		return reconcile(ctx, request)
	}
	return liveResultObservation(request), nil
}

func (reconciler *liveResultReconciler) setReconcile(reconcile func(context.Context, agentturn.OutcomeReconciliation) (store.AgentTurnSettlementObservation, error)) {
	reconciler.mutex.Lock()
	defer reconciler.mutex.Unlock()
	reconciler.reconcile = reconcile
}

func (reconciler *liveResultReconciler) snapshot() (int, agentturn.OutcomeReconciliation) {
	reconciler.mutex.Lock()
	defer reconciler.mutex.Unlock()
	return reconciler.calls, reconciler.last
}

// liveResultObservation interprets a completed prompt without a terminal
// intent, or a failed prompt, as an infrastructure failure of the Turn.
func liveResultObservation(request agentturn.OutcomeReconciliation) store.AgentTurnSettlementObservation {
	if request.PromptResponse == nil {
		return failedSettlementObservation("runtime transport failed")
	}
	evidence, _ := json.Marshal(agent.OutcomeEvidence{Admitted: request.PromptResponse.Admitted, Status: request.PromptResponse.Status})
	const diagnostic = "Agent ended without a terminal intent"
	return store.AgentTurnSettlementObservation{
		ObservedAt: time.Date(2026, time.September, 4, 10, 0, 0, 0, time.UTC),
		Outcome:    workflow.TurnOutcomeInfrastructureFailed, Diagnostic: diagnostic,
		Completion: store.AgentTurnCompletion{Status: store.AgentTurnFailed, Outcome: evidence, LastError: diagnostic},
	}
}

// blockingLiveReconcile signals entry and then holds the consumer inside its
// evidence read, outside any database transaction, until released.
func blockingLiveReconcile(entered chan<- struct{}, release <-chan struct{}) func(context.Context, agentturn.OutcomeReconciliation) (store.AgentTurnSettlementObservation, error) {
	var once sync.Once
	return func(ctx context.Context, request agentturn.OutcomeReconciliation) (store.AgentTurnSettlementObservation, error) {
		once.Do(func() { close(entered) })
		select {
		case <-release:
		case <-ctx.Done():
			return store.AgentTurnSettlementObservation{}, ctx.Err()
		}
		return liveResultObservation(request), nil
	}
}

func countingLivePrompter(count *atomic.Int32, outcome agent.Outcome, err error) *phaseNineExecutionPrompter {
	return &phaseNineExecutionPrompter{prompt: func(context.Context) (agent.Outcome, error) {
		count.Add(1)
		return outcome, err
	}}
}

func newLiveResultConsumer(t *testing.T, database agentturn.ResultConsumerStore, outcomes *liveResultReconciler, owner string, configure ...func(*agentturn.ResultConsumerConfig)) *agentturn.ResultConsumer {
	t.Helper()
	config := agentturn.ResultConsumerConfig{
		ClaimOwner: owner, LeaseDuration: 5 * time.Second, HeartbeatInterval: 500 * time.Millisecond,
		IdlePollInterval: time.Millisecond, RetryDelay: time.Millisecond,
	}
	for _, update := range configure {
		update(&config)
	}
	consumer, err := agentturn.NewResultConsumer(agentturn.ResultConsumerDependencies{Store: database, Outcomes: outcomes}, config)
	if err != nil {
		t.Fatalf("NewResultConsumer() error = %v", err)
	}
	return consumer
}

// makeLiveResultDeliveryDue makes a retried result-ready job claimable now, so
// retry delays chosen by the implementation do not slow the test.
func makeLiveResultDeliveryDue(t *testing.T, pool *pgxpool.Pool, ctx context.Context, resultJobID string) {
	t.Helper()
	if _, err := pool.Exec(ctx, `UPDATE jobs SET available_at = clock_timestamp() WHERE id = $1 AND status = 'AVAILABLE'`, resultJobID); err != nil {
		t.Fatal(err)
	}
}

// drainLiveResultConsumer runs the consumer until its result-ready job is no
// longer pending and the consumer reports idle.
func drainLiveResultConsumer(t *testing.T, consumer *agentturn.ResultConsumer, pool *pgxpool.Pool, ctx context.Context, resultJobID string) {
	t.Helper()
	for attempt := 1; attempt <= 10; attempt++ {
		processed, err := consumer.ProcessNext(ctx)
		if !processed && err == nil {
			return
		}
		makeLiveResultDeliveryDue(t, pool, ctx, resultJobID)
	}
	t.Fatal("result consumer did not become idle")
}

// completeClosureWithPendingLiveResult acknowledges the closure stop barrier
// when closure scheduled one, then requires closure settlement to complete
// and schedule retention.
func completeClosureWithPendingLiveResult(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, workflowID string) {
	t.Helper()
	stop, err := database.ClaimJobKind(ctx, store.WorkflowActionQueue, store.StopAgentTurnJobKind, "closure-stop-live-result", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if stop != nil {
		if _, err := database.AcknowledgeClosureTurnStopped(ctx, *stop); err != nil {
			t.Fatalf("AcknowledgeClosureTurnStopped() with a pending live result error = %v", err)
		}
	}
	settlement, err := database.ClaimJobKind(ctx, store.WorkflowActionQueue, store.SettleClosureJobKind, "closure-settler-live-result", time.Minute)
	if err != nil || settlement == nil {
		t.Fatalf("claim closure settlement = (%#v, %v)", settlement, err)
	}
	if _, err := database.CompleteClosureSettlement(ctx, *settlement); err != nil {
		t.Fatalf("CompleteClosureSettlement() with a pending live result error = %v", err)
	}
	var state string
	var collections int
	if err := pool.QueryRow(ctx, `
SELECT status, (SELECT count(*) FROM jobs WHERE workflow_id = $1 AND kind = $2 AND status = 'AVAILABLE')
FROM workflows WHERE id = $1`, workflowID, store.CollectAssignmentsJobKind).Scan(&state, &collections); err != nil {
		t.Fatal(err)
	}
	if state != string(workflow.StateClosed) || collections != 1 {
		t.Fatalf("closure with a pending live result: Workflow %s, %d collection Jobs; want CLOSED with retention scheduled", state, collections)
	}
}

// assertLiveResultRetiredByClosure requires the retired shape: the Turn
// interrupted and inactive, delivery no longer pending, the checkpoint
// evidence retained, and no business reduction.
func assertLiveResultRetiredByClosure(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, lease store.AgentTurnLease, published store.AgentTurnResult) {
	t.Helper()
	footprint := assertNoLiveResultReduction(t, pool, ctx, lease, published.ResultJobID)
	if footprint.TurnActive || !footprint.TurnCompleted || footprint.TurnStatus != string(store.AgentTurnInterrupted) ||
		footprint.ResultJobStatus == string(store.JobAvailable) || footprint.ResultJobStatus == string(store.JobLeased) {
		t.Fatalf("closure did not retire the pending live result: %+v", footprint)
	}
	if stored, err := database.GetAgentTurnResult(ctx, lease.ID, lease.ExecutionEpoch); err != nil || stored.ResultJobID != published.ResultJobID {
		t.Fatalf("checkpoint after closure retirement = (%#v, %v)", stored, err)
	}
}

// awaitLiveReconcile waits until a consumer is inside its blocked evidence
// read, failing at once if the consumer returned without reaching it.
func awaitLiveReconcile(t *testing.T, ctx context.Context, entered <-chan struct{}, done <-chan phaseNineProcessResult, description string) {
	t.Helper()
	select {
	case <-entered:
	case result := <-done:
		t.Fatalf("%s ProcessNext() = (%t, %v) before reading business evidence", description, result.processed, result.err)
	case <-ctx.Done():
		t.Fatalf("timed out waiting for %s to read business evidence: %v", description, ctx.Err())
	}
}
