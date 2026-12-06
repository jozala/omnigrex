//go:build integration

package store_test

// Worker-driven boundary scenarios for recovery publication (phase-one plan
// sections 7.3 to 7.6, 8.3 and 9; delivery slice S7). The store contract is
// described in recovery_result_protocol_integration_test.go. The real
// turnexecution.StopWorker and legacyworkflow.RecoveryWorker keep their constructors and
// store interfaces; their final barrier acknowledgment publishes the
// recovered result, and the real agentturn.ResultConsumer on another Store
// instance applies the legacy policy.
//
// recoveryPublicationStore is the guard: it wraps the workers' Store and fails
// any test in which a recovery acknowledgment it observes changes the
// Workflow reduction footprint (state, revision, Human Handoff, budget,
// successor, or settlement). Each scenario also checks the durable footprint
// after the workers and before the consumer, so a renamed acknowledgment that
// still reduces inline is caught as well.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/legacyworkflow"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/workflow"
)

// TestRecoveryWorkersPublishRecoveredResultForDurableConsumption drives the
// real stop and mutation recovery workers over an expired execution with an
// ambiguous mutation, then the legacy consumer on another Store instance.
// The workers close the barriers and publish once without reducing; the
// consumer applies the recovery policy once under the reconciliation job's
// provenance.
func TestRecoveryWorkersPublishRecoveredResultForDurableConsumption(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 2)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	fixture, lease, _ := fenceExpiredDeveloperTurn(t, databases[0], pool, ctx, 1831, true, false)
	before := readRecoveryReductionFootprint(t, pool, ctx, fixture.workflowID)
	guard := &recoveryPublicationStore{Store: databases[0], t: t, pool: pool}

	if processed, err := newRecoveryPublicationStopWorker(t, guard, "publishing-stop-worker").ProcessNext(ctx); err != nil || !processed {
		t.Fatalf("stop worker ProcessNext() = (%t, %v)", processed, err)
	}
	if result, err := databases[0].GetAgentTurnResult(ctx, lease.ID, lease.ExecutionEpoch); !errors.Is(err, store.ErrAgentTurnResultNotFound) {
		t.Fatalf("GetAgentTurnResult() with the mutation barrier pending = (%#v, %v), want ErrAgentTurnResultNotFound", result, err)
	}
	if processed, err := newRecoveryPublicationWorker(t, guard, phaseNineFoundReconciler{}, "publishing-recovery-worker").ProcessNext(ctx); err != nil || !processed {
		t.Fatalf("recovery worker ProcessNext() = (%t, %v)", processed, err)
	}
	published := assertRecoveredResultPending(t, databases[0], pool, ctx, lease, before)
	reconcile := guard.lastLease(store.ReconcileAgentTurnMutationsJobKind)

	consumer := newLiveResultConsumer(t, databases[1], &liveResultReconciler{}, "recovered-worker-consumer")
	drainLiveResultConsumer(t, consumer, pool, ctx, published.ResultJobID)
	assertRecoveredResultConsumed(t, pool, ctx, lease, published, reconcile, workflow.ReasonInfrastructureRetry, 1, recoveredInterruptionDiagnostic)
	if processed, err := consumer.ProcessNext(ctx); err != nil || processed {
		t.Fatalf("consumer ProcessNext() after recovered consumption = (%t, %v), want idle", processed, err)
	}
}

