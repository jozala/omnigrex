//go:build integration

package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/provider/github/identity"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// fixtureOwnerKind is the owner kind of every store fixture Participant.
const fixtureOwnerKind = "fixture"

// agentFixture is one provisioned Participant and its Agent Session.
type agentFixture struct {
	owner                   store.Owner
	assignmentID, sessionID string
}

// fixtureTurnSpec is the neutral request of one fixture Turn.
type fixtureTurnSpec struct {
	SessionID string
	Route     turnexecution.ResultRoute
}

func (fixture agentFixture) turnSpec() fixtureTurnSpec {
	return fixtureTurnSpec{SessionID: fixture.sessionID, Route: conformanceRoute}
}

func fixtureRuntimeBinding() runtimeprofile.Binding {
	return runtimeprofile.Binding{Name: "pi-rpc", Version: "v2", ContentSHA256: strings.Repeat("a", 64), Image: "sha256:test"}
}

func seedAgentSession(t *testing.T, pool *pgxpool.Pool, number int) agentFixture {
	binding := fixtureRuntimeBinding()
	return seedAgentSessionWithRuntimeBindings(t, pool, number, binding, binding)
}

func seedCreatingAgentSession(t *testing.T, pool *pgxpool.Pool, number int) agentFixture {
	t.Helper()
	binding := fixtureRuntimeBinding()
	return seedAgentSessionWithRuntimeBindingsAndStatus(t, pool, number, binding, binding, store.AgentSessionCreating)
}

func seedAgentSessionWithRuntimeStatePaths(t *testing.T, pool *pgxpool.Pool, number int, participantPath, sessionPath string) agentFixture {
	binding := fixtureRuntimeBinding()
	return seedAgentSessionWithRuntimeBindings(t, pool, number, binding, binding, participantPath, sessionPath)
}

func seedAgentSessionWithRuntimeBindings(t *testing.T, pool *pgxpool.Pool, number int, participantBinding, sessionBinding runtimeprofile.Binding, runtimeStatePaths ...string) agentFixture {
	return seedAgentSessionWithRuntimeBindingsAndStatus(t, pool, number, participantBinding, sessionBinding, store.AgentSessionActive, runtimeStatePaths...)
}

