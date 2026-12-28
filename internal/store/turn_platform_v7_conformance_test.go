package store_test

// Phase-two V7 carry-over 2 (F1b r3 and r4): the memory binding of the
// platform ports must match the PostgreSQL binding on two paths where it
// was looser. Both run on both bindings: the memory binding here, in the
// default unit gate, and PostgreSQL in
// turn_platform_v7_conformance_integration_test.go.
//
//   - A never-started proof settles recovery without a terminal capture.
//     The stop worker observes that the execution's exact main resource was
//     created but never started (a crash after creation before start), and
//     records that proof with RecordNeverStarted. The execution had no
//     prompt activity, so TerminalCaptureRequired exempts it, as PostgreSQL
//     does through its preparation-only cleanup proof, whether the Session
//     is still CREATING or already bound by an earlier Turn: a Session
//     binding belongs to earlier Turns too, so it alone never requires a
//     capture. The memory binding records the proof but never reads it.
//   - Prompt evidence is the ending of a prompt that ran, and a prompt runs
//     only while mutation admission is open. Closing admission with prompt
//     evidence is therefore refused, and records nothing, when admission
//     never opened (only early-prerequisite subscription evidence may close
//     an unopened admission), and after admission was already closed
//     without evidence, whose ending is then decided. The execution worker
//     never takes these paths; the bindings must still agree on them.

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

func TestMemoryNeverStartedRecoveryConformance(t *testing.T) {
	t.Parallel()
	runNeverStartedRecoveryConformance(t, newMemoryPlatformHarness)
}

func TestMemoryNeverStartedProofRefusedAfterPromptActivityConformance(t *testing.T) {
	t.Parallel()
	runNeverStartedProofRefusedAfterPromptActivityConformance(t, newMemoryPlatformHarness)
}

func TestMemoryPromptEvidenceClosureConformance(t *testing.T) {
	t.Parallel()
	runPromptEvidenceClosureConformance(t, newMemoryPlatformHarness)
}

// neverStartedResource is the exact main resource the fixture executions
// create and never start.
const neverStartedResource = "exact-created-never-started"

func runNeverStartedRecoveryConformance(t *testing.T, newHarness platformHarnessFactory) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		// later runs a first Turn to its consumed result before the
		// recovered one, so the recovered Turn's Session is ACTIVE and bound.
		later bool
		// expire lets the lease expire into recovery, as a worker that dies
		// after creating the resource does; otherwise the execution hands its
		// Turn to recovery live.
		expire bool
	}{
		{name: "first Turn, live recovery handoff"},
		{name: "first Turn, worker dies after creation", expire: true},
		{name: "later Turn on a bound Session, live recovery handoff", later: true},
		{name: "later Turn on a bound Session, worker dies after creation", later: true, expire: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			harness := newHarness(t)
			session := harness.NewSession(t)
			if tc.later {
				submitPlatform(t, session, platformRequest(session, "request-"+uuid.NewString(), "first"))
				publishPlatform(t, claimPlatform(t, harness, "worker-first", 8))
				consumeDelivery(t, requireDelivery(t, harness, conformanceRoute, "consumer-first", time.Minute))
			}
			request := platformRequest(session, "request-"+uuid.NewString(), "count")
			acceptance := submitPlatform(t, session, request)
			lease := time.Minute
			if tc.expire {
				lease = 400 * time.Millisecond
			}
			turn, claimed := claimWithLease(t, harness, "worker-1", lease, 8)
			if !claimed || turn.Authority().Key.AgentTurnID != acceptance.AgentTurnID {
				t.Fatalf("Claim() = (%v, %t), want the submitted Turn %s", turn, claimed, acceptance.AgentTurnID)
			}
			key := turn.Authority().Key
			ledger := turn.Ledger()
			if _, _, err := ledger.ReserveExecution(ctx, key, "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"); err != nil {
				t.Fatalf("ReserveExecution() error = %v", err)
			}
			if err := ledger.BeginExecutionPhase(ctx, key, execution.Main); err != nil {
				t.Fatalf("BeginExecutionPhase(main) error = %v", err)
			}
			if err := ledger.BindExecution(ctx, key, neverStartedResource); err != nil {
				t.Fatalf("BindExecution() error = %v", err)
			}
			if tc.expire {
				time.Sleep(3 * lease)
				if recovered, err := harness.Expired().RecoverNextExpired(ctx); err != nil || !recovered {
					t.Fatalf("RecoverNextExpired() = (%t, %v), want the expired Turn fenced into recovery", recovered, err)
				}
			} else {
				if err := turn.CloseMutationAdmission(ctx); err != nil {
					t.Fatalf("CloseMutationAdmission() error = %v", err)
				}
				if err := turn.BeginRecovery(ctx); err != nil {
					t.Fatalf("BeginRecovery() under the live lease error = %v, want the live recovery handoff", err)
				}
			}

			runtime := &neverStartedRuntime{resource: neverStartedResource, backend: harness.(dispatchRevoker)}
			workspaces := &absentWorkspace{}
			processed, err := newConformanceStopWorker(t, harness, runtime, workspaces).ProcessNext(ctx)
			if !processed {
				t.Fatalf("stop worker ProcessNext() claimed nothing: %v", err)
			}
			if err != nil || workspaces.captures.Load() != 0 || runtime.removals.Load() != 1 {
				t.Fatalf("recovery stop = (error %v, captures %d, removals %d), want it settled by the never-started proof without a terminal capture: no prompt ran",
					err, workspaces.captures.Load(), runtime.removals.Load())
			}
			delivery, delivered := claimDelivery(t, harness, conformanceRoute, "consumer-1", time.Minute)
			if !delivered {
				t.Fatal("no recovered result was delivered after the never-started recovery stop")
			}
			result := delivery.Result()
			if result.AgentTurnID != acceptance.AgentTurnID || result.RequestID != request.ID ||
				result.Technical.Recovery == nil || result.Technical.Recovery.RuntimeOOM || result.Technical.PromptResponse != nil {
				t.Fatalf("delivered result = %#v, want the recovered result of Turn %s", result, acceptance.AgentTurnID)
			}
			consumeDelivery(t, delivery)
			requireNoClaim(t, harness, 8, "a recovered Turn is never relaunched")
			next := requireNextTurn(t, harness, session, platformRequest(session, "request-"+uuid.NewString(), "next"))
			publishPlatform(t, next)
			consumeDelivery(t, requireDelivery(t, harness, conformanceRoute, "consumer-next", time.Minute))
		})
	}
}