// TestStopWorkerLostAcknowledgmentAfterRecoveryPublicationReplays loses the
// stop acknowledgment's response after its publication committed. The stop
// worker's failure handling must neither reopen the acknowledged barrier nor
// schedule a safety Human Handoff, a later worker finds nothing to do, and the
// one published result is consumed exactly once.
func TestStopWorkerLostAcknowledgmentAfterRecoveryPublicationReplays(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 2)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	fixture, lease, _ := fenceExpiredDeveloperTurn(t, databases[0], pool, ctx, 1832, false, false)
	before := readRecoveryReductionFootprint(t, pool, ctx, fixture.workflowID)
	guard := &recoveryPublicationStore{Store: databases[0], t: t, pool: pool, loseStopAcknowledgment: true}
	worker := newRecoveryPublicationStopWorker(t, guard, "lossy-stop-worker")
	if processed, err := worker.ProcessNext(ctx); !processed {
		t.Fatalf("stop worker ProcessNext() with a lost acknowledgment = (%t, %v), want processed", processed, err)
	}
	if processed, err := worker.ProcessNext(ctx); err != nil || processed {
		t.Fatalf("stop worker ProcessNext() after the lost acknowledgment = (%t, %v), want idle", processed, err)
	}
	published := assertRecoveredResultPending(t, databases[0], pool, ctx, lease, before)
	assertRecoveryStopJobSucceededOnce(t, pool, ctx, lease)

	drainLiveResultConsumer(t, newLiveResultConsumer(t, databases[1], &liveResultReconciler{}, "lossy-stop-consumer"), pool, ctx, published.ResultJobID)
	assertRecoveredResultConsumed(t, pool, ctx, lease, published, guard.lastLease(store.StopStaleRuntimeJobKind),
		workflow.ReasonInfrastructureRetry, 1, recoveredInterruptionDiagnostic)
}

// TestRecoveryWorkerExhaustionPublishesWithoutInlineHandoff drives the real
// recovery worker until verification of an ambiguous mutation exhausts. The
// worker publishes the failure fact and schedules no Human Handoff itself; the
// legacy consumer applies the exhaustion handoff exactly once.
func TestRecoveryWorkerExhaustionPublishesWithoutInlineHandoff(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 2)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	fixture, lease, _ := fenceExpiredDeveloperTurn(t, databases[0], pool, ctx, 1833, true, true)
	before := readRecoveryReductionFootprint(t, pool, ctx, fixture.workflowID)
	guard := &recoveryPublicationStore{Store: databases[0], t: t, pool: pool}
	worker := newRecoveryPublicationWorker(t, guard, unresolvedMutationReconciler{}, "exhausting-recovery-worker")
	for attempt := 1; ; attempt++ {
		if attempt > 10 {
			t.Fatal("recovery worker did not exhaust mutation reconciliation")
		}
		processed, err := worker.ProcessNext(ctx)
		if !processed {
			break
		}
		if !errors.Is(err, legacyworkflow.ErrMutationReconciliationUnresolved) {
			t.Fatalf("recovery worker ProcessNext() attempt %d error = %v, want ErrMutationReconciliationUnresolved", attempt, err)
		}
		if _, err := pool.Exec(ctx, `UPDATE jobs SET available_at = clock_timestamp() WHERE agent_turn_id = $1 AND kind = $2 AND status = 'AVAILABLE'`,
			lease.ID, store.ReconcileAgentTurnMutationsJobKind); err != nil {
			t.Fatal(err)
		}
	}
	published := assertRecoveredResultPending(t, databases[0], pool, ctx, lease, before)

	drainLiveResultConsumer(t, newLiveResultConsumer(t, databases[1], &liveResultReconciler{}, "exhausted-worker-consumer"), pool, ctx, published.ResultJobID)
	assertRecoveredHandoffConsumed(t, pool, ctx, lease, published, workflow.ReasonAgentTurnMutationReconciliationExhausted,
		"MUTATION_RECONCILIATION_HANDOFF_APPLIED")
}

