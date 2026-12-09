//go:build integration

package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/runtime/composition"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/store/testcoordinator"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// Phase-two plan section 6.6: the recovery gate drives the selected real
// backend, the production Pi adapter, Store, Launcher, MCP gateway,
// capture/publication service, and recovery workers through the test-only
// coordinator (see pi_workflow_integration_test.go for its assumed API).
// Recovery is proven on platform evidence only: the recovery barrier (no
// result, ErrSessionBusy, no claim), the exact stop, the recovered result
// that ResultDeliveries hands to the owner, the successor's greater epoch
// in the same Session, the fenced stale ledger, and mutation reconciliation
// without repeated external effects. testdata/pi-gate-assertion-map.md maps
// the removed Workflow assertions to the goldens that cover them.
//
// Since V7 the configurable coordinator drives every mode
// (pi_gate_recovery_integration_test.go): the successor Turn of the
// recovered Session is its infrastructure retry of the recovered Turn, a new
// Turn request of the same activation (Q11).
func TestPiFailureRecovery(t *testing.T) {
	for _, mode := range []string{
		"clarification-restart", "restart-during-creation", "restart-during-prompt", "lost-transport",
		"runtime-exit-137", "resource-exhaustion", "lease-expiry", "mcp-expiry",
		"cleanup-failure", "post-publication-cleanup", "interrupted-publication-capture", "lost-terminal-mutation-response", "concurrent-turns", "startup-timeout",
	} {
		t.Run(mode, func(t *testing.T) {
			f := newPiWorkflowFixture(t, mode)
			switch mode {
			case "clarification-restart":
				f.testClarificationRestart(t, "developer")
				reviewerFixture := newPiWorkflowFixture(t, mode)
				reviewerFixture.testClarificationRestart(t, "reviewer")
			case "post-publication-cleanup":
				f.testPostPublicationCleanupRecovery(t)
			case "startup-timeout":
				f.testStartupTimeout(t)
			case "interrupted-publication-capture", "lost-terminal-mutation-response":
				f.testMutationFault(t)
			case "concurrent-turns":
				f.testConcurrentTurns(t)
			default:
				f.testExecutionFault(t)
			}
		})
	}
}

// piLaunchedTurn is one Turn claimed through the production TurnSource and
// launched by the test, so that a fault can be placed inside its prompt.
type piLaunchedTurn struct {
	piGateTurn
	claim  turnexecution.Claim
	handle *turnexecution.RuntimeHandle
}

func (turn piLaunchedTurn) key() execution.Key { return turn.claim.Turn.Authority().Key }

// prompt renders the coordinator's prompt and submits it to the launched
// Runtime Process, as the execution worker does.
func (f *piWorkflowFixture) prompt(t *testing.T, turn piLaunchedTurn, onAdmitted func()) (agent.Outcome, error) {
	t.Helper()
	record, err := turn.claim.Application.CurrentSession(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	renderer, err := turn.claim.Application.Refresh(f.ctx, turnexecution.PromptRefresh{DefaultRevision: f.head})
	if err != nil {
		t.Fatal(err)
	}
	if err := turn.claim.Turn.OpenMutationAdmission(f.ctx); err != nil {
		t.Fatal(err)
	}
	content, err := renderer.Render()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(f.ctx, 45*time.Second)
	defer cancel()
	return turn.handle.AgentConnection().Prompt(ctx, record, content, &piAdmissionSink{admitted: onAdmitted})
}

func (f *piWorkflowFixture) testStartupTimeout(t *testing.T) {
	turn := f.submit(t, "developer", "INITIAL_DEVELOPMENT")
	processed, err := f.worker.ProcessNext(f.ctx)
	if !processed || !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, execution.ErrUnknownEffect) {
		t.Fatalf("startup timeout with unconfirmed stop: %t %v", processed, err)
	}
	if len(f.fault.executions) != 1 || f.fault.executions[0].key.AgentTurnID != turn.turnID || f.github.openCalls != 0 {
		t.Fatalf("startup timeout admitted prompt or lost execution identity: %+v", f.fault.executions)
	}
	// The Session is still CREATING: the runtime never became ready, so it
	// was never bound. Pre-launch finalization runs live under the full
	// execution lease fence on a CREATING Session, including the recovery
	// handoff: the worker closes admission, finds the runtime stop
	// unconfirmed, and hands the Turn to fenced recovery at once. Nothing is
	// left for lease-expiry recovery, which the restart-during-creation case
	// covers for a CREATING Session whose execution was abandoned.
	if errors.Is(err, execution.ErrAuthorityLost) {
		t.Fatalf("startup timeout lost its authority under the live lease instead of handing off to recovery: %v", err)
	}
	var status string
	if queryErr := f.pool(t).QueryRow(f.ctx, `SELECT status FROM agent_sessions WHERE id = $1`, f.fault.executions[0].key.AgentSessionID).Scan(&status); queryErr != nil || status != string(store.AgentSessionCreating) {
		t.Fatalf("Session after the startup timeout = (%q, %v), want CREATING", status, queryErr)
	}
	if recovered, err := f.database.ExecutionRecovery().RecoverNextExpired(f.ctx); err != nil || recovered {
		t.Fatalf("live recovery handoff left an execution to lease-expiry recovery: %t %v", recovered, err)
	}
	f.assertRecoveryBarrier(t, turn)
	f.recover(t, turn, true)
	f.requireRecovered(t, turn)
	f.assertSuccessorAllowed(t, turn, f.fault.executions[0].key)
}