// V7 review round 1: the negative cases of the never-started proof. An
// execution with prompt activity has no never-started proof, whatever the
// runtime backend observes: RecordNeverStarted refuses it with
// execution.ErrConflict, as PostgreSQL does, so the stop records nothing,
// neither captures nor removes anything, and delivers no result.
func runNeverStartedProofRefusedAfterPromptActivityConformance(t *testing.T, newHarness platformHarnessFactory) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		// expire lets the lease expire into recovery while mutation
		// admission is open; otherwise the prompt ran to its evidence and
		// the execution hands its Turn to recovery live.
		expire bool
	}{
		{name: "a prompt that ran, live recovery handoff"},
		{name: "admission open when the worker dies", expire: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			harness := newHarness(t)
			session := harness.NewSession(t)
			submitPlatform(t, session, platformRequest(session, "request-"+uuid.NewString(), "count"))
			lease := time.Minute
			if tc.expire {
				lease = 400 * time.Millisecond
			}
			turn, claimed := claimWithLease(t, harness, "worker-1", lease, 8)
			if !claimed {
				t.Fatal("Claim() claimed nothing")
			}
			key := turn.Authority().Key
			ledger := turn.Ledger()
			if _, _, err := ledger.ReserveExecution(ctx, key, "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"); err != nil {
				t.Fatalf("ReserveExecution() error = %v", err)
			}
			if err := ledger.BeginExecutionPhase(ctx, key, execution.Main); err != nil {
				t.Fatalf("BeginExecutionPhase(main) error = %v", err)
			}
			if err := ledger.BindExecution(ctx, key, neverStartedResource); err != nil {
				t.Fatalf("BindExecution() error = %v", err)
			}
			bindRuntime(t, turn)
			if err := turn.OpenMutationAdmission(ctx); err != nil {
				t.Fatalf("OpenMutationAdmission() error = %v", err)
			}
			if tc.expire {
				time.Sleep(3 * lease)
				if recovered, err := harness.Expired().RecoverNextExpired(ctx); err != nil || !recovered {
					t.Fatalf("RecoverNextExpired() = (%t, %v), want the expired Turn fenced into recovery", recovered, err)
				}
			} else {
				if err := turn.CloseMutationAdmissionWithPromptEvidence(ctx, string(agent.Completed), ""); err != nil {
					t.Fatalf("CloseMutationAdmissionWithPromptEvidence() error = %v", err)
				}
				if err := turn.BeginRecovery(ctx); err != nil {
					t.Fatalf("BeginRecovery() under the live lease error = %v", err)
				}
			}

			runtime := &neverStartedRuntime{resource: neverStartedResource, backend: harness.(dispatchRevoker)}
			workspaces := &absentWorkspace{}
			processed, err := newConformanceStopWorker(t, harness, runtime, workspaces).ProcessNext(ctx)
			if !processed || !errors.Is(err, execution.ErrConflict) {
				t.Fatalf("stop worker ProcessNext() = (%t, %v), want the never-started proof refused with ErrConflict: a prompt ran", processed, err)
			}
			if workspaces.captures.Load() != 0 || runtime.removals.Load() != 0 {
				t.Fatalf("refused never-started stop captured %d and removed %d times, want neither", workspaces.captures.Load(), runtime.removals.Load())
			}
			if _, delivered := claimDelivery(t, harness, conformanceRoute, "consumer-1", time.Minute); delivered {
				t.Fatal("a result was delivered after the refused never-started proof")
			}
		})
	}
}

