//go:build integration

package store_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/agentturn"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/runtime/session"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/workflow"
)

func TestCompleteWebhookTransitionUsesStoreReducerForSharedStageIDs(t *testing.T) {
	definition, err := workflow.NewDefinition(role.BuiltinCatalog(), workflow.StageEntry{
		Stage: workflow.StageImplementation, Purpose: workflow.TurnPurposeRetry,
	}, []workflow.StageDefinition{
		{
			ID: workflow.StageImplementation, Role: workflow.RoleDeveloper, State: workflow.StateDeveloping,
			AcceptedPurposes: []workflow.TurnPurpose{workflow.TurnPurposeInitialDevelopment, workflow.TurnPurposeRequestedChanges, workflow.TurnPurposeRetry, workflow.TurnPurposeReactivation},
			Transitions: []workflow.OutcomeTransition{{
				Outcome: workflow.TurnOutcomeChangeProposalReady, NextStage: workflow.StageReview, NextPurpose: workflow.TurnPurposeReview,
			}},
		},
		{
			ID: workflow.StageReview, Role: workflow.RoleReviewer, State: workflow.StateReviewing, ReviewLimit: 1,
			AcceptedPurposes: []workflow.TurnPurpose{workflow.TurnPurposeReview, workflow.TurnPurposeRetry, workflow.TurnPurposeSynchronization, workflow.TurnPurposeReactivation},
			Transitions: []workflow.OutcomeTransition{{
				Outcome: workflow.TurnOutcomeApproved, TerminalState: workflow.StatePRReady, ContinuationStage: workflow.StageReview, ConsumesReviewCycle: true,
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	reducer, err := workflow.NewReducer(definition, 1)
	if err != nil {
		t.Fatal(err)
	}
	postgres := startPostgres(t)
	passwordFile := filepath.Join(t.TempDir(), "database-password")
	if err := os.WriteFile(passwordFile, []byte(postgresPassword), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	database, err := openTimedStore(t, ctx, postgres.databaseURL(false), passwordFile, storeConfigForReducer(t, reducer))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	pool := openPool(t, postgres.databaseURL(true))
	claim := claimWorkflowDelivery(t, database, ctx, workflowDelivery("60000000-0000-4000-8000-000000000090"))
	application, err := database.CompleteWebhookTransition(ctx, claim.DeliveryID, claim.ClaimToken,
		normalizedPayload(claim.DeliveryID, "trigger"), workflowLocator(),
		func(context store.WorkflowEventContext) (workflow.Event, error) {
			return workflow.TriggerEvent{
				EventMetadata: context.Metadata,
				AttemptID:     "60000000-0000-4000-8000-000000000091", AttemptNumber: context.Snapshot.LastAttemptNumber + 1,
			}, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	var stage workflow.StageID
	var jobPayload struct {
		Purpose workflow.TurnPurpose `json:"purpose"`
	}
	var rawPayload []byte
	if err := pool.QueryRow(ctx, `SELECT current_stage FROM workflow_attempts WHERE workflow_id = $1 AND active`, application.WorkflowID).Scan(&stage); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT payload FROM jobs WHERE workflow_id = $1 AND kind = 'PREPARE_AGENT_TURN'`, application.WorkflowID).Scan(&rawPayload); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rawPayload, &jobPayload); err != nil {
		t.Fatal(err)
	}
	if stage != workflow.StageImplementation || jobPayload.Purpose != workflow.TurnPurposeRetry {
		t.Fatalf("Store reducer result = Stage %q Purpose %q, want shared implementation Stage with custom RETRY entry", stage, jobPayload.Purpose)
	}
}

func TestAgentProfileRoleIdentityIsScopedToRepository(t *testing.T) {
	_, pool := openPhaseFiveStores(t, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	for _, workflowSeed := range []struct {
		id           string
		repositoryID int64
		issue        int
	}{
		{id: "60000000-0000-4000-8000-000000000081", repositoryID: 81, issue: 1},
		{id: "60000000-0000-4000-8000-000000000082", repositoryID: 81, issue: 2},
		{id: "60000000-0000-4000-8000-000000000083", repositoryID: 82, issue: 3},
		{id: "60000000-0000-4000-8000-000000000087", repositoryID: 83, issue: 4},
	} {
		if _, err := pool.Exec(ctx, `
INSERT INTO workflows (id, repository_id, repository_owner, repository_name, issue_id, issue_number, status)
VALUES ($1, $2, 'owner', 'repo', $3, $3, 'ACTIVE')`, workflowSeed.id, workflowSeed.repositoryID, workflowSeed.issue); err != nil {
			t.Fatal(err)
		}
	}

	insertParticipant := func(id, workflowID string, participantRole workflow.Role, statePath string) error {
		_, err := pool.Exec(ctx, `
INSERT INTO agent_participants (
    id, workflow_id, role, status, agent_profile_name, runtime_profile_name,
    runtime_profile_version, runtime_profile_content_sha256, runtime_image_digest, runtime_state_path
)
VALUES ($1, $2, $3, 'ACTIVE', 'default', 'pi-rpc', 'v2', repeat('a', 64), 'runtime:image', $4)`,
			id, workflowID, participantRole, statePath)
		return err
	}
	if err := insertParticipant("60000000-0000-4000-8000-000000000084",
		"60000000-0000-4000-8000-000000000081", workflow.RoleDeveloper, "profile-role/one"); err != nil {
		t.Fatal(err)
	}
	if err := insertParticipant("60000000-0000-4000-8000-000000000085",
		"60000000-0000-4000-8000-000000000082", workflow.RoleReviewer, "profile-role/two"); err == nil {
		t.Fatal("same repository accepted one Agent Profile name for different Roles")
	}
	if err := insertParticipant("60000000-0000-4000-8000-000000000086",
		"60000000-0000-4000-8000-000000000083", workflow.RoleReviewer, "profile-role/three"); err != nil {
		t.Fatalf("different repository rejected local Agent Profile name: %v", err)
	}
	if _, err := pool.Exec(ctx, `
UPDATE workflows SET repository_id = 81
WHERE id = '60000000-0000-4000-8000-000000000083'`); err == nil {
		t.Fatal("moving Workflow bypassed repository-local Agent Profile Role ownership")
	}

	start := make(chan struct{})
	results := make(chan error, 2)
	go func() {
		<-start
		_, err := pool.Exec(ctx, `
UPDATE workflows SET repository_id = 81
WHERE id = '60000000-0000-4000-8000-000000000087'`)
		results <- err
	}()
	go func() {
		<-start
		results <- insertParticipant("60000000-0000-4000-8000-000000000088",
			"60000000-0000-4000-8000-000000000087", workflow.RoleReviewer, "profile-role/four")
	}()
	close(start)
	successes := 0
	for range 2 {
		if err := <-results; err == nil {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("concurrent Workflow move and Participant insert successes = %d, want exactly one", successes)
	}
	var destinationRoles int
	if err := pool.QueryRow(ctx, `
SELECT count(DISTINCT participant.role)
FROM agent_participants AS participant
JOIN workflows AS workflow ON workflow.id = participant.workflow_id
WHERE workflow.repository_id = 81 AND participant.agent_profile_name = 'default'`).Scan(&destinationRoles); err != nil {
		t.Fatal(err)
	}
	if destinationRoles != 1 {
		t.Fatalf("destination repository has %d Roles for Agent Profile default, want one", destinationRoles)
	}
}

func TestStageAssignmentsReuseParticipantAndSessionForSameProfile(t *testing.T) {
	postgres := startPostgres(t)
	passwordFile := filepath.Join(t.TempDir(), "database-password")
	if err := os.WriteFile(passwordFile, []byte(postgresPassword), 0o600); err != nil {
		t.Fatal(err)
	}
	followup := workflow.StageID("implementation-followup")
	definition, err := workflow.NewDefinition(role.BuiltinCatalog(), workflow.StageEntry{
		Stage: workflow.StageImplementation, Purpose: workflow.TurnPurposeInitialDevelopment,
	}, []workflow.StageDefinition{
		{
			ID: workflow.StageImplementation, Role: workflow.RoleDeveloper, State: workflow.StateDeveloping,
			AcceptedPurposes: []workflow.TurnPurpose{workflow.TurnPurposeInitialDevelopment, workflow.TurnPurposeRetry, workflow.TurnPurposeReactivation},
			Transitions: []workflow.OutcomeTransition{{
				Outcome: workflow.TurnOutcomeChangeProposalReady, NextStage: followup,
				NextPurpose: workflow.TurnPurposeRequestedChanges,
			}},
		},
		{
			ID: followup, Role: workflow.RoleDeveloper, State: workflow.StateDeveloping,
			AcceptedPurposes: []workflow.TurnPurpose{workflow.TurnPurposeRequestedChanges, workflow.TurnPurposeRetry, workflow.TurnPurposeReactivation},
			Transitions: []workflow.OutcomeTransition{{
				Outcome: workflow.TurnOutcomeChangeProposalReady, NextStage: workflow.StageImplementation,
				NextPurpose: workflow.TurnPurposeInitialDevelopment,
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	reducer, err := workflow.NewReducer(definition, 1)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	database, err := openTimedStore(t, ctx, postgres.databaseURL(false), passwordFile, storeConfigForReducer(t, reducer))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	pool := openPool(t, postgres.databaseURL(true))
	application := triggerPreparationWorkflow(t, database, ctx,
		"60000000-0000-4000-8000-000000000091", "60000000-0000-4000-8000-000000000092")
	preparation := preparationSpec("shared-profile", "openai/shared")
	selected := preparation.Stages[workflow.StageImplementation]
	selected.Binding.AgentProfileName = "alternate-developer"
	selected.ProfilePath = ".omnigrex/team/alternate-developer.md"
	selected.Profile.Config = agentProfileConfig("alternate-developer", workflow.RoleDeveloper,
		"pi-rpc/v2", "openai/shared", "", 40, "Perform development.", nil)
	preparation.Stages = map[workflow.StageID]store.ParticipantPreparation{
		workflow.StageImplementation: selected,
		followup:                     selected,
	}
	first, err := database.PrepareAgentTurn(ctx, claimPreparationJob(t, database, ctx), preparation)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
UPDATE agent_turns SET status = 'SUCCEEDED', active = FALSE, completed_at = clock_timestamp()
WHERE id = $1`, first.Turn.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
UPDATE jobs SET status = 'SUCCEEDED', completed_at = clock_timestamp()
WHERE id = $1`, first.Job.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE workflows SET state_revision = 2 WHERE id = $1`, application.WorkflowID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE workflow_attempts SET current_stage = $2 WHERE id = $1`,
		first.Turn.WorkflowAttemptID, followup); err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(map[string]any{
		"mode": workflow.AssignmentGenerationCurrent, "stage": followup,
		"role": workflow.RoleDeveloper, "purpose": workflow.TurnPurposeRequestedChanges,
		"expected_head_sha": "", "retry_of_turn_id": "", "revision": 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO jobs (
    id, queue, kind, payload, status, available_at, max_attempts,
    idempotency_key, workflow_id, workflow_attempt_id
)
VALUES ('60000000-0000-4000-8000-000000000093', $1, $2, $3, 'AVAILABLE',
        clock_timestamp(), 3, 'shared-profile-followup', $4, $5)`,
		store.WorkflowActionQueue, store.PrepareAgentTurnJobKind, payload,
		application.WorkflowID, first.Turn.WorkflowAttemptID); err != nil {
		t.Fatal(err)
	}
	second, err := database.PrepareAgentTurn(ctx, claimPreparationJob(t, database, ctx), preparation)
	if err != nil {
		t.Fatal(err)
	}
	if second.Participant.ID != first.Participant.ID || second.Session.ID != first.Session.ID || second.Turn.TurnNumber != 2 {
		t.Fatalf("shared profile identities = first %#v, second %#v", first, second)
	}
	participants, err := database.ListAgentParticipants(ctx, application.WorkflowID)
	if err != nil || len(participants) != 1 {
		t.Fatalf("Participants = (%#v, %v), want one", participants, err)
	}
	assignments, err := database.ListStageAssignments(ctx, application.WorkflowID)
	if err != nil || len(assignments) != 2 || assignments[0].AgentParticipantID != assignments[1].AgentParticipantID {
		t.Fatalf("Stage Assignments = (%#v, %v), want two bindings to one Participant", assignments, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE stage_assignments SET role = 'REVIEWER' WHERE workflow_id = $1`, application.WorkflowID); err == nil {
		t.Fatal("mutable Stage Assignment update succeeded")
	}
	if _, err := pool.Exec(ctx, `UPDATE agent_participants SET runtime_image_digest = 'sha256:drift' WHERE id = $1`, first.Participant.ID); err == nil {
		t.Fatal("assigned Participant Runtime binding update succeeded")
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO agent_participants (
    id, workflow_id, role, generation, status, agent_profile_name,
    runtime_profile_name, runtime_profile_version, runtime_profile_content_sha256,
    runtime_image_digest, runtime_state_path
)
VALUES ('60000000-0000-4000-8000-000000000094', $1, 'REVIEWER', 2, 'ACTIVE',
        'alternate-developer', 'pi-rpc', 'v2', $2, 'sha256:reviewer',
        'assignment-60000000-0000-4000-8000-000000000094/runtime-state')`,
		application.WorkflowID, strings.Repeat("d", 64)); err == nil {
		t.Fatal("cross-Role Agent Profile sharing succeeded")
	}
}

func TestPrepareAgentTurnSupportsPolicyDefinedRole(t *testing.T) {
	const architect role.ID = "ARCHITECT"
	const architecture workflow.StageID = "architecture"
	const validation workflow.StageID = "validation"
	policies, err := role.NewPolicyCatalog([]role.ID{architect}, []role.Policy{{
		Role:     architect,
		MCPTools: []string{"get_issue", "request_review", "submit_review", "comment_on_issue", "report_blocked"}, RepositoryCredentialAuthority: role.OrchestratorAuthority,
		ToolCredentialAuthorities: map[string]role.CredentialAuthority{"submit_review": role.ReviewerAuthority},
		AllowHumanSessionControl:  true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	definition, err := workflow.NewDefinition(policies, workflow.StageEntry{
		Stage: architecture, Purpose: workflow.TurnPurposeInitialDevelopment,
	}, []workflow.StageDefinition{
		{
			ID: architecture, Role: architect, State: workflow.StateDeveloping,
			AcceptedPurposes: []workflow.TurnPurpose{workflow.TurnPurposeInitialDevelopment, workflow.TurnPurposeRetry, workflow.TurnPurposeReactivation},
			Transitions: []workflow.OutcomeTransition{{
				Outcome: workflow.TurnOutcomeChangeProposalReady, NextStage: validation, NextPurpose: workflow.TurnPurposeReview,
			}},
		},
		{
			ID: validation, Role: architect, State: workflow.StateReviewing, ReviewLimit: 1,
			AcceptedPurposes: []workflow.TurnPurpose{workflow.TurnPurposeReview, workflow.TurnPurposeRetry, workflow.TurnPurposeSynchronization, workflow.TurnPurposeReactivation},
			Transitions: []workflow.OutcomeTransition{{
				Outcome: workflow.TurnOutcomeApproved, TerminalState: workflow.StatePRReady, ContinuationStage: validation, ConsumesReviewCycle: true,
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	reducer, err := workflow.NewReducer(definition, 1)
	if err != nil {
		t.Fatal(err)
	}
	postgres := startPostgres(t)
	passwordFile := filepath.Join(t.TempDir(), "database-password")
	if err := os.WriteFile(passwordFile, []byte(postgresPassword), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	database, err := openTimedStore(t, ctx, postgres.databaseURL(false), passwordFile, store.Config{Reducer: reducer, Policies: policies, ResultRoutes: legacyResultRoutes})
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	pool := openPool(t, postgres.databaseURL(true))
	claim := claimWorkflowDelivery(t, database, ctx, workflowDelivery("60000000-0000-4000-8000-000000000095"))
	application, err := database.CompleteWebhookTransition(ctx, claim.DeliveryID, claim.ClaimToken,
		normalizedPayload(claim.DeliveryID, "trigger"), workflowLocator(), func(context store.WorkflowEventContext) (workflow.Event, error) {
			return workflow.TriggerEvent{
				EventMetadata: context.Metadata,
				AttemptID:     "60000000-0000-4000-8000-000000000096", AttemptNumber: 1,
			}, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	preparation := preparationSpec("architect-profile", "openai/architect")
	architectPreparation := preparation.Stages[workflow.StageImplementation]
	architectPreparation.Binding.AgentProfileName = "architect"
	architectPreparation.ProfilePath = ".omnigrex/team/architect.md"
	architectPreparation.Profile.Config = agentProfileConfig("architect", architect, "pi-rpc/v2", "openai/architect", "", 40, "Design the change.", nil)
	preparation = store.AgentTurnPreparationSpec{Stages: map[workflow.StageID]store.ParticipantPreparation{architecture: architectPreparation}}

	prepared, err := database.PrepareAgentTurn(ctx, claimPreparationJob(t, database, ctx), preparation)
	if err != nil {
		t.Fatalf("PrepareAgentTurn() error = %v", err)
	}
	if prepared.Participant.Role != architect || prepared.Participant.AgentProfileName != "architect" || prepared.Turn.Stage != architecture {
		t.Fatalf("custom Role preparation = %#v", prepared)
	}
	assignments, err := database.ListStageAssignments(ctx, application.WorkflowID)
	if err != nil || len(assignments) != 1 || assignments[0].Stage != architecture || assignments[0].Role != architect {
		t.Fatalf("custom Stage Assignments = (%#v, %v)", assignments, err)
	}
	job := agentTurnExecutionJob(t, pool, ctx, prepared.Turn)
	lease, err := acquireFixtureAgentTurn(t, database, pool, ctx, job, prepared.Turn.ControlRevision, "architect-runtime", 20*time.Second, 100)
	if err != nil {
		t.Fatal(err)
	}
	bindPreparedRuntime(t, database, ctx, lease)
	if err := database.OpenMutationAdmission(ctx, lease); err != nil {
		t.Fatal(err)
	}
	mutation, err := database.ReserveMutation(ctx, lease, store.MutationSpec{
		OperationID: "architect-submit-review", ToolName: "submit_review", Request: json.RawMessage(`{"event":"APPROVE"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.StartMutation(ctx, lease, mutation.ID); err != nil {
		t.Fatal(err)
	}
	if err := database.CompleteMutation(ctx, lease, mutation.ID, json.RawMessage(`{"review_id":1,"actor_id":9101}`)); err != nil {
		t.Fatalf("custom Role submit_review completion error = %v", err)
	}
	var actorID int64
	if err := pool.QueryRow(ctx, `SELECT github_app_actor_id FROM agent_participants WHERE id = $1`, prepared.Participant.ID).Scan(&actorID); err != nil || actorID != 9101 {
		t.Fatalf("custom Role reviewer actor = (%d, %v)", actorID, err)
	}
	unknown, err := database.ReserveMutation(ctx, lease, store.MutationSpec{
		OperationID: "architect-unknown-comment", ToolName: "comment_on_issue",
		Request: json.RawMessage(`{"operation_id":"architect-unknown-comment","body":"Update"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.StartMutation(ctx, lease, unknown.ID); err != nil {
		t.Fatal(err)
	}
	unknownReview, err := database.ReserveMutation(ctx, lease, store.MutationSpec{
		OperationID: "architect-unknown-review", ToolName: "submit_review",
		Request: json.RawMessage(`{"operation_id":"architect-unknown-review","event":"APPROVE"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.StartMutation(ctx, lease, unknownReview.ID); err != nil {
		t.Fatal(err)
	}
	if err := database.CloseMutationAdmission(ctx, lease); err != nil {
		t.Fatal(err)
	}
	database.Close()
	database, err = openTimedStore(t, ctx, postgres.databaseURL(false), passwordFile, builtinStoreConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	handoffDelivery := workflowDelivery("60000000-0000-4000-8000-000000000097")
	handoffClaim := claimWorkflowDelivery(t, database, ctx, handoffDelivery)
	handoff, err := database.CompleteWebhookTransition(ctx, handoffClaim.DeliveryID, handoffClaim.ClaimToken,
		normalizedPayload(handoffClaim.DeliveryID, "edited"), workflowLocator(), func(store.WorkflowEventContext) (workflow.Event, error) {
			t.Fatal("transition callback ran for a removed custom Role")
			return nil, nil
		})
	if err != nil || handoff.State != workflow.StateNeedsHuman {
		t.Fatalf("retired Role definition handoff = (%#v, %v)", handoff, err)
	}
	stopLease, err := database.ClaimJobKind(ctx, store.AgentTurnRecoveryQueue, store.StopStaleRuntimeJobKind, "architect-stop", 5*time.Second)
	if err != nil || stopLease == nil {
		t.Fatalf("ClaimJobKind() custom Role stop = (%#v, %v)", stopLease, err)
	}
	reconcileLease, err := database.ClaimJobKind(ctx, store.AgentTurnRecoveryQueue, store.ReconcileAgentTurnMutationsJobKind, "architect-reconcile", 5*time.Second)
	if err != nil || reconcileLease == nil {
		t.Fatalf("ClaimJobKind() custom Role reconciliation = (%#v, %v)", reconcileLease, err)
	}
	cleanup, err := database.GetAgentTurnRuntimeCleanupContext(ctx, *stopLease)
	if err != nil || cleanup.Role != architect || cleanup.AssignmentID != prepared.Participant.ID || cleanup.DiscardWorkspace {
		t.Fatalf("custom Role runtime cleanup = (%#v, %v)", cleanup, err)
	}
	if _, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, *stopLease); err != nil {
		t.Fatal(err)
	}
	reconciliation, err := database.GetAgentTurnMutationReconciliationContext(ctx, *reconcileLease)
	if err != nil || reconciliation.Role != architect {
		t.Fatalf("retired Role mutation reconciliation = (%#v, %v)", reconciliation, err)
	}
	if _, err := database.ReconcileRecoveredMutation(ctx, *reconcileLease, unknownReview.ID, store.RecoveredMutationOutcome{
		State: store.MutationSucceeded, Result: json.RawMessage(`{"review_id":2,"actor_id":9101}`),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE jobs SET max_attempts = attempt_count WHERE id = $1`, reconcileLease.ID); err != nil {
		t.Fatal(err)
	}
	acknowledgement, err := database.AcknowledgeAgentTurnMutationReconciliationFailure(ctx, *reconcileLease, errors.New("artifact lookup unavailable"), 0)
	if err != nil || !acknowledgement.Escalated {
		t.Fatalf("retired Role reconciliation exhaustion = (%#v, %v)", acknowledgement, err)
	}
	recovery, err := completeConsumedRecovery(t, database, pool, ctx, prepared.Turn.ID, prepared.Turn.ExecutionEpoch)
	if err != nil || recovery.RecoverySettledAt == nil {
		t.Fatalf("retired Role recovery settlement = (%#v, %v)", recovery, err)
	}
}

func TestPrepareAgentTurnAllocatesCreatingSessionBeforeFencedRuntimeBind(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	application := triggerPreparationWorkflow(t, database, ctx, "61000000-0000-4000-8000-000000000006", "62000000-0000-4000-8000-000000000006")
	preparationJob := claimPreparationJob(t, database, ctx)
	if err := database.CompleteJob(ctx, preparationJob, json.RawMessage(`{"unsafe":true}`)); !errors.Is(err, store.ErrWorkflowJobRequiresAcknowledgement) {
		t.Fatalf("CompleteJob() for preparation job error = %v, want fenced acknowledgement", err)
	}
	spec := preparationSpec("atomic-profile", "openai/gpt-5.2")
	updateStagePreparation(&spec, workflow.StageImplementation, func(preparation *store.ParticipantPreparation) {
		preparation.Profile.Config = json.RawMessage(`{
  "role": "DEVELOPER",
  "permissions": {"read": "allow", "edit": "deny"},
  "path": ".omnigrex/team/developer.md",
  "name": "developer",
  "runtime": "pi-rpc/v2",
  "model": "openai/gpt-5.2",
  "instructions": "Perform development."
}`)
		preparation.TurnConfiguration = json.RawMessage(`{"directories":{"build":"turn"},"environment":{"GOTMPDIR":"build"}}`)
	})
	wantProfileConfig := agentProfileConfig("developer", workflow.RoleDeveloper, "pi-rpc/v2", "openai/gpt-5.2", "", 40, "Perform development.", nil)
	updateStagePreparation(&spec, workflow.StageReview, func(preparation *store.ParticipantPreparation) { preparation.Profile = store.AgentProfileSnapshot{} })
	prepared, err := database.PrepareAgentTurn(ctx, preparationJob, spec)
	if err != nil {
		t.Fatalf("PrepareAgentTurn() with unselected empty Reviewer profile error = %v", err)
	}
	if prepared.Participant.WorkflowID != application.WorkflowID || prepared.Session.AgentParticipantID != prepared.Participant.ID ||
		prepared.Session.Status != store.AgentSessionCreating || prepared.Session.RuntimeSessionID != "" || len(prepared.Session.RuntimeCapabilities) != 0 ||
		prepared.Participant.RuntimeProfileContentSHA256 != spec.Stages[workflow.StageImplementation].Binding.RuntimeProfileContentSHA256 ||
		prepared.Session.RuntimeProfileContentSHA256 != spec.Stages[workflow.StageImplementation].Binding.RuntimeProfileContentSHA256 ||
		prepared.Turn.AgentSessionID != prepared.Session.ID || prepared.Turn.ExecutionEpoch != 1 ||
		prepared.Turn.Purpose != workflow.TurnPurposeInitialDevelopment ||
		prepared.Turn.AgentProfileCommitSHA != "atomic-profile" ||
		string(prepared.Turn.AgentProfileConfig) != string(wantProfileConfig) ||
		prepared.Job.Kind != store.RunAgentTurnJobKind || prepared.Job.AgentTurnID != prepared.Turn.ID {
		t.Fatalf("PrepareAgentTurn() = %#v", prepared)
	}
	completedPreparation := readStoredJob(t, pool, ctx, preparationJob.ID)
	if completedPreparation.Status != store.JobSucceeded {
		t.Fatalf("preparation Job = %#v, want SUCCEEDED", completedPreparation)
	}
	participants, err := database.ListAgentParticipants(ctx, application.WorkflowID)
	if err != nil || len(participants) != 1 || participants[0].ID != prepared.Participant.ID {
		t.Fatalf("ListAgentParticipants() = (%#v, %v), want only the prepared Stage Participant", participants, err)
	}
	stageAssignments, err := database.ListStageAssignments(ctx, application.WorkflowID)
	if err != nil || len(stageAssignments) != 1 || stageAssignments[0].Stage != workflow.StageImplementation ||
		stageAssignments[0].AgentParticipantID != prepared.Participant.ID {
		t.Fatalf("ListStageAssignments() = (%#v, %v), want immutable implementation binding", stageAssignments, err)
	}
	storedSession, err := database.GetAgentSession(ctx, prepared.Session.ID)
	if err != nil || storedSession.RuntimeProfileContentSHA256 != spec.Stages[workflow.StageImplementation].Binding.RuntimeProfileContentSHA256 {
		t.Fatalf("GetAgentSession() = (%#v, %v), want persisted Runtime Profile hash", storedSession, err)
	}
	runJob := agentTurnExecutionJob(t, pool, ctx, prepared.Turn)
	turnLease, err := acquireFixtureAgentTurn(t, database, pool, ctx, runJob, prepared.Turn.ControlRevision, "runtime", time.Second, 1)
	if err != nil {
		t.Fatalf("ClaimAndAcquireAgentTurn() for CREATING Session error = %v", err)
	}
	execution, err := database.GetAgentTurnExecutionContext(ctx, turnLease)
	var saved struct {
		Directories map[string]string `json:"directories"`
		Environment map[string]string `json:"environment"`
	}
	if err != nil || json.Unmarshal(execution.Turn.TurnConfiguration, &saved) != nil || saved.Directories["build"] != "turn" || saved.Environment["GOTMPDIR"] != "build" {
		t.Fatalf("turn configuration survived preparation and acquisition = (%s, %v)", execution.Turn.TurnConfiguration, err)
	}
	reserved, err := database.ReserveAgentSessionRuntime(ctx, turnLease)
	if err != nil {
		t.Fatalf("ReserveAgentSessionRuntime() error = %v", err)
	}
	if reserved.Status != store.AgentSessionCreating || reserved.RuntimeSessionID != prepared.Session.ID || len(reserved.RuntimeCapabilities) != 0 {
		t.Fatalf("reserved Session = %#v, want exact identity without activation", reserved)
	}
	ready := preparedRuntimeReady(reserved.RuntimeSessionID)
	bound, err := database.BindAgentSessionRuntime(ctx, turnLease, ready)
	if err != nil {
		t.Fatalf("BindAgentSessionRuntime() error = %v", err)
	}
	if bound.Status != store.AgentSessionActive || bound.RuntimeSessionID != reserved.RuntimeSessionID || string(bound.RuntimeCapabilities) != string(ready.Capabilities) {
		t.Fatalf("bound Session = %#v", bound)
	}
	stale := turnLease
	stale.OwnerToken = "65000000-0000-4000-8000-000000000006"
	if _, err := database.ReserveAgentSessionRuntime(ctx, stale); !errors.Is(err, store.ErrAgentTurnFenceLost) {
		t.Fatalf("ReserveAgentSessionRuntime() with stale owner error = %v, want ErrAgentTurnFenceLost", err)
	}
	if _, err := database.BindAgentSessionRuntime(ctx, stale, ready); !errors.Is(err, store.ErrAgentTurnFenceLost) {
		t.Fatalf("BindAgentSessionRuntime() with stale owner error = %v, want ErrAgentTurnFenceLost", err)
	}
	ready.RuntimeSessionID = "different-runtime-session"
	if _, err := database.BindAgentSessionRuntime(ctx, turnLease, ready); !errors.Is(err, store.ErrAgentSessionRuntimeConflict) {
		t.Fatalf("BindAgentSessionRuntime() conflicting identity error = %v, want ErrAgentSessionRuntimeConflict", err)
	}
}

func TestPrepareAgentTurnSelectsReviewerProfileFromFencedJobIntent(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	application := triggerPreparationWorkflow(t, database, ctx, "61000000-0000-4000-8000-000000000010", "62000000-0000-4000-8000-000000000010")
	if _, err := pool.Exec(ctx, `UPDATE workflows SET status = 'REVIEWING' WHERE id = $1`, application.WorkflowID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE workflow_attempts SET current_stage = 'review' WHERE workflow_id = $1 AND active`, application.WorkflowID); err != nil {
		t.Fatal(err)
	}
	proposalID := "63000000-0000-4000-8000-000000000010"
	if _, err := pool.Exec(ctx, `
INSERT INTO change_proposals (
    id, workflow_id, repository_id, repository_owner, repository_name,
    pull_request_id, pull_request_number, status, base_ref, base_sha, head_ref, head_sha
)
VALUES ($1, $2, 9123, 'owner', 'repo', 10, 10, 'OPEN', 'main', 'base', 'feature', 'review-head')`,
		proposalID, application.WorkflowID); err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(map[string]any{
		"mode": workflow.AssignmentGenerationNew, "stage": workflow.StageReview, "role": workflow.RoleReviewer,
		"purpose": workflow.TurnPurposeReview, "expected_head_sha": "review-head",
		"retry_of_turn_id": "", "revision": 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE jobs SET payload = $2 WHERE workflow_id = $1 AND kind = 'PREPARE_AGENT_TURN'`, application.WorkflowID, payload); err != nil {
		t.Fatal(err)
	}

	lease := claimPreparationJob(t, database, ctx)
	prepared, err := prepareWithFixtureAdmission(t, database, ctx, lease, preparationSpec("profile-set", "openai/developer"))
	if err != nil {
		t.Fatalf("PrepareAgentTurn() Reviewer error = %v", err)
	}
	if prepared.Participant.Role != workflow.RoleReviewer || prepared.Participant.AgentProfileName != "reviewer" ||
		prepared.Turn.AgentProfileCommitSHA != "profile-set-reviewer" ||
		!json.Valid(prepared.Turn.AgentProfileConfig) {
		t.Fatalf("Reviewer preparation selected wrong Role profile: %#v", prepared)
	}
	var profile map[string]any
	if err := json.Unmarshal(prepared.Turn.AgentProfileConfig, &profile); err != nil ||
		profile["path"] != ".omnigrex/team/reviewer.md" || profile["model"] != "anthropic/reviewer" {
		t.Fatalf("persisted Reviewer profile = (%#v, %v)", profile, err)
	}
}

func TestTrackingOnlySynchronizationPreservesHandoffReason(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	application := triggerPreparationWorkflow(t, database, ctx, "63000000-0000-4000-8000-000000000081", "64000000-0000-4000-8000-000000000081")
	if _, err := pool.Exec(ctx, `
UPDATE workflows
SET status = 'NEEDS_HUMAN', desired_assignment_status = 'WAITING_FOR_HUMAN',
    resume_role = 'DEVELOPER', human_handoff_reason = 'agent_blocked'
WHERE id = $1`, application.WorkflowID); err != nil {
		t.Fatalf("seed Human Handoff: %v", err)
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO change_proposals (
    id, workflow_id, repository_id, repository_owner, repository_name,
    pull_request_id, pull_request_number, status, base_ref, base_sha, head_ref, head_sha
)
VALUES ('65000000-0000-4000-8000-000000000081', $1, 9123, 'jozala', 'omnigrex', 10, 10, 'OPEN', 'main', 'base', 'feature', 'old-head')`,
		application.WorkflowID); err != nil {
		t.Fatalf("seed Change Proposal: %v", err)
	}

	syncDelivery := workflowDelivery("63000000-0000-4000-8000-000000000082")
	syncDelivery.IssueID, syncDelivery.IssueNumber = 0, 0
	syncClaim := claimWorkflowDelivery(t, database, ctx, syncDelivery)
	sync, err := database.CompleteWebhookTransition(ctx, syncClaim.DeliveryID, syncClaim.ClaimToken,
		normalizedPayload(syncClaim.DeliveryID, "synchronize"), store.WorkflowLocator{RepositoryID: 9123, PullRequestID: 10, PullRequestNumber: 10},
		func(context store.WorkflowEventContext) (workflow.Event, error) {
			return workflow.SynchronizationEvent{
				EventMetadata: context.Metadata, ChangeProposalID: 10,
				PreviousHeadSHA: "old-head", HeadSHA: "new-head",
			}, nil
		})
	if err != nil {
		t.Fatalf("CompleteWebhookTransition() synchronization error = %v", err)
	}
	if sync.Disposition != workflow.DispositionApplied || sync.Revision != 2 {
		t.Fatalf("synchronization = (%s, %d), want (APPLIED, 2)", sync.Disposition, sync.Revision)
	}
	var head string
	var reason *string
	if err := pool.QueryRow(ctx, `
SELECT proposal.head_sha, workflow.human_handoff_reason
FROM change_proposals AS proposal
JOIN workflows AS workflow ON workflow.id = proposal.workflow_id
WHERE workflow.id = $1 AND proposal.active`, application.WorkflowID).Scan(&head, &reason); err != nil {
		t.Fatalf("read tracked head and handoff reason: %v", err)
	}
	if head != "new-head" || reason == nil || *reason != string(workflow.ReasonAgentBlocked) {
		t.Errorf("tracked state = (head %q, reason %v), want (new-head, agent_blocked)", head, reason)
	}
	var prepare, labels int
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE kind = 'PREPARE_AGENT_TURN'), count(*) FILTER (WHERE kind = 'RECONCILE_GITHUB_LABELS') FROM jobs WHERE workflow_id = $1 AND normalized_event_id = $2`, application.WorkflowID, syncClaim.DeliveryID).Scan(&prepare, &labels); err != nil {
		t.Fatalf("count synchronization jobs: %v", err)
	}
	if prepare != 0 || labels != 1 {
		t.Errorf("synchronization jobs = %d preparations and %d label reconciliations, want 0 and 1", prepare, labels)
	}

	// The fixture trigger left an AVAILABLE preparation that a genuine settled
	// handoff would have consumed; retire it so the retrigger does not trip
	// the single-live-successor constraint. Production behavior is unchanged.
	if _, err := pool.Exec(ctx, `
UPDATE jobs
SET status = 'CANCELLED', lease_owner = NULL, lease_token = NULL, leased_at = NULL,
    lease_expires_at = NULL, heartbeat_at = NULL,
    completed_at = clock_timestamp(), updated_at = clock_timestamp(),
    last_error = 'fixture retires superseded preparation'
WHERE workflow_id = $1 AND kind = 'PREPARE_AGENT_TURN' AND status = 'AVAILABLE'`, application.WorkflowID); err != nil {
		t.Fatalf("retire superseded preparation: %v", err)
	}

	retriggerClaim := claimWorkflowDelivery(t, database, ctx, workflowDelivery("63000000-0000-4000-8000-000000000083"))
	retriggered, err := database.CompleteWebhookTransition(ctx, retriggerClaim.DeliveryID, retriggerClaim.ClaimToken,
		normalizedPayload(retriggerClaim.DeliveryID, "trigger"), workflowLocator(), func(context store.WorkflowEventContext) (workflow.Event, error) {
			return workflow.TriggerEvent{
				EventMetadata: context.Metadata,
				AttemptID:     "64000000-0000-4000-8000-000000000083", AttemptNumber: context.Snapshot.LastAttemptNumber + 1,
			}, nil
		})
	if err != nil {
		t.Fatalf("CompleteWebhookTransition() trigger error = %v", err)
	}
	if retriggered.Disposition != workflow.DispositionApplied {
		t.Fatalf("retrigger disposition = %s, want APPLIED", retriggered.Disposition)
	}
	var state string
	var clearedReason *string
	if err := pool.QueryRow(ctx, `SELECT status, human_handoff_reason FROM workflows WHERE id = $1`, application.WorkflowID).Scan(&state, &clearedReason); err != nil {
		t.Fatalf("read retriggered Workflow: %v", err)
	}
	if state != string(workflow.StateDeveloping) || clearedReason != nil {
		t.Errorf("retriggered state = (%s, reason %v), want (DEVELOPING, cleared)", state, clearedReason)
	}
}

func TestDeferredTriggerLabelsFlipOnlyAfterVerifiedPreparation(t *testing.T) {
	const verifiedHead = "dddddddddddddddddddddddddddddddddddddddd"
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	application := triggerPreparationWorkflow(t, database, ctx, "63000000-0000-4000-8000-0000000000a0", "64000000-0000-4000-8000-0000000000a0")
	if _, err := pool.Exec(ctx, `
UPDATE workflows
SET status = 'NEEDS_HUMAN', desired_assignment_status = 'WAITING_FOR_HUMAN',
    resume_role = 'DEVELOPER', human_handoff_reason = 'agent_blocked'
WHERE id = $1`, application.WorkflowID); err != nil {
		t.Fatalf("seed Human Handoff: %v", err)
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO change_proposals (
    id, workflow_id, repository_id, repository_owner, repository_name,
    pull_request_id, pull_request_number, status, base_ref, base_sha, head_ref, head_sha
)
VALUES ('65000000-0000-4000-8000-0000000000a0', $1, 9123, 'jozala', 'omnigrex', 10, 10, 'OPEN', 'main', 'base', 'feature', $2)`,
		application.WorkflowID, verifiedHead); err != nil {
		t.Fatalf("seed Change Proposal: %v", err)
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO agent_participants (
    id, workflow_id, role, status, agent_profile_name, runtime_profile_name,
    runtime_profile_version, runtime_profile_content_sha256, runtime_image_digest, runtime_state_path
)
VALUES ('65000000-0000-4000-8000-0000000000a1', $1, 'DEVELOPER', 'ACTIVE',
        'developer', 'pi-rpc', 'v2', repeat('a', 64), 'sha256:developer-runtime',
        'assignment-65000000-0000-4000-8000-0000000000a1/runtime-state')`, application.WorkflowID); err != nil {
		t.Fatalf("seed Developer Assignment: %v", err)
	}
	if _, err := pool.Exec(ctx, `
UPDATE jobs
SET status = 'CANCELLED', lease_owner = NULL, lease_token = NULL, leased_at = NULL,
    lease_expires_at = NULL, heartbeat_at = NULL,
    completed_at = clock_timestamp(), updated_at = clock_timestamp(),
    last_error = 'fixture retires superseded preparation'
WHERE workflow_id = $1 AND kind = 'PREPARE_AGENT_TURN' AND status = 'AVAILABLE'`, application.WorkflowID); err != nil {
		t.Fatalf("retire superseded preparation: %v", err)
	}

	retriggerDelivery := workflowDelivery("63000000-0000-4000-8000-0000000000a2")
	retriggerClaim := claimWorkflowDelivery(t, database, ctx, retriggerDelivery)
	retriggered, err := database.CompleteWebhookTransition(ctx, retriggerClaim.DeliveryID, retriggerClaim.ClaimToken,
		normalizedPayload(retriggerClaim.DeliveryID, "trigger"), workflowLocator(), func(context store.WorkflowEventContext) (workflow.Event, error) {
			return workflow.TriggerEvent{
				EventMetadata: context.Metadata,
				AttemptID:     "64000000-0000-4000-8000-0000000000a2", AttemptNumber: context.Snapshot.LastAttemptNumber + 1,
			}, nil
		})
	if err != nil {
		t.Fatalf("CompleteWebhookTransition() trigger error = %v", err)
	}
	if retriggered.Disposition != workflow.DispositionApplied || retriggered.State != workflow.StateDeveloping {
		t.Fatalf("retrigger = (%s, %s), want (APPLIED, DEVELOPING)", retriggered.Disposition, retriggered.State)
	}
	var triggerLabels int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE workflow_id = $1 AND kind = 'RECONCILE_GITHUB_LABELS' AND normalized_event_id = $2`, application.WorkflowID, retriggerClaim.DeliveryID).Scan(&triggerLabels); err != nil {
		t.Fatalf("count trigger label jobs: %v", err)
	}
	if triggerLabels != 0 {
		t.Errorf("trigger label jobs = %d, want none while verification is pending", triggerLabels)
	}

	lease := claimPreparationJob(t, database, ctx)
	if _, err := database.AcknowledgeAgentTurnPreparationFailure(ctx, lease, errors.New("GitHub temporarily unavailable"), true, 0); err != nil {
		t.Fatalf("AcknowledgeAgentTurnPreparationFailure() error = %v", err)
	}
	var pendingLabels int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE workflow_id = $1 AND kind = 'RECONCILE_GITHUB_LABELS' AND normalized_event_id IS NULL`, application.WorkflowID).Scan(&pendingLabels); err != nil {
		t.Fatalf("count verification label jobs after failure: %v", err)
	}
	if pendingLabels != 0 {
		t.Errorf("verification label jobs after failure = %d, want none until verification succeeds", pendingLabels)
	}

	retry := claimPreparationJob(t, database, ctx)
	spec := preparationSpec("deferred-profile", "openai/gpt-5.2")
	spec.VerifiedHeadSHA = verifiedHead
	spec.VerifiedPRID = 10
	spec.VerifiedPRNumber = 10
	prepared, err := database.PrepareAgentTurn(ctx, retry, spec)
	if err != nil {
		t.Fatalf("verified PrepareAgentTurn() error = %v", err)
	}
	if prepared.Turn.ExpectedHeadSHA != verifiedHead {
		t.Errorf("Turn head = %q, want %q", prepared.Turn.ExpectedHeadSHA, verifiedHead)
	}
	var labelState, consumeRun string
	if err := pool.QueryRow(ctx, `SELECT payload->>'state', payload->>'consume_run' FROM jobs WHERE workflow_id = $1 AND kind = 'RECONCILE_GITHUB_LABELS' AND normalized_event_id IS NULL`, application.WorkflowID).Scan(&labelState, &consumeRun); err != nil {
		t.Fatalf("read verification label job: %v", err)
	}
	if labelState != string(workflow.StateDeveloping) || consumeRun != "true" {
		t.Errorf("verification label job = (state %q, consume_run %q), want (DEVELOPING, true)", labelState, consumeRun)
	}
}

func TestPrepareAgentTurnRepairsVerifiedStaleHead(t *testing.T) {
	const (
		staleHeadA    = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		verifiedHeadB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		advancedHeadC = "cccccccccccccccccccccccccccccccccccccccc"
	)

	setupVerifiedPreparation := func(t *testing.T, deliveryID, attemptID, proposalID, storedHead, payloadHead string, seedReadiness bool) (*store.Store, *pgxpool.Pool, context.Context, string) {
		t.Helper()
		databases, pool := openPhaseFiveStores(t, 1)
		database := databases[0]
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		t.Cleanup(cancel)
		application := triggerPreparationWorkflow(t, database, ctx, deliveryID, attemptID)
		if _, err := pool.Exec(ctx, `
INSERT INTO change_proposals (
    id, workflow_id, repository_id, repository_owner, repository_name,
    pull_request_id, pull_request_number, status, base_ref, base_sha, head_ref, head_sha
)
VALUES ($1, $2, 9123, 'jozala', 'omnigrex', 10, 10, 'OPEN', 'main', 'base', 'feature', $3)`,
			proposalID, application.WorkflowID, storedHead); err != nil {
			t.Fatalf("seed Change Proposal: %v", err)
		}
		if seedReadiness {
			if _, err := pool.Exec(ctx, `UPDATE change_proposals SET ready_for_sha = head_sha WHERE workflow_id = $1 AND active`, application.WorkflowID); err != nil {
				t.Fatalf("seed stale readiness: %v", err)
			}
		}
		payload, err := json.Marshal(map[string]any{
			"mode": workflow.AssignmentGenerationNew, "stage": workflow.StageImplementation, "role": workflow.RoleDeveloper,
			"purpose": workflow.TurnPurposeInitialDevelopment, "expected_head_sha": payloadHead,
			"retry_of_turn_id": "", "revision": 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `UPDATE jobs SET payload = $2 WHERE workflow_id = $1 AND kind = 'PREPARE_AGENT_TURN'`, application.WorkflowID, payload); err != nil {
			t.Fatalf("stage stale preparation payload: %v", err)
		}
		return database, pool, ctx, application.WorkflowID
	}

	verifiedSpec := func() store.AgentTurnPreparationSpec {
		spec := preparationSpec("verified-profile", "openai/gpt-5.2")
		spec.VerifiedHeadSHA = verifiedHeadB
		spec.VerifiedPRID = 10
		spec.VerifiedPRNumber = 10
		return spec
	}

	storedHead := func(t *testing.T, pool *pgxpool.Pool, ctx context.Context, workflowID string) (string, *string) {
		t.Helper()
		var head string
		var ready *string
		if err := pool.QueryRow(ctx, `SELECT head_sha, ready_for_sha FROM change_proposals WHERE workflow_id = $1 AND active`, workflowID).Scan(&head, &ready); err != nil {
			t.Fatalf("read Change Proposal head: %v", err)
		}
		return head, ready
	}

	turnCount := func(t *testing.T, pool *pgxpool.Pool, ctx context.Context, workflowID string) int {
		t.Helper()
		var count int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent_turns WHERE workflow_id = $1`, workflowID).Scan(&count); err != nil {
			t.Fatalf("count Agent Turns: %v", err)
		}
		return count
	}

	t.Run("repair stale stored head", func(t *testing.T) {
		database, pool, ctx, workflowID := setupVerifiedPreparation(t,
			"63000000-0000-4000-8000-000000000071", "64000000-0000-4000-8000-000000000071", "65000000-0000-4000-8000-000000000071",
			staleHeadA, staleHeadA, true)
		lease := claimPreparationJob(t, database, ctx)
		prepared, err := database.PrepareAgentTurn(ctx, lease, verifiedSpec())
		if err != nil {
			t.Fatalf("PrepareAgentTurn() error = %v", err)
		}
		if prepared.Turn.ExpectedHeadSHA != verifiedHeadB || prepared.Turn.ChangeProposalID != "65000000-0000-4000-8000-000000000071" {
			t.Errorf("Turn = (proposal %q, head %q), want (65000000-0000-4000-8000-000000000071, %q)",
				prepared.Turn.ChangeProposalID, prepared.Turn.ExpectedHeadSHA, verifiedHeadB)
		}
		if head, ready := storedHead(t, pool, ctx, workflowID); head != verifiedHeadB || ready != nil {
			t.Errorf("stored head = (%q, readiness %v), want (%q, cleared)", head, ready, verifiedHeadB)
		}
	})

	t.Run("discard stale payload when durable already advanced", func(t *testing.T) {
		database, pool, ctx, workflowID := setupVerifiedPreparation(t,
			"63000000-0000-4000-8000-000000000072", "64000000-0000-4000-8000-000000000072", "65000000-0000-4000-8000-000000000072",
			verifiedHeadB, staleHeadA, false)
		lease := claimPreparationJob(t, database, ctx)
		prepared, err := database.PrepareAgentTurn(ctx, lease, verifiedSpec())
		if err != nil {
			t.Fatalf("PrepareAgentTurn() error = %v", err)
		}
		if prepared.Turn.ExpectedHeadSHA != verifiedHeadB {
			t.Errorf("Turn head = %q, want %q", prepared.Turn.ExpectedHeadSHA, verifiedHeadB)
		}
		if head, _ := storedHead(t, pool, ctx, workflowID); head != verifiedHeadB {
			t.Errorf("stored head = %q, want %q", head, verifiedHeadB)
		}
	})

	t.Run("stale observation requests fresh retry", func(t *testing.T) {
		database, pool, ctx, workflowID := setupVerifiedPreparation(t,
			"63000000-0000-4000-8000-000000000073", "64000000-0000-4000-8000-000000000073", "65000000-0000-4000-8000-000000000073",
			advancedHeadC, staleHeadA, false)
		lease := claimPreparationJob(t, database, ctx)
		if _, err := database.PrepareAgentTurn(ctx, lease, verifiedSpec()); !errors.Is(err, store.ErrAgentTurnPreparationVerificationStale) {
			t.Fatalf("PrepareAgentTurn() error = %v, want ErrAgentTurnPreparationVerificationStale", err)
		}
		if count := turnCount(t, pool, ctx, workflowID); count != 0 {
			t.Errorf("Agent Turns = %d, want none after stale observation", count)
		}
		if head, _ := storedHead(t, pool, ctx, workflowID); head != advancedHeadC {
			t.Errorf("stored head = %q, want unchanged %q", head, advancedHeadC)
		}
	})

	t.Run("identity mismatch is fenced", func(t *testing.T) {
		database, pool, ctx, workflowID := setupVerifiedPreparation(t,
			"63000000-0000-4000-8000-000000000074", "64000000-0000-4000-8000-000000000074", "65000000-0000-4000-8000-000000000074",
			staleHeadA, staleHeadA, false)
		lease := claimPreparationJob(t, database, ctx)
		spec := verifiedSpec()
		spec.VerifiedPRID = 99
		if _, err := database.PrepareAgentTurn(ctx, lease, spec); !errors.Is(err, store.ErrAgentTurnPreparationFenceLost) {
			t.Fatalf("PrepareAgentTurn() error = %v, want ErrAgentTurnPreparationFenceLost", err)
		}
		if count := turnCount(t, pool, ctx, workflowID); count != 0 {
			t.Errorf("Agent Turns = %d, want none after identity mismatch", count)
		}
		if head, _ := storedHead(t, pool, ctx, workflowID); head != staleHeadA {
			t.Errorf("stored head = %q, want unchanged %q", head, staleHeadA)
		}
	})
}

func TestPreparationFailureRefreshesSupersededObservation(t *testing.T) {
	const (
		staleHead   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		currentHead = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	)

	setupRacingPreparation := func(t *testing.T, deliveryID, attemptID, proposalID, syncDeliveryID string) (*store.Store, *pgxpool.Pool, context.Context, string) {
		t.Helper()
		databases, pool := openPhaseFiveStores(t, 1)
		database := databases[0]
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		t.Cleanup(cancel)
		application := triggerPreparationWorkflow(t, database, ctx, deliveryID, attemptID)
		if _, err := pool.Exec(ctx, `
INSERT INTO change_proposals (
    id, workflow_id, repository_id, repository_owner, repository_name,
    pull_request_id, pull_request_number, status, base_ref, base_sha, head_ref, head_sha
)
VALUES ($1, $2, 9123, 'jozala', 'omnigrex', 10, 10, 'OPEN', 'main', 'base', 'feature', $3)`,
			proposalID, application.WorkflowID, staleHead); err != nil {
			t.Fatalf("seed Change Proposal: %v", err)
		}
		payload, err := json.Marshal(map[string]any{
			"mode": workflow.AssignmentGenerationNew, "stage": workflow.StageImplementation, "role": workflow.RoleDeveloper,
			"purpose": workflow.TurnPurposeInitialDevelopment, "expected_head_sha": staleHead,
			"retry_of_turn_id": "", "revision": 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `UPDATE jobs SET payload = $2 WHERE workflow_id = $1 AND kind = 'PREPARE_AGENT_TURN'`, application.WorkflowID, payload); err != nil {
			t.Fatalf("stage stale preparation payload: %v", err)
		}
		syncDelivery := workflowDelivery(syncDeliveryID)
		syncDelivery.IssueID, syncDelivery.IssueNumber = 0, 0
		syncClaim := claimWorkflowDelivery(t, database, ctx, syncDelivery)
		sync, err := database.CompleteWebhookTransition(ctx, syncClaim.DeliveryID, syncClaim.ClaimToken,
			normalizedPayload(syncClaim.DeliveryID, "synchronize"), store.WorkflowLocator{RepositoryID: 9123, PullRequestID: 10, PullRequestNumber: 10},
			func(context store.WorkflowEventContext) (workflow.Event, error) {
				return workflow.SynchronizationEvent{
					EventMetadata: context.Metadata, ChangeProposalID: 10,
					PreviousHeadSHA: staleHead, HeadSHA: currentHead,
				}, nil
			})
		if err != nil || sync.Disposition != workflow.DispositionApplied || sync.Revision != 2 {
			t.Fatalf("racing synchronization = (%#v, %v), want APPLIED at revision 2", sync, err)
		}
		return database, pool, ctx, application.WorkflowID
	}

	readPayloadHead := func(t *testing.T, pool *pgxpool.Pool, ctx context.Context, jobID string) (int64, string, string) {
		t.Helper()
		var revision int64
		var head, status string
		if err := pool.QueryRow(ctx, `SELECT (payload->>'revision')::bigint, payload->>'expected_head_sha', status FROM jobs WHERE id = $1`, jobID).Scan(&revision, &head, &status); err != nil {
			t.Fatalf("read preparation payload: %v", err)
		}
		return revision, head, status
	}

	t.Run("fence loss reschedules with refreshed observation", func(t *testing.T) {
		database, pool, ctx, workflowID := setupRacingPreparation(t,
			"63000000-0000-4000-8000-000000000091", "64000000-0000-4000-8000-000000000091", "65000000-0000-4000-8000-000000000091",
			"63000000-0000-4000-8000-000000000092")
		lease := claimPreparationJob(t, database, ctx)
		_, prepErr := database.PrepareAgentTurn(ctx, lease, preparationSpec("racing-profile", "openai/gpt-5.2"))
		if !errors.Is(prepErr, store.ErrAgentTurnPreparationFenceLost) {
			t.Fatalf("PrepareAgentTurn() error = %v, want fence lost after racing synchronization", prepErr)
		}
		// Zero delay keeps this reschedule-then-prepare behavior test synchronous;
		// scheduling-delay semantics are covered by the dedicated retry-delay test.
		acknowledgement, err := database.AcknowledgeAgentTurnPreparationFailure(ctx, lease, prepErr, false, 0)
		if err != nil {
			t.Fatalf("AcknowledgeAgentTurnPreparationFailure() error = %v", err)
		}
		if !acknowledgement.RetryScheduled || acknowledgement.WorkflowRevision != 2 {
			t.Fatalf("acknowledgement = %#v, want rescheduled retry at revision 2", acknowledgement)
		}
		if revision, head, status := readPayloadHead(t, pool, ctx, lease.ID); revision != 2 || head != currentHead || status != string(store.JobAvailable) {
			t.Errorf("re-staged job = (revision %d, head %q, %s), want (2, current head, AVAILABLE)", revision, head, status)
		}
		retry := claimPreparationJob(t, database, ctx)
		if retry.Attempt != 2 {
			t.Fatalf("retry attempt = %d, want 2", retry.Attempt)
		}
		prepared, err := database.PrepareAgentTurn(ctx, retry, preparationSpec("racing-profile", "openai/gpt-5.2"))
		if err != nil {
			t.Fatalf("retry PrepareAgentTurn() error = %v", err)
		}
		if prepared.Turn.ExpectedHeadSHA != currentHead {
			t.Errorf("retry Turn head = %q, want %q", prepared.Turn.ExpectedHeadSHA, currentHead)
		}
		var workflowStatus string
		var reason *string
		if err := pool.QueryRow(ctx, `SELECT status, human_handoff_reason FROM workflows WHERE id = $1`, workflowID).Scan(&workflowStatus, &reason); err != nil {
			t.Fatalf("read Workflow after recovery: %v", err)
		}
		if workflowStatus != string(workflow.StateDeveloping) || reason != nil {
			t.Errorf("Workflow after recovery = (%s, reason %v), want (DEVELOPING, no handoff)", workflowStatus, reason)
		}
	})

	t.Run("stale verification observation reschedules", func(t *testing.T) {
		database, pool, ctx, _ := setupRacingPreparation(t,
			"63000000-0000-4000-8000-000000000093", "64000000-0000-4000-8000-000000000093", "65000000-0000-4000-8000-000000000093",
			"63000000-0000-4000-8000-000000000094")
		lease := claimPreparationJob(t, database, ctx)
		acknowledgement, err := database.AcknowledgeAgentTurnPreparationFailure(ctx, lease, store.ErrAgentTurnPreparationVerificationStale, true, time.Second)
		if err != nil {
			t.Fatalf("AcknowledgeAgentTurnPreparationFailure() error = %v", err)
		}
		if !acknowledgement.RetryScheduled || acknowledgement.WorkflowRevision != 2 {
			t.Fatalf("acknowledgement = %#v, want rescheduled retry at revision 2", acknowledgement)
		}
		if revision, head, status := readPayloadHead(t, pool, ctx, lease.ID); revision != 2 || head != currentHead || status != string(store.JobAvailable) {
			t.Errorf("re-staged job = (revision %d, head %q, %s), want (2, current head, AVAILABLE)", revision, head, status)
		}
	})

	t.Run("transient verification failure racing synchronization reschedules", func(t *testing.T) {
		database, pool, ctx, _ := setupRacingPreparation(t,
			"63000000-0000-4000-8000-000000000097", "64000000-0000-4000-8000-000000000097", "65000000-0000-4000-8000-000000000097",
			"63000000-0000-4000-8000-000000000098")
		lease := claimPreparationJob(t, database, ctx)
		transient := errors.New("GitHub verification transport failed")
		acknowledgement, err := database.AcknowledgeAgentTurnPreparationFailure(ctx, lease, transient, true, 0)
		if err != nil {
			t.Fatalf("AcknowledgeAgentTurnPreparationFailure() error = %v", err)
		}
		if !acknowledgement.RetryScheduled || acknowledgement.WorkflowRevision != 2 {
			t.Fatalf("acknowledgement = %#v, want rescheduled retry at revision 2", acknowledgement)
		}
		if revision, head, status := readPayloadHead(t, pool, ctx, lease.ID); revision != 2 || head != currentHead || status != string(store.JobAvailable) {
			t.Fatalf("re-staged job = (revision %d, head %q, %s), want (2, current head, AVAILABLE)", revision, head, status)
		}
		retry := claimPreparationJob(t, database, ctx)
		spec := preparationSpec("racing-transient-profile", "openai/gpt-5.2")
		spec.VerifiedHeadSHA = currentHead
		spec.VerifiedPRID = 10
		spec.VerifiedPRNumber = 10
		prepared, err := database.PrepareAgentTurn(ctx, retry, spec)
		if err != nil {
			t.Fatalf("freshly verified retry PrepareAgentTurn() error = %v", err)
		}
		if prepared.Turn.ExpectedHeadSHA != currentHead {
			t.Errorf("freshly verified Turn head = %q, want %q", prepared.Turn.ExpectedHeadSHA, currentHead)
		}
	})

	t.Run("exhaustion still hands off", func(t *testing.T) {
		database, pool, ctx, workflowID := setupRacingPreparation(t,
			"63000000-0000-4000-8000-000000000095", "64000000-0000-4000-8000-000000000095", "65000000-0000-4000-8000-000000000095",
			"63000000-0000-4000-8000-000000000096")
		if _, err := pool.Exec(ctx, `UPDATE jobs SET max_attempts = 1 WHERE workflow_id = $1 AND kind = 'PREPARE_AGENT_TURN'`, workflowID); err != nil {
			t.Fatal(err)
		}
		lease := claimPreparationJob(t, database, ctx)
		_, prepErr := database.PrepareAgentTurn(ctx, lease, preparationSpec("racing-profile", "openai/gpt-5.2"))
		if !errors.Is(prepErr, store.ErrAgentTurnPreparationFenceLost) {
			t.Fatalf("PrepareAgentTurn() error = %v, want fence lost after racing synchronization", prepErr)
		}
		acknowledgement, err := database.AcknowledgeAgentTurnPreparationFailure(ctx, lease, prepErr, false, time.Second)
		if err != nil {
			t.Fatalf("AcknowledgeAgentTurnPreparationFailure() error = %v", err)
		}
		if acknowledgement.RetryScheduled || acknowledgement.WorkflowRevision != 3 {
			t.Fatalf("acknowledgement = %#v, want terminal handoff at revision 3", acknowledgement)
		}
		var workflowStatus, reason, jobStatus string
		if err := pool.QueryRow(ctx, `
SELECT workflow.status, workflow.human_handoff_reason, preparation.status
FROM workflows AS workflow
JOIN jobs AS preparation ON preparation.workflow_id = workflow.id AND preparation.kind = 'PREPARE_AGENT_TURN'
WHERE workflow.id = $1`, workflowID).Scan(&workflowStatus, &reason, &jobStatus); err != nil {
			t.Fatalf("read exhausted Workflow: %v", err)
		}
		if workflowStatus != string(workflow.StateNeedsHuman) || reason != string(workflow.ReasonAgentTurnPreparationFailed) || jobStatus != string(store.JobFailed) {
			t.Errorf("exhausted state = (%s, %s, job %s), want (NEEDS_HUMAN, preparation failed, FAILED)", workflowStatus, reason, jobStatus)
		}
	})
}

func TestPrepareAgentTurnBlocksReviewerWhileDeveloperRecoveryIsUnsettled(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	application := triggerPreparationWorkflow(t, database, ctx, "61000000-0000-4000-8000-000000000042", "62000000-0000-4000-8000-000000000042")
	developer := prepareTurn(t, database, ctx, claimPreparationJob(t, database, ctx), "recovery-profile", "openai/developer")
	lease := acquireAndBindTurn(t, database, pool, ctx, developer, "developer-recovery-session")
	if err := database.OpenMutationAdmission(ctx, lease); err != nil {
		t.Fatal(err)
	}
	mutation, err := database.ReserveMutation(ctx, lease, store.MutationSpec{
		OperationID: "developer-recovery-before-review", ToolName: "comment_on_issue", Request: json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.StartMutation(ctx, lease, mutation.ID); err != nil {
		t.Fatal(err)
	}
	if err := database.MarkMutationUnknown(ctx, lease, mutation.ID, errors.New("unknown")); err != nil {
		t.Fatal(err)
	}
	if err := database.CloseMutationAdmission(ctx, lease); err != nil {
		t.Fatal(err)
	}
	if _, err := database.BeginAgentTurnRecovery(ctx, lease); err != nil {
		t.Fatal(err)
	}

	proposalID := "63000000-0000-4000-8000-000000000042"
	if _, err := pool.Exec(ctx, `UPDATE workflows SET status = 'REVIEWING', state_revision = 2 WHERE id = $1`, application.WorkflowID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE workflow_attempts SET current_stage = 'review' WHERE workflow_id = $1 AND active`, application.WorkflowID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO change_proposals (
    id, workflow_id, repository_id, repository_owner, repository_name,
    pull_request_id, pull_request_number, status, base_ref, base_sha, head_ref, head_sha
)
VALUES ($2, $1, 9123, 'owner', 'repo', 42, 42, 'OPEN', 'main', 'base', 'feature', 'review-head')`,
		application.WorkflowID, proposalID); err != nil {
		t.Fatal(err)
	}
	insertPreparationJob(t, pool, application.WorkflowID, developer.Turn.WorkflowAttemptID, 2,
		workflow.AssignmentGenerationCurrent, workflow.RoleReviewer, workflow.TurnPurposeReview, "review-head", "")
	reviewerJob := claimPreparationJob(t, database, ctx)
	if _, err := database.PrepareAgentTurn(ctx, reviewerJob, preparationSpec("reviewer-after-recovery", "openai/developer")); !errors.Is(err, store.ErrAgentTurnRecoveryUnsettled) {
		t.Fatalf("PrepareAgentTurn() Reviewer successor error = %v, want ErrAgentTurnRecoveryUnsettled", err)
	}
	var reviewerSessions, reviewerTurns int
	var preparationStatus string
	if err := pool.QueryRow(ctx, `
SELECT count(session.id),
       (SELECT count(*) FROM agent_turns WHERE workflow_id = $1 AND id <> $2)
FROM agent_participants AS assignment
LEFT JOIN agent_sessions AS session ON session.agent_participant_id = assignment.id
WHERE assignment.workflow_id = $1 AND assignment.role = 'REVIEWER'`,
		application.WorkflowID, developer.Turn.ID).Scan(&reviewerSessions, &reviewerTurns); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT status FROM jobs WHERE id = $1`, reviewerJob.ID).Scan(&preparationStatus); err != nil {
		t.Fatal(err)
	}
	if reviewerSessions != 0 || reviewerTurns != 0 || preparationStatus != string(store.JobLeased) {
		t.Errorf("blocked Reviewer preparation left sessions=%d turns=%d job=%s; want 0, 0, LEASED", reviewerSessions, reviewerTurns, preparationStatus)
	}
}

func TestPrepareAgentTurnRollsBackInvalidProfileAndPreservesPathValidation(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	application := triggerPreparationWorkflow(t, database, ctx, "61000000-0000-4000-8000-000000000007", "62000000-0000-4000-8000-000000000007")
	lease := claimPreparationJob(t, database, ctx)
	baseConfig := agentProfileConfig("developer", workflow.RoleDeveloper, "pi-rpc/v2", "openai/gpt-5.2", "", 40, "Implement safely.", nil)
	for name, invalidate := range map[string]func(*store.ParticipantPreparation){
		"Developer binding":            func(preparation *store.ParticipantPreparation) { preparation.Binding.RuntimeImageDigest = "" },
		"missing Runtime Profile hash": func(preparation *store.ParticipantPreparation) { preparation.Binding.RuntimeProfileContentSHA256 = "" },
		"short Runtime Profile hash": func(preparation *store.ParticipantPreparation) {
			preparation.Binding.RuntimeProfileContentSHA256 = "abcd"
		},
		"uppercase Runtime Profile hash": func(preparation *store.ParticipantPreparation) {
			preparation.Binding.RuntimeProfileContentSHA256 = strings.Repeat("A", 64)
		},
	} {
		t.Run(name, func(t *testing.T) {
			spec := preparationSpec("invalid-binding", "openai/gpt-5.2")
			updateStagePreparation(&spec, workflow.StageImplementation, invalidate)
			if _, err := database.PrepareAgentTurn(ctx, lease, spec); err == nil {
				t.Fatalf("PrepareAgentTurn() with incomplete %s succeeded", name)
			}
		})
	}
	var decoded map[string]any
	if err := json.Unmarshal(baseConfig, &decoded); err != nil {
		t.Fatal(err)
	}
	invalidConfigs := map[string]func(map[string]any){
		"missing path":        func(config map[string]any) { delete(config, "path") },
		"mismatched path":     func(config map[string]any) { config["path"] = ".omnigrex/team/reviewer.md" },
		"mismatched name":     func(config map[string]any) { config["name"] = "reviewer" },
		"mismatched role":     func(config map[string]any) { config["role"] = workflow.RoleReviewer },
		"missing runtime":     func(config map[string]any) { delete(config, "runtime") },
		"unsupported runtime": func(config map[string]any) { config["runtime"] = "unsupported/v1" },
		"invalid model":       func(config map[string]any) { config["model"] = "gpt-5.2" },
		"removed steps":       func(config map[string]any) { config["steps"] = 0 },
		"empty permissions":   func(config map[string]any) { config["permissions"] = map[string]string{} },
		"blank instructions":  func(config map[string]any) { config["instructions"] = " " },
		"removed variant":     func(config map[string]any) { config["variant"] = "high" },
		"invalid thinking":    func(config map[string]any) { config["thinking"] = " " },
		"unknown field":       func(config map[string]any) { config["extra"] = true },
		"credential":          func(config map[string]any) { config["permissions"] = map[string]string{"api_token": "allow"} },
	}
	for name, mutate := range invalidConfigs {
		t.Run(name, func(t *testing.T) {
			config := make(map[string]any, len(decoded))
			for key, value := range decoded {
				config[key] = value
			}
			mutate(config)
			encoded, err := json.Marshal(config)
			if err != nil {
				t.Fatal(err)
			}
			hash := sha256.Sum256([]byte(name))
			spec := preparationSpec("invalid-profile", "openai/gpt-5.2")
			updateStagePreparation(&spec, workflow.StageImplementation, func(preparation *store.ParticipantPreparation) {
				preparation.Profile = store.AgentProfileSnapshot{CommitSHA: "invalid-profile", ContentSHA256: hash[:], Config: encoded}
			})
			_, err = database.PrepareAgentTurn(ctx, lease, spec)
			if err == nil {
				t.Fatalf("PrepareAgentTurn() with %s succeeded", name)
			}
		})
	}
	for name, profile := range map[string]store.AgentProfileSnapshot{
		"missing commit": {ContentSHA256: make([]byte, 32), Config: baseConfig},
		"invalid digest": {CommitSHA: "invalid-profile", ContentSHA256: []byte("short"), Config: baseConfig},
	} {
		t.Run(name, func(t *testing.T) {
			spec := preparationSpec("invalid-profile", "openai/gpt-5.2")
			updateStagePreparation(&spec, workflow.StageImplementation, func(preparation *store.ParticipantPreparation) { preparation.Profile = profile })
			if _, err := database.PrepareAgentTurn(ctx, lease, spec); err == nil {
				t.Fatalf("PrepareAgentTurn() with %s succeeded", name)
			}
		})
	}
	assignments, listErr := database.ListAgentParticipants(ctx, application.WorkflowID)
	if listErr != nil || len(assignments) != 0 {
		t.Fatalf("Assignments after rolled-back preparation = (%#v, %v), want none", assignments, listErr)
	}
	job := readStoredJob(t, pool, ctx, lease.ID)
	if job.Status != store.JobLeased {
		t.Fatalf("preparation Job after rollback = %#v, want LEASED", job)
	}
	var executionJobs int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE workflow_id = $1 AND kind = 'RUN_AGENT_TURN'`, application.WorkflowID).Scan(&executionJobs); err != nil || executionJobs != 0 {
		t.Fatalf("execution Jobs after rollback = (%d, %v), want none", executionJobs, err)
	}
	prepareTurn(t, database, ctx, lease, "valid-profile", "openai/gpt-5.2")
}

func TestPrepareAgentTurnRejectsUnsafePersistedProfileBeforeAllocatingTurn(t *testing.T) {
	tests := []struct {
		name        string
		role        workflow.Role
		thinking    string
		permissions map[string]string
	}{
		{name: "unsupported thinking", role: workflow.RoleDeveloper, thinking: "unsupported", permissions: map[string]string{"read": "allow"}},
		{name: "unknown permission tool", role: workflow.RoleDeveloper, permissions: map[string]string{"execute": "allow"}},
		{name: "unknown permission action", role: workflow.RoleDeveloper, permissions: map[string]string{"read": "ask"}},
		{name: "Reviewer edit allowance", role: workflow.RoleReviewer, permissions: map[string]string{"edit": "allow"}},
		{name: "Reviewer write allowance", role: workflow.RoleReviewer, permissions: map[string]string{"write": "allow"}},
	}
	for index, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			databases, pool := openPhaseFiveStores(t, 1)
			database := databases[0]
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			sequence := index + 51
			workflowID := fmt.Sprintf("61000000-0000-4000-8000-%012d", sequence)
			attemptID := fmt.Sprintf("62000000-0000-4000-8000-%012d", sequence)
			status, purpose, expectedHeadSHA := workflow.StateDeveloping, workflow.TurnPurposeInitialDevelopment, ""
			if test.role == workflow.RoleReviewer {
				status, purpose, expectedHeadSHA = workflow.StateReviewing, workflow.TurnPurposeReview, "review-head"
			}
			if _, err := pool.Exec(ctx, `
INSERT INTO workflows (id, repository_id, repository_owner, repository_name, issue_id, issue_number, status)
VALUES ($1, 9123, 'owner', 'repo', $2, $2, $3)`, workflowID, sequence, status); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `
INSERT INTO workflow_attempts (id, workflow_id, attempt_number, status)
VALUES ($1, $2, 1, 'ACTIVE')`, attemptID, workflowID); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `UPDATE workflow_attempts SET current_stage = $2 WHERE id = $1`, attemptID, stageForRole(test.role)); err != nil {
				t.Fatal(err)
			}
			if test.role == workflow.RoleReviewer {
				proposalID := fmt.Sprintf("63000000-0000-4000-8000-%012d", sequence)
				if _, err := pool.Exec(ctx, `
INSERT INTO change_proposals (
    id, workflow_id, repository_id, repository_owner, repository_name,
    pull_request_id, pull_request_number, status, base_ref, base_sha, head_ref, head_sha
)
VALUES ($1, $2, 9123, 'owner', 'repo', $3, $3, 'OPEN', 'main', 'base', 'feature', 'review-head')`,
					proposalID, workflowID, sequence); err != nil {
					t.Fatal(err)
				}
			}
			insertPreparationJob(t, pool, workflowID, attemptID, 1, workflow.AssignmentGenerationNew, test.role, purpose, expectedHeadSHA, "")

			lease := claimPreparationJob(t, database, ctx)
			spec := preparationSpec("unsafe-persisted-profile", "openai/gpt-5.2")
			stage := workflow.StageImplementation
			name, role, model, instructions := "developer", workflow.RoleDeveloper, "openai/gpt-5.2", "Perform development."
			if test.role == workflow.RoleReviewer {
				stage = workflow.StageReview
				name, role, model, instructions = "reviewer", workflow.RoleReviewer, "anthropic/reviewer", "Perform review."
			}
			updateStagePreparation(&spec, stage, func(preparation *store.ParticipantPreparation) {
				preparation.Profile.Config = agentProfileConfig(name, role, "pi-rpc/v2", model, test.thinking, 0, instructions, test.permissions)
			})

			if _, err := database.PrepareAgentTurn(ctx, lease, spec); !errors.Is(err, agentprofile.ErrInvalidProfile) {
				t.Fatalf("PrepareAgentTurn() error = %v, want Agent Profile policy rejection", err)
			}
			var assignments, sessions, turns, executionJobs int
			if err := pool.QueryRow(ctx, `
SELECT (SELECT count(*) FROM agent_participants WHERE workflow_id = $1),
       (SELECT count(*) FROM agent_sessions AS session
        JOIN agent_participants AS assignment ON assignment.id = session.agent_participant_id
        WHERE assignment.workflow_id = $1),
       (SELECT count(*) FROM agent_turns WHERE workflow_id = $1),
       (SELECT count(*) FROM jobs WHERE workflow_id = $1 AND kind = 'RUN_AGENT_TURN')`,
				workflowID).Scan(&assignments, &sessions, &turns, &executionJobs); err != nil {
				t.Fatal(err)
			}
			job := readStoredJob(t, pool, ctx, lease.ID)
			if assignments != 0 || sessions != 0 || turns != 0 || executionJobs != 0 || job.Status != store.JobLeased {
				t.Fatalf("rejected preparation left assignments=%d sessions=%d turns=%d execution jobs=%d job=%s; want 0, 0, 0, 0, LEASED",
					assignments, sessions, turns, executionJobs, job.Status)
			}
		})
	}
}

func TestPrepareAgentTurnPreservesMaxThinking(t *testing.T) {
	databases, _ := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	triggerPreparationWorkflow(t, database, ctx, "61000000-0000-4000-8000-000000000099", "62000000-0000-4000-8000-000000000099")
	spec := preparationSpec("max-profile", "openai/gpt-5.2")
	updateStagePreparation(&spec, workflow.StageImplementation, func(preparation *store.ParticipantPreparation) {
		preparation.Profile.Config = agentProfileConfig("developer", workflow.RoleDeveloper, "pi-rpc/v2", "openai/gpt-5.2", "max", 0, "Perform development.", map[string]string{"read": "allow"})
	})
	prepared, err := database.PrepareAgentTurn(ctx, claimPreparationJob(t, database, ctx), spec)
	if err != nil {
		t.Fatalf("PrepareAgentTurn() with max thinking error = %v", err)
	}
	var stored struct {
		Thinking string `json:"thinking"`
	}
	if err := json.Unmarshal(prepared.Turn.AgentProfileConfig, &stored); err != nil || stored.Thinking != "max" {
		t.Fatalf("prepared Turn thinking = (%q, %v), want max", stored.Thinking, err)
	}
	if !strings.Contains(string(prepared.Turn.AgentProfileConfig), `"thinking":"max"`) {
		t.Fatalf("prepared Turn config does not preserve max: %s", prepared.Turn.AgentProfileConfig)
	}
}

func TestClaimAndAcquireAgentTurnAllowsLaterTurnToRecoverUnboundCreatingSession(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	application := triggerPreparationWorkflow(t, database, ctx, "61000000-0000-4000-8000-000000000009", "62000000-0000-4000-8000-000000000009")
	first := prepareTurn(t, database, ctx, claimPreparationJob(t, database, ctx), "profile-1", "openai/one")
	if _, err := pool.Exec(ctx, `UPDATE agent_turns SET status = 'FAILED', active = FALSE WHERE id = $1`, first.Turn.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE jobs SET status = 'SUCCEEDED' WHERE id = $1`, first.Job.ID); err != nil {
		t.Fatal(err)
	}
	setWorkflowRevision(t, pool, application.WorkflowID, 2)
	insertPreparationJob(t, pool, application.WorkflowID, first.Turn.WorkflowAttemptID, 2,
		workflow.AssignmentGenerationCurrent, workflow.RoleDeveloper, workflow.TurnPurposeRequestedChanges, "", "")
	second := prepareTurn(t, database, ctx, claimPreparationJob(t, database, ctx), "profile-2", "openai/two")
	if second.Turn.TurnNumber != 2 || second.Session.Status != store.AgentSessionCreating {
		t.Fatalf("second preparation = %#v, want turn 2 on CREATING Session", second)
	}
	job := agentTurnExecutionJob(t, pool, ctx, second.Turn)
	lease, err := acquireFixtureAgentTurn(t, database, pool, ctx, job, second.Turn.ControlRevision, "runtime", time.Second, 1)
	if err != nil {
		t.Fatalf("ClaimAndAcquireAgentTurn() for later CREATING turn error = %v", err)
	}
	if lease.ID != second.Turn.ID || lease.AgentSessionID != first.Session.ID {
		t.Fatalf("ClaimAndAcquireAgentTurn() lease = %#v, want second turn on original Session", lease)
	}
}

func TestFakeHumanControllerFencesAutomationDrainsMutationsAndReturnsControl(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	triggerPreparationWorkflow(t, database, ctx, "61000000-0000-4000-8000-000000000019", "62000000-0000-4000-8000-000000000019")
	prepared := prepareTurn(t, database, ctx, claimPreparationJob(t, database, ctx), "profile-1", "openai/one")
	lease := acquireAndBindTurn(t, database, pool, ctx, prepared, "developer-runtime")
	active, err := database.GetAgentSession(ctx, prepared.Session.ID)
	if err != nil {
		t.Fatalf("GetAgentSession() error = %v", err)
	}
	if err := database.OpenMutationAdmission(ctx, lease); err != nil {
		t.Fatalf("OpenMutationAdmission() error = %v", err)
	}
	mutation, err := database.ReserveMutation(ctx, lease, store.MutationSpec{
		OperationID: "github:comment:human-handoff", ToolName: "comment_on_issue", Request: json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("ReserveMutation() error = %v", err)
	}
	if _, err := database.StartMutation(ctx, lease, mutation.ID); err != nil {
		t.Fatalf("StartMutation() error = %v", err)
	}
	client := newFakeHumanControllerClient()
	client.ready = preparedRuntimeReady(active.RuntimeSessionID)
	automationCtx, cancelAutomation := context.WithCancel(ctx)
	automationDone := make(chan error, 1)
	go func() {
		_, promptErr := agentTurnCoordinator(t, database, lease, active).Prompt(automationCtx, session.RuntimePromptRequest{
			Session: active.SessionRecord(), Connection: client, Text: "automation prompt", Sink: agentevent.NoopSink{},
		})
		automationDone <- promptErr
	}()
	<-client.automationStarted
	if _, err := database.TransferAgentSessionControl(ctx, active.ID, active.ControlRevision, store.SessionControlHuman, "human-1"); !errors.Is(err, store.ErrAgentTurnActive) {
		t.Fatalf("TransferAgentSessionControl() during active prompt error = %v, want ErrAgentTurnActive", err)
	}
	cancelAutomation()
	if err := <-automationDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled automation Prompt() error = %v, want context.Canceled", err)
	}
	if err := database.CompleteMutation(ctx, lease, mutation.ID, json.RawMessage(`{"comment_id":42}`)); err != nil {
		t.Fatalf("CompleteMutation() error = %v", err)
	}
	if err := database.CloseMutationAdmission(ctx, lease); err != nil {
		t.Fatalf("CloseMutationAdmission() error = %v", err)
	}
	if err := store.FinishLiveAgentTurnForTest(ctx, database, lease, store.AgentTurnCompletion{Status: store.AgentTurnFailed}); err != nil {
		t.Fatalf("FinishLiveAgentTurnForTest() error = %v", err)
	}

	human, err := database.TransferAgentSessionControl(ctx, active.ID, active.ControlRevision, store.SessionControlHuman, "human-1")
	if err != nil {
		t.Fatalf("TransferAgentSessionControl() to human error = %v", err)
	}
	if _, err := agentTurnCoordinator(t, database, lease, active).Prompt(ctx, session.RuntimePromptRequest{
		Session: active.SessionRecord(), Connection: client, Text: "stale automation", Sink: agentevent.NoopSink{},
	}); !errors.Is(err, store.ErrAgentTurnFenceLost) {
		t.Fatalf("stale automation Prompt() error = %v, want ErrAgentTurnFenceLost", err)
	}
	if human.ControlOwner != store.SessionControlHuman || human.ControlRevision != active.ControlRevision+1 ||
		human.ControllerID != "human-1" || human.ControlAcquiredAt == nil {
		t.Fatalf("human control = %#v", human)
	}
	coordinator := session.NewHumanPromptCoordinator(database.HumanPromptAdmission())
	staleRevision := human
	staleRevision.ControlRevision--
	if _, err := coordinator.HumanPrompt(ctx, session.RuntimeHumanPromptRequest{
		Session: staleRevision.SessionRecord(), Connect: humanRuntimeConnect(human, client), Text: "stale human revision", Sink: agentevent.NoopSink{},
	}); !errors.Is(err, store.ErrAgentSessionControlFenceLost) {
		t.Fatalf("HumanPrompt() stale revision error = %v, want ErrAgentSessionControlFenceLost", err)
	}
	staleRuntime := human
	staleRuntime.RuntimeSessionID = "stale-runtime-session"
	if _, err := coordinator.HumanPrompt(ctx, session.RuntimeHumanPromptRequest{
		Session: staleRuntime.SessionRecord(), Connect: humanRuntimeConnect(human, client), Text: "stale human runtime identity", Sink: agentevent.NoopSink{},
	}); !errors.Is(err, store.ErrAgentSessionRuntimeConflict) {
		t.Fatalf("HumanPrompt() stale runtime identity error = %v, want ErrAgentSessionRuntimeConflict", err)
	}
	humanDone := make(chan error, 1)
	go func() {
		_, promptErr := coordinator.HumanPrompt(ctx, session.RuntimeHumanPromptRequest{
			Session: human.SessionRecord(), Connect: humanRuntimeConnect(human, client), Text: "human follow-up", Sink: agentevent.NoopSink{},
			LeaseDuration: 80 * time.Millisecond, HeartbeatInterval: 20 * time.Millisecond,
		})
		humanDone <- promptErr
	}()
	<-client.humanStarted
	time.Sleep(100 * time.Millisecond)
	if _, err := database.TransferAgentSessionControl(ctx, human.ID, human.ControlRevision, store.SessionControlAutomation, "orchestrator"); !errors.Is(err, store.ErrHumanPromptLeaseActive) {
		t.Fatalf("TransferAgentSessionControl() during human prompt error = %v, want ErrHumanPromptLeaseActive", err)
	}
	blockedSpec := prepared.Turn.AgentTurnSpec
	blockedSpec.ControlRevision = human.ControlRevision
	if _, err := prepareFixtureAgentTurn(t, database, pool, ctx, blockedSpec); !errors.Is(err, store.ErrAgentTurnPreparationFenceLost) {
		t.Fatalf("PrepareAgentTurn() under human control error = %v, want ErrAgentTurnPreparationFenceLost", err)
	}
	close(client.releaseHuman)
	if err := <-humanDone; err != nil {
		t.Fatalf("human Prompt() error = %v", err)
	}
	automation, err := database.TransferAgentSessionControl(ctx, human.ID, human.ControlRevision, store.SessionControlAutomation, "orchestrator")
	if err != nil {
		t.Fatalf("TransferAgentSessionControl() to automation error = %v", err)
	}
	client.mutex.Lock()
	historyReplayed, prompts, maxConcurrent := client.historyReplayed, client.prompts, client.maxConcurrentPrompts
	client.mutex.Unlock()
	if !historyReplayed || prompts != 2 || maxConcurrent != 1 {
		t.Fatalf("fake human controller = %#v, want replay before one human prompt and no dual prompts", client)
	}
	if automation.ControlOwner != store.SessionControlAutomation || automation.ControlRevision != human.ControlRevision+1 {
		t.Fatalf("returned control = %#v", automation)
	}
	var promptLeaseCleared bool
	if err := pool.QueryRow(ctx, `
SELECT human_prompt_token IS NULL AND human_prompt_leased_at IS NULL
   AND human_prompt_lease_expires_at IS NULL AND human_prompt_heartbeat_at IS NULL
FROM agent_sessions WHERE id = $1`, human.ID).Scan(&promptLeaseCleared); err != nil || !promptLeaseCleared {
		t.Fatalf("human prompt lease after successful prompt = (%t, %v), want cleared", promptLeaseCleared, err)
	}
}

func TestHumanControlIsUniquePerWorkflow(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	human := prepareHumanControlledSession(t, database, pool, ctx,
		"61000000-0000-4000-8000-000000000093", "62000000-0000-4000-8000-000000000093")
	const participantID = "63000000-0000-4000-8000-000000000093"
	const sessionID = "64000000-0000-4000-8000-000000000093"
	if _, err := pool.Exec(ctx, `
INSERT INTO agent_participants (
    id, workflow_id, role, status, agent_profile_name, runtime_profile_name,
    runtime_profile_version, runtime_profile_content_sha256, runtime_image_digest, runtime_state_path
)
SELECT $2, workflow_id, 'REVIEWER', 'ACTIVE', 'reviewer', 'pi-rpc', 'v2',
       runtime_profile_content_sha256, runtime_image_digest, $3
FROM agent_sessions WHERE id = $1`, human.ID, participantID, "assignment-"+participantID+"/runtime-state"); err != nil {
		t.Fatalf("insert second Agent Participant: %v", err)
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO agent_sessions (
    id, agent_participant_id, session_number, runtime_session_id, runtime_profile_name,
    runtime_profile_version, runtime_profile_content_sha256, runtime_image_digest, runtime_state_path, status, runtime_capabilities
)
VALUES ($1::uuid, $2, 1, ($1::uuid)::text, 'pi-rpc', 'v2', $5, $6, $3, 'ACTIVE', $4)`,
		sessionID, participantID, "assignment-"+participantID+"/runtime-state", preparedRuntimeReady(sessionID).Capabilities, human.RuntimeProfileContentSHA256, human.RuntimeImageDigest); err != nil {
		t.Fatalf("insert second Agent Session: %v", err)
	}

	if _, err := database.TransferAgentSessionControl(ctx, sessionID, 1, store.SessionControlHuman, "human-2"); !errors.Is(err, store.ErrHumanSessionControlActive) {
		t.Fatalf("second human control transfer error = %v, want ErrHumanSessionControlActive", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE agent_sessions SET control_owner = 'HUMAN' WHERE id = $1`, sessionID); err == nil {
		t.Fatal("database allowed a second human-controlled Session in one Workflow")
	}
}

func TestHumanControlHonorsRolePolicy(t *testing.T) {
	postgres := startPostgres(t)
	passwordFile := filepath.Join(t.TempDir(), "database-password")
	if err := os.WriteFile(passwordFile, []byte(postgresPassword), 0o600); err != nil {
		t.Fatal(err)
	}
	definition, err := workflow.NewBuiltinDefinition(role.BuiltinCatalog())
	if err != nil {
		t.Fatal(err)
	}
	reducer, err := workflow.NewReducer(definition, workflow.BuiltinInfrastructureRetryLimit)
	if err != nil {
		t.Fatal(err)
	}
	builtin := role.BuiltinPolicyCatalog()
	developer, _ := builtin.Lookup(role.Developer)
	reviewer, _ := builtin.Lookup(role.Reviewer)
	developer.AllowHumanSessionControl = false
	planner, _ := builtin.Lookup(role.Planner)
	policies, err := role.NewPolicyCatalog(definition.Roles(), []role.Policy{planner, developer, reviewer})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	database, err := openTimedStore(t, ctx, postgres.databaseURL(false), passwordFile, store.Config{Reducer: reducer, Policies: policies, ResultRoutes: legacyResultRoutes})
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	pool := openPool(t, postgres.databaseURL(true))

	triggerPreparationWorkflow(t, database, ctx,
		"61000000-0000-4000-8000-000000000094", "62000000-0000-4000-8000-000000000094")
	prepared := prepareTurn(t, database, ctx, claimPreparationJob(t, database, ctx), "policy-profile", "openai/policy")
	lease := acquireAndBindTurn(t, database, pool, ctx, prepared, "policy-runtime")
	settleAcquiredTurn(t, database, ctx, lease, store.AgentTurnSucceeded)
	active, err := database.GetAgentSession(ctx, prepared.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.TransferAgentSessionControl(ctx, active.ID, active.ControlRevision, store.SessionControlHuman, "human"); !errors.Is(err, store.ErrAgentSessionControlFenceLost) {
		t.Fatalf("human control with denied Role policy error = %v", err)
	}
}

func TestHumanPromptAdmissionLeaseEnforcesFencesAndFailsClosedAfterExpiry(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 2)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	human := prepareHumanControlledSession(t, databases[0], pool, ctx,
		"61000000-0000-4000-8000-000000000020", "62000000-0000-4000-8000-000000000020")

	if _, err := databases[0].AcquireHumanPromptLease(ctx, human.ID, human.ControlRevision-1, human.RuntimeSessionID, time.Second); !errors.Is(err, store.ErrAgentSessionControlFenceLost) {
		t.Fatalf("AcquireHumanPromptLease() stale revision error = %v, want ErrAgentSessionControlFenceLost", err)
	}
	if _, err := databases[0].AcquireHumanPromptLease(ctx, human.ID, human.ControlRevision, "stale-runtime", time.Second); !errors.Is(err, store.ErrAgentSessionRuntimeConflict) {
		t.Fatalf("AcquireHumanPromptLease() stale runtime ID error = %v, want ErrAgentSessionRuntimeConflict", err)
	}

	first, err := databases[0].AcquireHumanPromptLease(ctx, human.ID, human.ControlRevision, human.RuntimeSessionID, 80*time.Millisecond)
	if err != nil {
		t.Fatalf("AcquireHumanPromptLease() error = %v", err)
	}
	if _, err := databases[1].AcquireHumanPromptLease(ctx, human.ID, human.ControlRevision, human.RuntimeSessionID, time.Second); !errors.Is(err, store.ErrHumanPromptLeaseActive) {
		t.Fatalf("duplicate AcquireHumanPromptLease() error = %v, want ErrHumanPromptLeaseActive", err)
	}
	if err := databases[0].HeartbeatHumanPromptLease(ctx, first, 180*time.Millisecond); err != nil {
		t.Fatalf("HeartbeatHumanPromptLease() error = %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	if _, err := databases[1].TransferAgentSessionControl(ctx, human.ID, human.ControlRevision, store.SessionControlAutomation, "orchestrator"); !errors.Is(err, store.ErrHumanPromptLeaseActive) {
		t.Fatalf("TransferAgentSessionControl() during renewed lease error = %v, want ErrHumanPromptLeaseActive", err)
	}
	if err := databases[0].ReleaseHumanPromptLease(ctx, first); err != nil {
		t.Fatalf("ReleaseHumanPromptLease() error = %v", err)
	}

	expiring, err := databases[0].AcquireHumanPromptLease(ctx, human.ID, human.ControlRevision, human.RuntimeSessionID, 40*time.Millisecond)
	if err != nil {
		t.Fatalf("AcquireHumanPromptLease() for expiry error = %v", err)
	}
	time.Sleep(80 * time.Millisecond)
	if _, err := databases[1].AcquireHumanPromptLease(ctx, human.ID, human.ControlRevision, human.RuntimeSessionID, time.Second); !errors.Is(err, store.ErrHumanPromptAdmissionUncertain) {
		t.Fatalf("AcquireHumanPromptLease() after expiry error = %v, want ErrHumanPromptAdmissionUncertain", err)
	}
	if err := databases[0].HeartbeatHumanPromptLease(ctx, expiring, time.Second); !errors.Is(err, store.ErrHumanPromptLeaseLost) {
		t.Fatalf("HeartbeatHumanPromptLease() after expiry error = %v, want ErrHumanPromptLeaseLost", err)
	}
	if _, err := databases[1].TransferAgentSessionControl(ctx, human.ID, human.ControlRevision, store.SessionControlAutomation, "orchestrator"); !errors.Is(err, store.ErrHumanPromptAdmissionUncertain) {
		t.Fatalf("TransferAgentSessionControl() after expiry error = %v, want ErrHumanPromptAdmissionUncertain", err)
	}
	if err := databases[0].ReleaseHumanPromptLease(ctx, expiring); err != nil {
		t.Fatalf("ReleaseHumanPromptLease() for exact expired token error = %v", err)
	}

	afterRelease, err := databases[1].AcquireHumanPromptLease(ctx, human.ID, human.ControlRevision, human.RuntimeSessionID, time.Second)
	if err != nil {
		t.Fatalf("AcquireHumanPromptLease() after exact release error = %v", err)
	}
	if afterRelease.Token == expiring.Token {
		t.Fatal("new human prompt lease reused the released token")
	}
	if err := databases[1].ReleaseHumanPromptLease(ctx, afterRelease); err != nil {
		t.Fatalf("ReleaseHumanPromptLease() for new lease error = %v", err)
	}
	if _, err := databases[1].TransferAgentSessionControl(ctx, human.ID, human.ControlRevision, store.SessionControlAutomation, "orchestrator"); err != nil {
		t.Fatalf("TransferAgentSessionControl() after exact release error = %v", err)
	}
}

func TestHumanPromptCoordinatorReleasesLeaseAfterRuntimeError(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	human := prepareHumanControlledSession(t, databases[0], pool, ctx,
		"61000000-0000-4000-8000-000000000021", "62000000-0000-4000-8000-000000000021")
	replayClient := newBlockingReplayHumanPromptClient()
	replayDone := make(chan error, 1)
	go func() {
		_, err := session.NewHumanPromptCoordinator(databases[0].HumanPromptAdmission()).HumanPrompt(ctx, session.RuntimeHumanPromptRequest{
			Session: human.SessionRecord(), Connect: humanRuntimeConnect(human, replayClient), Text: "after replay", Sink: agentevent.NoopSink{},
			LeaseDuration: 80 * time.Millisecond, HeartbeatInterval: 20 * time.Millisecond,
		})
		replayDone <- err
	}()
	<-replayClient.replayStarted
	time.Sleep(100 * time.Millisecond)
	if _, err := databases[0].TransferAgentSessionControl(ctx, human.ID, human.ControlRevision, store.SessionControlAutomation, "orchestrator"); !errors.Is(err, store.ErrHumanPromptLeaseActive) {
		t.Fatalf("TransferAgentSessionControl() during history replay error = %v, want ErrHumanPromptLeaseActive", err)
	}
	close(replayClient.releaseReplay)
	if err := <-replayDone; err != nil {
		t.Fatalf("HumanPrompt() after blocked replay error = %v", err)
	}

	want := errors.New("runtime prompt failed")
	client := &failingHumanPromptClient{promptErr: want}

	if _, err := session.NewHumanPromptCoordinator(databases[0].HumanPromptAdmission()).HumanPrompt(ctx, session.RuntimeHumanPromptRequest{
		Session: human.SessionRecord(), Connect: humanRuntimeConnect(human, client), Text: "fail", Sink: agentevent.NoopSink{},
	}); !errors.Is(err, want) {
		t.Fatalf("HumanPrompt() error = %v, want runtime error", err)
	}
	var promptLeaseCleared bool
	if err := pool.QueryRow(ctx, `SELECT human_prompt_token IS NULL FROM agent_sessions WHERE id = $1`, human.ID).Scan(&promptLeaseCleared); err != nil || !promptLeaseCleared {
		t.Fatalf("human prompt lease after runtime error = (%t, %v), want cleared", promptLeaseCleared, err)
	}
}

func TestHumanPromptCoordinatorCancelsRuntimeWhenHeartbeatLosesFence(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	human := prepareHumanControlledSession(t, databases[0], pool, ctx,
		"61000000-0000-4000-8000-000000000022", "62000000-0000-4000-8000-000000000022")
	client := newFakeHumanControllerClient()
	done := make(chan error, 1)
	go func() {
		_, err := session.NewHumanPromptCoordinator(databases[0].HumanPromptAdmission()).HumanPrompt(ctx, session.RuntimeHumanPromptRequest{
			Session: human.SessionRecord(), Connect: humanRuntimeConnect(human, client), Text: "human follow-up", Sink: agentevent.NoopSink{},
			LeaseDuration: 150 * time.Millisecond, HeartbeatInterval: 20 * time.Millisecond,
		})
		done <- err
	}()
	<-client.humanStarted
	if _, err := pool.Exec(ctx, `
UPDATE agent_sessions
SET human_prompt_token = '69000000-0000-4000-8000-000000000001'
WHERE id = $1`, human.ID); err != nil {
		t.Fatalf("replace human prompt fence: %v", err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, store.ErrHumanPromptLeaseLost) || !errors.Is(err, session.ErrHumanPromptOutcomeUncertain) {
			t.Fatalf("HumanPrompt() after heartbeat fence loss error = %v, want lease loss and uncertain outcome", err)
		}
	case <-ctx.Done():
		t.Fatal("HumanPrompt() did not cancel runtime after heartbeat fence loss")
	}
	var retainedToken string
	if err := pool.QueryRow(ctx, `SELECT human_prompt_token::text FROM agent_sessions WHERE id = $1`, human.ID).Scan(&retainedToken); err != nil || retainedToken != "69000000-0000-4000-8000-000000000001" {
		t.Fatalf("uncertain prompt admission token = (%q, %v), want retained replacement fence", retainedToken, err)
	}
}

type fakeHumanControllerClient struct {
	runtimeControlConnection
	mutex                sync.Mutex
	historyReplayed      bool
	prompts              int
	activePrompts        int
	maxConcurrentPrompts int
	automationStarted    chan struct{}
	humanStarted         chan struct{}
	releaseHuman         chan struct{}
}

type failingHumanPromptClient struct {
	runtimeControlConnection
	promptErr error
}

type blockingReplayHumanPromptClient struct {
	runtimeControlConnection
	replayStarted chan struct{}
	releaseReplay chan struct{}
}

func newBlockingReplayHumanPromptClient() *blockingReplayHumanPromptClient {
	return &blockingReplayHumanPromptClient{replayStarted: make(chan struct{}), releaseReplay: make(chan struct{})}
}

func (client *blockingReplayHumanPromptClient) Replay(ctx context.Context, cursor agent.HistoryCursor, _ agentevent.Sink) (agent.HistoryCursor, error) {
	close(client.replayStarted)
	select {
	case <-client.releaseReplay:
		return cursor, nil
	case <-ctx.Done():
		return cursor, ctx.Err()
	}
}

func (*blockingReplayHumanPromptClient) Prompt(context.Context, string, agentevent.Sink) (agent.Outcome, error) {
	return agent.Outcome{Admitted: true, Status: agent.Completed}, nil
}

func (client *failingHumanPromptClient) Prompt(context.Context, string, agentevent.Sink) (agent.Outcome, error) {
	return agent.Outcome{Admitted: true, Status: agent.Failed}, client.promptErr
}

func newFakeHumanControllerClient() *fakeHumanControllerClient {
	return &fakeHumanControllerClient{
		automationStarted: make(chan struct{}), humanStarted: make(chan struct{}), releaseHuman: make(chan struct{}),
	}
}

func (client *fakeHumanControllerClient) Replay(_ context.Context, cursor agent.HistoryCursor, _ agentevent.Sink) (agent.HistoryCursor, error) {
	client.mutex.Lock()
	defer client.mutex.Unlock()
	client.historyReplayed = true
	return cursor, nil
}

func (client *fakeHumanControllerClient) Prompt(ctx context.Context, text string, _ agentevent.Sink) (agent.Outcome, error) {
	client.mutex.Lock()
	client.activePrompts++
	if client.activePrompts > client.maxConcurrentPrompts {
		client.maxConcurrentPrompts = client.activePrompts
	}
	client.prompts++
	human := text == "human follow-up"
	if human && !client.historyReplayed {
		client.activePrompts--
		client.mutex.Unlock()
		return agent.Outcome{Status: agent.Rejected}, errors.New("history was not replayed")
	}
	client.mutex.Unlock()
	if human {
		close(client.humanStarted)
		select {
		case <-client.releaseHuman:
		case <-ctx.Done():
		}
	} else {
		close(client.automationStarted)
		<-ctx.Done()
	}
	client.mutex.Lock()
	client.activePrompts--
	client.mutex.Unlock()
	if err := ctx.Err(); err != nil {
		return agent.Outcome{Admitted: true, Status: agent.Unknown}, err
	}
	return agent.Outcome{Admitted: true, Status: agent.Completed}, nil
}

type runtimeControlConnection struct {
	ready agent.Ready
}

func (connection *runtimeControlConnection) Prepare(context.Context) (agent.Ready, error) {
	return connection.ready, nil
}
func (connection *runtimeControlConnection) PreparedSessionID() string {
	return connection.ready.RuntimeSessionID
}
func (connection *runtimeControlConnection) setReady(ready agent.Ready)   { connection.ready = ready }
func (*runtimeControlConnection) SetAgentEventContext(agentevent.Context) {}
func (*runtimeControlConnection) Replay(_ context.Context, cursor agent.HistoryCursor, _ agentevent.Sink) (agent.HistoryCursor, error) {
	return cursor, nil
}
func (*runtimeControlConnection) Cancel(context.Context) error { return nil }
func (*runtimeControlConnection) Close() error                 { return nil }

// agentTurnCoordinator binds Session coordination to the claimed lease through
// the PostgreSQL adapter, as the execution owner does at launch.
func agentTurnCoordinator(t *testing.T, database *store.Store, lease store.AgentTurnLease, s store.AgentSession) *session.RuntimeCoordinator {
	t.Helper()
	turn, err := database.AgentTurnSession(lease, execution.Key{
		AssignmentID: lease.AgentParticipantID, AgentSessionID: lease.AgentSessionID, AgentTurnID: lease.ID, ExecutionEpoch: lease.ExecutionEpoch,
		RuntimeProfileName: s.RuntimeProfileName, RuntimeProfileVersion: s.RuntimeProfileVersion,
	})
	if err != nil {
		t.Fatalf("AgentTurnSession() error = %v", err)
	}
	return session.NewRuntimeCoordinator(turn, session.Correlation{WorkflowID: lease.JobLease.WorkflowID, RetryOfTurnID: lease.RetryOfTurnID})
}

func humanRuntimeConnect(s store.AgentSession, connection interface {
	agent.Connection
	setReady(agent.Ready)
}) agent.Connect {
	return func(_ context.Context, identity agent.SessionIdentity) (agent.Connection, error) {
		if identity.AgentSessionID != s.ID || identity.RuntimeSessionID != s.RuntimeSessionID || !identity.MustExist {
			return nil, agent.ErrSession
		}
		connection.setReady(agent.Ready{RuntimeSessionID: identity.RuntimeSessionID, Capabilities: s.RuntimeCapabilities, Disposition: "continued"})
		return connection, nil
	}
}

func TestPrepareAgentTurnReusesReturningAndRetainedSessionsAndReplacesNewGeneration(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	application := triggerPreparationWorkflow(t, database, ctx, "61000000-0000-4000-8000-000000000008", "62000000-0000-4000-8000-000000000008")
	first := prepareTurn(t, database, ctx, claimPreparationJob(t, database, ctx), "profile-1", "openai/one")
	firstLease := acquireAndBindTurn(t, database, pool, ctx, first, "developer-runtime")
	settleAcquiredTurn(t, database, ctx, firstLease, store.AgentTurnSucceeded)

	setWorkflowRevision(t, pool, application.WorkflowID, 2)
	insertPreparationJob(t, pool, application.WorkflowID, first.Turn.WorkflowAttemptID, 2,
		workflow.AssignmentGenerationCurrent, workflow.RoleDeveloper, workflow.TurnPurposeRequestedChanges, "", "")
	returningJob := claimPreparationJob(t, database, ctx)
	if _, err := pool.Exec(ctx, `
UPDATE agent_sessions SET runtime_profile_content_sha256 = $2 WHERE id = $1`,
		first.Session.ID, strings.Repeat("c", 64)); err != nil {
		t.Fatal(err)
	}
	if _, err := database.PrepareAgentTurn(ctx, returningJob, preparationSpec("profile-2", "openai/two")); !errors.Is(err, store.ErrParticipantConfigurationConflict) {
		t.Fatalf("PrepareAgentTurn() with Session Runtime Profile hash drift error = %v, want ErrParticipantConfigurationConflict", err)
	}
	if _, err := pool.Exec(ctx, `
UPDATE agent_sessions SET runtime_profile_content_sha256 = $2 WHERE id = $1`,
		first.Session.ID, first.Participant.RuntimeProfileContentSHA256); err != nil {
		t.Fatal(err)
	}
	returning := prepareTurn(t, database, ctx, returningJob, "profile-2", "openai/two")
	if returning.Participant.ID != first.Participant.ID || returning.Session.ID != first.Session.ID ||
		returning.Session.RuntimeSessionID != first.Session.ID || len(returning.Session.RuntimeCapabilities) == 0 || returning.Turn.ExecutionEpoch != 2 {
		t.Fatalf("returning preparation = %#v, want reused identity and epoch 2", returning)
	}
	returningLease := acquireAndBindTurn(t, database, pool, ctx, returning, "developer-runtime")
	settleAcquiredTurn(t, database, ctx, returningLease, store.AgentTurnSucceeded)

	if _, err := pool.Exec(ctx, `
UPDATE agent_participants SET status = 'COMPLETED', completed_at = clock_timestamp(), retention_until = clock_timestamp() + interval '1 day'
WHERE workflow_id = $1`, application.WorkflowID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE agent_sessions SET status = 'RETAINED', retained_at = clock_timestamp() WHERE id = $1`, first.Session.ID); err != nil {
		t.Fatal(err)
	}
	setWorkflowRevision(t, pool, application.WorkflowID, 3)
	insertPreparationJob(t, pool, application.WorkflowID, first.Turn.WorkflowAttemptID, 3,
		workflow.AssignmentGenerationRetained, workflow.RoleDeveloper, workflow.TurnPurposeRequestedChanges, "", "")
	retained := prepareTurn(t, database, ctx, claimPreparationJob(t, database, ctx), "profile-3", "openai/three")
	if retained.Participant.ID != first.Participant.ID || retained.Session.ID != first.Session.ID ||
		retained.Session.Status != store.AgentSessionActive || retained.Session.RuntimeSessionID != first.Session.ID || len(retained.Session.RuntimeCapabilities) == 0 {
		t.Fatalf("retained preparation = %#v, want reactivated durable identity", retained)
	}
	retainedLease := acquireAndBindTurn(t, database, pool, ctx, retained, "developer-runtime")
	settleAcquiredTurn(t, database, ctx, retainedLease, store.AgentTurnSucceeded)

	setWorkflowRevision(t, pool, application.WorkflowID, 4)
	insertPreparationJob(t, pool, application.WorkflowID, first.Turn.WorkflowAttemptID, 4,
		workflow.AssignmentGenerationNew, workflow.RoleDeveloper, workflow.TurnPurposeRequestedChanges, "", "")
	newGeneration := prepareTurn(t, database, ctx, claimPreparationJob(t, database, ctx), "profile-4", "openai/four")
	if newGeneration.Participant.ID == first.Participant.ID || newGeneration.Session.ID == first.Session.ID ||
		newGeneration.Participant.Generation != 2 || newGeneration.Session.Status != store.AgentSessionCreating {
		t.Fatalf("new-generation preparation = %#v", newGeneration)
	}
	assignments, err := database.ListAgentParticipants(ctx, application.WorkflowID)
	if err != nil || len(assignments) != 2 {
		t.Fatalf("all Participant generations = (%#v, %v), want two lazy records", assignments, err)
	}
}

func TestPrepareAgentTurnInheritsOperationLineageAcrossRetryChain(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	application := triggerPreparationWorkflow(t, database, ctx, "61000000-0000-4000-8000-000000000043", "62000000-0000-4000-8000-000000000043")
	root := prepareTurn(t, database, ctx, claimPreparationJob(t, database, ctx), "lineage-root", "openai/root")
	rootLease := acquireAndBindTurn(t, database, pool, ctx, root, "lineage-session")
	settleAcquiredTurn(t, database, ctx, rootLease, store.AgentTurnFailed)

	prepareRetry := func(revision int64, target store.AgentTurn, profile string) store.AgentTurnPreparationCommit {
		t.Helper()
		setWorkflowRevision(t, pool, application.WorkflowID, revision)
		insertPreparationJob(t, pool, application.WorkflowID, root.Turn.WorkflowAttemptID, revision,
			workflow.AssignmentGenerationCurrent, workflow.RoleDeveloper, workflow.TurnPurposeRetry, "", target.ID)
		return prepareTurn(t, database, ctx, claimPreparationJob(t, database, ctx), profile, "openai/retry")
	}

	firstRetry := prepareRetry(2, root.Turn, "lineage-retry-1")
	firstRetryLease := acquireAndBindTurn(t, database, pool, ctx, firstRetry, "lineage-session")
	settleAcquiredTurn(t, database, ctx, firstRetryLease, store.AgentTurnFailed)
	secondRetry := prepareRetry(3, firstRetry.Turn, "lineage-retry-2")

	var rootLineage, firstRetryLineage, secondRetryLineage string
	if err := pool.QueryRow(ctx, `
SELECT root.operation_lineage_id::text, first_retry.operation_lineage_id::text,
       second_retry.operation_lineage_id::text
FROM agent_turns AS root
JOIN agent_turns AS first_retry ON first_retry.id = $2
JOIN agent_turns AS second_retry ON second_retry.id = $3
WHERE root.id = $1`, root.Turn.ID, firstRetry.Turn.ID, secondRetry.Turn.ID).Scan(
		&rootLineage, &firstRetryLineage, &secondRetryLineage,
	); err != nil {
		t.Fatal(err)
	}
	if rootLineage != root.Turn.ID || firstRetryLineage != root.Turn.ID || secondRetryLineage != root.Turn.ID {
		t.Errorf("prepared operation lineages = root %s, first retry %s, second retry %s; want %s", rootLineage, firstRetryLineage, secondRetryLineage, root.Turn.ID)
	}
}

func TestRuntimeProfilePlatformDriftCreatesConfigurationConflictAndHumanHandoff(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	application := triggerPreparationWorkflow(t, database, ctx, "61000000-0000-4000-8000-000000000011", "62000000-0000-4000-8000-000000000011")
	const image = "registry.example/omnigrex/pi@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	amd64Profile, err := runtimeprofile.NewPiV2(image, runtimeprofile.Platform{OS: "linux", Arch: "amd64"})
	if err != nil {
		t.Fatal(err)
	}
	arm64Profile, err := runtimeprofile.NewCandidatePiV2(image, runtimeprofile.Platform{OS: "linux", Arch: "arm64"})
	if err != nil {
		t.Fatal(err)
	}
	if amd64Profile.ContentSHA256() == arm64Profile.ContentSHA256() {
		t.Fatal("Runtime Profiles for different platforms have the same content hash")
	}
	bindings := preparationBindings()
	developerBinding := bindings[workflow.RoleDeveloper]
	developerBinding.RuntimeImageDigest = image
	developerBinding.RuntimeProfileContentSHA256 = amd64Profile.ContentSHA256()
	bindings[workflow.RoleDeveloper] = developerBinding
	for index, role := range []workflow.Role{workflow.RoleDeveloper, workflow.RoleReviewer} {
		binding := bindings[role]
		assignmentID := fmt.Sprintf("63000000-0000-4000-8000-%012d", 11+index)
		if _, err := pool.Exec(ctx, `
INSERT INTO agent_participants (
    id, workflow_id, role, status, agent_profile_name, runtime_profile_name,
    runtime_profile_version, runtime_profile_content_sha256, runtime_image_digest, runtime_state_path
)
VALUES ($1, $2, $3, 'ACTIVE', $4, $5, $6, $7, $8, $9)`, assignmentID,
			application.WorkflowID, role, binding.AgentProfileName, binding.RuntimeProfileName,
			binding.RuntimeProfileVersion, binding.RuntimeProfileContentSHA256,
			binding.RuntimeImageDigest, "/state/"+assignmentID); err != nil {
			t.Fatalf("seed %s Assignment: %v", role, err)
		}
	}
	if _, err := pool.Exec(ctx, `
UPDATE jobs
SET payload = jsonb_set(payload, '{mode}', '"CURRENT"'::jsonb)
WHERE workflow_id = $1 AND kind = 'PREPARE_AGENT_TURN'`, application.WorkflowID); err != nil {
		t.Fatalf("prepare current-generation Job: %v", err)
	}
	lease := claimPreparationJob(t, database, ctx)
	matching := preparationSpec("matching-profile", "openai/matching")
	updateStagePreparation(&matching, workflow.StageImplementation, func(preparation *store.ParticipantPreparation) { preparation.Binding = developerBinding })
	conflicting := matching
	updateStagePreparation(&conflicting, workflow.StageImplementation, func(preparation *store.ParticipantPreparation) {
		preparation.Binding.RuntimeProfileContentSHA256 = arm64Profile.ContentSHA256()
	})

	if _, err := database.PrepareAgentTurn(ctx, lease, conflicting); !errors.Is(err, store.ErrParticipantConfigurationConflict) {
		t.Fatalf("PrepareAgentTurn() error = %v, want ErrParticipantConfigurationConflict", err)
	}
	if _, err := database.AcknowledgeParticipantConfigurationConflict(ctx, lease, matching); !errors.Is(err, store.ErrAgentTurnPreparationFenceLost) {
		t.Fatalf("acknowledgement without a current conflict error = %v, want ErrAgentTurnPreparationFenceLost", err)
	}
	stale := lease
	stale.LeaseOwner = "stale-preparation-worker"
	if _, err := database.AcknowledgeParticipantConfigurationConflict(ctx, stale, conflicting); !errors.Is(err, store.ErrAgentTurnPreparationFenceLost) {
		t.Fatalf("stale acknowledgement error = %v, want ErrAgentTurnPreparationFenceLost", err)
	}

	handoff, err := database.AcknowledgeParticipantConfigurationConflict(ctx, lease, conflicting)
	if err != nil {
		t.Fatalf("AcknowledgeParticipantConfigurationConflict() error = %v", err)
	}
	if handoff.JobID != lease.ID || handoff.WorkflowID != application.WorkflowID ||
		handoff.WorkflowAttemptID != lease.WorkflowAttemptID || handoff.Role != workflow.RoleDeveloper ||
		handoff.WorkflowRevision != 2 {
		t.Fatalf("configuration handoff = %#v", handoff)
	}
	if _, err := database.AcknowledgeParticipantConfigurationConflict(ctx, lease, conflicting); !errors.Is(err, store.ErrAgentTurnPreparationFenceLost) {
		t.Fatalf("duplicate acknowledgement error = %v, want ErrAgentTurnPreparationFenceLost", err)
	}

	var workflowStatus, desiredAssignmentStatus, workflowReason, attemptReason, preparationStatus, preparationAttemptStatus string
	var revision int64
	if err := pool.QueryRow(ctx, `
SELECT workflow.status, workflow.state_revision, workflow.desired_assignment_status,
       workflow.human_handoff_reason, attempt.human_handoff_reason, preparation.status,
       preparation_attempt.status
FROM workflows AS workflow
JOIN workflow_attempts AS attempt ON attempt.id = $2
JOIN jobs AS preparation ON preparation.id = $3
JOIN job_attempts AS preparation_attempt
  ON preparation_attempt.job_id = preparation.id AND preparation_attempt.attempt_number = $4
WHERE workflow.id = $1`, application.WorkflowID, lease.WorkflowAttemptID, lease.ID, lease.Attempt).Scan(
		&workflowStatus, &revision, &desiredAssignmentStatus, &workflowReason, &attemptReason,
		&preparationStatus, &preparationAttemptStatus,
	); err != nil {
		t.Fatalf("read durable configuration handoff: %v", err)
	}
	if workflowStatus != string(workflow.StateNeedsHuman) || revision != 2 ||
		desiredAssignmentStatus != string(workflow.AssignmentWaitingForHuman) ||
		workflowReason != string(workflow.ReasonAssignmentConfigurationConflict) ||
		attemptReason != string(workflow.ReasonAssignmentConfigurationConflict) ||
		preparationStatus != string(store.JobSucceeded) || preparationAttemptStatus != string(store.JobSucceeded) {
		t.Errorf("durable handoff = state %s@%d, desired %s, reasons %s/%s, preparation %s/%s",
			workflowStatus, revision, desiredAssignmentStatus, workflowReason, attemptReason,
			preparationStatus, preparationAttemptStatus)
	}
	var waitingAssignments, unchangedBindings, turns, runJobs int
	if err := pool.QueryRow(ctx, `
SELECT count(*) FILTER (WHERE status = 'WAITING_FOR_HUMAN'),
       count(*) FILTER (WHERE runtime_profile_content_sha256 <> $2)
FROM agent_participants WHERE workflow_id = $1`, application.WorkflowID, arm64Profile.ContentSHA256()).Scan(&waitingAssignments, &unchangedBindings); err != nil {
		t.Fatalf("read acknowledged Assignments: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent_turns WHERE workflow_id = $1`, application.WorkflowID).Scan(&turns); err != nil {
		t.Fatalf("count Agent Turns: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE workflow_id = $1 AND kind = 'RUN_AGENT_TURN'`, application.WorkflowID).Scan(&runJobs); err != nil {
		t.Fatalf("count execution Jobs: %v", err)
	}
	if waitingAssignments != 2 || unchangedBindings != 2 || turns != 0 || runJobs != 0 {
		t.Errorf("conflict acknowledgement left %d waiting Assignments, %d unchanged bindings, %d Turns, and %d execution Jobs; want 2, 2, 0, and 0",
			waitingAssignments, unchangedBindings, turns, runJobs)
	}

	namespace := "prepare-agent-turn:" + lease.ID + ":"
	rows, err := pool.Query(ctx, `
SELECT kind, action_key, idempotency_key, normalized_event_id::text, payload::text
FROM jobs
WHERE workflow_id = $1 AND action_key LIKE $2
ORDER BY kind`, application.WorkflowID, namespace+"%")
	if err != nil {
		t.Fatalf("read derived outbox Jobs: %v", err)
	}
	defer rows.Close()
	derived := map[string]string{}
	derivedCount := 0
	for rows.Next() {
		var kind, actionKey, idempotencyKey, normalizedEventID, payload string
		if err := rows.Scan(&kind, &actionKey, &idempotencyKey, &normalizedEventID, &payload); err != nil {
			t.Fatalf("scan derived outbox Job: %v", err)
		}
		derivedCount++
		if !strings.HasPrefix(actionKey, namespace) || !strings.Contains(idempotencyKey, ":action:"+namespace) {
			t.Errorf("derived outbox keys = %q / %q, want namespace %q", actionKey, idempotencyKey, namespace)
		}
		if normalizedEventID != application.DeliveryID {
			t.Errorf("derived outbox normalized event = %q, want %q", normalizedEventID, application.DeliveryID)
		}
		if strings.Contains(payload, arm64Profile.ContentSHA256()) {
			t.Errorf("derived outbox payload exposed conflicting configuration: %s", payload)
		}
		derived[kind] = payload
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate derived outbox Jobs: %v", err)
	}
	if derivedCount != 2 || len(derived) != 2 || derived["PUBLISH_HUMAN_HANDOFF"] == "" || derived["RECONCILE_GITHUB_LABELS"] == "" {
		t.Errorf("derived outbox Jobs = %#v, want one handoff and one label reconciliation", derived)
	}
}

func TestPreparationWorkerPreservesConfigurationConflictHandoffAcrossUnresolvedRetriggers(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	application := triggerPreparationWorkflow(t, database, ctx, "61000000-0000-4000-8000-000000000031", "62000000-0000-4000-8000-000000000032")
	bindings := preparationBindings()
	assignmentIDs := map[workflow.Role]string{
		workflow.RoleDeveloper: "63000000-0000-4000-8000-000000000032",
		workflow.RoleReviewer:  "63000000-0000-4000-8000-000000000033",
	}
	for _, role := range []workflow.Role{workflow.RoleDeveloper, workflow.RoleReviewer} {
		binding := bindings[role]
		if _, err := pool.Exec(ctx, `
INSERT INTO agent_participants (
    id, workflow_id, role, status, agent_profile_name, runtime_profile_name,
    runtime_profile_version, runtime_profile_content_sha256, runtime_image_digest, runtime_state_path
)
VALUES ($1, $2, $3, 'ACTIVE', $4, $5, $6, $7, $8, $9)`, assignmentIDs[role],
			application.WorkflowID, role, binding.AgentProfileName, binding.RuntimeProfileName,
			binding.RuntimeProfileVersion, binding.RuntimeProfileContentSHA256,
			binding.RuntimeImageDigest, "repeated-conflict/"+strings.ToLower(string(role))); err != nil {
			t.Fatalf("seed %s Assignment: %v", role, err)
		}
	}
	if _, err := pool.Exec(ctx, `
UPDATE jobs SET payload = jsonb_set(payload, '{mode}', '"CURRENT"'::jsonb)
WHERE workflow_id = $1 AND kind = 'PREPARE_AGENT_TURN'`, application.WorkflowID); err != nil {
		t.Fatalf("prepare current-generation Job: %v", err)
	}

	conflicting := preparationSpec("repeated-conflict-profile", "openai/repeated-conflict")
	updateStagePreparation(&conflicting, workflow.StageImplementation, func(preparation *store.ParticipantPreparation) {
		preparation.Binding.RuntimeImageDigest = "sha256:unresolved-developer-runtime"
	})
	preparer := integrationTurnPreparerFunc(func(context.Context, agentturn.Request) (agentturn.Result, error) {
		return agentturn.Result{}, &agentturn.ParticipantConfigurationConflictError{
			Preparation: conflicting,
			Cause:       store.ErrParticipantConfigurationConflict,
		}
	})
	worker, err := agentturn.NewWorker(database,
		&integrationCredentialProvider{credential: "developer-installation-token"},
		preparer,
		agentturn.WorkerConfig{
			ClaimOwner: "repeated-conflict-worker", LeaseDuration: 5 * time.Second,
			HeartbeatInterval: time.Second, IdlePollInterval: time.Millisecond, RetryDelay: time.Second,
		})
	if err != nil {
		t.Fatal(err)
	}

	assertConflictHandoff := func(attemptID string) {
		t.Helper()
		processed, err := worker.ProcessNext(ctx)
		if err != nil || !processed {
			t.Fatalf("ProcessNext() = (%t, %v), want acknowledged configuration conflict", processed, err)
		}

		var workflowStatus, desiredAssignmentStatus, workflowReason, attemptReason string
		var preparationStatus, preparationReason, handoffReason, handoffDiagnostic string
		if err := pool.QueryRow(ctx, `
SELECT workflow.status, workflow.desired_assignment_status, workflow.human_handoff_reason,
       attempt.human_handoff_reason, preparation.status, preparation.result->>'reason',
       handoff.payload->>'reason', handoff.payload->>'diagnostic'
FROM workflows AS workflow
JOIN workflow_attempts AS attempt ON attempt.id = $2
JOIN jobs AS preparation
  ON preparation.workflow_attempt_id = attempt.id AND preparation.kind = 'PREPARE_AGENT_TURN'
JOIN jobs AS handoff
  ON handoff.workflow_attempt_id = attempt.id
 AND handoff.action_key = 'prepare-agent-turn:' || preparation.id::text || ':publish-human-handoff'
WHERE workflow.id = $1`, application.WorkflowID, attemptID).Scan(
			&workflowStatus, &desiredAssignmentStatus, &workflowReason, &attemptReason,
			&preparationStatus, &preparationReason, &handoffReason, &handoffDiagnostic,
		); err != nil {
			t.Fatalf("read durable configuration conflict handoff: %v", err)
		}
		wantReason := string(workflow.ReasonAssignmentConfigurationConflict)
		if workflowStatus != string(workflow.StateNeedsHuman) ||
			desiredAssignmentStatus != string(workflow.AssignmentWaitingForHuman) ||
			workflowReason != wantReason || attemptReason != wantReason ||
			preparationStatus != string(store.JobSucceeded) || preparationReason != wantReason ||
			handoffReason != wantReason || handoffDiagnostic != "" {
			t.Errorf("configuration conflict handoff = Workflow %s desired %s reasons %s/%s, preparation %s/%s, published %s diagnostic %q",
				workflowStatus, desiredAssignmentStatus, workflowReason, attemptReason,
				preparationStatus, preparationReason, handoffReason, handoffDiagnostic)
		}

		assignments, err := database.ListAgentParticipants(ctx, application.WorkflowID)
		if err != nil || len(assignments) != 2 {
			t.Fatalf("ListAgentParticipants() = (%#v, %v), want exact Role pair", assignments, err)
		}
		for _, assignment := range assignments {
			if assignment.ID != assignmentIDs[assignment.Role] ||
				assignment.Status != store.AgentParticipantWaitingForHuman ||
				assignment.ParticipantRuntimeBinding != bindings[assignment.Role] {
				t.Errorf("configuration-conflicted Assignment = %#v, want unchanged waiting %s", assignment, assignmentIDs[assignment.Role])
			}
		}
	}

	assertConflictHandoff("62000000-0000-4000-8000-000000000032")
	for _, retrigger := range []struct {
		deliveryID string
		attemptID  string
	}{
		{deliveryID: "61000000-0000-4000-8000-000000000032", attemptID: "62000000-0000-4000-8000-000000000033"},
		{deliveryID: "61000000-0000-4000-8000-000000000033", attemptID: "62000000-0000-4000-8000-000000000034"},
	} {
		triggerPreparationWorkflow(t, database, ctx, retrigger.deliveryID, retrigger.attemptID)
		assertConflictHandoff(retrigger.attemptID)
	}

	var conflictHandoffs, genericPreparationHandoffs int
	if err := pool.QueryRow(ctx, `
SELECT count(*) FILTER (WHERE human_handoff_reason = $2),
       count(*) FILTER (WHERE human_handoff_reason = $3)
FROM workflow_attempts WHERE workflow_id = $1`, application.WorkflowID,
		workflow.ReasonAssignmentConfigurationConflict, workflow.ReasonAgentTurnPreparationFailed).Scan(
		&conflictHandoffs, &genericPreparationHandoffs,
	); err != nil {
		t.Fatal(err)
	}
	if conflictHandoffs != 3 || genericPreparationHandoffs != 0 {
		t.Errorf("durable Human Handoffs = %d configuration conflicts and %d generic preparation failures, want 3 and 0",
			conflictHandoffs, genericPreparationHandoffs)
	}
}

func TestPermanentAgentTurnPreparationFailureAtomicallyCreatesHumanHandoff(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	application := triggerPreparationWorkflow(t, database, ctx, "61000000-0000-4000-8000-000000000021", "62000000-0000-4000-8000-000000000021")
	if _, err := pool.Exec(ctx, `
INSERT INTO agent_participants (
    id, workflow_id, role, status, agent_profile_name, runtime_profile_name,
    runtime_profile_version, runtime_profile_content_sha256, runtime_image_digest, runtime_state_path
)
VALUES ('63000000-0000-4000-8000-000000000021', $1, 'DEVELOPER', 'ACTIVE',
        'developer', 'pi-rpc', 'v2', repeat('a', 64), 'sha256:developer', 'failure/developer'),
       ('63000000-0000-4000-8000-000000000022', $1, 'REVIEWER', 'ACTIVE',
        'reviewer', 'pi-rpc', 'v2', repeat('b', 64), 'sha256:reviewer', 'failure/reviewer')`, application.WorkflowID); err != nil {
		t.Fatalf("seed relevant Assignments: %v", err)
	}
	lease := claimPreparationJob(t, database, ctx)
	diagnostic := errors.New("Reviewer GitHub App is not installed")
	stale := lease
	stale.LeaseOwner = "stale-preparation-worker"
	if _, err := database.AcknowledgeAgentTurnPreparationFailure(ctx, stale, diagnostic, false, time.Second); !errors.Is(err, store.ErrAgentTurnPreparationFenceLost) {
		t.Fatalf("stale acknowledgement error = %v, want ErrAgentTurnPreparationFenceLost", err)
	}

	acknowledgement, err := database.AcknowledgeAgentTurnPreparationFailure(ctx, lease, diagnostic, false, time.Second)
	if err != nil {
		t.Fatalf("AcknowledgeAgentTurnPreparationFailure() error = %v", err)
	}
	if acknowledgement.JobID != lease.ID || acknowledgement.WorkflowID != application.WorkflowID ||
		acknowledgement.WorkflowAttemptID != lease.WorkflowAttemptID || acknowledgement.RetryScheduled ||
		acknowledgement.WorkflowRevision != 2 {
		t.Fatalf("preparation failure acknowledgement = %#v", acknowledgement)
	}

	var workflowStatus, desiredAssignmentStatus, workflowReason, attemptReason, jobStatus, attemptStatus, jobError, attemptError string
	var revision int64
	if err := pool.QueryRow(ctx, `
SELECT workflow.status, workflow.state_revision, workflow.desired_assignment_status,
       workflow.human_handoff_reason, attempt.human_handoff_reason,
       preparation.status, preparation_attempt.status,
       preparation.last_error, preparation_attempt.last_error
FROM workflows AS workflow
JOIN workflow_attempts AS attempt ON attempt.id = $2
JOIN jobs AS preparation ON preparation.id = $3
JOIN job_attempts AS preparation_attempt
  ON preparation_attempt.job_id = preparation.id AND preparation_attempt.attempt_number = $4
WHERE workflow.id = $1`, application.WorkflowID, lease.WorkflowAttemptID, lease.ID, lease.Attempt).Scan(
		&workflowStatus, &revision, &desiredAssignmentStatus, &workflowReason, &attemptReason,
		&jobStatus, &attemptStatus, &jobError, &attemptError,
	); err != nil {
		t.Fatalf("read durable preparation failure handoff: %v", err)
	}
	if workflowStatus != string(workflow.StateNeedsHuman) || revision != 2 ||
		desiredAssignmentStatus != string(workflow.AssignmentWaitingForHuman) ||
		workflowReason != string(workflow.ReasonAgentTurnPreparationFailed) ||
		attemptReason != string(workflow.ReasonAgentTurnPreparationFailed) ||
		jobStatus != string(store.JobFailed) || attemptStatus != string(store.JobFailed) ||
		jobError != diagnostic.Error() || attemptError != diagnostic.Error() {
		t.Errorf("durable preparation failure = state %s@%d desired %s reasons %s/%s job %s/%s errors %q/%q",
			workflowStatus, revision, desiredAssignmentStatus, workflowReason, attemptReason,
			jobStatus, attemptStatus, jobError, attemptError)
	}
	var turns, executionJobs int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent_turns WHERE workflow_id = $1`, application.WorkflowID).Scan(&turns); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE workflow_id = $1 AND kind = 'RUN_AGENT_TURN'`, application.WorkflowID).Scan(&executionJobs); err != nil {
		t.Fatal(err)
	}
	if turns != 0 || executionJobs != 0 {
		t.Errorf("terminal preparation failure created %d Agent Turns and %d execution Jobs", turns, executionJobs)
	}
	var waitingAssignments int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent_participants WHERE workflow_id = $1 AND status = 'WAITING_FOR_HUMAN'`, application.WorkflowID).Scan(&waitingAssignments); err != nil {
		t.Fatal(err)
	}
	if waitingAssignments != 2 {
		t.Errorf("waiting Assignments = %d, want 2", waitingAssignments)
	}
	namespace := "prepare-agent-turn:" + lease.ID + ":"
	var outboxCount int
	if err := pool.QueryRow(ctx, `
SELECT count(*) FROM jobs
WHERE workflow_id = $1 AND action_key LIKE $2
  AND kind IN ('PUBLISH_HUMAN_HANDOFF', 'RECONCILE_GITHUB_LABELS')`, application.WorkflowID, namespace+"%").Scan(&outboxCount); err != nil {
		t.Fatal(err)
	}
	if outboxCount != 2 {
		t.Errorf("terminal preparation outbox count = %d, want 2", outboxCount)
	}
	if _, err := database.AcknowledgeAgentTurnPreparationFailure(ctx, lease, diagnostic, false, time.Second); !errors.Is(err, store.ErrAgentTurnPreparationFenceLost) {
		t.Errorf("duplicate acknowledgement error = %v, want ErrAgentTurnPreparationFenceLost", err)
	}
}

func TestPreparationFailureHandoffRetriggerReactivatesExistingAssignments(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	application := triggerPreparationWorkflow(t, database, ctx, "61000000-0000-4000-8000-000000000026", "62000000-0000-4000-8000-000000000026")
	bindings := preparationBindings()
	assignmentIDs := map[workflow.Role]string{
		workflow.RoleDeveloper: "63000000-0000-4000-8000-000000000026",
		workflow.RoleReviewer:  "63000000-0000-4000-8000-000000000027",
	}
	for _, role := range []workflow.Role{workflow.RoleDeveloper, workflow.RoleReviewer} {
		binding := bindings[role]
		if _, err := pool.Exec(ctx, `
INSERT INTO agent_participants (
    id, workflow_id, role, status, agent_profile_name, runtime_profile_name,
    runtime_profile_version, runtime_profile_content_sha256, runtime_image_digest, runtime_state_path
)
VALUES ($1, $2, $3, 'ACTIVE', $4, $5, $6, $7, $8, $9)`, assignmentIDs[role],
			application.WorkflowID, role, binding.AgentProfileName, binding.RuntimeProfileName,
			binding.RuntimeProfileVersion, binding.RuntimeProfileContentSHA256,
			binding.RuntimeImageDigest, "retrigger/"+strings.ToLower(string(role))); err != nil {
			t.Fatalf("seed %s Assignment: %v", role, err)
		}
	}
	failed := claimPreparationJob(t, database, ctx)
	if _, err := database.AcknowledgeAgentTurnPreparationFailure(ctx, failed, errors.New("preparation dependency is unavailable"), false, time.Second); err != nil {
		t.Fatalf("AcknowledgeAgentTurnPreparationFailure() error = %v", err)
	}

	triggerPreparationWorkflow(t, database, ctx, "61000000-0000-4000-8000-000000000027", "62000000-0000-4000-8000-000000000028")
	retriggered := claimPreparationJob(t, database, ctx)
	drifted := preparationSpec("retriggered-profile", "openai/retriggered")
	updateStagePreparation(&drifted, workflow.StageImplementation, func(preparation *store.ParticipantPreparation) {
		preparation.Binding.RuntimeImageDigest = "sha256:drifted-developer-runtime"
	})
	if _, err := database.PrepareAgentTurn(ctx, retriggered, drifted); !errors.Is(err, store.ErrParticipantConfigurationConflict) {
		t.Fatalf("PrepareAgentTurn() with binding drift error = %v, want ErrParticipantConfigurationConflict", err)
	}
	var waiting, reactivated int
	if err := pool.QueryRow(ctx, `
SELECT count(*) FILTER (WHERE status = 'WAITING_FOR_HUMAN'),
       count(*) FILTER (WHERE reactivated_by_preparation_job_id IS NOT NULL)
FROM agent_participants WHERE workflow_id = $1`, application.WorkflowID).Scan(&waiting, &reactivated); err != nil {
		t.Fatal(err)
	}
	if waiting != 2 || reactivated != 0 {
		t.Fatalf("Assignments after drift = %d waiting and %d reactivated, want 2 and 0", waiting, reactivated)
	}

	prepared := prepareTurn(t, database, ctx, retriggered, "retriggered-profile", "openai/retriggered")
	if prepared.Participant.ID != assignmentIDs[workflow.RoleDeveloper] || prepared.Participant.Generation != 1 ||
		prepared.Participant.Status != store.AgentParticipantActive || prepared.Turn.Purpose != workflow.TurnPurposeReactivation {
		t.Fatalf("retriggered preparation = %#v", prepared)
	}
	assignments, err := database.ListAgentParticipants(ctx, application.WorkflowID)
	if err != nil || len(assignments) != 2 {
		t.Fatalf("ListAgentParticipants() = (%#v, %v), want original pair", assignments, err)
	}
	for _, assignment := range assignments {
		wantStatus := store.AgentParticipantWaitingForHuman
		if assignment.Role == workflow.RoleDeveloper {
			wantStatus = store.AgentParticipantActive
		}
		if assignment.ID != assignmentIDs[assignment.Role] || assignment.Status != wantStatus {
			t.Errorf("reactivated Participant = %#v, want only selected Stage Participant active", assignment)
		}
	}
	var correctlyReactivated, turns int
	if err := pool.QueryRow(ctx, `
SELECT count(*) FILTER (
           WHERE status = 'ACTIVE' AND reactivated_by_preparation_job_id = $2
       ),
       (SELECT count(*) FROM agent_turns WHERE workflow_id = $1)
FROM agent_participants WHERE workflow_id = $1`, application.WorkflowID, retriggered.ID).Scan(&correctlyReactivated, &turns); err != nil {
		t.Fatal(err)
	}
	if correctlyReactivated != 1 || turns != 1 {
		t.Errorf("retrigger result = %d Participants reactivated by new preparation and %d Turns, want 1 and 1", correctlyReactivated, turns)
	}
	if _, err := database.PrepareAgentTurn(ctx, retriggered, preparationSpec("retriggered-profile", "openai/retriggered")); !errors.Is(err, store.ErrAgentTurnPreparationFenceLost) {
		t.Fatalf("duplicate PrepareAgentTurn() error = %v, want ErrAgentTurnPreparationFenceLost", err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent_turns WHERE workflow_id = $1`, application.WorkflowID).Scan(&turns); err != nil || turns != 1 {
		t.Fatalf("Turns after duplicate preparation = (%d, %v), want 1", turns, err)
	}
}

func TestInfrastructureHandoffRetriggerReactivatesCurrentParticipant(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	application := triggerPreparationWorkflow(t, database, ctx,
		"61000000-0000-4000-8000-000000000050", "62000000-0000-4000-8000-000000000050")
	prepared := prepareTurn(t, database, ctx, claimPreparationJob(t, database, ctx), "infrastructure-profile", "openai/test")
	for attempt := 0; attempt < 2; attempt++ {
		lease := acquireAndBindTurn(t, database, pool, ctx, prepared, "infrastructure-runtime")
		if err := database.OpenMutationAdmission(ctx, lease); err != nil {
			t.Fatal(err)
		}
		if err := database.CloseMutationAdmission(ctx, lease); err != nil {
			t.Fatal(err)
		}
		settled, err := settleLiveTurn(t, database, ctx, lease, failedSettlementObservation("tool provisioning failed"))
		if err != nil {
			t.Fatal(err)
		}
		if attempt == 0 {
			if settled.Reason != workflow.ReasonInfrastructureRetry {
				t.Fatalf("first settlement = %#v, want infrastructure retry", settled)
			}
			prepared = prepareTurn(t, database, ctx, claimPreparationJob(t, database, ctx), "infrastructure-profile", "openai/test")
		} else if settled.Reason != workflow.ReasonInfrastructureRetriesExhausted || settled.State != workflow.StateNeedsHuman {
			t.Fatalf("second settlement = %#v, want infrastructure Human Handoff", settled)
		}
	}

	triggerPreparationWorkflow(t, database, ctx,
		"61000000-0000-4000-8000-000000000051", "62000000-0000-4000-8000-000000000051")
	reactivated := prepareTurn(t, database, ctx, claimPreparationJob(t, database, ctx), "infrastructure-profile", "openai/test")
	if reactivated.Participant.ID != prepared.Participant.ID || reactivated.Session.ID != prepared.Session.ID ||
		reactivated.Participant.Status != store.AgentParticipantActive || reactivated.Turn.Purpose != workflow.TurnPurposeReactivation {
		t.Fatalf("infrastructure handoff reactivation = %#v, want same Participant and Session", reactivated)
	}
	var waiting int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent_participants WHERE workflow_id = $1 AND status = 'WAITING_FOR_HUMAN'`, application.WorkflowID).Scan(&waiting); err != nil || waiting != 0 {
		t.Fatalf("waiting Participants after reactivation = %d, %v", waiting, err)
	}
}

func TestConfigurationConflictHandoffRetriggerReactivatesExistingAssignments(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	application := triggerPreparationWorkflow(t, database, ctx, "61000000-0000-4000-8000-000000000028", "62000000-0000-4000-8000-000000000029")
	bindings := preparationBindings()
	assignmentIDs := map[workflow.Role]string{
		workflow.RoleDeveloper: "63000000-0000-4000-8000-000000000028",
		workflow.RoleReviewer:  "63000000-0000-4000-8000-000000000029",
	}
	for _, role := range []workflow.Role{workflow.RoleDeveloper, workflow.RoleReviewer} {
		binding := bindings[role]
		if _, err := pool.Exec(ctx, `
INSERT INTO agent_participants (
    id, workflow_id, role, status, agent_profile_name, runtime_profile_name,
    runtime_profile_version, runtime_profile_content_sha256, runtime_image_digest, runtime_state_path
)
VALUES ($1, $2, $3, 'ACTIVE', $4, $5, $6, $7, $8, $9)`, assignmentIDs[role],
			application.WorkflowID, role, binding.AgentProfileName, binding.RuntimeProfileName,
			binding.RuntimeProfileVersion, binding.RuntimeProfileContentSHA256,
			binding.RuntimeImageDigest, "configuration-retrigger/"+strings.ToLower(string(role))); err != nil {
			t.Fatalf("seed %s Assignment: %v", role, err)
		}
	}
	if _, err := pool.Exec(ctx, `
UPDATE jobs SET payload = jsonb_set(payload, '{mode}', '"CURRENT"'::jsonb)
WHERE workflow_id = $1 AND kind = 'PREPARE_AGENT_TURN'`, application.WorkflowID); err != nil {
		t.Fatalf("prepare current-generation Job: %v", err)
	}
	conflicted := claimPreparationJob(t, database, ctx)
	conflicting := preparationSpec("conflicting-profile", "openai/conflicting")
	updateStagePreparation(&conflicting, workflow.StageImplementation, func(preparation *store.ParticipantPreparation) {
		preparation.Binding.RuntimeImageDigest = "sha256:conflicting-developer-runtime"
	})
	if _, err := database.PrepareAgentTurn(ctx, conflicted, conflicting); !errors.Is(err, store.ErrParticipantConfigurationConflict) {
		t.Fatalf("PrepareAgentTurn() error = %v, want ErrParticipantConfigurationConflict", err)
	}
	if _, err := database.AcknowledgeParticipantConfigurationConflict(ctx, conflicted, conflicting); err != nil {
		t.Fatalf("AcknowledgeParticipantConfigurationConflict() error = %v", err)
	}

	triggerPreparationWorkflow(t, database, ctx, "61000000-0000-4000-8000-000000000029", "62000000-0000-4000-8000-000000000030")
	retriggered := claimPreparationJob(t, database, ctx)
	prepared := prepareTurn(t, database, ctx, retriggered, "resolved-profile", "openai/resolved")
	if prepared.Participant.ID != assignmentIDs[workflow.RoleDeveloper] || prepared.Participant.Status != store.AgentParticipantActive {
		t.Fatalf("retriggered preparation = %#v, want original Developer Assignment", prepared)
	}
	assignments, err := database.ListAgentParticipants(ctx, application.WorkflowID)
	if err != nil || len(assignments) != 2 {
		t.Fatalf("ListAgentParticipants() = (%#v, %v), want original pair", assignments, err)
	}
	for _, assignment := range assignments {
		wantStatus := store.AgentParticipantWaitingForHuman
		if assignment.Role == workflow.RoleDeveloper {
			wantStatus = store.AgentParticipantActive
		}
		if assignment.ID != assignmentIDs[assignment.Role] || assignment.Status != wantStatus {
			t.Errorf("reactivated Participant = %#v, want only selected Stage Participant active", assignment)
		}
	}
	var correctlyReactivated int
	if err := pool.QueryRow(ctx, `
SELECT count(*) FROM agent_participants
WHERE workflow_id = $1 AND status = 'ACTIVE' AND reactivated_by_preparation_job_id = $2`,
		application.WorkflowID, retriggered.ID).Scan(&correctlyReactivated); err != nil {
		t.Fatal(err)
	}
	if correctlyReactivated != 1 {
		t.Errorf("Participants reactivated by new preparation = %d, want 1", correctlyReactivated)
	}
}

func TestCurrentPreparationRejectsUnrelatedWaitingAssignments(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	application := triggerPreparationWorkflow(t, database, ctx, "61000000-0000-4000-8000-000000000030", "62000000-0000-4000-8000-000000000031")
	bindings := preparationBindings()
	for index, role := range []workflow.Role{workflow.RoleDeveloper, workflow.RoleReviewer} {
		binding := bindings[role]
		if _, err := pool.Exec(ctx, `
INSERT INTO agent_participants (
    id, workflow_id, role, status, agent_profile_name, runtime_profile_name,
    runtime_profile_version, runtime_profile_content_sha256, runtime_image_digest, runtime_state_path
)
VALUES ($1, $2, $3, 'WAITING_FOR_HUMAN', $4, $5, $6, $7, $8, $9)`,
			fmt.Sprintf("63000000-0000-4000-8000-%012d", 30+index), application.WorkflowID, role,
			binding.AgentProfileName, binding.RuntimeProfileName, binding.RuntimeProfileVersion,
			binding.RuntimeProfileContentSHA256, binding.RuntimeImageDigest,
			"unrelated-waiting/"+strings.ToLower(string(role))); err != nil {
			t.Fatalf("seed %s Assignment: %v", role, err)
		}
	}
	if _, err := pool.Exec(ctx, `
UPDATE jobs SET payload = jsonb_set(payload, '{mode}', '"CURRENT"'::jsonb)
WHERE workflow_id = $1 AND kind = 'PREPARE_AGENT_TURN'`, application.WorkflowID); err != nil {
		t.Fatalf("prepare current-generation Job: %v", err)
	}
	preparation := claimPreparationJob(t, database, ctx)
	if _, err := database.PrepareAgentTurn(ctx, preparation, preparationSpec("unrelated-waiting", "openai/waiting")); !errors.Is(err, store.ErrAgentTurnPreparationFenceLost) {
		t.Fatalf("PrepareAgentTurn() error = %v, want ErrAgentTurnPreparationFenceLost", err)
	}
	var waiting, reactivated, turns int
	if err := pool.QueryRow(ctx, `
SELECT count(*) FILTER (WHERE status = 'WAITING_FOR_HUMAN'),
       count(*) FILTER (WHERE reactivated_by_preparation_job_id IS NOT NULL),
       (SELECT count(*) FROM agent_turns WHERE workflow_id = $1)
FROM agent_participants WHERE workflow_id = $1`, application.WorkflowID).Scan(&waiting, &reactivated, &turns); err != nil {
		t.Fatal(err)
	}
	if waiting != 2 || reactivated != 0 || turns != 0 {
		t.Errorf("unrelated waiting state = %d waiting, %d reactivated, %d Turns; want 2, 0, 0", waiting, reactivated, turns)
	}
}

func TestTransientAgentTurnPreparationFailureRetriesThenAtomicallyCreatesHumanHandoff(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	application := triggerPreparationWorkflow(t, database, ctx, "61000000-0000-4000-8000-000000000022", "62000000-0000-4000-8000-000000000022")
	if _, err := pool.Exec(ctx, `UPDATE jobs SET max_attempts = 2 WHERE workflow_id = $1 AND kind = 'PREPARE_AGENT_TURN'`, application.WorkflowID); err != nil {
		t.Fatal(err)
	}
	first := claimPreparationJob(t, database, ctx)
	retryDelay := 100 * time.Millisecond
	acknowledgement, err := database.AcknowledgeAgentTurnPreparationFailure(ctx, first, errors.New("GitHub temporarily unavailable"), true, retryDelay)
	if err != nil {
		t.Fatalf("first AcknowledgeAgentTurnPreparationFailure() error = %v", err)
	}
	if !acknowledgement.RetryScheduled || acknowledgement.WorkflowRevision != 1 {
		t.Fatalf("first preparation failure acknowledgement = %#v, want retry at revision 1", acknowledgement)
	}
	var workflowStatus, jobStatus string
	var revision, retryDelayMicros int64
	var handoffReason *string
	if err := pool.QueryRow(ctx, `
SELECT workflow.status, workflow.state_revision, workflow.human_handoff_reason,
       preparation.status,
       (EXTRACT(EPOCH FROM (preparation.available_at - preparation.updated_at)) * 1000000)::bigint
FROM workflows AS workflow
JOIN jobs AS preparation ON preparation.workflow_id = workflow.id AND preparation.kind = 'PREPARE_AGENT_TURN'
WHERE workflow.id = $1`, application.WorkflowID).Scan(&workflowStatus, &revision, &handoffReason, &jobStatus, &retryDelayMicros); err != nil {
		t.Fatal(err)
	}
	if workflowStatus != string(workflow.StateDeveloping) || revision != 1 || handoffReason != nil ||
		jobStatus != string(store.JobAvailable) || retryDelayMicros < retryDelay.Microseconds()-10_000 {
		t.Errorf("scheduled retry = Workflow %s@%d reason %v job %s delay %dus",
			workflowStatus, revision, handoffReason, jobStatus, retryDelayMicros)
	}

	time.Sleep(retryDelay + 25*time.Millisecond)
	second := claimPreparationJob(t, database, ctx)
	if second.Attempt != 2 {
		t.Fatalf("second preparation attempt = %d, want 2", second.Attempt)
	}
	exhausted := errors.New("GitHub remains unavailable")
	acknowledgement, err = database.AcknowledgeAgentTurnPreparationFailure(ctx, second, exhausted, true, retryDelay)
	if err != nil {
		t.Fatalf("exhausted AcknowledgeAgentTurnPreparationFailure() error = %v", err)
	}
	if acknowledgement.RetryScheduled || acknowledgement.WorkflowRevision != 2 {
		t.Fatalf("exhausted preparation failure acknowledgement = %#v, want terminal revision 2", acknowledgement)
	}
	var workflowReason, attemptReason, lastError string
	var attemptRetryable bool
	if err := pool.QueryRow(ctx, `
SELECT workflow.status, workflow.state_revision, workflow.human_handoff_reason,
       attempt.human_handoff_reason, preparation.status, preparation.last_error,
       preparation_attempt.retryable
FROM workflows AS workflow
JOIN workflow_attempts AS attempt ON attempt.id = $2
JOIN jobs AS preparation ON preparation.id = $3
JOIN job_attempts AS preparation_attempt
  ON preparation_attempt.job_id = preparation.id AND preparation_attempt.attempt_number = $4
WHERE workflow.id = $1`, application.WorkflowID, second.WorkflowAttemptID, second.ID, second.Attempt).Scan(
		&workflowStatus, &revision, &workflowReason, &attemptReason, &jobStatus, &lastError, &attemptRetryable,
	); err != nil {
		t.Fatal(err)
	}
	if workflowStatus != string(workflow.StateNeedsHuman) || revision != 2 ||
		workflowReason != string(workflow.ReasonAgentTurnPreparationFailed) ||
		attemptReason != string(workflow.ReasonAgentTurnPreparationFailed) ||
		jobStatus != string(store.JobFailed) || lastError != exhausted.Error() || !attemptRetryable {
		t.Errorf("exhausted retry = Workflow %s@%d reasons %s/%s job %s retryable %t error %q",
			workflowStatus, revision, workflowReason, attemptReason, jobStatus, attemptRetryable, lastError)
	}
}

func TestInitialPreparationFailureRetriggersWithNewAssignments(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	application := triggerPreparationWorkflow(t, database, ctx, "61000000-0000-4000-8000-000000000024", "62000000-0000-4000-8000-000000000024")
	failed := claimPreparationJob(t, database, ctx)
	if _, err := database.AcknowledgeAgentTurnPreparationFailure(ctx, failed, errors.New("Reviewer GitHub App is not installed"), false, time.Second); err != nil {
		t.Fatalf("AcknowledgeAgentTurnPreparationFailure() error = %v", err)
	}

	var assignmentCount int
	var workflowStatus, runtimeState string
	if err := pool.QueryRow(ctx, `
SELECT count(assignment.id), workflow.status, workflow.desired_runtime_state
FROM workflows AS workflow
LEFT JOIN agent_participants AS assignment ON assignment.workflow_id = workflow.id
WHERE workflow.id = $1
GROUP BY workflow.id`, application.WorkflowID).Scan(&assignmentCount, &workflowStatus, &runtimeState); err != nil {
		t.Fatal(err)
	}
	if assignmentCount != 0 || workflowStatus != string(workflow.StateNeedsHuman) || runtimeState != string(workflow.RuntimeStateCollected) {
		t.Fatalf("failed initial preparation = %d Assignments, Workflow %s with runtime %s; want 0, NEEDS_HUMAN, COLLECTED",
			assignmentCount, workflowStatus, runtimeState)
	}

	triggerPreparationWorkflow(t, database, ctx, "61000000-0000-4000-8000-000000000025", "62000000-0000-4000-8000-000000000025")
	prepared := prepareTurn(t, database, ctx, claimPreparationJob(t, database, ctx), "recovered-profile", "openai/recovered")
	if prepared.Participant.Role != workflow.RoleDeveloper || prepared.Participant.Generation != 1 || prepared.Turn.Purpose != workflow.TurnPurposeReactivation {
		t.Fatalf("retriggered preparation = %#v, want first-generation Developer reactivation", prepared)
	}
	assignments, err := database.ListAgentParticipants(ctx, application.WorkflowID)
	if err != nil || len(assignments) != 1 {
		t.Fatalf("retriggered Participants = (%#v, %v), want only Developer", assignments, err)
	}
}

type integrationCredentialProvider struct {
	credential string
	err        error
	calls      int
}

func (provider *integrationCredentialProvider) RepositoryCredential(context.Context, string, string) (string, error) {
	provider.calls++
	return provider.credential, provider.err
}

type integrationTurnPreparer struct {
	called bool
}

type integrationTurnPreparerFunc func(context.Context, agentturn.Request) (agentturn.Result, error)

func (prepare integrationTurnPreparerFunc) Prepare(ctx context.Context, request agentturn.Request) (agentturn.Result, error) {
	return prepare(ctx, request)
}

func (preparer *integrationTurnPreparer) Prepare(context.Context, agentturn.Request) (agentturn.Result, error) {
	preparer.called = true
	return agentturn.Result{}, nil
}

func prepareTurn(t *testing.T, database *store.Store, ctx context.Context, lease store.JobLease, commitSHA, model string) store.AgentTurnPreparationCommit {
	t.Helper()
	prepared, err := prepareWithFixtureAdmission(t, database, ctx, lease, preparationSpec(commitSHA, model))
	if err != nil {
		t.Fatalf("PrepareAgentTurn() error = %v", err)
	}
	return prepared
}

func preparationSpec(commitSHA, developerModel string) store.AgentTurnPreparationSpec {
	bindings := preparationBindings()
	developerHash := sha256.Sum256([]byte(commitSHA))
	reviewerHash := sha256.Sum256([]byte(commitSHA + "-reviewer"))
	spec := store.AgentTurnPreparationSpec{
		Stages: map[workflow.StageID]store.ParticipantPreparation{
			workflow.StageImplementation: {
				ProfilePath: ".omnigrex/team/developer.md",
				Binding:     bindings[workflow.RoleDeveloper],
				Profile: store.AgentProfileSnapshot{
					CommitSHA: commitSHA, ContentSHA256: developerHash[:],
					Config: agentProfileConfig("developer", workflow.RoleDeveloper, "pi-rpc/v2", developerModel, "", 40, "Perform development.", nil),
				},
			},
			workflow.StageReview: {
				ProfilePath: ".omnigrex/team/reviewer.md",
				Binding:     bindings[workflow.RoleReviewer],
				Profile: store.AgentProfileSnapshot{
					CommitSHA: commitSHA + "-reviewer", ContentSHA256: reviewerHash[:],
					Config: agentProfileConfig("reviewer", workflow.RoleReviewer, "pi-rpc/v2", "anthropic/reviewer", "", 40, "Perform review.", nil),
				},
			},
		},
	}
	return spec
}

func updateStagePreparation(spec *store.AgentTurnPreparationSpec, stage workflow.StageID, update func(*store.ParticipantPreparation)) {
	stages := make(map[workflow.StageID]store.ParticipantPreparation, len(spec.Stages))
	for id, preparation := range spec.Stages {
		stages[id] = preparation
	}
	preparation := stages[stage]
	update(&preparation)
	stages[stage] = preparation
	spec.Stages = stages
}

func acquireAndBindTurn(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, prepared store.AgentTurnPreparationCommit, _ string) store.AgentTurnLease {
	t.Helper()
	job := agentTurnExecutionJob(t, pool, ctx, prepared.Turn)
	lease, err := acquireFixtureAgentTurn(t, database, pool, ctx, job, prepared.Turn.ControlRevision, "runtime", time.Second, 1)
	if err != nil {
		t.Fatalf("ClaimAndAcquireAgentTurn() error = %v", err)
	}
	bindPreparedRuntime(t, database, ctx, lease)
	return lease
}

func preparedRuntimeReady(runtimeSessionID string) agent.Ready {
	return agent.Ready{RuntimeSessionID: runtimeSessionID, Disposition: "created", Capabilities: json.RawMessage(`{"history_replay":true,"session_continuation":true,"state_format":"pi-session/v3"}`)}
}

func bindPreparedRuntime(t *testing.T, database *store.Store, ctx context.Context, lease store.AgentTurnLease) store.AgentSession {
	t.Helper()
	reserved, err := database.ReserveAgentSessionRuntime(ctx, lease)
	if err != nil {
		t.Fatalf("ReserveAgentSessionRuntime() error = %v", err)
	}
	bound, err := database.BindAgentSessionRuntime(ctx, lease, preparedRuntimeReady(reserved.RuntimeSessionID))
	if err != nil {
		t.Fatalf("BindAgentSessionRuntime() error = %v", err)
	}
	return bound
}

func prepareHumanControlledSession(t *testing.T, database *store.Store, pool *pgxpool.Pool, ctx context.Context, deliveryID, eventID string) store.AgentSession {
	t.Helper()
	triggerPreparationWorkflow(t, database, ctx, deliveryID, eventID)
	prepared := prepareTurn(t, database, ctx, claimPreparationJob(t, database, ctx), "human-profile", "openai/human")
	lease := acquireAndBindTurn(t, database, pool, ctx, prepared, "human-runtime")
	settleAcquiredTurn(t, database, ctx, lease, store.AgentTurnSucceeded)
	active, err := database.GetAgentSession(ctx, prepared.Session.ID)
	if err != nil {
		t.Fatalf("GetAgentSession() before human transfer error = %v", err)
	}
	human, err := database.TransferAgentSessionControl(ctx, active.ID, active.ControlRevision, store.SessionControlHuman, "human-controller")
	if err != nil {
		t.Fatalf("TransferAgentSessionControl() to human error = %v", err)
	}
	return human
}

func settleAcquiredTurn(t *testing.T, database *store.Store, ctx context.Context, lease store.AgentTurnLease, status store.AgentTurnStatus) {
	t.Helper()
	if err := database.OpenMutationAdmission(ctx, lease); err != nil {
		t.Fatalf("OpenMutationAdmission() error = %v", err)
	}
	if err := database.CloseMutationAdmission(ctx, lease); err != nil {
		t.Fatalf("CloseMutationAdmission() error = %v", err)
	}
	completion := store.AgentTurnCompletion{Status: status}
	if status == store.AgentTurnSucceeded {
		completion.Outcome = json.RawMessage(`{"ok":true}`)
	} else {
		completion.LastError = "test failure"
	}
	if err := store.FinishLiveAgentTurnForTest(ctx, database, lease, completion); err != nil {
		t.Fatalf("FinishLiveAgentTurnForTest() error = %v", err)
	}
}

func preparationBindings() map[workflow.Role]store.ParticipantRuntimeBinding {
	return map[workflow.Role]store.ParticipantRuntimeBinding{
		workflow.RoleDeveloper: {
			AgentProfileName: "developer", RuntimeProfileName: "pi-rpc", RuntimeProfileVersion: "v2",
			RuntimeProfileContentSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			RuntimeImageDigest:          "sha256:developer-runtime",
		},
		workflow.RoleReviewer: {
			AgentProfileName: "reviewer", RuntimeProfileName: "pi-rpc", RuntimeProfileVersion: "v2",
			RuntimeProfileContentSHA256: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			RuntimeImageDigest:          "sha256:reviewer-runtime",
		},
	}
}

func agentProfileConfig(name string, role workflow.Role, _ string, model, thinking string, _ int, instructions string, permissions map[string]string) json.RawMessage {
	if permissions == nil {
		permissions = map[string]string{"edit": "deny", "read": "allow"}
	}
	profile := map[string]any{
		"name": name, "path": ".omnigrex/team/" + name + ".md", "role": role,
		"runtime": "pi-rpc/v2", "model": model,
		"permissions": permissions, "instructions": instructions,
	}
	if thinking != "" {
		profile["thinking"] = thinking
	}
	encoded, _ := json.Marshal(profile)
	return encoded
}

func triggerPreparationWorkflow(t *testing.T, database *store.Store, ctx context.Context, deliveryID, attemptID string) store.WorkflowApplication {
	t.Helper()
	claim := claimWorkflowDelivery(t, database, ctx, workflowDelivery(deliveryID))
	application, err := database.CompleteWebhookTransition(ctx, claim.DeliveryID, claim.ClaimToken,
		normalizedPayload(claim.DeliveryID, "trigger"), workflowLocator(), func(context store.WorkflowEventContext) (workflow.Event, error) {
			return workflow.TriggerEvent{
				EventMetadata: context.Metadata,
				AttemptID:     attemptID, AttemptNumber: context.Snapshot.LastAttemptNumber + 1,
			}, nil
		})
	if err != nil {
		t.Fatalf("CompleteWebhookTransition() error = %v", err)
	}
	return application
}

func claimPreparationJob(t *testing.T, database *store.Store, ctx context.Context) store.JobLease {
	t.Helper()
	lease, err := database.ClaimJobKind(ctx, store.WorkflowActionQueue, store.PrepareAgentTurnJobKind, "preparation-worker", 5*time.Second)
	if err != nil || lease == nil {
		t.Fatalf("ClaimJobKind() = (%#v, %v), want preparation job", lease, err)
	}
	return *lease
}

func insertPreparationJob(t *testing.T, pool *pgxpool.Pool, workflowID, attemptID string, revision int64, mode workflow.AssignmentGeneration, role workflow.Role, purpose workflow.TurnPurpose, expectedHeadSHA, retryOfTurnID string) {
	t.Helper()
	jobID := fmt.Sprintf("64000000-0000-4000-8000-%012d", revision)
	payload, err := json.Marshal(map[string]any{
		"mode": mode, "stage": stageForRole(role), "role": role, "purpose": purpose, "expected_head_sha": expectedHeadSHA,
		"retry_of_turn_id": retryOfTurnID, "revision": revision,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(context.Background(), `
INSERT INTO jobs (
    id, queue, kind, payload, status, priority, available_at, max_attempts,
    idempotency_key, workflow_id, workflow_attempt_id
)
VALUES ($1, $2, $3, $4, 'AVAILABLE', 0, clock_timestamp(), 3, $5, $6, $7)`,
		jobID, store.WorkflowActionQueue, store.PrepareAgentTurnJobKind, payload,
		fmt.Sprintf("test-preparation:%s:%d", workflowID, revision), workflowID, attemptID); err != nil {
		t.Fatalf("insert preparation Job: %v", err)
	}
}

func stageForRole(role workflow.Role) workflow.StageID {
	if role == workflow.RoleReviewer {
		return workflow.StageReview
	}
	return workflow.StageImplementation
}

func setWorkflowRevision(t *testing.T, pool *pgxpool.Pool, workflowID string, revision int64) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `UPDATE workflows SET state_revision = $2 WHERE id = $1`, workflowID, revision); err != nil {
		t.Fatalf("update Workflow revision: %v", err)
	}
}