func (f *piWorkflowFixture) testExecutionFault(t *testing.T) {
	turn, err := f.launchClaimed(t, f.bind(t))
	if f.fault.mode == "restart-during-creation" {
		if !errors.Is(err, execution.ErrUnknownEffect) || turn.handle == nil {
			t.Fatalf("lost creation response did not retain recovery ownership: %v", err)
		}
	} else {
		if err != nil || turn.handle == nil {
			t.Fatalf("launch: %v", err)
		}
		outcome, promptErr := f.prompt(t, turn, func() {
			switch f.fault.mode {
			case "lost-transport", "restart-during-prompt", "lease-expiry", "cleanup-failure":
				_ = f.fault.executions[0].process.Transport().Close()
			case "mcp-expiry":
				f.fault.clockOffset.Store(int64(2 * time.Hour))
			}
		})
		if !outcome.Admitted {
			t.Fatalf("fault did not occur after prompt admission: %+v %v", outcome, promptErr)
		}
		if f.fault.mode != "mcp-expiry" && (outcome.Status != agent.Unknown || promptErr == nil) {
			t.Fatalf("fault invented settled execution: %+v %v", outcome, promptErr)
		}
		if f.fault.mode == "mcp-expiry" {
			f.assertTokenRejected(t, f.onlyBearer(t))
			var mutations int
			if err := f.pool(t).QueryRow(f.ctx, `SELECT count(*) FROM tool_invocations WHERE agent_turn_id=$1`, turn.turnID).Scan(&mutations); err != nil || mutations != 0 {
				t.Fatalf("expired MCP authority admitted mutation: %d %v", mutations, err)
			}
		}
		if f.fault.mode == "lost-transport" || f.fault.mode == "cleanup-failure" || f.fault.mode == "restart-during-prompt" || f.fault.mode == "lease-expiry" {
			observation, err := f.fault.executions[0].process.ObserveExit(f.ctx)
			if err != nil || !observation.Running || observation.Exited || observation.OOMKilled {
				t.Fatalf("transport loss treated as stop: %+v %v", observation, err)
			}
		}
		if f.fault.mode == "runtime-exit-137" || f.fault.mode == "resource-exhaustion" {
			observation, err := f.fault.executions[0].process.ObserveExit(f.ctx)
			if err != nil || !observation.Exited || observation.Running || f.fault.mode == "runtime-exit-137" && observation.OOMKilled {
				t.Fatalf("runtime exit evidence: %+v %v", observation, err)
			}
		}
		if f.fault.mode == "cleanup-failure" {
			if err := turn.handle.Cleanup(f.ctx); !errors.Is(err, execution.ErrUnknownEffect) {
				t.Fatalf("unconfirmed stop cleanup: %v", err)
			}
			if _, err := f.workspaces.TerminalCapture(f.ctx, f.fault.executions[0].key); err == nil {
				t.Fatal("unconfirmed stop created terminal evidence")
			}
		}
	}
	// Expire every element of the durable authority chain, then detach the old
	// control plane. The fresh Store/backend must recover only persisted facts.
	if err := testcoordinator.ExpireExecution(f.ctx, f.pool(t), turn.key()); err != nil {
		t.Fatal(err)
	}
	if f.fault.mode == "lease-expiry" {
		if err := turn.claim.Turn.Validate(f.ctx); !errors.Is(err, execution.ErrAuthorityLost) {
			t.Fatalf("stale fence: %v", err)
		}
		if err := turn.claim.Turn.OpenMutationAdmission(f.ctx); !errors.Is(err, execution.ErrAuthorityLost) {
			t.Fatalf("stale mutation admission: %v", err)
		}
	}
	if connection := turn.handle.AgentConnection(); connection != nil {
		_ = connection.Close()
	}
	f.restart(t)
	f.assertRecoveryBarrier(t, turn.piGateTurn)
	f.recover(t, turn.piGateTurn, true)
	result := f.requireRecovered(t, turn.piGateTurn)
	if f.fault.mode == "runtime-exit-137" && result.Technical.Recovery.RuntimeOOM {
		t.Fatalf("exit 137 without OOM evidence recovered as OOM: %+v", result.Technical.Recovery)
	}
	if observation, err := f.backend.Cleaner.ObserveKeyExit(f.ctx, f.fault.executions[0].key); err != nil || observation.Running || observation.Exited || observation.OOMKilled {
		t.Fatalf("removed resource invented exit evidence: %+v %v", observation, err)
	}
	f.assertSuccessorAllowed(t, turn.piGateTurn, f.fault.executions[0].key)
	if err := f.backend.Cleaner.EnsureKeyAbsent(f.ctx, f.fault.executions[0].key); err != nil {
		t.Fatalf("idempotent exact cleanup: %v", err)
	}
}

