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
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/agentturn"
	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/config"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/legacyworkflow"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/runtime/composition"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/workflow"
	"github.com/jozala/omnigrex/internal/workspace"
)

// Every scenario uses the selected real backend and the production Pi adapter,
// Store, Launcher, MCP gateway, capture/publication service and recovery workers.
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
				f.testClarificationRestart(t, workflow.RoleDeveloper)
				reviewerFixture := newPiWorkflowFixture(t, mode)
				reviewerFixture.testClarificationRestart(t, workflow.RoleReviewer)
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

func (f *piWorkflowFixture) testStartupTimeout(t *testing.T) {
	prepared := f.prepare(t)
	processed, err := f.worker.ProcessNext(f.ctx)
	if !processed || !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, execution.ErrUnknownEffect) {
		t.Fatalf("startup timeout with unconfirmed stop: %t %v", processed, err)
	}
	if len(f.fault.executions) != 1 || f.fault.executions[0].key.AgentTurnID != prepared.Commit.Turn.ID || f.github.openCalls != 0 {
		t.Fatalf("startup timeout admitted prompt or lost execution identity: %+v", f.fault.executions)
	}
	// The Session is still CREATING. Live finalization cannot close mutation
	// admission under an active-Session fence, so recovery starts only after
	// the abandoned execution lease is expired and reconciled.
	job := agentTurnExecutionJob(t, f.pool(t), f.ctx, prepared.Commit.Turn)
	expireAgentTurnExecution(t, f.pool(t), f.ctx, job.ID, prepared.Commit.Turn.ID)
	recovery, err := f.database.RecoverExpiredAgentTurn(f.ctx, prepared.Commit.Turn.ID, prepared.Commit.Turn.ExecutionEpoch)
	if err != nil || recovery.StopRuntimeJobID == "" {
		t.Fatalf("startup timeout did not enqueue fenced stop: %+v %v", recovery, err)
	}
	lease := store.AgentTurnLease{AgentTurn: prepared.Commit.Turn}
	f.assertRecoveryBarrier(t, lease)
	f.recover(t, lease, true)
	f.assertSuccessorAllowed(t, lease)
}

type piWorkflowFixture struct {
	ctx                   context.Context
	database              *store.Store
	databaseURL, password string
	settings              config.Config
	runtime               profile.Profile
	backend               *composition.Backend
	fault                 *piWorkflowFault
	launcher              *integrationLauncher
	preparer              *agentturn.Preparer
	worker                *piWorkflowPipeline
	workspaces            *workspace.Lifecycle
	github                *workflowQualificationGitHub
	authority             *workflowAuthorityAudit
	workflowID, head, git string
}

// piWorkflowPipeline runs one Agent Turn execution and then delivers every
// technical result it published to the legacy result consumer, as the
// production execution worker and result consumer do concurrently.
type piWorkflowPipeline struct {
	execution *turnexecution.ExecutionWorker
	consumer  *agentturn.ResultConsumer
}

func (pipeline *piWorkflowPipeline) ProcessNext(ctx context.Context) (bool, error) {
	processed, err := pipeline.execution.ProcessNext(ctx)
	if !processed {
		return processed, err
	}
	for {
		delivered, deliveryErr := pipeline.consumer.ProcessNext(ctx)
		if deliveryErr != nil {
			return processed, errors.Join(err, deliveryErr)
		}
		if !delivered {
			return processed, err
		}
	}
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

func (f *piWorkflowFixture) pool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	return openPool(t, f.databaseURL+"&password=qualification-only-password")
}

func (f *piWorkflowFixture) prepare(t *testing.T) agentturn.Result {
	t.Helper()
	prepared, err := f.preparer.Prepare(f.ctx, agentturn.Request{Lease: claimPreparationJob(t, f.database, f.ctx), InstallationCredential: "developer-token", RepositoryOwner: "owner", RepositoryName: "repo"})
	if err != nil {
		t.Fatal(err)
	}
	return prepared
}

func (f *piWorkflowFixture) assertState(t *testing.T, wanted workflow.State) {
	t.Helper()
	var state workflow.State
	if err := f.pool(t).QueryRow(f.ctx, `SELECT status FROM workflows WHERE id=$1`, f.workflowID).Scan(&state); err != nil || state != wanted {
		t.Fatalf("Workflow: %s %v; want %s", state, err, wanted)
	}
}

