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
	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/workflow"
)

func TestWorkflowGitHubEffectContextAndAcknowledgementAreFencedByCurrentState(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	workflowID := "7a000000-0000-4000-8000-000000000001"
	if _, err := pool.Exec(ctx, `
INSERT INTO workflows (
    id, repository_id, repository_owner, repository_name, issue_id, issue_number,
    status, state_revision, human_handoff_reason
)
VALUES ($1, 91, 'acme', 'widgets', 92, 17, 'NEEDS_HUMAN', 7, $2)`,
		workflowID, workflow.ReasonReviewBudgetExhausted); err != nil {
		t.Fatalf("seed Workflow: %v", err)
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO change_proposals (
    id, workflow_id, repository_id, repository_owner, repository_name,
    pull_request_id, pull_request_number, status, base_ref, base_sha,
    head_ref, head_sha, ready_for_sha
)
VALUES ('7a000000-0000-4000-8000-000000000002', $1, 91, 'acme', 'widgets',
        93, 23, 'OPEN', 'main', repeat('b', 40), 'feature', repeat('a', 40), repeat('a', 40))`, workflowID); err != nil {
		t.Fatalf("seed Change Proposal: %v", err)
	}
	jobID := insertJob(t, pool, ctx, jobSeed{
		Queue: store.WorkflowActionQueue, Kind: store.PublishHumanHandoffJobKind,
		Payload:     json.RawMessage(`{"reason":"review_budget_exhausted","diagnostic":"latest safe diagnostic","revision":7}`),
		MaxAttempts: 3, IdempotencyKey: "handoff-effect-fence", WorkflowID: workflowID,
	})
	lease, err := databases[0].ClaimWorkflowGitHubEffectJob(ctx, store.PublishHumanHandoffJobKind, "handoff-worker", time.Second)
	if err != nil || lease == nil || lease.ID != jobID {
		t.Fatalf("ClaimWorkflowGitHubEffectJob() = (%#v, %v)", lease, err)
	}
	if err := databases[0].CompleteJob(ctx, *lease, json.RawMessage(`{}`)); !errors.Is(err, store.ErrWorkflowJobRequiresAcknowledgement) {
		t.Fatalf("generic CompleteJob() error = %v, want fenced acknowledgement", err)
	}

	effect, err := databases[0].GetWorkflowGitHubEffectContext(ctx, *lease)
	if err != nil {
		t.Fatalf("GetWorkflowGitHubEffectContext() error = %v", err)
	}
	if effect.RepositoryID != 91 || effect.RepositoryOwner != "acme" || effect.RepositoryName != "widgets" ||
		effect.IssueNumber != 17 || effect.State != workflow.StateNeedsHuman || effect.Revision != 7 || effect.JobRevision != 7 ||
		effect.HandoffReason != string(workflow.ReasonReviewBudgetExhausted) || effect.HandoffDiagnostic != "latest safe diagnostic" ||
		effect.ChangeProposal == nil || effect.ChangeProposal.Number != 23 || effect.ChangeProposal.HeadSHA != strings.Repeat("a", 40) || effect.ReadyForSHA != strings.Repeat("a", 40) {
		t.Fatalf("effect context = %#v", effect)
	}

	if _, err := pool.Exec(ctx, `UPDATE workflows SET status = 'REVIEWING', state_revision = 8, human_handoff_reason = NULL WHERE id = $1`, workflowID); err != nil {
		t.Fatalf("advance Workflow: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE workflow_attempts SET current_stage = 'review' WHERE workflow_id = $1 AND active`, workflowID); err != nil {
		t.Fatalf("advance Workflow Stage: %v", err)
	}
	acknowledgement, err := databases[0].AcknowledgeWorkflowGitHubEffect(ctx, *lease, effect, json.RawMessage(`{"comment_id":99}`))
	if err != nil {
		t.Fatalf("AcknowledgeWorkflowGitHubEffect() error = %v", err)
	}
	if !acknowledgement.Superseded || !acknowledgement.CleanupRequired || acknowledgement.Revision != 8 || acknowledgement.State != workflow.StateReviewing {
		t.Fatalf("acknowledgement = %#v, want superseded revision 8", acknowledgement)
	}
	stored := readStoredJob(t, pool, ctx, lease.ID)
	if stored.Status != store.JobLeased || len(stored.Result) != 0 {
		t.Fatalf("stored cleanup-pending job = %#v", stored)
	}
	if _, err := databases[0].AcknowledgeWorkflowGitHubEffectCleanup(ctx, *lease); err != nil {
		t.Fatalf("AcknowledgeWorkflowGitHubEffectCleanup() error = %v", err)
	}
	stored = readStoredJob(t, pool, ctx, lease.ID)
	var cleanedResult struct {
		CleanupVerified bool `json:"cleanup_verified"`
	}
	decodeErr := json.Unmarshal(stored.Result, &cleanedResult)
	if decodeErr != nil || stored.Status != store.JobSucceeded || !cleanedResult.CleanupVerified || strings.Contains(string(stored.Result), "comment_id") {
		t.Fatalf("stored cleaned job = %#v, decode error %v", stored, decodeErr)
	}
}