// restart detaches the whole control plane and composes a fresh Store,
// backend, workspaces, coordinator of the same owner, launcher, and worker
// from persisted facts only, then runs startup reconciliation.
func (f *piWorkflowFixture) restart(t *testing.T) {
	t.Helper()
	owner := f.coordinator.Owner()
	f.coordinator.RevokeAll()
	f.database.Close()
	if err := f.backend.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(f.ctx, 30*time.Second)
	defer cancel()
	var err error
	f.database, err = store.Open(ctx, f.databaseURL, f.password, piGateStoreConfig())
	if err != nil {
		t.Fatal(err)
	}
	f.backend, err = composition.NewBackend(f.ctx, f.settings, f.runtime, f.database, f.database)
	if err != nil {
		t.Fatal(err)
	}
	f.attach(t, owner)
	if f.coordinator.Owner() != owner {
		t.Fatalf("restarted coordinator owner = %+v, want %+v", f.coordinator.Owner(), owner)
	}
	reconciler, err := turnexecution.NewReconciler(f.database.ExecutionRecovery(), f.backend.Recovery, f.backend.Recovery, f.backend.Recovery, turnexecution.ReconcilerOptions{MaxPasses: 10, MaxRuntimeProcesses: 100, MaxRecoveries: 100})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reconciler.Reconcile(f.ctx); err != nil {
		t.Fatal(err)
	}
}

// assertSuccessorAllowed requires that, once recovery delivered its result,
// the same Participant and Session admit and claim a successor Turn with a
// greater epoch, and that the recovered execution's ledger stays fenced.
//
// On the configurable coordinator the successor is the coordinator's own
// infrastructure retry of the recovered Turn (V7, Q11): the gate requests
// nothing, and requireRetry requires the retry's Turn request.
func (f *piWorkflowFixture) assertSuccessorAllowed(t *testing.T, recovered piGateTurn, stale execution.Key) {
	t.Helper()
	var successor piGateTurn
	if recovered.route == coordinator.ResultRoute {
		successor = f.requireRetry(t, recovered)
	} else {
		successor = f.submit(t, recovered.participant.Profile, "INITIAL_DEVELOPMENT")
	}
	if successor.participant != recovered.participant {
		t.Fatal("successor changed retained ownership")
	}
	claim, claimed, err := f.database.TurnSource(f.applications()).Claim(f.ctx, "successor", time.Minute, 2)
	if err != nil || !claimed {
		t.Fatalf("confirmed recovery did not release successor: %t %v", claimed, err)
	}
	key := claim.Turn.Authority().Key
	if key.AgentTurnID != successor.turnID || key.AgentSessionID != stale.AgentSessionID || key.AssignmentID != stale.AssignmentID || key.ExecutionEpoch <= stale.ExecutionEpoch {
		t.Fatalf("successor %+v changed retained ownership or reused stale epoch of %+v", key, stale)
	}
	if _, _, err := f.database.ExecutionLedger(stale).ReserveExecution(f.ctx, stale, strings.Repeat("a", 64)); !errors.Is(err, execution.ErrAuthorityLost) {
		t.Fatalf("stale execution dispatch admitted after recovery: %v", err)
	}
}