func (f *piWorkflowFixture) launch(t *testing.T) (store.AgentTurnLease, *turnexecution.RuntimeHandle, error) {
	t.Helper()
	f.prepare(t)
	lease, acquired, err := f.database.ClaimAndAcquireAgentTurn(f.ctx, "failure-qualification", time.Minute, 2)
	if err != nil || !acquired {
		t.Fatalf("acquire Turn: %t %v", acquired, err)
	}
	scope, err := f.database.GetAgentTurnExecutionContext(f.ctx, lease)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := f.launcher.Launch(f.ctx, integrationLaunchRequest{Lease: lease, LeaseDuration: time.Minute, RepositoryURL: "https://github.com/owner/repo.git", DefaultBranchName: "main", DefaultBranchSHA: f.head, InitialFeatureBranch: fmt.Sprintf("omnigrex/issue-%d", scope.Issue.Number), RepositoryCredential: "developer-token", ProviderCredentialJSON: json.RawMessage(`{"controlled":{"type":"api_key","key":"workflow-only-provider-key"}}`)})
	return lease, handle, err
}

func (f *piWorkflowFixture) prompt(t *testing.T, lease store.AgentTurnLease, handle *turnexecution.RuntimeHandle, onAdmitted func()) (agent.Outcome, error) {
	t.Helper()
	execution, err := f.database.GetAgentTurnExecutionContext(f.ctx, lease)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.database.OpenMutationAdmission(f.ctx, lease); err != nil {
		t.Fatal(err)
	}
	definition := builtinStoreConfig(t).Reducer.Definition()
	envelope, err := agentturn.BuildEventEnvelope(execution, f.head, definition, builtinStoreConfig(t).Policies)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(f.ctx, 45*time.Second)
	defer cancel()
	return handle.AgentConnection().Prompt(ctx, execution.Session.SessionRecord(), envelope, &piAdmissionSink{admitted: onAdmitted})
}