// seedAgentSessionWithRuntimeBindingsAndStatus seeds the durable state that
// ProvisionAgentSession and a bound runtime leave, with exact identities
// derived from number, so that tests can also seed bindings and states that
// provisioning refuses.
func seedAgentSessionWithRuntimeBindingsAndStatus(t *testing.T, pool *pgxpool.Pool, number int, participantBinding, sessionBinding runtimeprofile.Binding, status store.AgentSessionStatus, runtimeStatePaths ...string) agentFixture {
	t.Helper()
	fixture := agentFixture{
		owner:        store.Owner{Kind: fixtureOwnerKind, ID: fmt.Sprintf("fixture-owner-%d", number)},
		assignmentID: fmt.Sprintf("40000000-0000-4000-8000-%012d", number*10+3),
		sessionID:    fmt.Sprintf("40000000-0000-4000-8000-%012d", number*10+4),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	participantPath := "assignment-" + fixture.assignmentID + "/runtime-state"
	sessionPath := participantPath
	if len(runtimeStatePaths) == 2 {
		participantPath, sessionPath = runtimeStatePaths[0], runtimeStatePaths[1]
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO agent_participants (
    id, owner_kind, owner_id, runtime_profile_name, runtime_profile_version,
    runtime_profile_content_sha256, runtime_image_digest, runtime_state_path
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, fixture.assignmentID, fixture.owner.Kind, fixture.owner.ID,
		participantBinding.Name, participantBinding.Version, participantBinding.ContentSHA256,
		participantBinding.Image, participantPath); err != nil {
		t.Fatalf("seed Agent Participant: %v", err)
	}
	var runtimeID *string
	var capabilities json.RawMessage
	if status == store.AgentSessionActive {
		runtimeID = &fixture.sessionID
		capabilities = json.RawMessage(`{"history_replay":true,"session_continuation":true,"state_format":"pi-session/v3"}`)
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO agent_sessions (
    id, agent_participant_id, session_number, runtime_session_id, runtime_profile_name,
    runtime_profile_version, runtime_profile_content_sha256, runtime_image_digest, runtime_state_path, status, runtime_capabilities
)
VALUES ($1, $2, 1, $3, $4, $5, $6, $7, $8, $9, $10)`, fixture.sessionID, fixture.assignmentID,
		runtimeID, sessionBinding.Name, sessionBinding.Version, sessionBinding.ContentSHA256,
		sessionBinding.Image, sessionPath, status, capabilities); err != nil {
		t.Fatalf("seed Agent Session: %v", err)
	}
	return fixture
}

// prepareFixtureAgentTurn admits one neutral Turn request into the spec's
// Session and returns the admitted Agent Turn.
func prepareFixtureAgentTurn(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, spec fixtureTurnSpec) (store.AgentTurn, error) {
	t.Helper()
	route := spec.Route
	if route == "" {
		route = conformanceRoute
	}
	acceptance, err := database.TurnRequests().Submit(ctx, turnexecution.TurnRequest{
		ID: uuid.NewString(), SessionID: spec.SessionID, Intent: json.RawMessage(`{"fixture":true}`), Route: route,
	})
	if err != nil {
		return store.AgentTurn{}, err
	}
	return readFixtureAgentTurn(t, pool, ctx, acceptance.AgentTurnID), nil
}

func readFixtureAgentTurn(t *testing.T, pool *pgxpool.Pool, ctx context.Context, turnID string) store.AgentTurn {
	t.Helper()
	var turn store.AgentTurn
	if err := pool.QueryRow(ctx, `
SELECT turn.id::text, session.agent_participant_id::text, turn.agent_session_id::text, turn.turn_number,
       turn.execution_epoch, turn.control_revision, turn.status, turn.mutation_admission_open, turn.created_at
FROM agent_turns AS turn JOIN agent_sessions AS session ON session.id = turn.agent_session_id
WHERE turn.id = $1`, turnID).Scan(&turn.ID, &turn.AgentParticipantID, &turn.AgentSessionID, &turn.TurnNumber,
		&turn.ExecutionEpoch, &turn.ControlRevision, &turn.Status, &turn.MutationAdmissionOpen, &turn.CreatedAt); err != nil {
		t.Fatalf("read fixture Agent Turn: %v", err)
	}
	return turn
}

func agentTurnExecutionJob(t *testing.T, pool *pgxpool.Pool, ctx context.Context, turn store.AgentTurn) store.JobLease {
	t.Helper()
	var job store.Job
	if err := pool.QueryRow(ctx, `
SELECT id::text, queue, kind, payload, status, priority, max_attempts,
       idempotency_key, agent_participant_id::text, agent_session_id::text, agent_turn_id::text,
       execution_epoch
FROM jobs
WHERE agent_turn_id = $1 AND kind = $2`, turn.ID, store.RunAgentTurnJobKind).Scan(
		&job.ID, &job.Queue, &job.Kind, &job.Payload, &job.Status, &job.Priority, &job.MaxAttempts,
		&job.IdempotencyKey, &job.AgentParticipantID, &job.AgentSessionID, &job.AgentTurnID, &job.ExecutionEpoch,
	); err != nil {
		t.Fatalf("read Agent Turn execution Job: %v", err)
	}
	if job.AgentTurnID != turn.ID || job.ExecutionEpoch != turn.ExecutionEpoch {
		t.Fatalf("Agent Turn job identity = (%s, %d), want (%s, %d)", job.AgentTurnID, job.ExecutionEpoch, turn.ID, turn.ExecutionEpoch)
	}
	return store.JobLease{Job: job}
}

func claimAndAcquireFixtureAgentTurn(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, turn store.AgentTurn, owner string, leaseDuration time.Duration, concurrencyLimit int) (store.AgentTurnLease, error) {
	t.Helper()
	var jobID string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM jobs WHERE agent_turn_id = $1 AND kind = $2`, turn.ID, store.RunAgentTurnJobKind).Scan(&jobID); err != nil {
		return store.AgentTurnLease{}, err
	}
	if err := prioritizeFixtureJob(pool, ctx, jobID, store.AgentTurnQueue, store.RunAgentTurnJobKind); err != nil {
		return store.AgentTurnLease{}, err
	}
	lease, acquired, err := database.ClaimAndAcquireAgentTurn(ctx, owner, leaseDuration, concurrencyLimit)
	if err != nil {
		return store.AgentTurnLease{}, err
	}
	if !acquired || lease.ID != turn.ID || lease.ExecutionEpoch != turn.ExecutionEpoch {
		return store.AgentTurnLease{}, errors.New("claim expected Agent Turn execution job")
	}
	return lease, nil
}

func acquireFixtureAgentTurn(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, job store.JobLease, controlRevision int64, owner string, leaseDuration time.Duration, concurrencyLimit int) (store.AgentTurnLease, error) {
	t.Helper()
	if err := prioritizeFixtureJob(pool, ctx, job.ID, store.AgentTurnQueue, store.RunAgentTurnJobKind); err != nil {
		return store.AgentTurnLease{}, err
	}
	lease, acquired, err := database.ClaimAndAcquireAgentTurn(ctx, owner, leaseDuration, concurrencyLimit)
	if err != nil {
		return store.AgentTurnLease{}, err
	}
	if !acquired || lease.JobLease.ID != job.ID || lease.ControlRevision != controlRevision {
		return store.AgentTurnLease{}, errors.New("claim expected Agent Turn execution job")
	}
	return lease, nil
}

func prioritizeFixtureJob(pool *pgxpool.Pool, ctx context.Context, jobID, queue, kind string) error {
	if _, err := pool.Exec(ctx, `UPDATE jobs SET priority = 2147483647 WHERE id = $1`, jobID); err != nil {
		return err
	}
	var nextJobID string
	if err := pool.QueryRow(ctx, `
SELECT id::text
FROM jobs
WHERE queue = $1 AND kind = $2 AND status = 'AVAILABLE'
  AND available_at <= clock_timestamp() AND attempt_count < max_attempts
ORDER BY priority DESC, available_at, id
LIMIT 1`, queue, kind).Scan(&nextJobID); err != nil {
		return err
	}
	if nextJobID != jobID {
		return errors.New("fixture job is not next in the production claim order")
	}
	return nil
}

// fixturePullRequest is the Pull Request a collaboration fixture Turn works on.
type fixturePullRequest struct {
	RepositoryID, PullRequestID, PullRequestNumber int64
	PullRequestNodeID                              string
	BaseRef, BaseSHA, HeadRef, HeadSHA             string
}

// fixtureIssue is the Issue that a fixture owner's collaboration is bound
// to.
type fixtureIssue struct {
	RepositoryID, IssueID, IssueNumber int64
}

// channel is the Issue's collaboration channel, as the GitHub provider binds
// it. A fixture Issue always has positive identities.
func (issue fixtureIssue) channel() repository.CollaborationChannel {
	channel, err := identity.IssueChannel(issue.RepositoryID, issue.IssueID)
	if err != nil {
		panic(err)
	}
	return channel
}

// fixtureWorkItemIssue is the Issue that a fixture owner's collaboration is
// bound to; identities derive from number so that owners stay distinct.
func fixtureWorkItemIssue(number int) fixtureIssue {
	return fixtureIssue{RepositoryID: int64(number), IssueID: int64(number*10 + 1), IssueNumber: int64(number)}
}

// openCollaborationTurn provisions an owner with an open Work Item
// collaboration, acquires one Turn in its Session, and opens the Turn's
// mutation admission. A Reviewer Participant has its GitHub App actor bound.
func openCollaborationTurn(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, number int, roleID role.ID, head string) (agentFixture, store.AgentTurnLease, *fixturePullRequest) {
	t.Helper()
	fixture := seedAgentSession(t, pool, number)
	if roleID == role.Reviewer {
		if _, err := pool.Exec(ctx, `UPDATE agent_participants SET github_app_actor_id = $2 WHERE id = $1`, fixture.assignmentID, int64(number*100+2)); err != nil {
			t.Fatal(err)
		}
	}
	if err := database.OpenWorkItemCollaboration(ctx, fixture.owner, fixtureWorkItemIssue(number).channel()); err != nil {
		t.Fatal(err)
	}
	lease := acquireCollaborationTurn(t, database, pool, ctx, fixture)
	if head == "" {
		head = "developer-head"
	}
	return fixture, lease, &fixturePullRequest{
		RepositoryID: int64(number), PullRequestID: int64(number * 100), PullRequestNumber: int64(number),
		PullRequestNodeID: fmt.Sprintf("PR_%d", number), BaseRef: "main", BaseSHA: "base-sha", HeadRef: "feature", HeadSHA: head,
	}
}

// acquireCollaborationTurn admits and acquires one Turn in the fixture's
// Session and opens the Turn's mutation admission.
func acquireCollaborationTurn(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, fixture agentFixture) store.AgentTurnLease {
	t.Helper()
	turn, err := prepareFixtureAgentTurn(t, database, pool, ctx, fixture.turnSpec())
	if err != nil {
		t.Fatal(err)
	}
	lease, err := acquireFixtureAgentTurn(t, database, pool, ctx, agentTurnExecutionJob(t, pool, ctx, turn), turn.ControlRevision, "collaboration-runtime", 20*time.Second, 100)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.OpenMutationAdmission(ctx, lease); err != nil {
		t.Fatal(err)
	}
	return lease
}

// seedCollaboratingWorkItem stores a configurable coordinator Work Item whose
// ACTIVE Attempt runs clarifyingSnapshot, seeds the Agent Session of the
// Participant of its development activation, and opens the Work Item's
// collaboration, so that the coordinator's repository.Collaboration, the
// production intake of human input, admits input for that Participant. A
// Reviewer Participant has its GitHub App actor bound.
func seedCollaboratingWorkItem(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, number int, roleID role.ID) agentFixture {
	t.Helper()
	workItem := fmt.Sprintf("work-item-%d", number)
	fixture := seedWorkItemSession(t, pool, number, workItem)
	if roleID == role.Reviewer {
		if _, err := pool.Exec(ctx, `UPDATE agent_participants SET github_app_actor_id = $2 WHERE id = $1`, fixture.assignmentID, int64(number*100+2)); err != nil {
			t.Fatal(err)
		}
	}
	repositories := database.CoordinatorRepositories()
	if err := repositories.Snapshots.Put(ctx, clarifyingSnapshot); err != nil {
		t.Fatalf("Put() error = %v", err)
	}
	if _, err := repositories.WorkItems.Create(ctx, repository.WorkItem{
		ID: workItem, Repository: repository.CodeRepository{ID: int64(number), Owner: "acme", Name: "widgets"}, Workflow: "x",
		Issue: repository.LinkedIssue{ID: int64(number*10 + 1), Number: int64(number)}, Texts: storedTexts(),
		Attempts: []repository.Attempt{{
			Number: 1, Definition: clarifyingSnapshot.Hash, SourceCommit: strings.Repeat("a", 40), State: repository.AttemptActive,
			Activations: []repository.Activation{{
				ID: "activation-1", Stage: "development", Trigger: "workflow.started", State: repository.ActivationActive,
				Participant: fixture.assignmentID, TurnRequestID: "turn-request-1",
			}},
		}},
		Participants: []repository.Participant{{ID: fixture.assignmentID, Profile: "developer", SessionID: fixture.sessionID}},
	}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if err := repositories.Collaboration.Open(ctx, workItem, fixtureWorkItemIssue(number).channel()); err != nil {
		t.Fatal(err)
	}
	return fixture
}

// openWorkItemCollaborationTurn is seedCollaboratingWorkItem with one
// acquired Turn of the Participant whose mutation admission is open.
func openWorkItemCollaborationTurn(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, number int, roleID role.ID) (agentFixture, store.AgentTurnLease) {
	t.Helper()
	fixture := seedCollaboratingWorkItem(t, database, pool, ctx, number, roleID)
	return fixture, acquireCollaborationTurn(t, database, pool, ctx, fixture)
}

// acquireAndBindFixtureTurn admits and acquires the next Turn of the
// fixture Session and binds its runtime Session, as a launch does.
func acquireAndBindFixtureTurn(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, fixture agentFixture, owner string) store.AgentTurnLease {
	t.Helper()
	turn, err := prepareFixtureAgentTurn(t, database, pool, ctx, fixture.turnSpec())
	if err != nil {
		t.Fatal(err)
	}
	lease, err := acquireFixtureAgentTurn(t, database, pool, ctx, agentTurnExecutionJob(t, pool, ctx, turn), turn.ControlRevision, owner, time.Minute, 1)
	if err != nil {
		t.Fatal(err)
	}
	reserved, err := database.ReserveAgentSessionRuntime(ctx, lease)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.BindAgentSessionRuntime(ctx, lease, agent.Ready{RuntimeSessionID: reserved.ID, Capabilities: json.RawMessage(`{"history_replay":true,"session_continuation":true,"state_format":"pi-session/v3"}`)}); err != nil {
		t.Fatal(err)
	}
	return lease
}

// consumeLiveTurn publishes the live Turn's technical result and consumes it
// through the production result delivery, which ends the Turn and frees its
// Session for the next request.
func consumeLiveTurn(t *testing.T, database *store.Store, ctx context.Context, lease store.AgentTurnLease, technical store.AgentTurnTechnicalResult) {
	t.Helper()
	if _, err := database.PublishAgentTurnResult(ctx, lease, technical); err != nil {
		t.Fatalf("publish live result of %s/%d: %v", lease.ID, lease.ExecutionEpoch, err)
	}
	delivery, claimed, err := database.ResultDeliveries().ClaimResult(ctx, conformanceRoute, "fixture-consumer", time.Minute)
	if err != nil || !claimed || delivery.Result().AgentTurnID != lease.ID {
		t.Fatalf("claim live result of %s = (%v, %t, %v)", lease.ID, delivery, claimed, err)
	}
	if err := delivery.Acknowledge(ctx, turnexecution.ConsumptionReceipt{ID: "receipt-" + uuid.NewString()}); err != nil {
		t.Fatalf("acknowledge live result of %s: %v", lease.ID, err)
	}
}

// failedTechnicalResult is the technical ending of a prompt that failed.
func failedTechnicalResult(diagnostic string) store.AgentTurnTechnicalResult {
	return store.AgentTurnTechnicalResult{PromptError: "FAILURE", PromptDiagnostic: diagnostic}
}