// dispatchRevoker is a binding's runtime-backend view of the execution
// ledger: a backend's exact-key stop revokes every further dispatch of the
// execution before the stop worker records a never-started proof, as the
// Docker exact-label cleaner does through its ledger.
type dispatchRevoker interface {
	RevokeDispatch(context.Context, execution.Key) error
}

// RevokeDispatch has nothing to revoke: the memory binding has no runtime
// backend of its own, and its stop job revokes dispatch itself.
func (*memoryPlatformHarness) RevokeDispatch(context.Context, execution.Key) error { return nil }

// neverStartedRuntime observes that the exact resource was created and never
// started; its stop revokes further dispatch through the backend ledger, and
// removal is counted.
type neverStartedRuntime struct {
	resource string
	backend  dispatchRevoker
	removals atomic.Int32
}

func (runtime *neverStartedRuntime) ObserveKeyExit(context.Context, execution.Key) (execution.ExitObservation, error) {
	return execution.ExitObservation{NeverStarted: true, Resource: runtime.resource}, nil
}

func (runtime *neverStartedRuntime) EnsureKeyStopped(ctx context.Context, key execution.Key) error {
	return runtime.backend.RevokeDispatch(ctx, key)
}

func (runtime *neverStartedRuntime) EnsureKeyAbsent(context.Context, execution.Key) error {
	runtime.removals.Add(1)
	return nil
}

func runPromptEvidenceClosureConformance(t *testing.T, newHarness platformHarnessFactory) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		// open opens admission and then closes it without evidence before
		// the evidence close; otherwise admission never opened.
		open       bool
		stopReason string
		class      turnexecution.PromptErrorClassification
	}{
		{name: "a completed prompt without an opened admission", stopReason: string(agent.Completed)},
		{name: "a failed prompt without an opened admission", class: turnexecution.PromptErrorFailure},
		{name: "a completed prompt after a plain close", open: true, stopReason: string(agent.Completed)},
		{name: "a failed prompt after a plain close", open: true, class: turnexecution.PromptErrorFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			harness := newHarness(t)
			session := harness.NewSession(t)
			submitPlatform(t, session, platformRequest(session, "request-"+uuid.NewString(), "count"))
			turn := claimPlatform(t, harness, "worker-1", 8)
			bindRuntime(t, turn)
			if tc.open {
				if err := turn.OpenMutationAdmission(ctx); err != nil {
					t.Fatalf("OpenMutationAdmission() error = %v", err)
				}
				if err := turn.CloseMutationAdmission(ctx); err != nil {
					t.Fatalf("CloseMutationAdmission() error = %v", err)
				}
			}
			requireAuthorityLostError(t, "CloseMutationAdmissionWithPromptEvidence() of "+tc.name,
				turn.CloseMutationAdmissionWithPromptEvidence(ctx, tc.stopReason, tc.class))
			// The refusal recorded nothing and kept the execution's authority:
			// a Turn whose admission never opened still runs its prompt, and
			// one closed plainly still publishes its result.
			if err := turn.Validate(ctx); err != nil {
				t.Fatalf("Validate() after the refused evidence close error = %v, want the authority kept", err)
			}
			technical := failedTechnical()
			if !tc.open {
				finishPrompt(t, turn)
				technical = completedTechnical()
			}
			if err := turn.PublishResult(ctx, technical); err != nil {
				t.Fatalf("PublishResult() after the refused evidence close error = %v", err)
			}
			consumeDelivery(t, requireDelivery(t, harness, conformanceRoute, "consumer-1", time.Minute))
		})
	}
}