// TestRetiredRoleRecoveryPublishesThroughResult keeps the retired-Role
// recovery exception (section 8.3): the Developer Role is absent from the
// deployed policy catalog, yet the production reconciler still verifies the
// already-admitted comment with the fixed orchestrator credential authority.
// The reconciliation then publishes the recovered result instead of settling
// it, and the consumer applies it once.
func TestRetiredRoleRecoveryPublishesThroughResult(t *testing.T) {
	const number = 1834
	databases, pool := openPhaseFiveStores(t, 2)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	fixture, lease, _ := prepareOpenSettlementTurn(t, databases[0], pool, ctx, number, workflow.RoleDeveloper, "")
	const body = "Retired Role update"
	mutation, err := databases[0].ReserveMutation(ctx, lease, store.MutationSpec{
		OperationID: "retired-comment", ToolName: mcp.ToolCommentOnIssue,
		Request:         json.RawMessage(fmt.Sprintf(`{"operation_id":"retired-comment","body":%q}`, body)),
		ExternalService: "github", ExternalResourceID: fmt.Sprintf("%d:%d", number, number),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := databases[0].StartMutation(ctx, lease, mutation.ID); err != nil {
		t.Fatal(err)
	}
	if err := databases[0].MarkMutationUnknown(ctx, lease, mutation.ID, errors.New("response lost")); err != nil {
		t.Fatal(err)
	}
	if err := databases[0].CloseMutationAdmission(ctx, lease); err != nil {
		t.Fatal(err)
	}
	expireAgentTurnExecution(t, pool, ctx, lease.JobLease.ID, lease.ID)
	if _, err := databases[0].RecoverExpiredAgentTurn(ctx, lease.ID, lease.ExecutionEpoch); err != nil {
		t.Fatal(err)
	}
	marker, err := githubapi.RenderMarker(githubapi.Marker{
		WorkflowID: fixture.workflowID, AgentParticipantID: lease.AgentParticipantID, OperationID: mutation.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	api := &retiredRoleGitHub{comments: []githubapi.IssueComment{{
		ID: number, NodeID: fmt.Sprintf("IC_%d", number), Body: githubapi.JoinBodyParts(body, marker),
		HTMLURL: fmt.Sprintf("https://github.test/owner/repo/issues/%d#issuecomment-%d", number, number),
	}}}
	catalog, err := role.NewBuiltinPolicyCatalog([]role.ID{role.Planner, role.Reviewer})
	if err != nil {
		t.Fatal(err)
	}
	if _, retained := catalog.Lookup(role.ID(workflow.RoleDeveloper)); retained {
		t.Fatal("policy catalog still contains the Developer Role")
	}
	reconciler, err := mcpgithub.NewProductionReconciler(mcpgithub.ProductionReconcilerConfig{
		ReportBlockedResult: legacyworkflow.ReportBlockedResult, GitHub: api,
		Credentials: retiredRoleCredentials{}, Publications: retiredRolePublications{}, Policies: catalog,
	})
	if err != nil {
		t.Fatal(err)
	}
	before := readRecoveryReductionFootprint(t, pool, ctx, fixture.workflowID)
	guard := &recoveryPublicationStore{Store: databases[0], t: t, pool: pool}
	if processed, err := newRecoveryPublicationStopWorker(t, guard, "retired-role-stop").ProcessNext(ctx); err != nil || !processed {
		t.Fatalf("stop worker ProcessNext() = (%t, %v)", processed, err)
	}
	if processed, err := newRecoveryPublicationWorker(t, guard, reconciler, "retired-role-recovery").ProcessNext(ctx); err != nil || !processed {
		t.Fatalf("recovery worker ProcessNext() for a retired Role = (%t, %v)", processed, err)
	}
	if credentials := api.usedCredentials(); len(credentials) != 1 || credentials[0] != retiredRoleDeveloperCredential {
		t.Fatalf("retired-Role verification used credentials %q, want the orchestrator credential once", credentials)
	}
	var state string
	if err := pool.QueryRow(ctx, `SELECT state FROM tool_invocations WHERE id = $1`, mutation.ID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != string(store.MutationSucceeded) {
		t.Fatalf("retired-Role mutation after verification = %s, want SUCCEEDED", state)
	}
	published := assertRecoveredResultPending(t, databases[0], pool, ctx, lease, before)

	drainLiveResultConsumer(t, newLiveResultConsumer(t, databases[1], &liveResultReconciler{}, "retired-role-consumer"), pool, ctx, published.ResultJobID)
	assertRecoveredResultConsumed(t, pool, ctx, lease, published, guard.lastLease(store.ReconcileAgentTurnMutationsJobKind),
		workflow.ReasonInfrastructureRetry, 1, recoveredInterruptionDiagnostic)
}

// recoveryPublicationStore is the stop and recovery workers' Store. It fails
// the test when a recovery acknowledgment reduces business state inline,
// records the leases it acknowledged, and can lose the stop acknowledgment's
// response after its commit.
type recoveryPublicationStore struct {
	*store.Store
	t                      *testing.T
	pool                   *pgxpool.Pool
	loseStopAcknowledgment bool
	mutex                  sync.Mutex
	leases                 map[string]store.JobLease
	stopAcknowledgments    int
}

func (database *recoveryPublicationStore) AcknowledgeRecoveredRuntimeStopped(ctx context.Context, lease store.JobLease) (store.AgentTurnRecovery, error) {
	var recovery store.AgentTurnRecovery
	err := database.guard(lease, "AcknowledgeRecoveredRuntimeStopped", func() error {
		var err error
		recovery, err = database.Store.AcknowledgeRecoveredRuntimeStopped(ctx, lease)
		return err
	})
	database.mutex.Lock()
	database.stopAcknowledgments++
	lose := err == nil && database.loseStopAcknowledgment && database.stopAcknowledgments == 1
	database.mutex.Unlock()
	if lose {
		return store.AgentTurnRecovery{}, errors.New("connection reset after stop acknowledgment commit")
	}
	return recovery, err
}

// ClaimStaleRuntimeStop binds claimed stop jobs to the PostgreSQL stop
// binding with the stop acknowledgment routed through this guard.
func (database *recoveryPublicationStore) ClaimStaleRuntimeStop(ctx context.Context, owner string, leaseDuration time.Duration) (turnexecution.StopJob, bool, error) {
	lease, err := database.ClaimJobKind(ctx, store.AgentTurnRecoveryQueue, store.StopStaleRuntimeJobKind, owner, leaseDuration)
	if err != nil || lease == nil {
		return nil, false, err
	}
	return recoveryPublicationStopJob{StopJob: store.StaleRuntimeStopForTest(database.Store, *lease), database: database, lease: *lease}, true, nil
}

type recoveryPublicationStopJob struct {
	turnexecution.StopJob
	database *recoveryPublicationStore
	lease    store.JobLease
}

func (job recoveryPublicationStopJob) AcknowledgeStopped(ctx context.Context) error {
	_, err := job.database.AcknowledgeRecoveredRuntimeStopped(ctx, job.lease)
	return store.StopJobError(err)
}

func (database *recoveryPublicationStore) CompleteAgentTurnMutationReconciliation(ctx context.Context, lease store.JobLease) (store.AgentTurnRecovery, error) {
	var recovery store.AgentTurnRecovery
	err := database.guard(lease, "CompleteAgentTurnMutationReconciliation", func() error {
		var err error
		recovery, err = database.Store.CompleteAgentTurnMutationReconciliation(ctx, lease)
		return err
	})
	return recovery, err
}

func (database *recoveryPublicationStore) AcknowledgeAgentTurnMutationReconciliationFailure(ctx context.Context, lease store.JobLease, cause error, retryDelay time.Duration) (store.AgentTurnMutationReconciliationAcknowledgement, error) {
	var acknowledgement store.AgentTurnMutationReconciliationAcknowledgement
	err := database.guard(lease, "AcknowledgeAgentTurnMutationReconciliationFailure", func() error {
		var err error
		acknowledgement, err = database.Store.AcknowledgeAgentTurnMutationReconciliationFailure(ctx, lease, cause, retryDelay)
		return err
	})
	return acknowledgement, err
}

// guard runs one recovery acknowledgment and fails the test if it changed
// the Workflow reduction footprint.
func (database *recoveryPublicationStore) guard(lease store.JobLease, method string, acknowledge func() error) error {
	readCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	before := readRecoveryReductionFootprint(database.t, database.pool, readCtx, lease.WorkflowID)
	err := acknowledge()
	if after := readRecoveryReductionFootprint(database.t, database.pool, readCtx, lease.WorkflowID); after != before {
		database.t.Errorf("%s reduced business state inline instead of publishing a technical result:\n before %+v\n after  %+v",
			method, before, after)
	}
	if err == nil {
		database.mutex.Lock()
		if database.leases == nil {
			database.leases = map[string]store.JobLease{}
		}
		database.leases[lease.Kind] = lease
		database.mutex.Unlock()
	}
	return err
}

func (database *recoveryPublicationStore) lastLease(kind string) store.JobLease {
	database.mutex.Lock()
	defer database.mutex.Unlock()
	lease, ok := database.leases[kind]
	if !ok {
		database.t.Fatalf("no successful %s acknowledgment was observed", kind)
	}
	return lease
}

func newRecoveryPublicationStopWorker(t *testing.T, database *recoveryPublicationStore, owner string) *turnexecution.StopWorker {
	t.Helper()
	worker, err := turnexecution.NewStopWorker(database, &phaseNineExactCleaner{}, phaseNineWorkspaceDiscarder{}, turnexecution.StopWorkerConfig{
		ClaimOwner: owner, LeaseDuration: 5 * time.Second, HeartbeatInterval: 500 * time.Millisecond,
		IdlePollInterval: time.Millisecond, CleanupRetryInterval: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	return worker
}

func newRecoveryPublicationWorker(t *testing.T, database *recoveryPublicationStore, reconciler mcpgithub.MutationReconciler, owner string) *legacyworkflow.RecoveryWorker {
	t.Helper()
	worker, err := legacyworkflow.NewRecoveryWorker(database, reconciler, legacyworkflow.RecoveryWorkerConfig{
		ClaimOwner: owner, LeaseDuration: 5 * time.Second, HeartbeatInterval: 500 * time.Millisecond,
		IdlePollInterval: time.Millisecond, RetryDelay: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	return worker
}

const (
	retiredRoleDeveloperCredential = "developer-installation"
	retiredRoleReviewerCredential  = "reviewer-installation"
)

// retiredRoleGitHub serves the exact marked comment and records the
// credentials used to read it.
type retiredRoleGitHub struct {
	mcpgithub.GitHubAPI
	mutex       sync.Mutex
	comments    []githubapi.IssueComment
	credentials []string
}

func (api *retiredRoleGitHub) ListIssueComments(_ context.Context, credential, _, _ string, _ int) ([]githubapi.IssueComment, error) {
	api.mutex.Lock()
	defer api.mutex.Unlock()
	api.credentials = append(api.credentials, credential)
	return append([]githubapi.IssueComment(nil), api.comments...), nil
}

func (api *retiredRoleGitHub) usedCredentials() []string {
	api.mutex.Lock()
	defer api.mutex.Unlock()
	return append([]string(nil), api.credentials...)
}

type retiredRoleCredentials struct{}

func (retiredRoleCredentials) DeveloperCredential(context.Context, mcpgithub.RepositoryScope) (string, error) {
	return retiredRoleDeveloperCredential, nil
}

func (retiredRoleCredentials) ReviewerCredential(context.Context, mcpgithub.RepositoryScope) (string, error) {
	return retiredRoleReviewerCredential, nil
}

// retiredRolePublications is never consulted for an Issue comment.
type retiredRolePublications struct {
	mcpgithub.PublicationReconciler
}