func (f *piWorkflowFixture) testMutationFault(t *testing.T) {
	if f.fault.mode == "interrupted-publication-capture" {
		turn := f.submit(t, "developer", "INITIAL_DEVELOPMENT")
		processed, err := f.worker.ProcessNext(f.ctx)
		if !processed || !f.fault.captureInterrupted.Load() {
			t.Fatalf("publication capture fault not exercised: %t %v", processed, err)
		}
		if output, err := exec.CommandContext(f.ctx, "/usr/bin/git", "--git-dir", f.github.bare, "show-ref", "--verify", "refs/heads/"+f.github.branch).Output(); err == nil || len(output) != 0 {
			t.Fatal("partial workspace capture reached remote publication")
		}
		if f.github.openCalls != 0 {
			t.Fatal("partial capture opened Change Proposal")
		}
		key := f.fault.executions[0].key
		if _, found, err := f.database.LoadCapture(f.ctx, execution.CaptureRequest{Workspace: execution.WorkspaceRef{Key: key, Seed: f.head}, OperationID: f.fault.captureOperation, Purpose: execution.PublicationCapture}); err != nil || found {
			t.Fatalf("partial capture sealed: %t %v", found, err)
		}
		if _, err := f.workspaces.TerminalCapture(f.ctx, key); err != nil {
			t.Fatalf("capture interruption broke later terminal observation: %v", err)
		}
		f.assertRecoveryBarrier(t, turn)
		f.recover(t, turn, false)
		worker := f.mutationWorker(t)
		for range 3 {
			if processed, err := worker.ProcessNext(f.ctx); !processed || !errors.Is(err, turnexecution.ErrMutationReconciliationUnresolved) {
				t.Fatalf("partial-capture bounded recovery: %t %v", processed, err)
			}
			time.Sleep(2 * time.Millisecond)
		}
		// The platform reports exhaustion as recovery evidence; what the
		// owner does with it is the coordinator's business.
		result := f.requireRecovered(t, turn)
		if ending := result.Technical.Recovery; !ending.MutationReconciliationExhausted || ending.MutationReconciliationDiagnostic == "" {
			t.Fatalf("unresolvable publication recovered as %+v, want MutationReconciliationExhausted with its diagnostic", ending)
		}
		var publications int
		if err := f.pool(t).QueryRow(f.ctx, `SELECT count(*) FROM tool_invocations WHERE agent_turn_id=$1 AND tool_name='publish_changes'`, turn.turnID).Scan(&publications); err != nil || publications != 1 {
			t.Fatalf("interrupted publication was blindly repeated: %d %v", publications, err)
		}
		if processed, err := worker.ProcessNext(f.ctx); processed || err != nil {
			t.Fatalf("exhausted recovery kept retrying: %t %v", processed, err)
		}
		// Phase-two V3 (carry-over 2): the coordinator moves the Work Item
		// to Human Handoff for the unreconciled mutations, the equivalent of
		// the legacy PUBLISH_HUMAN_HANDOFF, and requests no successor Turn.
		f.requireStageHandoff(t, turn, repository.HandoffMutationsUnreconciled)
		if processed, err := f.worker.ProcessNext(f.ctx); processed || err != nil {
			t.Fatalf("the coordinator requested a Turn after the Human Handoff: %t %v", processed, err)
		}
		return
	}
	// V7: the review chain on the configurable coordinator. The Developer's
	// published outcome activates the review Stage, whose Reviewer Turn
	// loses its submit_review response.
	f.github.workflow = piGateReviewWorkflow
	developer := f.submit(t, "developer", "INITIAL_DEVELOPMENT")
	f.runTurn(t)
	f.requireCompleted(t, developer)
	f.requireStageOutcome(t, developer, "published", false)
	turn := f.requestedTurn(t, "reviewer")
	if processed, err := f.worker.ProcessNext(f.ctx); !processed {
		t.Fatalf("Reviewer fault not processed: %v", err)
	}
	var unknown int
	if err := f.pool(t).QueryRow(f.ctx, `SELECT count(*) FROM tool_invocations WHERE agent_turn_id=$1 AND tool_name='submit_review' AND state IN ('UNKNOWN','RECONCILING')`, turn.turnID).Scan(&unknown); err != nil || unknown != 1 || f.github.reviewCalls != 1 {
		t.Fatalf("lost review response was repeated or lost: unknown=%d calls=%d %v", unknown, f.github.reviewCalls, err)
	}
	f.assertRecoveryBarrier(t, turn)
	f.recover(t, turn, false)
	worker := f.reconcileMutations(t)
	f.requireRecovered(t, turn)
	var found int
	if err := f.pool(t).QueryRow(f.ctx, `SELECT count(*) FROM tool_invocations WHERE agent_turn_id=$1 AND tool_name='submit_review' AND state='SUCCEEDED'`, turn.turnID).Scan(&found); err != nil || found != 1 {
		t.Fatalf("lost review response was not reconciled as found: %d %v", found, err)
	}
	if f.github.reviewCalls != 1 {
		t.Fatal("recovery repeated native review")
	}
	if processed, err := worker.ProcessNext(f.ctx); processed || err != nil {
		t.Fatalf("recovery was not idempotent: %t %v", processed, err)
	}
	// V7: the recovered Reviewer Turn declared nothing, so the coordinator
	// retries it under the infrastructure retry limit in the same activation,
	// Participant, and Session. The retry finds the reconciled native
	// approval of the current head and declares approved on it without
	// reviewing again, which completes the Attempt.
	retry := f.requireRetry(t, turn)
	f.runTurn(t)
	f.requireCompleted(t, retry)
	if head := f.requireStageOutcome(t, retry, "approved", true); head == "" || head != f.github.review.CommitID {
		t.Fatalf("the retried approved declaration verified head %q, want the reconciled review's commit %q", head, f.github.review.CommitID)
	}
	if f.github.reviewCalls != 1 || f.github.openCalls != 1 {
		t.Fatalf("the retry repeated an external effect: reviews=%d opened=%d", f.github.reviewCalls, f.github.openCalls)
	}
	f.requireNoTurnRequested(t)
}