func TestGitHubEffectVerificationPendingFollowsPreparationOutcome(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	workflowID := "7a000000-0000-4000-8000-000000000011"
	attemptID := "7a000000-0000-4000-8000-000000000012"
	if _, err := pool.Exec(ctx, `
INSERT INTO workflows (
    id, repository_id, repository_owner, repository_name, issue_id, issue_number,
    status, state_revision
)
VALUES ($1, 91, 'acme', 'widgets', 92, 17, 'DEVELOPING', 1)`, workflowID); err != nil {
		t.Fatalf("seed Workflow: %v", err)
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO workflow_attempts (id, workflow_id, attempt_number, status)
VALUES ($1, $2, 1, 'ACTIVE')`, attemptID, workflowID); err != nil {
		t.Fatalf("seed Workflow Attempt: %v", err)
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO change_proposals (
    id, workflow_id, repository_id, repository_owner, repository_name,
    pull_request_id, pull_request_number, status, base_ref, base_sha,
    head_ref, head_sha
)
VALUES ('7a000000-0000-4000-8000-000000000013', $1, 91, 'acme', 'widgets',
        93, 23, 'OPEN', 'main', 'base-sha', 'feature', 'head-sha')`, workflowID); err != nil {
		t.Fatalf("seed Change Proposal: %v", err)
	}
	labelJobID := insertJob(t, pool, ctx, jobSeed{
		Queue: store.WorkflowActionQueue, Kind: store.ReconcileGitHubLabelsJobKind,
		Payload:     json.RawMessage(`{"revision":1}`),
		MaxAttempts: 3, IdempotencyKey: "verification-pending-label", WorkflowID: workflowID,
	})
	lease, err := databases[0].ClaimWorkflowGitHubEffectJob(ctx, store.ReconcileGitHubLabelsJobKind, "label-worker", time.Minute)
	if err != nil || lease == nil || lease.ID != labelJobID {
		t.Fatalf("ClaimWorkflowGitHubEffectJob() = (%#v, %v), want label job", lease, err)
	}
	readPending := func() bool {
		t.Helper()
		effect, err := databases[0].GetWorkflowGitHubEffectContext(ctx, *lease)
		if err != nil {
			t.Fatalf("GetWorkflowGitHubEffectContext() error = %v", err)
		}
		if effect.State != workflow.StateDeveloping {
			t.Fatalf("effect state = %s, want DEVELOPING", effect.State)
		}
		return effect.VerificationPending
	}
	if readPending() {
		t.Errorf("verification is pending without any preparation job")
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO jobs (
    id, queue, kind, payload, status, priority, available_at, max_attempts,
    idempotency_key, workflow_id, workflow_attempt_id
)
VALUES ('7a000000-0000-4000-8000-000000000014', $1, 'PREPARE_AGENT_TURN',
        '{"mode":"CURRENT","stage":"implementation","role":"DEVELOPER","purpose":"REACTIVATION","expected_head_sha":"head-sha","retry_of_turn_id":"","revision":1}',
        'AVAILABLE', 0, clock_timestamp(), 3, 'verification-pending-preparation', $2, $3)`, store.WorkflowActionQueue, workflowID, attemptID); err != nil {
		t.Fatalf("seed pending preparation: %v", err)
	}
	if !readPending() {
		t.Errorf("verification is not pending with an unfinished preparation job")
	}
	if _, err := pool.Exec(ctx, `UPDATE jobs SET status = 'SUCCEEDED', completed_at = clock_timestamp() WHERE id = '7a000000-0000-4000-8000-000000000014'`); err != nil {
		t.Fatalf("complete preparation: %v", err)
	}
	if readPending() {
		t.Errorf("verification is pending after preparation succeeded")
	}
}

func TestGitHubEffectVerificationPendingIncludesRevalidation(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	workflowID := "7b000000-0000-4000-8000-000000000011"
	attemptID := "7b000000-0000-4000-8000-000000000012"
	if _, err := pool.Exec(ctx, `
INSERT INTO workflows (
    id, repository_id, repository_owner, repository_name, issue_id, issue_number,
    status, state_revision
)
VALUES ($1, 91, 'acme', 'widgets', 92, 17, 'DEVELOPING', 1)`, workflowID); err != nil {
		t.Fatalf("seed Workflow: %v", err)
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO workflow_attempts (id, workflow_id, attempt_number, status)
VALUES ($1, $2, 1, 'ACTIVE')`, attemptID, workflowID); err != nil {
		t.Fatalf("seed Workflow Attempt: %v", err)
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO change_proposals (
    id, workflow_id, repository_id, repository_owner, repository_name,
    pull_request_id, pull_request_number, status, base_ref, base_sha,
    head_ref, head_sha
)
VALUES ('7b000000-0000-4000-8000-000000000013', $1, 91, 'acme', 'widgets',
        93, 23, 'OPEN', 'main', 'base-sha', 'feature', 'head-sha')`, workflowID); err != nil {
		t.Fatalf("seed Change Proposal: %v", err)
	}
	labelJobID := insertJob(t, pool, ctx, jobSeed{
		Queue: store.WorkflowActionQueue, Kind: store.ReconcileGitHubLabelsJobKind,
		Payload:     json.RawMessage(`{"revision":1}`),
		MaxAttempts: 3, IdempotencyKey: "revalidation-pending-label", WorkflowID: workflowID,
	})
	lease, err := databases[0].ClaimWorkflowGitHubEffectJob(ctx, store.ReconcileGitHubLabelsJobKind, "label-worker", time.Minute)
	if err != nil || lease == nil || lease.ID != labelJobID {
		t.Fatalf("ClaimWorkflowGitHubEffectJob() = (%#v, %v), want label job", lease, err)
	}
	readPending := func() bool {
		t.Helper()
		effect, err := databases[0].GetWorkflowGitHubEffectContext(ctx, *lease)
		if err != nil {
			t.Fatalf("GetWorkflowGitHubEffectContext() error = %v", err)
		}
		return effect.VerificationPending
	}
	if readPending() {
		t.Errorf("verification is pending without any revalidation job")
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO jobs (
    id, queue, kind, payload, status, priority, available_at, max_attempts,
    idempotency_key, workflow_id, workflow_attempt_id
)
VALUES ('7b000000-0000-4000-8000-000000000014', $1, 'REVALIDATE_TERMINAL_INTENT',
        '{"source_turn_id":"7b000000-0000-4000-8000-000000000015"}',
        'AVAILABLE', 0, clock_timestamp(), 3, 'revalidation-pending-revalidation', $2, $3)`, store.WorkflowActionQueue, workflowID, attemptID); err != nil {
		t.Fatalf("seed pending revalidation: %v", err)
	}
	if !readPending() {
		t.Errorf("verification is not pending with an unfinished revalidation job")
	}
	if _, err := pool.Exec(ctx, `UPDATE jobs SET status = 'SUCCEEDED', completed_at = clock_timestamp() WHERE id = '7b000000-0000-4000-8000-000000000014'`); err != nil {
		t.Fatalf("complete revalidation: %v", err)
	}
	if readPending() {
		t.Errorf("verification is pending after settled revalidation without a following preparation")
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO jobs (
    id, queue, kind, payload, status, priority, available_at, max_attempts,
    idempotency_key, workflow_id, workflow_attempt_id
)
VALUES ('7b000000-0000-4000-8000-000000000016', $1, 'PREPARE_AGENT_TURN',
        '{"mode":"CURRENT","stage":"implementation","role":"DEVELOPER","purpose":"REACTIVATION","expected_head_sha":"head-sha","retry_of_turn_id":"","revision":1}',
        'AVAILABLE', 0, clock_timestamp(), 3, 'revalidation-pending-preparation', $2, $3)`, store.WorkflowActionQueue, workflowID, attemptID); err != nil {
		t.Fatalf("seed redirected preparation: %v", err)
	}
	if !readPending() {
		t.Errorf("verification is not pending with a redirected preparation outstanding")
	}
}

func TestWorkflowGitHubEffectFailureRetriesDurably(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	workflowID := "7b000000-0000-4000-8000-000000000001"
	if _, err := pool.Exec(ctx, `
INSERT INTO workflows (id, repository_id, repository_owner, repository_name, issue_id, issue_number, status, state_revision)
VALUES ($1, 101, 'acme', 'widgets', 102, 17, 'DEVELOPING', 2)`, workflowID); err != nil {
		t.Fatalf("seed Workflow: %v", err)
	}
	insertJob(t, pool, ctx, jobSeed{
		Queue: store.WorkflowActionQueue, Kind: store.ReconcileGitHubLabelsJobKind,
		Payload: json.RawMessage(`{"state":"DEVELOPING","revision":2}`), MaxAttempts: 3,
		IdempotencyKey: "label-effect-retry", WorkflowID: workflowID,
	})
	lease, err := databases[0].ClaimWorkflowGitHubEffectJob(ctx, store.ReconcileGitHubLabelsJobKind, "label-worker", time.Second)
	if err != nil || lease == nil {
		t.Fatalf("ClaimWorkflowGitHubEffectJob() = (%#v, %v)", lease, err)
	}
	effect, err := databases[0].GetWorkflowGitHubEffectContext(ctx, *lease)
	if err != nil {
		t.Fatalf("GetWorkflowGitHubEffectContext() error = %v", err)
	}
	acknowledgement, err := databases[0].AcknowledgeWorkflowGitHubEffectFailure(ctx, *lease, effect, errors.New("GitHub unavailable"), true, time.Millisecond)
	if err != nil || !acknowledgement.RetryScheduled || acknowledgement.Superseded {
		t.Fatalf("failure acknowledgement = (%#v, %v)", acknowledgement, err)
	}
	stored := readStoredJob(t, pool, ctx, lease.ID)
	if stored.Status != store.JobAvailable || stored.LastError != "GitHub unavailable" || stored.AttemptCount != 1 {
		t.Fatalf("stored retry job = %#v", stored)
	}
}

func TestWorkflowGitHubEffectExhaustionWaitsForTurnMutationAndSuccessorBeforeOneHandoff(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 3)
	fixture := seedAgentSession(t, pool, 49)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := pool.Exec(ctx, `
UPDATE workflows SET status = 'DEVELOPING', state_revision = 3,
    desired_assignment_status = 'ACTIVE', desired_runtime_state = 'ACTIVE'
WHERE id = $1`, fixture.workflowID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE workflow_attempts SET infrastructure_failure_limit = 1 WHERE id = $1`, fixture.attemptID); err != nil {
		t.Fatal(err)
	}
	activeTurn, err := prepareFixtureAgentTurn(t, databases[0], pool, ctx, fixture.turnSpec())
	if err != nil {
		t.Fatal(err)
	}
	executionJob := agentTurnExecutionJob(t, pool, ctx, activeTurn)
	turnLease, err := acquireFixtureAgentTurn(t, databases[0], pool, ctx, executionJob, activeTurn.ControlRevision, "runtime", 10*time.Second, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := databases[0].OpenMutationAdmission(ctx, turnLease); err != nil {
		t.Fatal(err)
	}
	mutation, err := databases[0].ReserveMutation(ctx, turnLease, store.MutationSpec{
		OperationID: "effect-exhaustion-in-flight", ToolName: "comment_on_issue", Request: json.RawMessage(`{"body":"in flight"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := databases[0].StartMutation(ctx, turnLease, mutation.ID); err != nil {
		t.Fatal(err)
	}
	originID := "49000000-0000-4000-8000-000000000001"
	delivery := workflowDelivery(originID)
	delivery.RepositoryID, delivery.IssueID, delivery.IssueNumber = 49, 49, 49
	delivery.RepositoryOwner, delivery.RepositoryName = "owner", "repo"
	if inserted, err := databases[0].InsertWebhookDelivery(ctx, delivery); err != nil || !inserted {
		t.Fatalf("InsertWebhookDelivery() = (%t, %v)", inserted, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE webhook_deliveries SET status = 'PROCESSED', workflow_id = $2, processed_at = clock_timestamp() WHERE delivery_id = $1`, originID, fixture.workflowID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO normalized_events (
    delivery_id, payload, status, workflow_id, disposition, reason, applied_revision, processed_at
) VALUES ($1, $3, 'COMPLETED', $2, 'APPLIED', 'workflow_triggered', 3, clock_timestamp())`,
		originID, fixture.workflowID, normalizedPayload(originID, "triggered")); err != nil {
		t.Fatal(err)
	}
	jobID := "49000000-0000-4000-8000-000000000002"
	if _, err := pool.Exec(ctx, `
INSERT INTO jobs (
    id, queue, kind, payload, max_attempts, idempotency_key, workflow_id,
    workflow_attempt_id, normalized_event_id, action_key
) VALUES ($1, 'workflow', 'RECONCILE_GITHUB_LABELS', '{"state":"DEVELOPING","revision":3}', 1,
    'label-exhaustion-49', $2, $3, $4, 'reconcile-github-labels')`,
		jobID, fixture.workflowID, fixture.attemptID, originID); err != nil {
		t.Fatal(err)
	}
	lease, err := databases[0].ClaimWorkflowGitHubEffectJob(ctx, store.ReconcileGitHubLabelsJobKind, "label-worker", 5*time.Second)
	if err != nil || lease == nil {
		t.Fatalf("ClaimWorkflowGitHubEffectJob() = (%#v, %v)", lease, err)
	}
	effect, err := databases[0].GetWorkflowGitHubEffectContext(ctx, *lease)
	if err != nil {
		t.Fatal(err)
	}
	acknowledgement, err := databases[0].AcknowledgeWorkflowGitHubEffectFailure(ctx, *lease, effect,
		errors.New("GitHub App installation is missing"), false, 0)
	if err != nil || acknowledgement.HandoffApplied || acknowledgement.Revision != 3 || acknowledgement.State != workflow.StateDeveloping {
		t.Fatalf("terminal visible-effect acknowledgement = (%#v, %v)", acknowledgement, err)
	}
	if escalated, err := databases[0].ApplyNextWorkflowActionFailureEscalation(ctx, "escalation-worker", 5*time.Second); err != nil || escalated != nil {
		t.Fatalf("escalation with active turn = (%#v, %v), want deferred", escalated, err)
	}
	var state, assignmentStatus, sourceStatus, turnStatus, executionStatus, mutationState string
	var revision, derived, slotCount int
	var turnActive, admissionOpen bool
	if err := pool.QueryRow(ctx, `
SELECT workflow.status, workflow.state_revision, workflow.desired_assignment_status, source.status,
	   (SELECT count(*) FROM jobs WHERE normalized_event_id = $2
           AND action_key IN (
               'workflow-action:reconcile_github_labels:' || $3 || ':publish-human-handoff',
               'workflow-action:reconcile_github_labels:' || $3 || ':reconcile-github-labels'
           ))
	   , turn.status, turn.active, turn.mutation_admission_open,
	   execution.status, invocation.state,
	   (SELECT count(*) FROM agent_turn_slots WHERE agent_turn_id = turn.id)
FROM workflows AS workflow JOIN jobs AS source ON source.id = $3
JOIN agent_turns AS turn ON turn.id = $4
JOIN jobs AS execution ON execution.agent_turn_id = turn.id AND execution.kind = 'RUN_AGENT_TURN'
JOIN tool_invocations AS invocation ON invocation.id = $5
WHERE workflow.id = $1`, fixture.workflowID, originID, jobID, activeTurn.ID, mutation.ID).Scan(
		&state, &revision, &assignmentStatus, &sourceStatus, &derived,
		&turnStatus, &turnActive, &admissionOpen, &executionStatus, &mutationState, &slotCount,
	); err != nil {
		t.Fatal(err)
	}
	if state != string(workflow.StateDeveloping) || revision != 3 || assignmentStatus != string(workflow.AssignmentActive) ||
		sourceStatus != string(store.JobFailed) || derived != 0 || turnStatus != "RUNNING" || !turnActive || !admissionOpen ||
		executionStatus != string(store.JobLeased) || mutationState != string(store.MutationInFlight) || slotCount != 1 {
		t.Errorf("deferred exhaustion altered authority = %s@%d assignment %s source %s derived %d turn %s/%t/%t execution %s mutation %s slots %d", state, revision, assignmentStatus, sourceStatus, derived, turnStatus, turnActive, admissionOpen, executionStatus, mutationState, slotCount)
	}
	if err := databases[0].CompleteMutation(ctx, turnLease, mutation.ID, json.RawMessage(`{"comment_id":42}`)); err != nil {
		t.Fatal(err)
	}
	if err := databases[0].CloseMutationAdmission(ctx, turnLease); err != nil {
		t.Fatal(err)
	}
	settlement, err := settleLiveTurn(t, databases[0], ctx, turnLease, failedSettlementObservation("runtime failed after mutation completion"))
	if err != nil || settlement.SuccessorJobID == "" || settlement.Revision != 4 {
		t.Fatalf("SettleAgentTurn() = (%#v, %v)", settlement, err)
	}
	if escalated, err := databases[0].ApplyNextWorkflowActionFailureEscalation(ctx, "escalation-worker", 5*time.Second); err != nil || escalated != nil {
		t.Fatalf("escalation with successor authority = (%#v, %v), want deferred", escalated, err)
	}
	if _, err := pool.Exec(ctx, `
UPDATE jobs SET status = 'CANCELLED', completed_at = clock_timestamp(), updated_at = clock_timestamp(),
    last_error = 'test resolved successor authority'
WHERE id = $1 AND status = 'AVAILABLE'`, settlement.SuccessorJobID); err != nil {
		t.Fatal(err)
	}
	type escalationResult struct {
		result *store.WorkflowActionFailureEscalation
		err    error
	}
	start := make(chan struct{})
	results := make(chan escalationResult, 2)
	for index := range 2 {
		go func(database *store.Store) {
			<-start
			result, err := database.ApplyNextWorkflowActionFailureEscalation(ctx, "escalation-worker", 5*time.Second)
			results <- escalationResult{result: result, err: err}
		}(databases[index])
	}
	close(start)
	var applied, empty int
	for range 2 {
		result := <-results
		if result.err != nil {
			t.Fatal(result.err)
		}
		if result.result == nil {
			empty++
		} else if result.result.HandoffApplied && result.result.WorkflowRevision == 5 {
			applied++
		}
	}
	if applied != 1 || empty != 1 {
		t.Fatalf("concurrent escalation outcomes = applied %d empty %d", applied, empty)
	}

	var generatedLabelID string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM jobs WHERE workflow_id = $1 AND action_key = $2`, fixture.workflowID,
		"workflow-action:reconcile_github_labels:"+jobID+":reconcile-github-labels").Scan(&generatedLabelID); err != nil {
		t.Fatal(err)
	}
	generated, err := databases[0].ClaimWorkflowGitHubEffectJob(ctx, store.ReconcileGitHubLabelsJobKind, "label-worker", 5*time.Second)
	if err != nil || generated == nil || generated.ID != generatedLabelID {
		t.Fatalf("claim generated NEEDS_HUMAN label = (%#v, %v)", generated, err)
	}
	generatedEffect, err := databases[0].GetWorkflowGitHubEffectContext(ctx, *generated)
	if err != nil {
		t.Fatal(err)
	}
	second, err := databases[0].AcknowledgeWorkflowGitHubEffectFailure(ctx, *generated, generatedEffect,
		errors.New("GitHub still denies writes"), false, 0)
	if err != nil || second.HandoffApplied || second.Revision != 5 {
		t.Fatalf("nonrecursive visible-effect exhaustion = (%#v, %v)", second, err)
	}
	handoff, err := databases[0].ClaimWorkflowGitHubEffectJob(ctx, store.PublishHumanHandoffJobKind, "handoff-worker", 5*time.Second)
	if err != nil || handoff == nil {
		t.Fatalf("claim generated handoff = (%#v, %v)", handoff, err)
	}
	handoffEffect, err := databases[0].GetWorkflowGitHubEffectContext(ctx, *handoff)
	if err != nil {
		t.Fatal(err)
	}
	publicationFailure, err := databases[0].AcknowledgeWorkflowGitHubEffectFailure(ctx, *handoff, handoffEffect,
		errors.New("GitHub App lacks Issues write permission"), false, 0)
	if err != nil || publicationFailure.HandoffApplied || publicationFailure.Revision != 5 {
		t.Fatalf("terminal handoff publication failure = (%#v, %v)", publicationFailure, err)
	}
	var escalationJobs, terminalFailures int
	if err := pool.QueryRow(ctx, `
SELECT workflow.state_revision,
       (SELECT count(*) FROM jobs WHERE workflow_id = workflow.id AND kind = 'ESCALATE_WORKFLOW_ACTION_FAILURE'),
       (SELECT count(*) FROM workflow_action_failures WHERE workflow_id = workflow.id AND status = 'TERMINAL')
FROM workflows AS workflow WHERE workflow.id = $1`, fixture.workflowID).Scan(&revision, &escalationJobs, &terminalFailures); err != nil || revision != 5 {
		t.Fatalf("Workflow revision after recursive denial = (%d, %v)", revision, err)
	}
	if escalationJobs != 1 || terminalFailures != 2 {
		t.Errorf("nonrecursive failures = %d escalation jobs, %d terminal records", escalationJobs, terminalFailures)
	}
}

func TestSupersededHumanHandoffCleanupSurvivesLeaseExpiry(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	workflowID := "4a000000-0000-4000-8000-000000000001"
	if _, err := pool.Exec(ctx, `INSERT INTO workflows (
    id, repository_id, repository_owner, repository_name, issue_id, issue_number,
    status, state_revision, human_handoff_reason
) VALUES ($1, 501, 'acme', 'widgets', 502, 17, 'NEEDS_HUMAN', 7, 'agent_blocked')`, workflowID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO change_proposals (
    id, workflow_id, repository_id, repository_owner, repository_name,
    pull_request_id, pull_request_number, status, base_ref, base_sha, head_ref, head_sha
) VALUES ('4a000000-0000-4000-8000-000000000002', $1, 501, 'acme', 'widgets',
    503, 23, 'OPEN', 'main', 'base', 'feature', 'head')`, workflowID); err != nil {
		t.Fatal(err)
	}
	jobID := insertJob(t, pool, ctx, jobSeed{
		Queue: store.WorkflowActionQueue, Kind: store.PublishHumanHandoffJobKind,
		Payload:     json.RawMessage(`{"reason":"agent_blocked","revision":7,"pull_request_number":23}`),
		MaxAttempts: 3, IdempotencyKey: "handoff-cleanup-expiry", WorkflowID: workflowID,
	})
	// Allow race-instrumented PostgreSQL calls to finish before deliberately
	// expiring this leased cleanup job below.
	first, err := databases[0].ClaimWorkflowGitHubEffectJob(ctx, store.PublishHumanHandoffJobKind, "handoff-1", 2*time.Second)
	if err != nil || first == nil {
		t.Fatalf("first claim = (%#v, %v)", first, err)
	}
	effect, err := databases[0].GetWorkflowGitHubEffectContext(ctx, *first)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE workflows SET status = 'REVIEWING', state_revision = 8, human_handoff_reason = NULL WHERE id = $1`, workflowID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE workflow_attempts SET current_stage = 'review' WHERE workflow_id = $1 AND active`, workflowID); err != nil {
		t.Fatal(err)
	}
	acknowledgement, err := databases[0].AcknowledgeWorkflowGitHubEffect(ctx, *first, effect, json.RawMessage(`{"issue":{"id":101},"pull_request":{"id":102}}`))
	if err != nil || !acknowledgement.CleanupRequired {
		t.Fatalf("superseded acknowledgement = (%#v, %v)", acknowledgement, err)
	}
	time.Sleep(2100 * time.Millisecond)
	second, err := databases[0].ClaimWorkflowGitHubEffectJob(ctx, store.PublishHumanHandoffJobKind, "handoff-2", 5*time.Second)
	if err != nil || second == nil || second.ID != jobID || second.Attempt != 2 {
		t.Fatalf("reclaimed cleanup claim = (%#v, %v)", second, err)
	}
	cleanup, err := databases[0].GetWorkflowGitHubEffectContext(ctx, *second)
	if err != nil || !cleanup.CleanupRequired || cleanup.CleanupIssueNumber != 17 || cleanup.CleanupPullRequestNumber != 23 {
		t.Fatalf("reclaimed cleanup context = (%#v, %v)", cleanup, err)
	}
	failure, err := databases[0].AcknowledgeWorkflowGitHubEffectFailure(ctx, *second, cleanup,
		errors.New("GitHub cleanup temporarily unavailable"), true, time.Millisecond)
	if err != nil || !failure.RetryScheduled {
		t.Fatalf("cleanup failure acknowledgement = (%#v, %v)", failure, err)
	}
	time.Sleep(2 * time.Millisecond)
	third, err := databases[0].ClaimWorkflowGitHubEffectJob(ctx, store.PublishHumanHandoffJobKind, "handoff-3", 5*time.Second)
	if err != nil || third == nil || third.ID != jobID || third.Attempt != 3 {
		t.Fatalf("retried cleanup claim = (%#v, %v)", third, err)
	}
	if retriedCleanup, err := databases[0].GetWorkflowGitHubEffectContext(ctx, *third); err != nil || !retriedCleanup.CleanupRequired {
		t.Fatalf("retried cleanup context = (%#v, %v)", retriedCleanup, err)
	}
	if _, err := databases[0].AcknowledgeWorkflowGitHubEffectCleanup(ctx, *third); err != nil {
		t.Fatal(err)
	}
	if _, err := databases[0].AcknowledgeWorkflowGitHubEffectCleanup(ctx, *first); !errors.Is(err, store.ErrWorkflowGitHubEffectFenceLost) {
		t.Fatalf("stale cleanup acknowledgement error = %v", err)
	}
	if _, err := databases[0].AcknowledgeWorkflowGitHubEffectCleanup(ctx, *second); !errors.Is(err, store.ErrWorkflowGitHubEffectFenceLost) {
		t.Fatalf("stale retried cleanup acknowledgement error = %v", err)
	}
}

func TestSupersededHumanHandoffCleanupFinalFailureIsTerminalAndEscalatesWithProvenance(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	fixture := seedAgentSession(t, pool, 51)
	workflowID := fixture.workflowID
	if _, err := pool.Exec(ctx, `UPDATE workflows SET status = 'NEEDS_HUMAN', state_revision = 7,
    human_handoff_reason = 'agent_blocked', resume_role = 'DEVELOPER',
    desired_assignment_status = 'WAITING_FOR_HUMAN', desired_runtime_state = 'ACTIVE'
WHERE id = $1`, workflowID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE workflow_attempts SET infrastructure_failure_limit = 1 WHERE id = $1`, fixture.attemptID); err != nil {
		t.Fatal(err)
	}
	jobID := insertJob(t, pool, ctx, jobSeed{
		Queue: store.WorkflowActionQueue, Kind: store.PublishHumanHandoffJobKind,
		Payload: json.RawMessage(`{"reason":"agent_blocked","revision":7}`), MaxAttempts: 1,
		IdempotencyKey: "handoff-cleanup-final", WorkflowID: workflowID,
	})
	lease, err := databases[0].ClaimWorkflowGitHubEffectJob(ctx, store.PublishHumanHandoffJobKind, "handoff-worker", 5*time.Second)
	if err != nil || lease == nil {
		t.Fatalf("claim handoff = (%#v, %v)", lease, err)
	}
	effect, err := databases[0].GetWorkflowGitHubEffectContext(ctx, *lease)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
UPDATE workflows SET status = 'DEVELOPING', state_revision = 8, human_handoff_reason = NULL,
    resume_role = NULL, desired_assignment_status = 'ACTIVE'
WHERE id = $1`, workflowID); err != nil {
		t.Fatal(err)
	}
	acknowledgement, err := databases[0].AcknowledgeWorkflowGitHubEffect(ctx, *lease, effect, json.RawMessage(`{"issue":{"id":101}}`))
	if err != nil || !acknowledgement.CleanupRequired {
		t.Fatalf("record superseded cleanup = (%#v, %v)", acknowledgement, err)
	}
	diagnostic := "GitHub denied exact marker deletion"
	failure, err := databases[0].AcknowledgeWorkflowGitHubEffectFailure(ctx, *lease, effect, errors.New(diagnostic), false, 0)
	if err != nil || failure.RetryScheduled || failure.CleanupRequired || !failure.Superseded {
		t.Fatalf("terminal cleanup failure = (%#v, %v)", failure, err)
	}
	var cleanupStatus, cleanupDiagnostic, sourceStatus, failureStatus, sourceKind string
	var observedRevision, currentRevision int
	if err := pool.QueryRow(ctx, `
SELECT cleanup.status, cleanup.last_error, cleanup.observed_revision, cleanup.current_revision,
       source.status, action_failure.status, action_failure.source_kind
FROM workflow_github_effect_cleanups AS cleanup
JOIN jobs AS source ON source.id = cleanup.job_id
JOIN workflow_action_failures AS action_failure ON action_failure.source_job_id = source.id
WHERE cleanup.job_id = $1`, jobID).Scan(&cleanupStatus, &cleanupDiagnostic, &observedRevision,
		&currentRevision, &sourceStatus, &failureStatus, &sourceKind); err != nil {
		t.Fatal(err)
	}
	if cleanupStatus != "EXHAUSTED" || cleanupDiagnostic != diagnostic || observedRevision != 7 || currentRevision != 8 ||
		sourceStatus != string(store.JobFailed) || failureStatus != "PENDING" || sourceKind != store.PublishHumanHandoffJobKind {
		t.Errorf("terminal cleanup provenance = %s/%q %d->%d source %s failure %s/%s", cleanupStatus, cleanupDiagnostic, observedRevision, currentRevision, sourceStatus, failureStatus, sourceKind)
	}
	escalation, err := databases[0].ApplyNextWorkflowActionFailureEscalation(ctx, "failure-escalation", 5*time.Second)
	if err != nil || escalation == nil || !escalation.HandoffApplied || escalation.WorkflowRevision != 9 {
		t.Fatalf("cleanup failure escalation = (%#v, %v)", escalation, err)
	}
	var generated int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE workflow_id = $1
    AND kind IN ('PUBLISH_HUMAN_HANDOFF', 'RECONCILE_GITHUB_LABELS') AND id <> $2`, workflowID, jobID).Scan(&generated); err != nil {
		t.Fatal(err)
	}
	if generated != 2 {
		t.Errorf("cleanup failure generated effects = %d, want 2", generated)
	}
}

func TestWorkflowGitHubEffectFinalLeaseExpiryCreatesHumanHandoff(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	fixture := seedAgentSession(t, pool, 50)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := pool.Exec(ctx, `
UPDATE workflows SET status = 'DEVELOPING', state_revision = 2,
    desired_assignment_status = 'ACTIVE', desired_runtime_state = 'ACTIVE'
WHERE id = $1`, fixture.workflowID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE workflow_attempts SET infrastructure_failure_limit = 1 WHERE id = $1`, fixture.attemptID); err != nil {
		t.Fatal(err)
	}
	jobID := insertJob(t, pool, ctx, jobSeed{
		Queue: store.WorkflowActionQueue, Kind: store.ReconcileGitHubLabelsJobKind,
		Payload: json.RawMessage(`{"state":"DEVELOPING","revision":2}`), MaxAttempts: 1,
		IdempotencyKey: "label-final-expiry-50", WorkflowID: fixture.workflowID,
	})
	lease, err := databases[0].ClaimWorkflowGitHubEffectJob(ctx, store.ReconcileGitHubLabelsJobKind, "crashing-label-worker", 25*time.Millisecond)
	if err != nil || lease == nil || lease.ID != jobID {
		t.Fatalf("ClaimWorkflowGitHubEffectJob() = (%#v, %v)", lease, err)
	}
	time.Sleep(35 * time.Millisecond)
	if reclaimed, err := databases[0].ClaimWorkflowGitHubEffectJob(ctx, store.ReconcileGitHubLabelsJobKind, "replacement-label-worker", time.Second); err != nil || reclaimed != nil {
		t.Fatalf("ClaimWorkflowGitHubEffectJob() after final expiry = (%#v, %v), want (nil, nil)", reclaimed, err)
	}
	escalation, err := databases[0].ApplyNextWorkflowActionFailureEscalation(ctx, "failure-escalation", 5*time.Second)
	if err != nil || escalation == nil || !escalation.HandoffApplied || escalation.WorkflowRevision != 3 {
		t.Fatalf("ApplyNextWorkflowActionFailureEscalation() = (%#v, %v)", escalation, err)
	}
	var state, assignmentStatus, sourceStatus string
	var revision, derived int
	if err := pool.QueryRow(ctx, `
SELECT workflow.status, workflow.state_revision, workflow.desired_assignment_status, source.status,
       (SELECT count(*) FROM jobs WHERE workflow_id = workflow.id
           AND kind IN ('PUBLISH_HUMAN_HANDOFF', 'RECONCILE_GITHUB_LABELS') AND id <> source.id)
FROM workflows AS workflow JOIN jobs AS source ON source.id = $2
WHERE workflow.id = $1`, fixture.workflowID, jobID).Scan(&state, &revision, &assignmentStatus, &sourceStatus, &derived); err != nil {
		t.Fatal(err)
	}
	if state != string(workflow.StateNeedsHuman) || revision != 3 || assignmentStatus != string(workflow.AssignmentWaitingForHuman) || sourceStatus != string(store.JobFailed) || derived != 2 {
		t.Errorf("final expiry = Workflow %s@%d assignment %s source %s derived %d", state, revision, assignmentStatus, sourceStatus, derived)
	}
}

func TestWorkflowGitHubEffectClaimsSerializeSameKindPerWorkflow(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 3)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	workflowA := "7c000000-0000-4000-8000-000000000001"
	workflowB := "7c000000-0000-4000-8000-000000000002"
	if _, err := pool.Exec(ctx, `
INSERT INTO workflows (
    id, repository_id, repository_owner, repository_name, issue_id, issue_number,
    status, state_revision
)
VALUES ($1, 201, 'acme', 'widgets-a', 202, 17, 'REVIEWING', 3),
       ($2, 211, 'acme', 'widgets-b', 212, 18, 'DEVELOPING', 1)`, workflowA, workflowB); err != nil {
		t.Fatalf("seed Workflows: %v", err)
	}
	enqueue := func(key, workflowID string, revision, priority int) string {
		t.Helper()
		return insertJob(t, pool, ctx, jobSeed{
			Queue: store.WorkflowActionQueue, Kind: store.ReconcileGitHubLabelsJobKind,
			Payload:  json.RawMessage(fmt.Sprintf(`{"state":"DEVELOPING","revision":%d}`, revision)),
			Priority: priority, MaxAttempts: 3, IdempotencyKey: key, WorkflowID: workflowID,
		})
	}
	oldA := enqueue("serialized-label-a-old", workflowA, 1, 20)
	newA := enqueue("serialized-label-a-new", workflowA, 2, 10)
	jobB := enqueue("serialized-label-b", workflowB, 1, 0)

	type claimResult struct {
		lease *store.JobLease
		err   error
	}
	start := make(chan struct{})
	results := make(chan claimResult, 2)
	for index := range 2 {
		go func(database *store.Store, owner string) {
			<-start
			lease, err := database.ClaimWorkflowGitHubEffectJob(ctx, store.ReconcileGitHubLabelsJobKind, owner, 5*time.Second)
			results <- claimResult{lease: lease, err: err}
		}(databases[index], fmt.Sprintf("label-worker-%d", index))
	}
	close(start)
	claimed := make(map[string]*store.JobLease, 2)
	for range 2 {
		result := <-results
		if result.err != nil || result.lease == nil {
			t.Fatalf("concurrent ClaimWorkflowGitHubEffectJob() = (%#v, %v)", result.lease, result.err)
		}
		if previous := claimed[result.lease.WorkflowID]; previous != nil {
			t.Fatalf("same Workflow leased concurrently: %#v and %#v", previous, result.lease)
		}
		claimed[result.lease.WorkflowID] = result.lease
	}
	if claimed[workflowA] == nil || claimed[workflowB] == nil || claimed[workflowB].ID != jobB {
		t.Fatalf("concurrent claims = %#v, want one eligible A job and unrelated B %s", claimed, jobB)
	}
	// SKIP LOCKED may skip the higher-priority A candidate under contention.
	// Exclusivity and unrelated progress hold regardless of which A job wins.
	remainingA, claimedRevision := newA, uint64(1)
	switch claimed[workflowA].ID {
	case oldA:
	case newA:
		remainingA, claimedRevision = oldA, 2
	default:
		t.Fatalf("Workflow A claimed an unseeded job: %#v", claimed[workflowA])
	}
	if blocked, err := databases[2].ClaimWorkflowGitHubEffectJob(ctx, store.ReconcileGitHubLabelsJobKind, "label-worker-2", 5*time.Second); err != nil || blocked != nil {
		t.Fatalf("claim while both Workflows have live label effects = (%#v, %v), want nil", blocked, err)
	}

	for workflowID, lease := range claimed {
		effect, err := databases[2].GetWorkflowGitHubEffectContext(ctx, *lease)
		if err != nil {
			t.Fatalf("GetWorkflowGitHubEffectContext(%s) error = %v", workflowID, err)
		}
		if workflowID == workflowA && (effect.JobRevision != claimedRevision || effect.Revision != 3 || effect.State != workflow.StateReviewing) {
			t.Fatalf("claimed A job context = %#v, want job revision %d and latest durable revision 3", effect, claimedRevision)
		}
		if _, err := databases[2].AcknowledgeWorkflowGitHubEffect(ctx, *lease, effect, json.RawMessage(`{}`)); err != nil {
			t.Fatalf("acknowledge %s: %v", workflowID, err)
		}
	}
	next, err := databases[2].ClaimWorkflowGitHubEffectJob(ctx, store.ReconcileGitHubLabelsJobKind, "label-worker-2", 5*time.Second)
	if err != nil || next == nil || next.ID != remainingA {
		t.Fatalf("next serialized A claim = (%#v, %v), want remaining job %s", next, err, remainingA)
	}
	effect, err := databases[2].GetWorkflowGitHubEffectContext(ctx, *next)
	if err != nil || effect.Revision != 3 || effect.State != workflow.StateReviewing {
		t.Fatalf("newer queued A job latest context = (%#v, %v)", effect, err)
	}
}

func TestWorkflowGitHubEffectClaimsKeepLiveLeasesExclusiveUnderContention(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 3)
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	const workflowA = "7d000000-0000-4000-8000-000000000001"
	const workflowB = "7d000000-0000-4000-8000-000000000002"
	if _, err := pool.Exec(ctx, `INSERT INTO workflows (
    id, repository_id, repository_owner, repository_name, issue_id, issue_number,
    status, state_revision, human_handoff_reason
)
VALUES ($1, 301, 'acme', 'widgets-a', 302, 17, 'NEEDS_HUMAN', 1, 'agent_blocked'),
       ($2, 311, 'acme', 'widgets-b', 312, 18, 'NEEDS_HUMAN', 1, 'agent_blocked')`, workflowA, workflowB); err != nil {
		t.Fatal(err)
	}
	const leaseDuration = 5 * time.Minute // Live for longer than the entire test deadline.
	acknowledge := func(lease *store.JobLease) {
		t.Helper()
		effect, err := databases[2].GetWorkflowGitHubEffectContext(ctx, *lease)
		if err != nil {
			t.Fatal(err)
		}
		ack, err := databases[2].AcknowledgeWorkflowGitHubEffect(ctx, *lease, effect, json.RawMessage(`{}`))
		if err != nil || ack.CleanupRequired || ack.Superseded {
			t.Fatalf("acknowledge contention fixture = (%#v, %v)", ack, err)
		}
	}
	for _, kind := range []string{store.ReconcileGitHubLabelsJobKind, store.PublishHumanHandoffJobKind} {
		otherKind := store.PublishHumanHandoffJobKind
		if kind == otherKind {
			otherKind = store.ReconcileGitHubLabelsJobKind
		}
		for round := range 50 {
			enqueue := func(suffix, workflowID, jobKind string, priority int) string {
				t.Helper()
				return insertJob(t, pool, ctx, jobSeed{
					Queue: store.WorkflowActionQueue, Kind: jobKind,
					Payload:  json.RawMessage(`{"state":"NEEDS_HUMAN","reason":"agent_blocked","revision":1}`),
					Priority: priority, MaxAttempts: 3,
					IdempotencyKey: fmt.Sprintf("effect-contention:%s:%d:%s", kind, round, suffix), WorkflowID: workflowID,
				})
			}
			firstA := enqueue("first-a", workflowA, kind, 100)
			secondA := enqueue("second-a", workflowA, kind, 50)
			jobB := enqueue("b", workflowB, kind, 0)
			otherA := enqueue("other-kind-a", workflowA, otherKind, 100)
			unlockCandidate := func() error { return nil }
			if round%2 == 1 {
				// Make the lower-priority winner deterministic in half the rounds.
				// A locked job is skipped, without excluding its entire Workflow.
				barrier, err := pool.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					_ = barrier.Rollback(cleanup)
				})
				var lockedID string
				if err := barrier.QueryRow(ctx, `SELECT id::text FROM jobs WHERE id = $1 FOR UPDATE`, firstA).Scan(&lockedID); err != nil || lockedID != firstA {
					t.Fatalf("lock higher-priority candidate = (%s, %v)", lockedID, err)
				}
				unlockCandidate = func() error { return barrier.Rollback(ctx) }
			}
			type claimResult struct {
				lease *store.JobLease
				err   error
			}
			start := make(chan struct{})
			results := make(chan claimResult, 2)
			for index := range 2 {
				go func(database *store.Store, owner string) {
					<-start
					lease, err := database.ClaimWorkflowGitHubEffectJob(ctx, kind, owner, leaseDuration)
					results <- claimResult{lease: lease, err: err}
				}(databases[index], fmt.Sprintf("effect-contender-%d", index))
			}
			close(start)
			claimed := make(map[string]*store.JobLease, 2)
			for range 2 {
				result := <-results
				if result.err != nil || result.lease == nil {
					t.Fatalf("%s round %d: concurrent claim = (%#v, %v)", kind, round, result.lease, result.err)
				}
				if previous := claimed[result.lease.WorkflowID]; previous != nil {
					t.Fatalf("%s round %d: overlapping live Workflow leases: %#v and %#v", kind, round, previous, result.lease)
				}
				claimed[result.lease.WorkflowID] = result.lease
			}
			if claimed[workflowA] == nil || claimed[workflowB] == nil || claimed[workflowB].ID != jobB {
				t.Fatalf("%s round %d: unrelated Workflow starved: claims %#v, want one eligible A job and B %s", kind, round, claimed, jobB)
			}
			if round%2 == 1 && claimed[workflowA].ID != secondA {
				t.Fatalf("%s round %d: locked first candidate was not skipped: %#v", kind, round, claimed[workflowA])
			}
			if err := unlockCandidate(); err != nil {
				t.Fatal(err)
			}
			remainingA := secondA
			switch claimed[workflowA].ID {
			case firstA:
			case secondA:
				remainingA = firstA
			default:
				t.Fatalf("%s round %d: Workflow A claimed an unseeded job: %#v", kind, round, claimed[workflowA])
			}
			if blocked, err := databases[2].ClaimWorkflowGitHubEffectJob(ctx, kind, "blocked-effect-contender", leaseDuration); err != nil || blocked != nil {
				t.Fatalf("%s round %d: claim alongside live same-kind lease = (%#v, %v)", kind, round, blocked, err)
			}
			other, err := databases[2].ClaimWorkflowGitHubEffectJob(ctx, otherKind, "independent-kind-contender", leaseDuration)
			if err != nil || other == nil || other.ID != otherA {
				t.Fatalf("%s round %d: independent kind blocked = (%#v, %v)", kind, round, other, err)
			}
			acknowledge(other)
			acknowledge(claimed[workflowA])
			acknowledge(claimed[workflowB])
			next, err := databases[2].ClaimWorkflowGitHubEffectJob(ctx, kind, "released-effect-contender", leaseDuration)
			if err != nil || next == nil || next.ID != remainingA {
				t.Fatalf("%s round %d: queued successor claim = (%#v, %v), want remaining job %s", kind, round, next, err, remainingA)
			}
			acknowledge(next)
		}
	}
}

func TestWorkflowGitHubEffectClaimsBlockUncommittedHeartbeatAcrossExpiry(t *testing.T) {
	for _, kind := range []string{store.ReconcileGitHubLabelsJobKind, store.PublishHumanHandoffJobKind} {
		for _, abortHeartbeat := range []bool{false, true} {
			outcome := "commit"
			if abortHeartbeat {
				outcome = "abort"
			}
			t.Run(kind+"/"+outcome, func(t *testing.T) {
				databases, pool := openPhaseFiveStores(t, 3)
				ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
				defer cancel()
				const workflowA = "7e000000-0000-4000-8000-000000000001"
				const workflowC = "7e000000-0000-4000-8000-000000000002"
				if _, err := pool.Exec(ctx, `INSERT INTO workflows (
    id, repository_id, repository_owner, repository_name, issue_id, issue_number,
    status, state_revision, human_handoff_reason
)
VALUES ($1, 401, 'acme', 'widgets-a', 402, 17, 'NEEDS_HUMAN', 1, 'agent_blocked'),
       ($2, 411, 'acme', 'widgets-c', 412, 18, 'NEEDS_HUMAN', 1, 'agent_blocked')`, workflowA, workflowC); err != nil {
					t.Fatal(err)
				}
				enqueue := func(key, workflowID string, priority int) string {
					t.Helper()
					return insertJob(t, pool, ctx, jobSeed{
						Queue: store.WorkflowActionQueue, Kind: kind,
						Payload:  json.RawMessage(`{"state":"NEEDS_HUMAN","reason":"agent_blocked","revision":1}`),
						Priority: priority, MaxAttempts: 3, IdempotencyKey: key, WorkflowID: workflowID,
					})
				}
				jobA := enqueue("heartbeat-expiry-a", workflowA, 100)
				jobB := enqueue("heartbeat-expiry-b", workflowA, 50)
				jobC := enqueue("heartbeat-expiry-c", workflowC, 0)
				original, err := databases[0].ClaimWorkflowGitHubEffectJob(ctx, kind, "original-effect-owner", 3*time.Second)
				if err != nil || original == nil || original.ID != jobA {
					t.Fatalf("claim A before heartbeat = (%#v, %v)", original, err)
				}
				barrier, err := pool.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					_ = barrier.Rollback(cleanup)
				}()
				var blockerPID, attempt int
				if err := barrier.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&blockerPID); err != nil {
					t.Fatal(err)
				}
				if err := barrier.QueryRow(ctx, `SELECT attempt_number FROM job_attempts
WHERE job_id = $1 AND attempt_number = $2 FOR UPDATE`, jobA, original.Attempt).Scan(&attempt); err != nil || attempt != original.Attempt {
					t.Fatalf("lock A's attempt row = (%d, %v)", attempt, err)
				}
				heartbeatCtx, stopHeartbeat := context.WithCancel(ctx)
				defer stopHeartbeat()
				heartbeatDone := make(chan error, 1)
				go func() {
					heartbeatDone <- databases[1].HeartbeatJob(heartbeatCtx, *original, time.Minute)
				}()
				await := func(description string, condition func() (bool, error)) {
					t.Helper()
					ticker := time.NewTicker(10 * time.Millisecond)
					defer ticker.Stop()
					for {
						ready, err := condition()
						if err != nil {
							t.Fatalf("wait for %s: %v", description, err)
						}
						if ready {
							return
						}
						select {
						case <-ctx.Done():
							t.Fatalf("wait for %s: %v", description, ctx.Err())
						case <-ticker.C:
						}
					}
				}
				isHeartbeatWaiting := func() (bool, error) {
					var waiting bool
					// The attempt UPDATE follows the job UPDATE, so this real lock
					// wait proves renewal has reached the uncommitted window.
					err := pool.QueryRow(ctx, `SELECT EXISTS (
    SELECT 1 FROM pg_stat_activity AS activity
    WHERE activity.wait_event_type = 'Lock'
      AND $1 = ANY(pg_blocking_pids(activity.pid))
      AND position('UPDATE job_attempts' IN activity.query) > 0
)`, blockerPID).Scan(&waiting)
					return waiting, err
				}
				await("heartbeat blocked on the attempt row", func() (bool, error) {
					select {
					case err := <-heartbeatDone:
						return false, fmt.Errorf("heartbeat ended before reaching the lock barrier: %v", err)
					default:
						return isHeartbeatWaiting()
					}
				})
				await("A's committed lease expiry", func() (bool, error) {
					var expired bool
					err := pool.QueryRow(ctx, `SELECT status = 'LEASED' AND lease_expires_at <= clock_timestamp()
FROM jobs WHERE id = $1`, jobA).Scan(&expired)
					return expired, err
				})
				if waiting, err := isHeartbeatWaiting(); err != nil || !waiting {
					t.Fatalf("heartbeat no longer waiting across committed expiry: %t, %v", waiting, err)
				}
				unrelated, err := databases[2].ClaimWorkflowGitHubEffectJob(ctx, kind, "unrelated-effect-owner", time.Minute)
				if err != nil || unrelated == nil || unrelated.ID != jobC {
					t.Fatalf("claim during uncommitted renewal = (%#v, %v), want unrelated C %s, never B %s", unrelated, err, jobC, jobB)
				}
				assertBlocked := func() {
					t.Helper()
					if lease, err := databases[2].ClaimWorkflowGitHubEffectJob(ctx, kind, "blocked-effect-owner", time.Minute); err != nil || lease != nil {
						t.Fatalf("claim B alongside unresolved A = (%#v, %v)", lease, err)
					}
				}
				assertBlocked()
				current := original
				if abortHeartbeat {
					stopHeartbeat()
					select {
					case err := <-heartbeatDone:
						if !errors.Is(err, context.Canceled) {
							t.Fatalf("aborted heartbeat = %v, want cancellation", err)
						}
					case <-ctx.Done():
						t.Fatalf("aborted heartbeat did not return: %v", ctx.Err())
					}
					if err := barrier.Rollback(ctx); err != nil {
						t.Fatal(err)
					}
					await("successful reclamation after heartbeat rollback", func() (bool, error) {
						var err error
						current, err = databases[2].ClaimWorkflowGitHubEffectJob(ctx, kind, "replacement-effect-owner", time.Minute)
						return current != nil, err
					})
					if current.ID != jobA || current.Attempt != original.Attempt+1 || current.LeaseToken == original.LeaseToken {
						t.Fatalf("reclaimed A after aborted renewal = %#v", current)
					}
					var expiredAttempt bool
					if err := pool.QueryRow(ctx, `SELECT status = 'EXPIRED' AND heartbeat_at IS NULL
FROM job_attempts WHERE job_id = $1 AND attempt_number = $2`, jobA, original.Attempt).Scan(&expiredAttempt); err != nil || !expiredAttempt {
						t.Fatalf("original attempt after heartbeat rollback = expired %t, error %v", expiredAttempt, err)
					}
					if _, err := databases[0].GetWorkflowGitHubEffectContext(ctx, *original); !errors.Is(err, store.ErrWorkflowGitHubEffectFenceLost) {
						t.Fatalf("original effect fence survived reclamation: %v", err)
					}
				} else {
					if err := barrier.Commit(ctx); err != nil {
						t.Fatal(err)
					}
					select {
					case err := <-heartbeatDone:
						if err != nil {
							t.Fatalf("commit heartbeat: %v", err)
						}
					case <-ctx.Done():
						t.Fatalf("renewing heartbeat did not commit: %v", ctx.Err())
					}
					var renewed bool
					if err := pool.QueryRow(ctx, `SELECT status = 'LEASED'
    AND lease_expires_at > clock_timestamp() AND lease_expires_at > $2
FROM jobs WHERE id = $1`, jobA, original.LeaseExpiresAt).Scan(&renewed); err != nil || !renewed {
						t.Fatalf("renewed A = %t, error %v", renewed, err)
					}
				}
				assertBlocked()
				acknowledge := func(lease *store.JobLease) {
					t.Helper()
					effect, err := databases[2].GetWorkflowGitHubEffectContext(ctx, *lease)
					if err != nil {
						t.Fatal(err)
					}
					if ack, err := databases[2].AcknowledgeWorkflowGitHubEffect(ctx, *lease, effect, json.RawMessage(`{}`)); err != nil || ack.CleanupRequired || ack.Superseded {
						t.Fatalf("acknowledge heartbeat fixture = (%#v, %v)", ack, err)
					}
				}
				acknowledge(current)
				next, err := databases[2].ClaimWorkflowGitHubEffectJob(ctx, kind, "queued-effect-owner", time.Minute)
				if err != nil || next == nil || next.ID != jobB {
					t.Fatalf("B after A acknowledgement = (%#v, %v), want %s", next, err, jobB)
				}
				acknowledge(next)
				acknowledge(unrelated)
			})
		}
	}
}

func TestNormalHandoffDiagnosticsRequireExactRevisionAndExcludeSafetyJobs(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	const workflowID = "7a000000-0000-4000-8000-000000000099"
	if _, err := pool.Exec(ctx, `INSERT INTO workflows (
    id, repository_id, repository_owner, repository_name, issue_id, issue_number,
    status, state_revision, human_handoff_reason
) VALUES ($1, 91, 'acme', 'widgets', 92, 17, 'NEEDS_HUMAN', 7, 'agent_blocked')`, workflowID); err != nil {
		t.Fatal(err)
	}
	enqueue := func(key, payload string) string {
		t.Helper()
		return insertJob(t, pool, ctx, jobSeed{
			Queue: store.WorkflowActionQueue, Kind: store.PublishHumanHandoffJobKind,
			Payload: json.RawMessage(payload), MaxAttempts: 3, IdempotencyKey: key, WorkflowID: workflowID,
		})
	}
	oldID := enqueue("old-normal", `{"reason":"agent_blocked","diagnostic":"obsolete blocker","revision":7}`)
	lease, err := databases[0].ClaimWorkflowGitHubEffectJob(ctx, store.PublishHumanHandoffJobKind, "handoff", 10*time.Second)
	if err != nil || lease == nil || lease.ID != oldID {
		t.Fatalf("claim old normal job = (%#v, %v)", lease, err)
	}
	observed, err := databases[0].GetWorkflowGitHubEffectContext(ctx, *lease)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE workflows SET state_revision = 8 WHERE id = $1`, workflowID); err != nil {
		t.Fatal(err)
	}
	currentID := enqueue("current-normal", `{"reason":"agent_blocked","diagnostic":"replacement blocker","revision":8,"context":{"explanation":"replacement context"},"source_head_sha":"source-head"}`)
	safetyID := enqueue("current-safety", `{"reason":"agent_blocked","diagnostic":"independent safety report","revision":8,"safety_diagnostic":true}`)
	current, err := databases[0].GetWorkflowGitHubEffectContext(ctx, *lease)
	if err != nil || current.JobRevision != 7 || current.Revision != 8 || current.HandoffDiagnostic != "replacement blocker" || current.HandoffContext == nil || current.HandoffContext.Explanation != "replacement context" || current.HandoffSourceHeadSHA != "source-head" {
		t.Fatalf("current explanation = (%#v, %v)", current, err)
	}
	ack, err := databases[0].AcknowledgeWorkflowGitHubEffect(ctx, *lease, observed, json.RawMessage(`{}`))
	if err != nil || !ack.Superseded || !ack.CleanupRequired {
		t.Fatalf("same-reason replacement acknowledgement = (%#v, %v)", ack, err)
	}
	if _, err := databases[0].AcknowledgeWorkflowGitHubEffectCleanup(ctx, *lease); err != nil {
		t.Fatal(err)
	}
	// Missing current normal evidence must not fall back to an older blocker,
	// even when its reason matches or a current safety report is available.
	if _, err := pool.Exec(ctx, `UPDATE workflows SET state_revision = 9 WHERE id = $1`, workflowID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE jobs SET status = 'SUCCEEDED' WHERE id = $1`, safetyID); err != nil {
		t.Fatal(err)
	}
	lease, err = databases[0].ClaimWorkflowGitHubEffectJob(ctx, store.PublishHumanHandoffJobKind, "handoff", 10*time.Second)
	if err != nil || lease == nil || lease.ID != currentID {
		t.Fatalf("claim stale replacement = (%#v, %v)", lease, err)
	}
	current, err = databases[0].GetWorkflowGitHubEffectContext(ctx, *lease)
	if err != nil || current.HandoffDiagnostic != "" || current.HandoffContext != nil || current.HandoffSourceHeadSHA != "" {
		t.Fatalf("missing current explanation = (%#v, %v)", current, err)
	}
}

func TestPlanningReadyFinalLabelFailureDrainsEscalation(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	fixture := seedAgentSessionForRole(t, pool, 1050, workflow.RolePlanner)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := pool.Exec(ctx, `
UPDATE workflows SET status = 'PLAN_READY', planning_only=true, state_revision = 2,
    desired_assignment_status = 'ACTIVE', desired_runtime_state = 'ACTIVE'
WHERE id = $1`, fixture.workflowID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE workflow_attempts SET infrastructure_failure_limit = 1, current_stage = 'planning' WHERE id = $1`, fixture.attemptID); err != nil {
		t.Fatal(err)
	}
	// Preserve genuine immutable completion history through operational recovery.
	stateHistory := collaboration.State{}
	if err := stateHistory.StartPlanning(collaboration.OriginalRequest{Title: "Checklist", Body: "Help small teams", Source: collaboration.Source{Channel: "fixture", ID: "original"}}); err != nil {
		t.Fatal(err)
	}
	stateHistory.Prepare(fixture.assignmentID, "planning-turn")
	content := collaboration.PlanningContent{Summary: "A complete local checklist with no retained personal data.", UnresolvedDecisions: []string{}, Title: "Checklist", Status: "proposed", Changes: "Initial plan", RequirementsBrief: "Ephemeral checklist", TechnicalPlan: "Local state and reset tests", InvestigatedCommit: strings.Repeat("a", 40), Evidence: []string{"README.md"}}
	if _, err := stateHistory.ReserveCheckpoint("P1", fixture.assignmentID, "planning-turn", content); err != nil {
		t.Fatal(err)
	}
	if err := stateHistory.ConfirmCheckpoint("P1", collaboration.Source{Channel: "fixture", ID: "published"}); err != nil {
		t.Fatal(err)
	}
	receipt := stateHistory.Accept("confirmation", collaboration.Command{Kind: "confirm-plan", Target: "P1"}, collaboration.Admission{Active: true, Authorized: true, ParticipantID: fixture.assignmentID, Actor: collaboration.Actor{ID: "human"}, Source: collaboration.Source{Channel: "fixture", ID: "confirmation"}, At: time.Now()})
	if receipt.ResponseID == "" {
		t.Fatal(receipt)
	}
	stateHistory.Prepare(fixture.assignmentID, "final-turn")
	if err := stateHistory.Assess("assessed-confirmation", fixture.assignmentID, "final-turn", []collaboration.Assessment{{InputID: "confirmation", EvidenceIDs: []string{"confirmation"}, Disposition: "confirmed", Explanation: "Exact published pair accepted without changes."}}); err != nil {
		t.Fatal(err)
	}
	if err := stateHistory.ValidatePlanning("complete", "P1", fixture.assignmentID, "final-turn", strings.Repeat("a", 40), "Still applicable", true); err != nil {
		t.Fatal(err)
	}
	stateHistory.Planning.ReadyRevision = "P1"
	history, _ := json.Marshal(stateHistory)
	if _, err := pool.Exec(ctx, `INSERT INTO work_item_collaboration(workflow_id,state) VALUES($1,$2)`, fixture.workflowID, history); err != nil {
		t.Fatal(err)
	}
	jobID := insertJob(t, pool, ctx, jobSeed{
		Queue: store.WorkflowActionQueue, Kind: store.ReconcileGitHubLabelsJobKind,
		Payload: json.RawMessage(`{"state":"PLAN_READY","revision":2}`), MaxAttempts: 1,
		IdempotencyKey: "label-final-expiry-50", WorkflowID: fixture.workflowID,
	})
	lease, err := databases[0].ClaimWorkflowGitHubEffectJob(ctx, store.ReconcileGitHubLabelsJobKind, "crashing-label-worker", 25*time.Millisecond)
	if err != nil || lease == nil || lease.ID != jobID {
		t.Fatalf("ClaimWorkflowGitHubEffectJob() = (%#v, %v)", lease, err)
	}
	time.Sleep(35 * time.Millisecond)
	if reclaimed, err := databases[0].ClaimWorkflowGitHubEffectJob(ctx, store.ReconcileGitHubLabelsJobKind, "replacement-label-worker", time.Second); err != nil || reclaimed != nil {
		t.Fatalf("ClaimWorkflowGitHubEffectJob() after final expiry = (%#v, %v), want (nil, nil)", reclaimed, err)
	}
	escalation, err := databases[0].ApplyNextWorkflowActionFailureEscalation(ctx, "failure-escalation", 5*time.Second)
	if err != nil || escalation == nil || !escalation.HandoffApplied || escalation.WorkflowRevision != 3 {
		t.Fatalf("ApplyNextWorkflowActionFailureEscalation() = (%#v, %v)", escalation, err)
	}
	var state, assignmentStatus, sourceStatus string
	var revision, derived int
	if err := pool.QueryRow(ctx, `
SELECT workflow.status, workflow.state_revision, workflow.desired_assignment_status, source.status,
       (SELECT count(*) FROM jobs WHERE workflow_id = workflow.id
           AND kind IN ('PUBLISH_HUMAN_HANDOFF', 'RECONCILE_GITHUB_LABELS') AND id <> source.id)
FROM workflows AS workflow JOIN jobs AS source ON source.id = $2
WHERE workflow.id = $1`, fixture.workflowID, jobID).Scan(&state, &revision, &assignmentStatus, &sourceStatus, &derived); err != nil {
		t.Fatal(err)
	}
	if state != string(workflow.StateNeedsHuman) || revision != 3 || assignmentStatus != string(workflow.AssignmentWaitingForHuman) || sourceStatus != string(store.JobFailed) || derived != 2 {
		t.Errorf("final expiry = Workflow %s@%d assignment %s source %s derived %d", state, revision, assignmentStatus, sourceStatus, derived)
	}
	if next, err := databases[0].ApplyNextWorkflowActionFailureEscalation(ctx, "failure-escalation", 5*time.Second); err != nil || next != nil {
		t.Fatal("escalation remained pending", next, err)
	}
	var successors int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE workflow_id=$1 AND kind='PREPARE_AGENT_TURN'`, fixture.workflowID).Scan(&successors); err != nil || successors != 0 {
		t.Fatal("implementation allocated", successors, err)
	}
	delivery := workflowDelivery(uuid.NewString())
	delivery.RepositoryID, delivery.IssueID, delivery.IssueNumber = 1050, 1050, 1050
	delivery.RepositoryOwner, delivery.RepositoryName = "owner", "repo"
	claim := claimWorkflowDelivery(t, databases[0], ctx, delivery)
	recovered, err := databases[0].CompleteWebhookTransition(ctx, claim.DeliveryID, claim.ClaimToken, normalizedPayload(claim.DeliveryID, "labeled"), store.WorkflowLocator{RepositoryID: 1050, IssueID: 1050, IssueNumber: 1050}, func(c store.WorkflowEventContext) (workflow.Event, error) {
		return workflow.TriggerEvent{EventMetadata: c.Metadata, AttemptID: uuid.NewString(), AttemptNumber: c.Snapshot.LastAttemptNumber + 1}, nil
	})
	if err != nil || recovered.State != workflow.StatePlanReady {
		t.Fatal("completed plan not restored", recovered, err)
	}
	var after []byte
	var attempts, turns int
	if err = pool.QueryRow(ctx, `SELECT c.state,(SELECT count(*) FROM workflow_attempts WHERE workflow_id=$1),(SELECT count(*) FROM jobs WHERE workflow_id=$1 AND kind IN ('PREPARE_AGENT_TURN','REVALIDATE_TERMINAL_INTENT')) FROM work_item_collaboration c WHERE c.workflow_id=$1`, fixture.workflowID).Scan(&after, &attempts, &turns); err != nil {
		t.Fatal(err)
	}
	var preserved collaboration.State
	if err = json.Unmarshal(after, &preserved); err != nil {
		t.Fatal(err)
	}
	if preserved.Planning.ReadyRevision != "P1" || len(preserved.Planning.Revalidations) != 1 || len(preserved.Planning.Revisions) != 1 || attempts != 1 || turns != 0 {
		t.Fatal("completed plan reopened", preserved.Planning, attempts, turns)
	}

	labels, err := databases[0].ClaimWorkflowGitHubEffectJob(ctx, store.ReconcileGitHubLabelsJobKind, "restored-labels", time.Minute)
	if err != nil || labels == nil {
		t.Fatal(labels, err)
	}
	effect, err := databases[0].GetWorkflowGitHubEffectContext(ctx, *labels)
	if err != nil || effect.State != workflow.StatePlanReady || effect.HandoffReason != "" {
		t.Fatal(effect, err)
	}
	if _, err = databases[0].AcknowledgeWorkflowGitHubEffect(ctx, *labels, effect, json.RawMessage(`{"reconciled":true}`)); err != nil {
		t.Fatal(err)
	}

}