func (f *piWorkflowFixture) testExecutionFault(t *testing.T) {
	lease, handle, err := f.launch(t)
	if f.fault.mode == "restart-during-creation" {
		if !errors.Is(err, execution.ErrUnknownEffect) || handle == nil {
			t.Fatalf("lost creation response did not retain recovery ownership: %v", err)
		}
	} else {
		if err != nil || handle == nil {
			t.Fatalf("launch: %v", err)
		}
		outcome, promptErr := f.prompt(t, lease, handle, func() {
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
			f.assertTokenRejected(t, f.authority.tokens[0])
			var mutations int
			if err := f.pool(t).QueryRow(f.ctx, `SELECT count(*) FROM tool_invocations WHERE agent_turn_id=$1`, lease.ID).Scan(&mutations); err != nil || mutations != 0 {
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
			if err := handle.Cleanup(f.ctx); !errors.Is(err, execution.ErrUnknownEffect) {
				t.Fatalf("unconfirmed stop cleanup: %v", err)
			}
			if _, err := f.workspaces.TerminalCapture(f.ctx, f.fault.executions[0].key); err == nil {
				t.Fatal("unconfirmed stop created terminal evidence")
			}
		}
	}
	// Expire every element of the durable authority chain, then detach the old
	// control plane. The fresh Store/backend must recover only persisted facts.
	expireAgentTurnExecution(t, f.pool(t), f.ctx, lease.JobLease.ID, lease.ID)
	if f.fault.mode == "lease-expiry" {
		if err := f.database.ValidateTurnFence(f.ctx, lease); !errors.Is(err, store.ErrAgentTurnFenceLost) {
			t.Fatalf("stale fence: %v", err)
		}
		if err := f.database.OpenMutationAdmission(f.ctx, lease); !errors.Is(err, store.ErrAgentTurnFenceLost) {
			t.Fatalf("stale mutation admission: %v", err)
		}
	}
	if connection := handle.AgentConnection(); connection != nil {
		_ = connection.Close()
	}
	f.authority.revokeAll()
	f.database.Close()
	if err := f.backend.Close(); err != nil {
		t.Fatal(err)
	}
	f.database, err = openTimedStore(t, f.ctx, f.databaseURL, f.password, builtinStoreConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	f.backend, err = composition.NewBackend(f.ctx, f.settings, f.runtime, f.database, f.database)
	if err != nil {
		t.Fatal(err)
	}
	f.workspaces, err = workspace.New(workspace.Options{WorkspaceRoot: f.settings.WorkspaceRoot, PublicationRoot: filepath.Join(os.Getenv("OMNIGREX_PI_WORKFLOW_ROOT"), "publication"), MiseRoot: f.settings.MiseRoot, CaptureRoot: filepath.Join(f.settings.RuntimeStateRoot, "captures"), CaptureSource: f.backend.Workspaces, CaptureLedger: f.database, GitExecutable: f.git})
	if err != nil {
		t.Fatal(err)
	}
	reconciler, err := turnexecution.NewReconciler(f.database.ExecutionRecovery(), f.backend.Recovery, f.backend.Recovery, f.backend.Recovery, turnexecution.ReconcilerOptions{MaxPasses: 10, MaxRuntimeProcesses: 100, MaxRecoveries: 100})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reconciler.Reconcile(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.assertRecoveryBarrier(t, lease)
	f.recover(t, lease, true)
	if observation, err := f.backend.Cleaner.ObserveKeyExit(f.ctx, f.fault.executions[0].key); err != nil || observation.Running || observation.Exited || observation.OOMKilled {
		t.Fatalf("removed resource invented exit evidence: %+v %v", observation, err)
	}
	f.assertSuccessorAllowed(t, lease)
	if err := f.backend.Cleaner.EnsureKeyAbsent(f.ctx, f.fault.executions[0].key); err != nil {
		t.Fatalf("idempotent exact cleanup: %v", err)
	}
}

func (f *piWorkflowFixture) assertSuccessorAllowed(t *testing.T, lease store.AgentTurnLease) {
	t.Helper()
	recovery, err := f.database.CompleteAgentTurnRecovery(f.ctx, lease.ID, lease.ExecutionEpoch)
	if err != nil || !recovery.SuccessorAllowed || recovery.SettlementID == "" {
		t.Fatalf("confirmed recovery did not release successor: %+v %v", recovery, err)
	}
	registry, err := profile.NewRegistry(f.runtime)
	if err != nil {
		t.Fatal(err)
	}
	f.preparer = agentturn.NewPreparer(agentprofile.NewLoader(workflowQualificationProfiles{head: f.head}, builtinStoreConfig(t).Policies, "TMPDIR", "GOTMPDIR", "GOCACHE", "GOPATH"), agentprofile.SingletonSelector{}, registry, f.database)
	f.preparer.SetReviewGate(&agentturn.ReviewGate{Store: f.database, Source: workflowQualificationProfiles{head: f.head}, Observer: f.github})
	prepared := f.prepare(t)
	if prepared.Commit.Participant.ID != lease.AgentParticipantID || prepared.Commit.Session.ID != lease.AgentSessionID || prepared.Commit.Turn.ExecutionEpoch <= lease.ExecutionEpoch {
		t.Fatal("successor changed retained ownership or reused stale epoch")
	}
	if _, _, err := f.database.ExecutionLedger(lease).ReserveExecution(f.ctx, f.fault.executions[0].key, strings.Repeat("a", 64)); !errors.Is(err, store.ErrAgentTurnFenceLost) {
		t.Fatalf("stale execution dispatch admitted after recovery: %v", err)
	}
}

func (f *piWorkflowFixture) testMutationFault(t *testing.T) {
	prepared := f.prepare(t)
	processed, err := f.worker.ProcessNext(f.ctx)
	if f.fault.mode == "interrupted-publication-capture" {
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
		lease := store.AgentTurnLease{AgentTurn: prepared.Commit.Turn}
		f.assertRecoveryBarrier(t, lease)
		f.recover(t, lease, false)
		worker := f.mutationWorker(t)
		for range 3 {
			if processed, err := worker.ProcessNext(f.ctx); !processed || !errors.Is(err, turnexecution.ErrMutationReconciliationUnresolved) {
				t.Fatalf("partial-capture bounded recovery: %t %v", processed, err)
			}
			time.Sleep(2 * time.Millisecond)
		}
		f.deliverResults(t)
		f.assertState(t, workflow.StateNeedsHuman)
		var handoffs, publications int
		if err := f.pool(t).QueryRow(f.ctx, `SELECT count(*) FROM jobs WHERE workflow_id=$1 AND kind='PUBLISH_HUMAN_HANDOFF' AND payload->>'reason'=$2`, f.workflowID, string(workflow.ReasonAgentTurnMutationReconciliationExhausted)).Scan(&handoffs); err != nil || handoffs != 1 {
			t.Fatalf("uncertainty did not produce one Human Handoff: %d %v", handoffs, err)
		}
		if err := f.pool(t).QueryRow(f.ctx, `SELECT count(*) FROM tool_invocations WHERE agent_turn_id=$1 AND tool_name='publish_changes'`, lease.ID).Scan(&publications); err != nil || publications != 1 {
			t.Fatalf("interrupted publication was blindly repeated: %d %v", publications, err)
		}
		if processed, err := worker.ProcessNext(f.ctx); processed || err != nil {
			t.Fatalf("exhausted recovery kept retrying: %t %v", processed, err)
		}
		return
	}
	if !processed || err != nil {
		t.Fatalf("prerequisite Developer Turn: %t %v", processed, err)
	}
	f.assertState(t, workflow.StateReviewing)
	prepared = f.prepare(t)
	processed, err = f.worker.ProcessNext(f.ctx)
	if !processed {
		t.Fatalf("Reviewer fault not processed: %v", err)
	}
	lease := store.AgentTurnLease{AgentTurn: prepared.Commit.Turn}
	var unknown int
	if err := f.pool(t).QueryRow(f.ctx, `SELECT count(*) FROM tool_invocations WHERE agent_turn_id=$1 AND tool_name='submit_review' AND state IN ('UNKNOWN','RECONCILING')`, lease.ID).Scan(&unknown); err != nil || unknown != 1 || f.github.reviewCalls != 1 {
		t.Fatalf("lost review response was repeated or lost: unknown=%d calls=%d %v", unknown, f.github.reviewCalls, err)
	}
	f.assertRecoveryBarrier(t, lease)
	f.recover(t, lease, false)
	worker := f.reconcileMutations(t)
	outcomes, err := agentturn.NewOutcomeReconciler(agentturn.OutcomeReconcilerConfig{Store: f.database, GitHub: f.github, Workspace: f.workspaces, DeveloperCredentials: &integrationCredentialProvider{credential: "developer-token"}, ReviewerCredentials: &integrationCredentialProvider{credential: "reviewer-token"}})
	if err != nil {
		t.Fatal(err)
	}
	terminal, err := agentturn.NewTerminalCorroborationWorker(f.database, outcomes, &integrationCredentialProvider{credential: "developer-token"}, &integrationCredentialProvider{credential: "reviewer-token"}, f.workspaces, agentturn.TerminalCorroborationWorkerConfig{ClaimOwner: "terminal-recovery", Window: time.Minute, PollInterval: time.Millisecond, LeaseDuration: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := terminal.ProcessOne(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.assertState(t, workflow.StatePRReady)
	if f.github.reviewCalls != 1 {
		t.Fatal("recovery repeated native review")
	}
	if processed, err := worker.ProcessNext(f.ctx); processed || err != nil {
		t.Fatalf("recovery was not idempotent: %t %v", processed, err)
	}
}

func (f *piWorkflowFixture) reconcileMutations(t *testing.T) *turnexecution.MutationRecoveryWorker {
	t.Helper()
	worker := f.mutationWorker(t)
	if processed, err := worker.ProcessNext(f.ctx); !processed || err != nil {
		t.Fatalf("read-only mutation recovery: %t %v", processed, err)
	}
	f.deliverResults(t)
	return worker
}

// mutationWorker composes mutation recovery after a restart exactly as
// cmd/omnigrex does: the production GitHub provider and tool composition
// behind a new gateway, and the production recovery Worker constructor over
// the Store, which is also the collaboration ledger that clarification and
// planning recovery read.
func (f *piWorkflowFixture) mutationWorker(t *testing.T) *turnexecution.MutationRecoveryWorker {
	t.Helper()
	policies := builtinStoreConfig(t).Policies
	provider, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		GitHub: f.github, Snapshots: f.workspaces, Installer: f.backend.Snapshots, Credentials: replayGatewayCredentials{},
		Publisher: f.workspaces, Publications: f.workspaces, Workflow: mcpgithub.LedgerWorkflowMutations{}, Handoffs: f.database,
		Policies: policies,
	})
	if err != nil {
		t.Fatal(err)
	}
	capabilities, err := legacyworkflow.Capabilities(legacyworkflow.CompositionConfig{GitHub: provider, Channel: provider})
	if err != nil {
		t.Fatal(err)
	}
	gateway, err := mcp.New(mcp.Config{
		EndpointURL: "https://gateway.internal/mcp", Capabilities: capabilities, TurnReleasers: []mcp.TurnReleaser{provider}, LifecycleContext: f.ctx,
	})
	if err != nil {
		t.Fatal(err)
	}
	recovery, err := legacyworkflow.NewStoreRecovery(f.database, policies)
	if err != nil {
		t.Fatal(err)
	}
	worker, err := legacyworkflow.NewMutationRecoveryWorker(recovery, gateway, turnexecution.MutationRecoveryWorkerConfig{ClaimOwner: "mutation-recovery", LeaseDuration: time.Minute, HeartbeatInterval: time.Second, IdlePollInterval: time.Millisecond, RetryDelay: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	return worker
}

func (f *piWorkflowFixture) testConcurrentTurns(t *testing.T) {
	first, firstHandle, err := f.launch(t)
	if err != nil {
		t.Fatal(err)
	}
	delivery := workflowDelivery(uuid.NewString())
	delivery.RepositoryOwner, delivery.RepositoryName = "owner", "repo"
	delivery.IssueID++
	delivery.IssueNumber++
	claim := claimWorkflowDelivery(t, f.database, f.ctx, delivery)
	locator := workflowLocator()
	locator.IssueID++
	locator.IssueNumber++
	if _, err := f.database.CompleteWebhookTransition(f.ctx, claim.DeliveryID, claim.ClaimToken, normalizedPayload(claim.DeliveryID, "trigger"), locator, func(eventContext store.WorkflowEventContext) (workflow.Event, error) {
		return workflow.TriggerEvent{EventMetadata: eventContext.Metadata, AttemptID: uuid.NewString(), AttemptNumber: 1}, nil
	}); err != nil {
		t.Fatal(err)
	}
	second, secondHandle, err := f.launch(t)
	if err != nil {
		t.Fatal(err)
	}
	if first.AgentSessionID == second.AgentSessionID || first.AgentParticipantID == second.AgentParticipantID || f.authority.tokens[0] == f.authority.tokens[1] {
		t.Fatal("concurrent Turns shared Session, Participant or MCP authority")
	}
	admitted := make(chan struct{}, 2)
	type result struct {
		outcome agent.Outcome
		err     error
	}
	done := make(chan result, 2)
	for _, turn := range []struct {
		lease  store.AgentTurnLease
		handle *turnexecution.RuntimeHandle
	}{{first, firstHandle}, {second, secondHandle}} {
		go func() {
			outcome, err := f.prompt(t, turn.lease, turn.handle, func() { admitted <- struct{}{} })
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
	f.expectScopedReads(t, "first", first, second)
	if err := firstHandle.Cleanup(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.assertTokenRejected(t, f.authority.tokens[0])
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
	f.expectScopedReads(t, "second", second)
	if err := secondHandle.Cleanup(f.ctx); err != nil {
		t.Fatal(err)
	}
	for _, pair := range []struct{ own, other store.AgentTurnLease }{{first, second}, {second, first}} {
		content, err := os.ReadFile(filepath.Join(f.settings.RuntimeStateRoot, "assignment-"+pair.own.AgentParticipantID, "runtime-state", "sessions", pair.own.AgentSessionID, "session.jsonl"))
		if err != nil || !strings.Contains(string(content), pair.own.ID) || strings.Contains(string(content), pair.other.ID) {
			t.Fatalf("concurrent retained Session isolation failed: %v", err)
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

func (f *piWorkflowFixture) assertRecoveryBarrier(t *testing.T, lease store.AgentTurnLease) {
	t.Helper()
	if _, err := f.database.CompleteAgentTurnRecovery(f.ctx, lease.ID, lease.ExecutionEpoch); !errors.Is(err, store.ErrAgentTurnRecoveryUnsettled) {
		t.Fatalf("recovery advanced without confirmed stop: %v", err)
	}
	if replacement, acquired, err := f.database.ClaimAndAcquireAgentTurn(f.ctx, "replacement", time.Minute, 2); err != nil || acquired || replacement.ID != "" {
		t.Fatalf("replacement overlapped unresolved execution: %t %v", acquired, err)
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

func (f *piWorkflowFixture) recover(t *testing.T, lease store.AgentTurnLease, failStop bool) {
	t.Helper()
	if failStop {
		worker := f.stopWorker(t, piUnknownStopCleaner{Cleanup: f.backend.Cleaner})
		if processed, err := worker.ProcessNext(f.ctx); !processed || !errors.Is(err, execution.ErrUnknownEffect) {
			t.Fatalf("uncertain cleanup was acknowledged: %t %v", processed, err)
		}
		f.assertRecoveryBarrier(t, lease)
	}
	worker := f.stopWorker(t, f.backend.Cleaner)
	if processed, err := worker.ProcessNext(f.ctx); !processed || err != nil {
		t.Fatalf("fresh stop/capture/removal recovery: %t %v", processed, err)
	}
	f.deliverResults(t)
}

// deliverResults runs the legacy result consumer until no published result
// is pending, as the production consumer does after the recovery
// acknowledgment that closes the last barrier publishes a recovered result.
// The consumer is bound to the fixture's current Store, which a simulated
// restart replaces.
func (f *piWorkflowFixture) deliverResults(t *testing.T) {
	t.Helper()
	outcomes, err := agentturn.NewOutcomeReconciler(agentturn.OutcomeReconcilerConfig{Store: f.database, GitHub: f.github, Workspace: f.workspaces, DeveloperCredentials: &integrationCredentialProvider{credential: "developer-token"}, ReviewerCredentials: &integrationCredentialProvider{credential: "reviewer-token"}})
	if err != nil {
		t.Fatal(err)
	}
	consumer, err := agentturn.NewResultConsumer(agentturn.ResultConsumerDependencies{Store: f.database, Outcomes: outcomes}, agentturn.ResultConsumerConfig{ClaimOwner: "recovered-workflow-results", LeaseDuration: 30 * time.Second, HeartbeatInterval: time.Second, IdlePollInterval: time.Millisecond, RetryDelay: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	for {
		delivered, err := consumer.ProcessNext(f.ctx)
		if err != nil {
			t.Fatalf("deliver published Agent Turn result: %v", err)
		}
		if !delivered {
			return
		}
	}
}

func (f *piWorkflowFixture) assertTokenRejected(t *testing.T, token string) {
	t.Helper()
	request, _ := http.NewRequestWithContext(f.ctx, http.MethodPost, f.settings.MCPEndpointURL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expired/revoked MCP token accepted: %d", response.StatusCode)
	}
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

func (f *piWorkflowFixture) expectScopedReads(t *testing.T, phase string, turns ...store.AgentTurnLease) {
	t.Helper()
	expected := make(map[string]int64, len(turns))
	for _, lease := range turns {
		scope, err := f.database.GetAgentTurnExecutionContext(f.ctx, lease)
		if err != nil {
			t.Fatal(err)
		}
		expected[lease.ID] = scope.Issue.Number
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

// The incident happened after request_review succeeded, not during publication
// or an unfinished prompt. A terminal intent must survive cleanup failure, but
// it cannot release the Reviewer before exact stop/capture/removal is proven.
func (f *piWorkflowFixture) testPostPublicationCleanupRecovery(t *testing.T) {
	prepared := f.prepare(t)
	processed, err := f.worker.ProcessNext(f.ctx)
	if !processed || !errors.Is(err, execution.ErrUnknownEffect) {
		t.Fatalf("post-publication cleanup fault: processed=%t, %v", processed, err)
	}
	lease := store.AgentTurnLease{AgentTurn: prepared.Commit.Turn}
	var succeeded int
	if err := f.pool(t).QueryRow(f.ctx, `SELECT count(*) FROM tool_invocations WHERE agent_turn_id=$1 AND tool_name IN ('publish_changes','request_review') AND state='SUCCEEDED'`, lease.ID).Scan(&succeeded); err != nil || succeeded != 2 || f.github.openCalls != 1 {
		t.Fatalf("cleanup failed before acknowledged publication/handoff: succeeded=%d opened=%d, %v", succeeded, f.github.openCalls, err)
	}
	f.assertRecoveryBarrier(t, lease)
	f.recover(t, lease, true)
	// Successful mutations still have a durable reconciliation job. Complete
	// that barrier before terminal corroboration can be enqueued.
	f.reconcileMutations(t)
	outcomes, err := agentturn.NewOutcomeReconciler(agentturn.OutcomeReconcilerConfig{Store: f.database, GitHub: f.github, Workspace: f.workspaces, DeveloperCredentials: &integrationCredentialProvider{credential: "developer-token"}, ReviewerCredentials: &integrationCredentialProvider{credential: "reviewer-token"}})
	if err != nil {
		t.Fatal(err)
	}
	terminal, err := agentturn.NewTerminalCorroborationWorker(f.database, outcomes, &integrationCredentialProvider{credential: "developer-token"}, &integrationCredentialProvider{credential: "reviewer-token"}, f.workspaces, agentturn.TerminalCorroborationWorkerConfig{ClaimOwner: "post-publication-recovery", Window: time.Minute, PollInterval: time.Millisecond, LeaseDuration: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if processed, err := terminal.ProcessOne(f.ctx); !processed || err != nil {
		t.Fatalf("terminal intent recovery: %t, %v", processed, err)
	}
	f.assertState(t, workflow.StateReviewing)
	if err := f.backend.Cleaner.EnsureKeyAbsent(f.ctx, f.fault.executions[0].key); err != nil {
		t.Fatalf("idempotent recovered cleanup: %v", err)
	}
	f.prepare(t)
	if processed, err := f.worker.ProcessNext(f.ctx); !processed || err != nil {
		t.Fatalf("Reviewer launch after cleanup recovery: %t, %v", processed, err)
	}
	f.assertState(t, workflow.StatePRReady)
	if f.github.openCalls != 1 || f.github.reviewCalls != 1 {
		t.Fatalf("publication/review replayed: opened=%d reviews=%d", f.github.openCalls, f.github.reviewCalls)
	}
	t.Log("POST-PUBLICATION RECOVERY PASS: publish_changes=request_review=acknowledged cleanup=unknown reviewer_before_confirmed_stop=blocked durable_terminal_intent=recovered exact_cleanup=idempotent reviewer_launch=pass external_effect_replay=none")
}

// Crash after a real Pi completed its prompt and published a question, before
// execution settlement. No live orchestrator state is reused by recovery.
func (f *piWorkflowFixture) testClarificationRestart(t *testing.T, role workflow.Role) {
	if role == workflow.RoleReviewer {
		f.fault.mode = ""
		f.prepare(t)
		if done, err := f.worker.ProcessNext(f.ctx); err != nil || !done {
			t.Fatal(done, err)
		}
		f.assertState(t, workflow.StateReviewing)
		f.fault.mode = "clarification-restart"
	}
	lease, handle, err := f.launch(t)
	if err != nil {
		t.Fatal(err)
	}
	outcome, err := f.prompt(t, lease, handle, nil)
	if err != nil || !outcome.Admitted || outcome.Status != agent.Completed {
		t.Fatal(outcome, err)
	}
	if err = f.database.CloseMutationAdmissionWithPromptEvidence(f.ctx, lease, "completed", ""); err != nil {
		t.Fatal(err)
	}
	expireAgentTurnExecution(t, f.pool(t), f.ctx, lease.JobLease.ID, lease.ID)
	_ = handle.AgentConnection().Close()
	f.authority.revokeAll()
	f.database.Close()
	if err = f.backend.Close(); err != nil {
		t.Fatal(err)
	}
	f.database, err = openTimedStore(t, f.ctx, f.databaseURL, f.password, builtinStoreConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	f.backend, err = composition.NewBackend(f.ctx, f.settings, f.runtime, f.database, f.database)
	if err != nil {
		t.Fatal(err)
	}
	f.workspaces, err = workspace.New(workspace.Options{WorkspaceRoot: f.settings.WorkspaceRoot, PublicationRoot: filepath.Join(os.Getenv("OMNIGREX_PI_WORKFLOW_ROOT"), "publication"), MiseRoot: f.settings.MiseRoot, CaptureRoot: filepath.Join(f.settings.RuntimeStateRoot, "captures"), CaptureSource: f.backend.Workspaces, CaptureLedger: f.database, GitExecutable: f.git})
	if err != nil {
		t.Fatal(err)
	}
	reconciler, err := turnexecution.NewReconciler(f.database.ExecutionRecovery(), f.backend.Recovery, f.backend.Recovery, f.backend.Recovery, turnexecution.ReconcilerOptions{MaxPasses: 10, MaxRuntimeProcesses: 100, MaxRecoveries: 100})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = reconciler.Reconcile(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.recover(t, lease, false)
	f.reconcileMutations(t)
	outcomes, err := agentturn.NewOutcomeReconciler(agentturn.OutcomeReconcilerConfig{Store: f.database, GitHub: f.github, Workspace: f.workspaces, DeveloperCredentials: &integrationCredentialProvider{credential: "developer-token"}, ReviewerCredentials: &integrationCredentialProvider{credential: "reviewer-token"}})
	if err != nil {
		t.Fatal(err)
	}
	terminal, err := agentturn.NewTerminalCorroborationWorker(f.database, outcomes, &integrationCredentialProvider{credential: "developer-token"}, &integrationCredentialProvider{credential: "reviewer-token"}, f.workspaces, agentturn.TerminalCorroborationWorkerConfig{ClaimOwner: "clarification-restart", Window: time.Minute, PollInterval: time.Millisecond, LeaseDuration: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if done, err := terminal.ProcessOne(f.ctx); err != nil || !done {
		t.Fatal(done, err)
	}
	var raw []byte
	var waiting bool
	var active, jobs, retries, rounds int
	if err = f.pool(t).QueryRow(f.ctx, `SELECT c.state,w.clarification_waiting,a.infrastructure_failures,(SELECT count(*) FROM agent_turns WHERE workflow_id=w.id AND active),(SELECT count(*) FROM jobs WHERE workflow_id=w.id AND kind IN ('RUN_AGENT_TURN','PREPARE_AGENT_TURN') AND status IN ('AVAILABLE','LEASED')),(SELECT count(*) FROM tool_invocations WHERE agent_turn_id=$2 AND tool_name='request_clarification') FROM workflows w JOIN work_item_collaboration c ON c.workflow_id=w.id JOIN workflow_attempts a ON a.id=$3 WHERE w.id=$1`, f.workflowID, lease.ID, lease.WorkflowAttemptID).Scan(&raw, &waiting, &retries, &active, &jobs, &rounds); err != nil {
		t.Fatal(err)
	}
	if !waiting || active != 0 || jobs != 0 || retries != 0 || rounds != 1 {
		t.Fatalf("restart invented retry or publication: waiting=%t active=%d jobs=%d retries=%d publications=%d", waiting, active, jobs, retries, rounds)
	}
	if observation, err := f.backend.Cleaner.ObserveKeyExit(f.ctx, f.fault.executions[len(f.fault.executions)-1].key); err != nil || observation.Running {
		t.Fatalf("Runtime Process retained during wait: %+v %v", observation, err)
	}
	if done, err := terminal.ProcessOne(f.ctx); err != nil || done {
		t.Fatal("duplicate corroboration", done, err)
	}
	var state collaboration.State
	if err = json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	if len(state.Rounds) != 1 || state.Rounds[0].ID != state.CurrentRound || state.Rounds[0].Reference != "R1" {
		t.Fatal("restart lost the permanent published target", state.Rounds)
	}
	receipt, err := f.database.AdmitHumanInput(f.ctx, store.HumanInputSubmission{WorkflowID: f.workflowID, Command: collaboration.Command{Kind: "answer", Target: state.Rounds[0].Reference, Body: "Use option one."}, Actor: collaboration.Actor{ID: "maintainer"}, Source: collaboration.Source{Channel: "qualification", ID: uuid.NewString()}, Authorized: true, At: time.Now()})
	if err != nil || receipt.ResponseID == "" {
		t.Fatal(receipt, err)
	}
	registry, err := profile.NewRegistry(f.runtime)
	if err != nil {
		t.Fatal(err)
	}
	f.preparer = agentturn.NewPreparer(agentprofile.NewLoader(workflowQualificationProfiles{head: f.head}, builtinStoreConfig(t).Policies, "TMPDIR", "GOTMPDIR", "GOCACHE", "GOPATH"), agentprofile.SingletonSelector{}, registry, f.database)
	f.preparer.SetReviewGate(&agentturn.ReviewGate{Store: f.database, Source: workflowQualificationProfiles{head: f.head}, Observer: f.github})
	next := f.prepare(t)
	var config struct {
		Input []collaboration.Input `json:"human_input"`
	}
	if err = json.Unmarshal(next.Commit.Turn.TurnConfiguration, &config); err != nil {
		t.Fatal(err)
	}
	if next.Commit.Participant.ID != lease.AgentParticipantID || next.Commit.Session.ID != lease.AgentSessionID || next.Commit.Turn.WorkflowAttemptID != lease.WorkflowAttemptID || len(config.Input) != 1 || config.Input[0].ID != receipt.ResponseID {
		t.Fatalf("recovered response lost retained ownership: %+v %+v", next, config)
	}
	t.Logf("%s: recovered published clarification waits without retry or Runtime Process; only the human reply schedules retained-Session continuation", role)
}