// reconcileMutations runs mutation recovery until no reconciliation job of
// a recovered execution remains.
func (f *piWorkflowFixture) reconcileMutations(t *testing.T) *turnexecution.MutationRecoveryWorker {
	t.Helper()
	worker := f.mutationWorker(t)
	if processed, err := worker.ProcessNext(f.ctx); !processed || err != nil {
		t.Fatalf("read-only mutation recovery: %t %v", processed, err)
	}
	for {
		processed, err := worker.ProcessNext(f.ctx)
		if err != nil {
			t.Fatalf("mutation recovery: %v", err)
		}
		if !processed {
			return worker
		}
	}
}

// mutationWorker composes mutation recovery after a restart as production
// does: the production recovery Worker over the Store's reconciliation jobs,
// whose recovery scope the coordinator of the recovered execution's owner
// supplies (the configurable coordinator through the production binding
// store.CoordinatorExecutions), dispatched through the shared real gateway
// and its GitHub and clarification groups.
func (f *piWorkflowFixture) mutationWorker(t *testing.T) *turnexecution.MutationRecoveryWorker {
	t.Helper()
	recoveries := piGateApplications{test: f.coordinator, configurable: store.CoordinatorExecutions{Coordinator: f.configurable}}
	worker, err := turnexecution.NewMutationRecoveryWorker(f.database.MutationReconciliationJobs(recoveries), f.coordinator.Gateway(), turnexecution.MutationRecoveryWorkerConfig{ClaimOwner: "mutation-recovery", LeaseDuration: time.Minute, HeartbeatInterval: time.Second, IdlePollInterval: time.Millisecond, RetryDelay: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	return worker
}

// Two Work Items' Turns run concurrently on the configurable coordinator
// (V7): each Runtime Process sees only its own Issue through its own MCP
// authority, and cleanup of one never stops or exposes the other.
func (f *piWorkflowFixture) testConcurrentTurns(t *testing.T) {
	first, err := f.launchClaimed(t, f.bind(t))
	if err != nil {
		t.Fatal(err)
	}
	neighborIssue := f.repository.IssueNumber + 1
	second, err := f.launchClaimed(t, f.bindNeighbor(t, f.repository.IssueID+1, neighborIssue))
	if err != nil {
		t.Fatal(err)
	}
	if first.workItem == second.workItem {
		t.Fatal("second Work Item shares the first Work Item's owner")
	}
	if first.participant.SessionID == second.participant.SessionID || first.participant.ID == second.participant.ID {
		t.Fatal("concurrent Turns shared Session or Participant")
	}
	admitted := make(chan struct{}, 2)
	type result struct {
		outcome agent.Outcome
		err     error
	}
	done := make(chan result, 2)
	for _, turn := range []piLaunchedTurn{first, second} {
		go func() {
			outcome, err := f.prompt(t, turn, func() { admitted <- struct{}{} })
			done <- result{outcome, err}
		}()
	}
	for range 2 {
		select {
		case <-admitted:
		case <-f.ctx.Done():
			t.Fatal("concurrent prompt admission timed out")
		}
	}
	issues := map[string]int64{first.turnID: f.repository.IssueNumber, second.turnID: neighborIssue}
	f.expectScopedReads(t, "first", issues, first.turnID, second.turnID)
	// Both processes read through the gateway by now, each with the bearer
	// of its own registration.
	tokens := f.bearers.list()
	if len(tokens) != 2 || tokens[0] == tokens[1] {
		t.Fatalf("concurrent Turns used %d MCP authorities, want two distinct ones", len(tokens))
	}
	if err := first.handle.Cleanup(f.ctx); err != nil {
		t.Fatal(err)
	}
	// The first Turn's cleanup revoked exactly its own authority.
	rejected := 0
	for _, token := range tokens {
		if f.tokenStatus(t, token) == http.StatusUnauthorized {
			rejected++
		}
	}
	if rejected != 1 {
		t.Fatalf("one Turn's cleanup revoked %d MCP authorities, want exactly its own", rejected)
	}
	if observation, err := f.fault.executions[1].process.ObserveExit(f.ctx); err != nil || !observation.Running {
		t.Fatalf("one Turn cleanup stopped its neighbor: %+v %v", observation, err)
	}
	if err := f.backend.Cleaner.EnsureKeyAbsent(f.ctx, f.fault.executions[0].key); err != nil {
		t.Fatal(err)
	}
	if observation, err := f.fault.executions[1].process.ObserveExit(f.ctx); err != nil || !observation.Running {
		t.Fatal("stale exact cleanup affected neighbor")
	}
	close(f.fault.continueReads)
	f.expectScopedReads(t, "second", issues, second.turnID)
	if err := second.handle.Cleanup(f.ctx); err != nil {
		t.Fatal(err)
	}
	// A Stage prompt names its Issue, not its Turn: each retained Session
	// holds its own Work Item's Stage prompt and never the neighbor's.
	for _, pair := range []struct{ own, other piLaunchedTurn }{{first, second}, {second, first}} {
		content := string(f.history(t, pair.own.participant))
		own, other := fmt.Sprintf(" for Issue #%d of ", issues[pair.own.turnID]), fmt.Sprintf(" for Issue #%d of ", issues[pair.other.turnID])
		if !strings.Contains(content, own) || strings.Contains(content, other) {
			t.Fatal("concurrent retained Session isolation failed")
		}
	}
	for range 2 {
		select {
		case result := <-done:
			if !result.outcome.Admitted || result.outcome.Status != agent.Unknown || result.err == nil {
				t.Fatalf("detached concurrent prompt: %+v %v", result.outcome, result.err)
			}
		case <-f.ctx.Done():
			t.Fatal("concurrent transport did not detach")
		}
	}
}

// assertRecoveryBarrier requires that an execution whose stop is not
// confirmed blocks everything after it: no result reaches the owner, the
// Session refuses another Turn, and no replacement can be claimed.
//
// For a Turn of the configurable coordinator, which never requests a second
// Turn in the Session of its one V1 Stage, the gate asks the platform's
// TurnRequests directly for another Turn in that Session on the
// coordinator's route, and the platform refuses it as the test coordinator's
// Submit is refused.
func (f *piWorkflowFixture) assertRecoveryBarrier(t *testing.T, turn piGateTurn) {
	t.Helper()
	if turn.route == coordinator.ResultRoute {
		if consumed, err := f.configurable.ConsumeResult(f.ctx); err != nil || consumed {
			t.Fatalf("recovery delivered %#v before a confirmed stop: %t %v", f.results.last(), consumed, err)
		}
		if acceptance, err := f.database.TurnRequests().Submit(f.ctx, turnexecution.TurnRequest{
			ID: uuid.NewString(), SessionID: turn.participant.SessionID, Intent: json.RawMessage(`{"gate":"recovery-barrier"}`),
			Capabilities: []string{"get_issue"}, Route: coordinator.ResultRoute,
		}); !errors.Is(err, turnexecution.ErrSessionBusy) {
			t.Fatalf("Session admitted %#v beside an unresolved execution: %v", acceptance, err)
		}
	} else {
		if result, delivered, err := f.coordinator.Deliver(f.ctx); err != nil || delivered {
			t.Fatalf("recovery delivered %#v before a confirmed stop: %v", result, err)
		}
		if acceptance, err := f.coordinator.Submit(f.ctx, testcoordinator.Turn{Participant: turn.participant, Purpose: "INITIAL_DEVELOPMENT"}); !errors.Is(err, turnexecution.ErrSessionBusy) {
			t.Fatalf("Session admitted %#v beside an unresolved execution: %v", acceptance, err)
		}
	}
	if replacement, claimed, err := f.database.TurnSource(f.coordinator).Claim(f.ctx, "replacement", time.Minute, 2); err != nil || claimed {
		t.Fatalf("replacement %#v overlapped unresolved execution: %t %v", replacement, claimed, err)
	}
}

func (f *piWorkflowFixture) stopWorker(t *testing.T, cleaner turnexecution.ExactRuntimeCleaner) *turnexecution.StopWorker {
	t.Helper()
	worker, err := turnexecution.NewStopWorker(f.database, cleaner, f.workspaces, turnexecution.StopWorkerConfig{ClaimOwner: "fresh-stop-worker", LeaseDuration: time.Minute, HeartbeatInterval: time.Second, IdlePollInterval: time.Millisecond, CleanupRetryInterval: time.Microsecond})
	if err != nil {
		t.Fatal(err)
	}
	return worker
}

// recover runs the fenced stop, optionally after one unconfirmed stop that
// must leave the barrier in place.
func (f *piWorkflowFixture) recover(t *testing.T, turn piGateTurn, failStop bool) {
	t.Helper()
	if failStop {
		worker := f.stopWorker(t, piUnknownStopCleaner{Cleanup: f.backend.Cleaner})
		if processed, err := worker.ProcessNext(f.ctx); !processed || !errors.Is(err, execution.ErrUnknownEffect) {
			t.Fatalf("uncertain cleanup was acknowledged: %t %v", processed, err)
		}
		f.assertRecoveryBarrier(t, turn)
	}
	worker := f.stopWorker(t, f.backend.Cleaner)
	if processed, err := worker.ProcessNext(f.ctx); !processed || err != nil {
		t.Fatalf("fresh stop/capture/removal recovery: %t %v", processed, err)
	}
}

// requireRecovered delivers the Turn's recovered result to its owner.
func (f *piWorkflowFixture) requireRecovered(t *testing.T, turn piGateTurn) turnexecution.PublishedResult {
	t.Helper()
	result := f.deliver(t, turn)
	if result.Technical.Recovery == nil || result.Technical.PromptResponse != nil {
		t.Fatalf("Turn %s result = %#v, want a recovered ending", turn.turnID, result.Technical)
	}
	if turn.route == coordinator.ResultRoute {
		if consumed, err := f.configurable.ConsumeResult(f.ctx); err != nil || consumed {
			t.Fatalf("recovery delivered a second result %#v: %t %v", f.results.last(), consumed, err)
		}
		return result
	}
	if next, delivered, err := f.coordinator.Deliver(f.ctx); err != nil || delivered {
		t.Fatalf("recovery delivered a second result %#v: %v", next, err)
	}
	return result
}

func (f *piWorkflowFixture) assertTokenRejected(t *testing.T, token string) {
	t.Helper()
	if status := f.tokenStatus(t, token); status != http.StatusUnauthorized {
		t.Fatalf("expired/revoked MCP token accepted: %d", status)
	}
}

// tokenStatus is the gateway's HTTP status for a tools/list with token.
func (f *piWorkflowFixture) tokenStatus(t *testing.T, token string) int {
	t.Helper()
	request, _ := http.NewRequestWithContext(f.ctx, http.MethodPost, f.settings.MCPEndpointURL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	return response.StatusCode
}

// The incident happened after the Developer declared its published outcome,
// not during publication or an unfinished prompt. The acknowledged
// publication and declaration must survive cleanup failure, but the
// Reviewer cannot launch before exact stop/capture/removal is proven. Since
// V7 the configurable coordinator drives it on the review chain: once the
// recovered result is delivered, the recorded published declaration
// activates the review Stage, and its Reviewer Turn is the only Turn the
// coordinator requests (no infrastructure retry of a Turn that declared).
func (f *piWorkflowFixture) testPostPublicationCleanupRecovery(t *testing.T) {
	f.github.workflow = piGateReviewWorkflow
	turn := f.submit(t, "developer", "INITIAL_DEVELOPMENT")
	processed, err := f.worker.ProcessNext(f.ctx)
	if !processed || !errors.Is(err, execution.ErrUnknownEffect) {
		t.Fatalf("post-publication cleanup fault: processed=%t, %v", processed, err)
	}
	var succeeded int
	if err := f.pool(t).QueryRow(f.ctx, `SELECT count(*) FROM tool_invocations WHERE agent_turn_id=$1 AND tool_name IN ('publish_changes','complete_stage') AND state='SUCCEEDED'`, turn.turnID).Scan(&succeeded); err != nil || succeeded != 2 || f.github.openCalls != 1 {
		t.Fatalf("cleanup failed before acknowledged publication/declaration: succeeded=%d opened=%d, %v", succeeded, f.github.openCalls, err)
	}
	f.assertRecoveryBarrier(t, turn)
	f.recover(t, turn, true)
	// Successful mutations still have a durable reconciliation job. Complete
	// that barrier before the recovered result is delivered.
	f.reconcileMutations(t)
	f.requireRecovered(t, turn)
	if err := f.backend.Cleaner.EnsureKeyAbsent(f.ctx, f.fault.executions[0].key); err != nil {
		t.Fatalf("idempotent recovered cleanup: %v", err)
	}
	f.requireStageOutcome(t, turn, "published", false)
	f.settleConfigurable(t)
	reviewer := f.requestedTurn(t, "reviewer")
	f.runTurn(t)
	f.requireCompleted(t, reviewer)
	f.requireStageOutcome(t, reviewer, "approved", true)
	if f.github.openCalls != 1 || f.github.reviewCalls != 1 {
		t.Fatalf("publication/review replayed: opened=%d reviews=%d", f.github.openCalls, f.github.reviewCalls)
	}
	f.requireNoTurnRequested(t)
	t.Log("POST-PUBLICATION RECOVERY PASS: publish_changes=complete_stage=acknowledged cleanup=unknown reviewer_before_confirmed_stop=blocked recovered_result=delivered exact_cleanup=idempotent reviewer_launch=pass external_effect_replay=none")
}

func isolatedPiWorkflowDatabase(t *testing.T, ctx context.Context) string {
	t.Helper()
	u, err := url.Parse(os.Getenv("OMNIGREX_PI_WORKFLOW_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword("postgres", "qualification-only-password")
	admin := openPool(t, u.String())
	name := "pi_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := admin.Exec(cleanup, "DROP DATABASE "+name+" WITH (FORCE)"); err != nil {
			t.Errorf("remove isolated qualification database: %v", err)
		}
	})
	u.Path = "/" + name
	u.User = url.User("postgres")
	return u.String()
}

type piWorkflowFault struct {
	mode               string
	clockOffset        atomic.Int64
	captureInterrupted atomic.Bool
	captureOperation   string
	executions         []piFixtureExecution
	controlURL         string
	continueReads      chan struct{}
	reads              chan piReadObservation
}

type piFixtureExecution struct {
	process execution.Process
	key     execution.Key
}

type piReadObservation struct {
	turnID, phase string
	issueNumber   int64
}

func (f *piWorkflowFault) serveReadBarrier(response http.ResponseWriter, request *http.Request) {
	query := request.URL.Query()
	if query.Get("phase") == "continue" {
		select {
		case <-f.continueReads:
			response.WriteHeader(http.StatusOK)
		case <-request.Context().Done():
		}
		return
	}
	number, err := strconv.ParseInt(query.Get("issue"), 10, 64)
	if err != nil {
		response.WriteHeader(http.StatusBadRequest)
		return
	}
	select {
	case f.reads <- piReadObservation{turnID: query.Get("turn"), phase: query.Get("phase"), issueNumber: number}:
		response.WriteHeader(http.StatusOK)
	case <-request.Context().Done():
	}
}

// expectScopedReads requires that each named Turn read exactly its own
// owner's Issue through its own MCP authority in phase.
func (f *piWorkflowFixture) expectScopedReads(t *testing.T, phase string, issues map[string]int64, turnIDs ...string) {
	t.Helper()
	expected := make(map[string]int64, len(turnIDs))
	for _, turnID := range turnIDs {
		expected[turnID] = issues[turnID]
	}
	timer := time.NewTimer(20 * time.Second)
	defer timer.Stop()
	for len(expected) > 0 {
		select {
		case read := <-f.fault.reads:
			if number, ok := expected[read.turnID]; !ok || read.phase != phase || read.issueNumber != number {
				t.Fatal("Pi process used another Turn's MCP authority")
			}
			delete(expected, read.turnID)
		case <-timer.C:
			t.Fatal("Pi process did not complete its scoped MCP read")
		case <-f.ctx.Done():
			t.Fatal(f.ctx.Err())
		}
	}
}

func (f *piWorkflowFixture) cleanup(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, execution := range f.fault.executions {
		_ = execution.process.Transport().Close()
		if err := f.backend.Cleaner.EnsureKeyAbsent(ctx, execution.key); err != nil {
			t.Errorf("exact fixture cleanup through live backend: %v", err)
		}
	}
}

func (f *piWorkflowFault) now() time.Time { return time.Now().Add(time.Duration(f.clockOffset.Load())) }

type piFaultProcess struct{ execution.Process }

func (piFaultProcess) Stop(context.Context, time.Duration) error { return execution.ErrUnknownEffect }

type piUnknownStopCleaner struct{ composition.Cleanup }

func (piUnknownStopCleaner) EnsureKeyStopped(context.Context, execution.Key) error {
	return execution.ErrUnknownEffect
}

type piFaultCaptureSource struct {
	execution.WorkspaceSource
	fault *piWorkflowFault
}

func (s piFaultCaptureSource) ReadWorkspace(ctx context.Context, request execution.CaptureRequest, consume func(io.Reader) error) error {
	if s.fault.mode == "interrupted-publication-capture" && request.Purpose == execution.PublicationCapture && s.fault.captureInterrupted.CompareAndSwap(false, true) {
		s.fault.captureOperation = request.OperationID
		return s.WorkspaceSource.ReadWorkspace(ctx, request, func(reader io.Reader) error {
			// Interrupt an actual quiesced transfer before its complete artifact can
			// be sealed, exercising the backend's suspension/resume cleanup too.
			if _, err := io.CopyN(io.Discard, reader, 512); err != nil {
				return err
			}
			return context.Canceled
		})
	}
	return s.WorkspaceSource.ReadWorkspace(ctx, request, consume)
}

type piAdmissionSink struct {
	once     sync.Once
	admitted func()
}

func (s *piAdmissionSink) Emit(_ context.Context, event agentevent.AgentEvent) error {
	if event.Kind == "prompt_admitted" && s.admitted != nil {
		s.once.Do(s.admitted)
	}
	return nil
}
