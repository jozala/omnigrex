package workflowevents_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/github/webhook"
	"github.com/jozala/omnigrex/internal/legacycoordinator/workflowevents"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/workflow"
)

func TestProcessorAppliesSupportedDeliveryAtomically(t *testing.T) {
	receivedAt := time.Date(2026, time.September, 2, 7, 30, 0, 0, time.UTC)
	inbox := &processorInbox{
		claims: []*store.WebhookClaim{{
			WebhookDelivery: store.WebhookDelivery{
				DeliveryID:      validDeliveryID(),
				EventName:       "issues",
				Action:          "labeled",
				RepositoryID:    9123,
				RepositoryOwner: "jozala",
				RepositoryName:  "omnigrex",
				IssueID:         456,
				IssueNumber:     12,
				Payload:         []byte(`{"action":"labeled","repository":{"id":9123,"name":"omnigrex","owner":{"login":"jozala"}},"issue":{"id":456,"number":12},"label":{"name":"omnigrex:run"}}`),
			},
			ClaimOwner: "processor-a",
			ClaimToken: "323e4567-e89b-12d3-a456-426614174000",
			ReceivedAt: receivedAt,
		}},
		atomicSnapshot: workflow.Snapshot{State: workflow.StateAbsent},
	}
	processor, err := newLegacyProcessor(inbox, webhook.ProcessorConfig{
		ClaimOwner:       "processor-a",
		LeaseDuration:    30 * time.Second,
		IdlePollInterval: time.Second,
		RetryDelay:       5 * time.Second,
	}, 30*24*time.Hour)
	if err != nil {
		t.Fatalf("NewProcessor() error = %v", err)
	}

	processed, err := processor.ProcessNext(context.Background())
	if err != nil {
		t.Fatalf("ProcessNext() error = %v", err)
	}
	if !processed {
		t.Fatal("ProcessNext() processed = false, want true")
	}
	if inbox.claimOwner != "processor-a" || inbox.claimLease != 30*time.Second {
		t.Errorf("claim arguments = (%q, %v), want (processor-a, 30s)", inbox.claimOwner, inbox.claimLease)
	}
	if !reflect.DeepEqual(inbox.operations, []string{"drain", "claim", "transition"}) {
		t.Fatalf("operations = %#v, want drain before claim and transition", inbox.operations)
	}
	if !reflect.DeepEqual(inbox.claimScopes, []string{"workflow"}) {
		t.Errorf("claim scopes = %v, want Workflow deliveries only", inbox.claimScopes)
	}
	if len(inbox.transitions) != 1 || len(inbox.completions) != 0 {
		t.Fatalf("transitions/completions = (%#v, %#v), want one atomic transition and no legacy completion", inbox.transitions, inbox.completions)
	}
	var event webhook.NormalizedEvent
	if err := json.Unmarshal(inbox.transitions[0].payload, &event); err != nil {
		t.Fatalf("decode normalized completion: %v", err)
	}
	if event.DeliveryID != validDeliveryID() || event.Issue == nil || event.Issue.ID != 456 {
		t.Errorf("normalized completion = %#v, want delivery and Issue identity", event)
	}
	decision := inbox.transitions[0].decision
	if decision.Disposition != workflow.DispositionApplied || decision.Snapshot.State != workflow.StateDeveloping || decision.Snapshot.Revision != 1 {
		t.Fatalf("trigger decision = %#v, want applied DEVELOPING revision 1", decision)
	}
	if decision.Snapshot.CurrentAttempt == nil || !decision.Snapshot.CurrentAttempt.StartedAt.Equal(receivedAt) || decision.Snapshot.CurrentAttempt.Number != 1 {
		t.Errorf("trigger attempt = %#v, want attempt 1 observed at ReceivedAt", decision.Snapshot.CurrentAttempt)
	}
	if len(inbox.failures) != 0 {
		t.Errorf("failures = %#v, want none", inbox.failures)
	}
}

func TestProcessorMapsPullRequestLabeledRunToSharedTrigger(t *testing.T) {
	receivedAt := time.Date(2026, time.September, 2, 7, 30, 0, 0, time.UTC)
	inbox := &processorInbox{
		claims: []*store.WebhookClaim{{
			WebhookDelivery: store.WebhookDelivery{
				DeliveryID:      validDeliveryID(),
				EventName:       "pull_request",
				Action:          "labeled",
				RepositoryID:    9123,
				RepositoryOwner: "jozala",
				RepositoryName:  "omnigrex",
				Payload:         []byte(`{"action":"labeled","repository":{"id":9123,"name":"omnigrex","owner":{"login":"jozala"}},"label":{"name":"omnigrex:run"},"pull_request":{"id":654,"number":21,"body":"<!-- omnigrex:v1 workflow=40000000-0000-4000-8000-000000000001 -->","base":{"ref":"main","sha":"base123"},"head":{"ref":"feature","sha":"head456"}}}`),
			},
			ClaimOwner: "processor-a",
			ClaimToken: "323e4567-e89b-12d3-a456-426614174000",
			ReceivedAt: receivedAt,
		}},
		atomicSnapshot: workflow.Snapshot{
			State:             workflow.StateNeedsHuman,
			Revision:          2,
			WorkItem:          workflow.WorkItem{RepositoryID: 9123, IssueID: 456, IssueNumber: 12},
			LastAttemptNumber: 1,
			CurrentAttempt: &workflow.WorkflowAttempt{
				ID: "50000000-0000-4000-8000-000000000001", Number: 1,
				StartedAt: time.Date(2026, time.August, 30, 10, 0, 0, 0, time.UTC), Lifecycle: workflow.AttemptActive,
				CurrentStage: workflow.StageImplementation, ReviewUsage: map[workflow.StageID]uint8{},
				InfrastructureRetryBudget: workflow.AttemptBudget{Limit: 1},
			},
			Assignments: workflow.Assignments{Status: workflow.AssignmentWaitingForHuman, RuntimeState: workflow.RuntimeStateActive},
			ResumeRole:  workflow.RoleDeveloper,
		},
	}
	processor := newTestProcessor(t, inbox)

	processed, err := processor.ProcessNext(context.Background())
	if err != nil {
		t.Fatalf("ProcessNext() error = %v", err)
	}
	if !processed {
		t.Fatal("ProcessNext() processed = false, want true")
	}
	if len(inbox.transitions) != 1 {
		t.Fatalf("transitions = %#v, want one atomic pull request activation", inbox.transitions)
	}
	transition := inbox.transitions[0]
	if !transition.locator.PullRequestActivation {
		t.Errorf("locator.PullRequestActivation = false, want true for pull_request.labeled")
	}
	if transition.locator.RepositoryID != 9123 || transition.locator.PullRequestID != 654 || transition.locator.PullRequestNumber != 21 {
		t.Errorf("locator PR identity = (%d, %d, %d), want (9123, 654, 21)", transition.locator.RepositoryID, transition.locator.PullRequestID, transition.locator.PullRequestNumber)
	}
	if transition.locator.IssueID != 0 || transition.locator.IssueNumber != 0 {
		t.Errorf("locator Issue identity = (%d, %d), want no Issue for pull request activation", transition.locator.IssueID, transition.locator.IssueNumber)
	}
	if transition.locator.WorkflowID != "40000000-0000-4000-8000-000000000001" {
		t.Errorf("locator WorkflowID = %q, want marker Workflow for conflict detection", transition.locator.WorkflowID)
	}
	var event webhook.NormalizedEvent
	if err := json.Unmarshal(transition.payload, &event); err != nil {
		t.Fatalf("decode normalized completion: %v", err)
	}
	if event.EventName != "pull_request" || event.Action != "labeled" || event.Label != "omnigrex:run" {
		t.Errorf("normalized event = (%q, %q, %q), want pull_request.labeled omnigrex:run", event.EventName, event.Action, event.Label)
	}
	if event.DeliveryID != validDeliveryID() || event.PullRequest == nil || event.PullRequest.ID != 654 {
		t.Errorf("normalized PR identity = %#v, want delivery and PR 654", event)
	}
	decision := transition.decision
	if decision.Disposition != workflow.DispositionApplied || decision.Snapshot.State != workflow.StateDeveloping || decision.Snapshot.Revision != 3 {
		t.Fatalf("trigger decision = %#v, want applied DEVELOPING revision 3", decision)
	}
	if decision.Snapshot.CurrentAttempt == nil || decision.Snapshot.CurrentAttempt.Number != 2 || !decision.Snapshot.CurrentAttempt.StartedAt.Equal(receivedAt) {
		t.Errorf("trigger attempt = %#v, want attempt 2 observed at ReceivedAt", decision.Snapshot.CurrentAttempt)
	}
	if decision.Snapshot.WorkItem != (workflow.WorkItem{RepositoryID: 9123, IssueID: 456, IssueNumber: 12}) {
		t.Errorf("trigger WorkItem = %#v, want associated Issue 456/12 not PR number", decision.Snapshot.WorkItem)
	}
}

func TestProcessorIgnoresNonRunPullRequestLabelWithoutTransition(t *testing.T) {
	inbox := &processorInbox{claims: []*store.WebhookClaim{{
		WebhookDelivery: store.WebhookDelivery{
			DeliveryID: validDeliveryID(),
			EventName:  "pull_request",
			Action:     "labeled",
			Payload:    []byte(`{"action":"labeled","repository":{"id":9123,"name":"omnigrex","owner":{"login":"jozala"}},"label":{"name":"bug"},"pull_request":{"id":654,"number":21,"base":{"ref":"main","sha":"base"},"head":{"ref":"feature","sha":"head"}}}`),
		},
		ClaimToken: "323e4567-e89b-12d3-a456-426614174000",
	}}}
	processor := newTestProcessor(t, inbox)

	processed, err := processor.ProcessNext(context.Background())
	if err != nil {
		t.Fatalf("ProcessNext() error = %v", err)
	}
	if !processed {
		t.Fatal("ProcessNext() processed = false, want true")
	}
	if len(inbox.transitions) != 0 || len(inbox.completions) != 1 {
		t.Fatalf("transitions/completions = (%#v, %#v), want ignored without transition", inbox.transitions, inbox.completions)
	}
	if inbox.completions[0].completion.Outcome != store.WebhookOutcomeIgnored {
		t.Errorf("completion = %#v, want ignored for non-run label", inbox.completions[0].completion)
	}
}

func TestProcessorIgnoresWorkflowBindingLabelWithoutTransition(t *testing.T) {
	inbox := &processorInbox{claims: []*store.WebhookClaim{{
		WebhookDelivery: store.WebhookDelivery{
			DeliveryID: validDeliveryID(),
			EventName:  "issues",
			Action:     "labeled",
			Payload:    []byte(`{"action":"labeled","repository":{"id":9123,"name":"omnigrex","owner":{"login":"jozala"}},"sender":{"id":77,"login":"alice"},"label":{"name":"omnigrex:workflow:x"},"issue":{"id":456,"number":12}}`),
		},
		ClaimToken: "323e4567-e89b-12d3-a456-426614174000",
	}}}
	processor := newTestProcessor(t, inbox)

	processed, err := processor.ProcessNext(context.Background())
	if err != nil || !processed {
		t.Fatalf("ProcessNext() = (%t, %v), want the binding delivery processed", processed, err)
	}
	if len(inbox.transitions) != 0 || len(inbox.completions) != 1 {
		t.Fatalf("transitions/completions = (%#v, %#v), want ignored without transition", inbox.transitions, inbox.completions)
	}
	if inbox.completions[0].completion.Outcome != store.WebhookOutcomeIgnored {
		t.Errorf("completion = %#v, want ignored for a Workflow binding label", inbox.completions[0].completion)
	}
}

func TestProcessorPendingReplayRetainsPullRequestActivationSemantics(t *testing.T) {
	createdAt := time.Date(2026, time.August, 31, 19, 0, 0, 0, time.UTC)
	payload := json.RawMessage(`{"delivery_id":"223e4567-e89b-12d3-a456-426614174000","event":"pull_request","action":"labeled","repository":{"id":9123,"owner":"jozala","name":"omnigrex"},"label":"omnigrex:run","pull_request":{"id":654,"number":21,"base_ref":"main","base_sha":"base123","head_ref":"feature","head_sha":"head456","workflow_marker_id":"40000000-0000-4000-8000-000000000001"}}`)
	inbox := &processorInbox{
		pending: []store.NormalizedEventRecord{{DeliveryID: "223e4567-e89b-12d3-a456-426614174000", Payload: payload, Status: store.NormalizedEventPending, CreatedAt: createdAt}},
		drainSnapshot: workflow.Snapshot{
			State: workflow.StateNeedsHuman, Revision: 2,
			WorkItem:          workflow.WorkItem{RepositoryID: 9123, IssueID: 456, IssueNumber: 12},
			LastAttemptNumber: 1,
			CurrentAttempt: &workflow.WorkflowAttempt{
				ID: "50000000-0000-4000-8000-000000000001", Number: 1,
				StartedAt: createdAt, Lifecycle: workflow.AttemptActive,
				CurrentStage: workflow.StageImplementation, ReviewUsage: map[workflow.StageID]uint8{},
				InfrastructureRetryBudget: workflow.AttemptBudget{Limit: 1},
			},
			Assignments: workflow.Assignments{Status: workflow.AssignmentWaitingForHuman, RuntimeState: workflow.RuntimeStateActive},
			ResumeRole:  workflow.RoleDeveloper,
		},
	}
	processor := newTestProcessor(t, inbox)

	processed, err := processor.ProcessNext(context.Background())
	if err != nil || !processed {
		t.Fatalf("ProcessNext() = (%t, %v), want historical PR activation processed", processed, err)
	}
	if len(inbox.drained) != 1 {
		t.Fatalf("drained = %#v, want one replayed PR activation", inbox.drained)
	}
	drained := inbox.drained[0]
	if !drained.locator.PullRequestActivation || drained.locator.PullRequestID != 654 || drained.locator.WorkflowID != "40000000-0000-4000-8000-000000000001" {
		t.Errorf("replayed locator = %#v, want PR activation with marker", drained.locator)
	}
	if drained.decision.Disposition != workflow.DispositionApplied || drained.decision.Snapshot.CurrentAttempt == nil || drained.decision.Snapshot.CurrentAttempt.Number != 2 {
		t.Errorf("replayed decision = %#v, want applied attempt 2", drained.decision)
	}
}

func TestProcessorRecordsIgnoredDeliveryWithoutNormalizedPayload(t *testing.T) {
	inbox := &processorInbox{claims: []*store.WebhookClaim{{
		WebhookDelivery: store.WebhookDelivery{
			DeliveryID: validDeliveryID(),
			EventName:  "push",
			Payload:    []byte(`{"repository":{"id":9123,"name":"omnigrex","owner":{"login":"jozala"}}}`),
		},
		ClaimToken: "323e4567-e89b-12d3-a456-426614174000",
	}}}
	processor := newTestProcessor(t, inbox)

	processed, err := processor.ProcessNext(context.Background())
	if err != nil {
		t.Fatalf("ProcessNext() error = %v", err)
	}
	if !processed {
		t.Fatal("ProcessNext() processed = false, want true")
	}
	if len(inbox.completions) != 1 {
		t.Fatalf("completions = %#v, want one", inbox.completions)
	}
	if len(inbox.transitions) != 0 {
		t.Errorf("atomic transitions = %#v, want none for ignored delivery", inbox.transitions)
	}
	completion := inbox.completions[0]
	if completion.deliveryID != validDeliveryID() || completion.claimToken != "323e4567-e89b-12d3-a456-426614174000" {
		t.Errorf("completion fence = (%q, %q), want claimed delivery and token", completion.deliveryID, completion.claimToken)
	}
	if completion.completion.Outcome != store.WebhookOutcomeIgnored || len(completion.completion.NormalizedPayload) != 0 {
		t.Errorf("completion = %#v, want ignored outcome without normalized payload", completion.completion)
	}
}

func TestProcessorDrainsHistoricalPendingEventBeforeClaimingInbox(t *testing.T) {
	createdAt := time.Date(2026, time.August, 31, 19, 0, 0, 0, time.UTC)
	payload := json.RawMessage(`{"delivery_id":"223e4567-e89b-12d3-a456-426614174000","event":"issues","action":"labeled","repository":{"id":9123,"owner":"jozala","name":"omnigrex"},"issue":{"id":456,"number":12},"label":"omnigrex:run"}`)
	inbox := &processorInbox{
		pending:       []store.NormalizedEventRecord{{DeliveryID: "223e4567-e89b-12d3-a456-426614174000", Payload: payload, Status: store.NormalizedEventPending, CreatedAt: createdAt}},
		drainSnapshot: workflow.Snapshot{State: workflow.StateAbsent},
	}
	processor := newTestProcessor(t, inbox)

	processed, err := processor.ProcessNext(context.Background())
	if err != nil || !processed {
		t.Fatalf("ProcessNext() = (%t, %v), want historical event processed", processed, err)
	}
	if !reflect.DeepEqual(inbox.operations, []string{"drain"}) || len(inbox.claims) != 0 {
		t.Errorf("operations = %#v, want only historical drain", inbox.operations)
	}
	if len(inbox.drained) != 1 || inbox.drained[0].decision.Snapshot.CurrentAttempt == nil || !inbox.drained[0].decision.Snapshot.CurrentAttempt.StartedAt.Equal(createdAt) {
		t.Errorf("drained transition = %#v, want CreatedAt event semantics", inbox.drained)
	}
}

func TestProcessorReportsTerminalizedHistoricalFailureOnceThenProcessesInbox(t *testing.T) {
	historicalFailure := fmt.Errorf("%w: corrupted historical payload", store.ErrPendingNormalizedEventInvalid)
	inbox := &processorInbox{
		drainErr: historicalFailure,
		claims: []*store.WebhookClaim{{
			WebhookDelivery: store.WebhookDelivery{
				DeliveryID: validDeliveryID(), EventName: "push",
				Payload: []byte(`{"repository":{"id":9123,"name":"omnigrex","owner":{"login":"jozala"}}}`),
			},
			ClaimToken: "323e4567-e89b-12d3-a456-426614174000", AttemptCount: 1,
		}},
	}
	processor := newTestProcessor(t, inbox)

	if processed, err := processor.ProcessNext(context.Background()); processed || !errors.Is(err, store.ErrPendingNormalizedEventInvalid) {
		t.Fatalf("first ProcessNext() = (%t, %v), want reported historical failure", processed, err)
	}
	// The real store commits the FAILED status before returning the first error.
	inbox.drainErr = nil
	if processed, err := processor.ProcessNext(context.Background()); !processed || err != nil {
		t.Fatalf("second ProcessNext() = (%t, %v), want later inbox delivery processed", processed, err)
	}
	if len(inbox.completions) != 1 || inbox.completions[0].completion.Outcome != store.WebhookOutcomeIgnored {
		t.Errorf("later inbox completions = %#v, want one ignored delivery", inbox.completions)
	}
}

func TestProcessorMapsIssueClosureFromReceivedAt(t *testing.T) {
	receivedAt := time.Date(2026, time.September, 1, 12, 0, 0, 0, time.UTC)
	inbox := &processorInbox{
		claims: []*store.WebhookClaim{{
			WebhookDelivery: store.WebhookDelivery{DeliveryID: validDeliveryID(), EventName: "issues", Action: "closed", RepositoryID: 9123, IssueID: 456, IssueNumber: 12,
				Payload: []byte(`{"action":"closed","repository":{"id":9123,"name":"omnigrex","owner":{"login":"jozala"}},"issue":{"id":456,"number":12}}`)},
			ClaimToken: "323e4567-e89b-12d3-a456-426614174000", ReceivedAt: receivedAt,
		}},
		atomicSnapshot: dormantSnapshot(),
	}
	processor := newTestProcessor(t, inbox)

	if processed, err := processor.ProcessNext(context.Background()); err != nil || !processed {
		t.Fatalf("ProcessNext() = (%t, %v), want closure applied", processed, err)
	}
	decision := inbox.transitions[0].decision
	wantDeadline := receivedAt.Add(30 * 24 * time.Hour)
	if decision.Disposition != workflow.DispositionApplied || decision.Snapshot.Closure == nil || !decision.Snapshot.Closure.RetainUntil.Equal(wantDeadline) {
		t.Fatalf("closure decision = %#v, want deadline %s", decision, wantDeadline)
	}
	if decision.Snapshot.Closure.ID == "" || decision.Snapshot.Closure.RetentionToken == "" || decision.Snapshot.Closure.ID == decision.Snapshot.Closure.RetentionToken {
		t.Errorf("closure identities = %#v, want independent random identities", decision.Snapshot.Closure)
	}
}

func TestProcessorRetryKeepsWebhookSemanticTimestamp(t *testing.T) {
	receivedAt := time.Date(2026, time.September, 1, 8, 15, 0, 0, time.UTC)
	claim := func() *store.WebhookClaim {
		return &store.WebhookClaim{
			WebhookDelivery: store.WebhookDelivery{DeliveryID: validDeliveryID(), EventName: "issues", Action: "labeled", RepositoryID: 9123, IssueID: 456, IssueNumber: 12,
				Payload: []byte(`{"action":"labeled","repository":{"id":9123,"name":"omnigrex","owner":{"login":"jozala"}},"issue":{"id":456,"number":12},"label":{"name":"omnigrex:run"}}`)},
			ClaimToken: "323e4567-e89b-12d3-a456-426614174000", ReceivedAt: receivedAt,
		}
	}
	inbox := &processorInbox{claims: []*store.WebhookClaim{claim(), claim()}, atomicSnapshot: workflow.Snapshot{State: workflow.StateAbsent}, transitionErr: errors.New("commit interrupted")}
	processor := newTestProcessor(t, inbox)

	for range 2 {
		if processed, err := processor.ProcessNext(context.Background()); !processed || err == nil {
			t.Fatalf("ProcessNext() = (%t, %v), want claimed retry failure", processed, err)
		}
	}
	if len(inbox.transitions) != 2 {
		t.Fatalf("transition attempts = %d, want 2", len(inbox.transitions))
	}
	if len(inbox.failures) != 2 || !inbox.failures[0].retryable || !inbox.failures[1].retryable {
		t.Fatalf("failure acknowledgements = %#v, want two retryable failures", inbox.failures)
	}
	for index, transition := range inbox.transitions {
		if transition.decision.Snapshot.CurrentAttempt == nil || !transition.decision.Snapshot.CurrentAttempt.StartedAt.Equal(receivedAt) {
			t.Errorf("retry %d StartedAt = %#v, want %s", index+1, transition.decision.Snapshot.CurrentAttempt, receivedAt)
		}
	}
}

func TestProcessorTerminallyAcknowledgesDeterministicTransitionFailure(t *testing.T) {
	inbox := &processorInbox{
		claims: []*store.WebhookClaim{{
			WebhookDelivery: store.WebhookDelivery{DeliveryID: validDeliveryID(), EventName: "pull_request", Action: "synchronize", RepositoryID: 9123,
				Payload: []byte(`{"action":"synchronize","before":"old-head","repository":{"id":9123,"name":"omnigrex","owner":{"login":"jozala"}},"pull_request":{"id":654,"number":21,"body":"<!-- omnigrex:v1 workflow=not-a-uuid -->","base":{"ref":"main","sha":"base"},"head":{"ref":"feature","sha":"new-head"}}}`)},
			ClaimToken: "323e4567-e89b-12d3-a456-426614174000", AttemptCount: 1, ReceivedAt: time.Now(),
		}},
		transitionErr: store.ErrWorkflowLocatorMismatch,
	}
	processor := newTestProcessor(t, inbox)

	processed, err := processor.ProcessNext(context.Background())
	if err != nil || !processed {
		t.Fatalf("ProcessNext() = (%t, %v), want durably handled deterministic failure", processed, err)
	}
	if len(inbox.failures) != 1 || inbox.failures[0].retryable || inbox.failures[0].attemptCount != 1 || !errors.Is(inbox.failures[0].cause, store.ErrWorkflowLocatorMismatch) {
		t.Errorf("failure acknowledgement = %#v, want fenced terminal locator failure", inbox.failures)
	}
	if len(inbox.transitions) != 1 || !inbox.transitions[0].locator.WorkflowMarkerInvalid || inbox.transitions[0].locator.WorkflowID != "" {
		t.Errorf("transition locator = %#v, want invalid marker state without trusted Workflow ID", inbox.transitions)
	}
}

func TestProcessorMapsSynchronizationAndReviewAsObservations(t *testing.T) {
	tests := []struct {
		name      string
		eventName string
		payload   []byte
		assert    func(*testing.T, workflow.Decision)
	}{
		{
			name:      "synchronize uses top-level before",
			eventName: "pull_request",
			payload:   []byte(`{"action":"synchronize","before":"old-head","repository":{"id":9123,"name":"omnigrex","owner":{"login":"jozala"}},"pull_request":{"id":654,"number":21,"base":{"ref":"main","sha":"base"},"head":{"ref":"feature","sha":"new-head"}}}`),
			assert: func(t *testing.T, decision workflow.Decision) {
				if decision.Disposition != workflow.DispositionApplied || decision.Snapshot.ChangeProposal == nil || decision.Snapshot.ChangeProposal.HeadSHA != "new-head" {
					t.Errorf("synchronization decision = %#v, want applied new head", decision)
				}
			},
		},
		{
			name:      "review remains deferred without consuming budget",
			eventName: "pull_request_review",
			payload:   []byte(`{"action":"submitted","repository":{"id":9123,"name":"omnigrex","owner":{"login":"jozala"}},"pull_request":{"id":654,"number":21,"base":{"ref":"main","sha":"base"},"head":{"ref":"feature","sha":"old-head"}},"review":{"id":987,"node_id":"PRR_node","state":"changes_requested","commit_id":"old-head","user":{"id":77,"login":"reviewer"}}}`),
			assert: func(t *testing.T, decision workflow.Decision) {
				if decision.Disposition != workflow.DispositionDeferred || decision.Snapshot.Revision != 4 || decision.Snapshot.CurrentAttempt.ReviewUsage[workflow.StageReview] != 1 {
					t.Errorf("review decision = %#v, want deferred at unchanged revision and budget", decision)
				}
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			snapshot := reviewingSnapshot()
			if test.eventName == "pull_request_review" {
				snapshot.ActiveTurn = &workflow.ActiveTurn{
					ID: "turn", SessionID: "session", AttemptID: snapshot.CurrentAttempt.ID,
					Stage: workflow.StageReview, Role: workflow.RoleReviewer, Epoch: 1, ControlRevision: 1,
					ChangeProposalID: snapshot.ChangeProposal.ID, ExpectedHeadSHA: snapshot.ChangeProposal.HeadSHA,
				}
			}
			inbox := &processorInbox{
				claims: []*store.WebhookClaim{{
					WebhookDelivery: store.WebhookDelivery{DeliveryID: validDeliveryID(), EventName: test.eventName, Action: map[string]string{"pull_request": "synchronize", "pull_request_review": "submitted"}[test.eventName], RepositoryID: 9123, Payload: test.payload},
					ClaimToken:      "323e4567-e89b-12d3-a456-426614174000", ReceivedAt: time.Date(2026, time.September, 2, 9, 0, 0, 0, time.UTC),
				}},
				atomicSnapshot: snapshot,
			}
			processor := newTestProcessor(t, inbox)
			if processed, err := processor.ProcessNext(context.Background()); err != nil || !processed {
				t.Fatalf("ProcessNext() = (%t, %v)", processed, err)
			}
			test.assert(t, inbox.transitions[0].decision)
		})
	}
}

func TestProcessorRecordsMalformedClaimAsFailedAndContinues(t *testing.T) {
	inbox := &processorInbox{claims: []*store.WebhookClaim{{
		WebhookDelivery: store.WebhookDelivery{
			DeliveryID: validDeliveryID(),
			EventName:  "issues",
			Action:     "closed",
			Payload:    []byte(`{`),
		},
		ClaimToken: "323e4567-e89b-12d3-a456-426614174000",
	}}}
	processor := newTestProcessor(t, inbox)

	processed, err := processor.ProcessNext(context.Background())
	if err != nil {
		t.Fatalf("ProcessNext() error = %v, want durably handled malformed delivery", err)
	}
	if !processed {
		t.Fatal("ProcessNext() processed = false, want true")
	}
	if len(inbox.completions) != 0 {
		t.Errorf("completions = %#v, want none", inbox.completions)
	}
	if len(inbox.failures) != 1 {
		t.Fatalf("failures = %#v, want one", inbox.failures)
	}
	failure := inbox.failures[0]
	if failure.deliveryID != validDeliveryID() || failure.claimToken != "323e4567-e89b-12d3-a456-426614174000" {
		t.Errorf("failure fence = (%q, %q), want claimed delivery and token", failure.deliveryID, failure.claimToken)
	}
	if !errors.Is(failure.cause, webhook.ErrMalformedPayload) {
		t.Errorf("failure cause = %v, want ErrMalformedPayload", failure.cause)
	}
}

func TestProcessorReturnsDurableOperationErrors(t *testing.T) {
	claimError := errors.New("database unavailable")
	processor := newTestProcessor(t, &processorInbox{claimErr: claimError})
	processed, err := processor.ProcessNext(context.Background())
	if processed || !errors.Is(err, claimError) {
		t.Errorf("ProcessNext() = (%v, %v), want false and claim error", processed, err)
	}

	failError := errors.New("failure fence lost")
	inbox := &processorInbox{
		claims: []*store.WebhookClaim{{
			WebhookDelivery: store.WebhookDelivery{DeliveryID: validDeliveryID(), EventName: "issues", Action: "closed", Payload: []byte(`{`)},
			ClaimToken:      "323e4567-e89b-12d3-a456-426614174000",
		}},
		failErr: failError,
	}
	processor = newTestProcessor(t, inbox)
	processed, err = processor.ProcessNext(context.Background())
	if !processed || !errors.Is(err, failError) || !errors.Is(err, webhook.ErrMalformedPayload) {
		t.Errorf("ProcessNext() = (%v, %v), want handled claim with normalization and failure errors", processed, err)
	}
}

func TestNewProcessorValidatesConfig(t *testing.T) {
	valid := webhook.ProcessorConfig{ClaimOwner: "processor", LeaseDuration: 30 * time.Second, IdlePollInterval: time.Second, RetryDelay: 5 * time.Second}
	tests := []struct {
		name      string
		store     workflowevents.Store
		config    webhook.ProcessorConfig
		retention time.Duration
	}{
		{name: "nil store", config: valid, retention: 30 * 24 * time.Hour},
		{name: "empty owner", store: &processorInbox{}, config: webhook.ProcessorConfig{LeaseDuration: time.Second, IdlePollInterval: time.Second}, retention: 30 * 24 * time.Hour},
		{name: "short lease", store: &processorInbox{}, config: webhook.ProcessorConfig{ClaimOwner: "processor", LeaseDuration: time.Second, IdlePollInterval: time.Second}, retention: 30 * 24 * time.Hour},
		{name: "zero idle poll", store: &processorInbox{}, config: webhook.ProcessorConfig{ClaimOwner: "processor", LeaseDuration: time.Second}, retention: 30 * 24 * time.Hour},
		{name: "zero assignment retention", store: &processorInbox{}, config: webhook.ProcessorConfig{ClaimOwner: "processor", LeaseDuration: 30 * time.Second, IdlePollInterval: time.Second}},
		{name: "zero retry delay", store: &processorInbox{}, config: webhook.ProcessorConfig{ClaimOwner: "processor", LeaseDuration: 30 * time.Second, IdlePollInterval: time.Second}, retention: time.Hour},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := newLegacyProcessor(test.store, test.config, test.retention); err == nil {
				t.Error("NewProcessor() error = nil, want invalid config error")
			}
		})
	}
}

func TestProcessorRunUsesBoundedIdlePollingUntilContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	inbox := &pollingInbox{cancel: cancel}
	processor, err := newLegacyProcessor(inbox, webhook.ProcessorConfig{
		ClaimOwner:       "processor",
		LeaseDuration:    30 * time.Second,
		IdlePollInterval: time.Millisecond,
		RetryDelay:       5 * time.Second,
	}, 30*24*time.Hour)
	if err != nil {
		t.Fatalf("NewProcessor() error = %v", err)
	}

	err = processor.Run(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Run() error = %v, want context.Canceled", err)
	}
	if calls := inbox.calls.Load(); calls != 3 {
		t.Errorf("claim calls = %d, want 3 bounded polls", calls)
	}
}

func TestProcessorRunReportsAndRetriesOperationFailures(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	operationErr := errors.New("database unavailable")
	inbox := &retryingInbox{operationErr: operationErr, cancel: cancel}
	var reported atomic.Int32
	processor, err := newLegacyProcessor(inbox, webhook.ProcessorConfig{
		ClaimOwner:       "processor",
		LeaseDuration:    30 * time.Second,
		IdlePollInterval: time.Millisecond,
		RetryDelay:       5 * time.Second,
		OnError: func(err error) {
			if !errors.Is(err, operationErr) {
				t.Errorf("reported error = %v, want database unavailable", err)
			}
			reported.Add(1)
		},
	}, 30*24*time.Hour)
	if err != nil {
		t.Fatalf("NewProcessor() error = %v", err)
	}

	if err := processor.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("Run() error = %v, want context.Canceled", err)
	}
	if inbox.calls.Load() != 3 || reported.Load() != 2 {
		t.Errorf("retry calls/reports = (%d, %d), want (3, 2)", inbox.calls.Load(), reported.Load())
	}
}

type processorInbox struct {
	mu             sync.Mutex
	claims         []*store.WebhookClaim
	claimScopes    []string
	claimOwner     string
	claimLease     time.Duration
	claimErr       error
	completions    []recordedCompletion
	completeErr    error
	failures       []recordedFailure
	failErr        error
	pending        []store.NormalizedEventRecord
	drained        []recordedTransition
	transitions    []recordedTransition
	provisioned    []recordedProvisioning
	renewals       []recordedRenewal
	renewErr       error
	atomicSnapshot workflow.Snapshot
	drainSnapshot  workflow.Snapshot
	transitionErr  error
	provisionErr   error
	drainErr       error
	operations     []string
	claimedAt      time.Time
}

// appendOperation records a fake store operation. The provisioning renewal
// goroutine runs concurrently with ProcessNext, so shared slices are guarded;
// reads after ProcessNext returns are ordered by the renewal shutdown.
func (inbox *processorInbox) appendOperation(operation string) {
	inbox.mu.Lock()
	defer inbox.mu.Unlock()
	inbox.operations = append(inbox.operations, operation)
}

type recordedProvisioning struct {
	deliveryID     string
	claimToken     string
	installationID int64
	repositories   []store.LabelProvisioningRepository
	invalid        []string
}

type recordedRenewal struct {
	deliveryID string
	claimToken string
}

type recordedTransition struct {
	deliveryID string
	payload    json.RawMessage
	locator    store.WorkflowLocator
	decision   workflow.Decision
}

type recordedCompletion struct {
	deliveryID string
	claimToken string
	completion store.WebhookCompletion
}

type recordedFailure struct {
	deliveryID   string
	claimToken   string
	attemptCount int
	cause        error
	retryable    bool
	retryDelay   time.Duration
}

func (inbox *processorInbox) ClaimWebhookDelivery(_ context.Context, owner string, lease time.Duration) (*store.WebhookClaim, error) {
	inbox.operations = append(inbox.operations, "claim")
	inbox.claimOwner = owner
	inbox.claimLease = lease
	if inbox.claimErr != nil {
		return nil, inbox.claimErr
	}
	if len(inbox.claims) == 0 {
		return nil, nil
	}
	claim := inbox.claims[0]
	inbox.claims = inbox.claims[1:]
	inbox.claimedAt = claim.ReceivedAt
	return claim, nil
}

func (inbox *processorInbox) ClaimWorkflowWebhookDelivery(ctx context.Context, owner string, lease time.Duration) (*store.WebhookClaim, error) {
	inbox.claimScopes = append(inbox.claimScopes, "workflow")
	return inbox.ClaimWebhookDelivery(ctx, owner, lease)
}

func (inbox *processorInbox) ClaimProvisioningWebhookDelivery(ctx context.Context, owner string, lease time.Duration) (*store.WebhookClaim, error) {
	inbox.claimScopes = append(inbox.claimScopes, "provisioning")
	return inbox.ClaimWebhookDelivery(ctx, owner, lease)
}

func (inbox *processorInbox) ApplyNextPendingNormalizedEvent(_ context.Context, factory store.PendingWorkflowEventFactory) (store.WorkflowApplication, bool, error) {
	inbox.operations = append(inbox.operations, "drain")
	if inbox.drainErr != nil {
		return store.WorkflowApplication{}, false, inbox.drainErr
	}
	if len(inbox.pending) == 0 {
		return store.WorkflowApplication{}, false, nil
	}
	record := inbox.pending[0]
	inbox.pending = inbox.pending[1:]
	locator, eventFactory, err := factory(record)
	if err != nil {
		return store.WorkflowApplication{}, false, err
	}
	domainEvent, err := eventFactory(store.WorkflowEventContext{
		Snapshot: inbox.drainSnapshot,
		Metadata: testEventMetadata(record.DeliveryID, record.CreatedAt, inbox.drainSnapshot, locator),
	})
	if err != nil {
		return store.WorkflowApplication{}, false, err
	}
	decision := webhookTestReducer.Reduce(inbox.drainSnapshot, domainEvent)
	inbox.drained = append(inbox.drained, recordedTransition{deliveryID: record.DeliveryID, payload: record.Payload, locator: locator, decision: decision})
	return store.WorkflowApplication{DeliveryID: record.DeliveryID}, true, nil
}

func (inbox *processorInbox) CompleteWebhookTransition(_ context.Context, deliveryID, _ string, payload json.RawMessage, locator store.WorkflowLocator, eventFactory store.WorkflowEventFactory) (store.WorkflowApplication, error) {
	inbox.operations = append(inbox.operations, "transition")
	domainEvent, err := eventFactory(store.WorkflowEventContext{
		Snapshot: inbox.atomicSnapshot,
		Metadata: testEventMetadata(deliveryID, inbox.claimedAt, inbox.atomicSnapshot, locator),
	})
	if err != nil {
		return store.WorkflowApplication{}, err
	}
	decision := webhookTestReducer.Reduce(inbox.atomicSnapshot, domainEvent)
	inbox.transitions = append(inbox.transitions, recordedTransition{deliveryID: deliveryID, payload: payload, locator: locator, decision: decision})
	return store.WorkflowApplication{DeliveryID: deliveryID}, inbox.transitionErr
}

func testEventMetadata(deliveryID string, observedAt time.Time, snapshot workflow.Snapshot, locator store.WorkflowLocator) workflow.EventMetadata {
	workItem := snapshot.WorkItem
	if snapshot.State == workflow.StateAbsent {
		workItem = workflow.WorkItem{RepositoryID: locator.RepositoryID, IssueID: locator.IssueID, IssueNumber: locator.IssueNumber}
		if locator.IssueID == 0 {
			workItem.IssueID, workItem.IssueNumber = locator.PullRequestID, locator.PullRequestNumber
		}
	}
	return workflow.EventMetadata{ID: deliveryID, ObservedAt: observedAt, WorkItem: workItem, ExpectedRevision: snapshot.Revision}
}

var webhookTestReducer = func() workflow.Reducer {
	definition, err := workflow.NewBuiltinDefinition(role.BuiltinCatalog())
	if err != nil {
		panic(err)
	}
	reducer, err := workflow.NewReducer(definition, workflow.BuiltinInfrastructureRetryLimit)
	if err != nil {
		panic(err)
	}
	return reducer
}()

func (inbox *processorInbox) CompleteWebhookDelivery(_ context.Context, deliveryID, claimToken string, completion store.WebhookCompletion) error {
	inbox.completions = append(inbox.completions, recordedCompletion{deliveryID: deliveryID, claimToken: claimToken, completion: completion})
	return inbox.completeErr
}

func (inbox *processorInbox) CompleteLabelProvisioningTransition(_ context.Context, deliveryID, claimToken string, installationID int64, repositories []store.LabelProvisioningRepository, invalid []string, _ time.Duration) error {
	inbox.mu.Lock()
	defer inbox.mu.Unlock()
	inbox.operations = append(inbox.operations, "provision")
	inbox.provisioned = append(inbox.provisioned, recordedProvisioning{deliveryID: deliveryID, claimToken: claimToken, installationID: installationID, repositories: repositories, invalid: invalid})
	return inbox.provisionErr
}

func (inbox *processorInbox) RenewWebhookClaim(_ context.Context, deliveryID, claimToken string, _ time.Duration) error {
	inbox.mu.Lock()
	defer inbox.mu.Unlock()
	inbox.operations = append(inbox.operations, "renew")
	inbox.renewals = append(inbox.renewals, recordedRenewal{deliveryID: deliveryID, claimToken: claimToken})
	return inbox.renewErr
}

func (inbox *processorInbox) AcknowledgeWebhookDeliveryFailure(_ context.Context, deliveryID, claimToken string, attemptCount int, cause error, retryable bool) error {
	inbox.failures = append(inbox.failures, recordedFailure{deliveryID: deliveryID, claimToken: claimToken, attemptCount: attemptCount, cause: cause, retryable: retryable})
	return inbox.failErr
}

func (inbox *processorInbox) AcknowledgeWebhookDeliveryFailureAfter(_ context.Context, deliveryID, claimToken string, attemptCount int, cause error, retryable bool, delay time.Duration) error {
	inbox.failures = append(inbox.failures, recordedFailure{deliveryID: deliveryID, claimToken: claimToken, attemptCount: attemptCount, cause: cause, retryable: retryable, retryDelay: delay})
	return inbox.failErr
}

type pollingInbox struct {
	calls  atomic.Int32
	cancel context.CancelFunc
}

type retryingInbox struct {
	calls        atomic.Int32
	operationErr error
	cancel       context.CancelFunc
}

func (inbox *retryingInbox) ClaimWebhookDelivery(context.Context, string, time.Duration) (*store.WebhookClaim, error) {
	if inbox.calls.Add(1) == 3 {
		inbox.cancel()
		return nil, nil
	}
	return nil, inbox.operationErr
}

func (inbox *retryingInbox) ClaimWorkflowWebhookDelivery(ctx context.Context, owner string, lease time.Duration) (*store.WebhookClaim, error) {
	return inbox.ClaimWebhookDelivery(ctx, owner, lease)
}

func (inbox *retryingInbox) ClaimProvisioningWebhookDelivery(ctx context.Context, owner string, lease time.Duration) (*store.WebhookClaim, error) {
	return inbox.ClaimWebhookDelivery(ctx, owner, lease)
}

func (*retryingInbox) CompleteWebhookDelivery(context.Context, string, string, store.WebhookCompletion) error {
	return nil
}

func (*retryingInbox) ApplyNextPendingNormalizedEvent(context.Context, store.PendingWorkflowEventFactory) (store.WorkflowApplication, bool, error) {
	return store.WorkflowApplication{}, false, nil
}

func (*retryingInbox) CompleteWebhookTransition(context.Context, string, string, json.RawMessage, store.WorkflowLocator, store.WorkflowEventFactory) (store.WorkflowApplication, error) {
	return store.WorkflowApplication{}, nil
}

func (*retryingInbox) CompleteLabelProvisioningTransition(context.Context, string, string, int64, []store.LabelProvisioningRepository, []string, time.Duration) error {
	return nil
}

func (*retryingInbox) RenewWebhookClaim(context.Context, string, string, time.Duration) error {
	return nil
}

func (*retryingInbox) AcknowledgeWebhookDeliveryFailure(context.Context, string, string, int, error, bool) error {
	return nil
}

func (*retryingInbox) AcknowledgeWebhookDeliveryFailureAfter(context.Context, string, string, int, error, bool, time.Duration) error {
	return nil
}

func (inbox *pollingInbox) ClaimWebhookDelivery(_ context.Context, _ string, _ time.Duration) (*store.WebhookClaim, error) {
	if inbox.calls.Add(1) == 3 {
		inbox.cancel()
	}
	return nil, nil
}

func (inbox *pollingInbox) ClaimWorkflowWebhookDelivery(ctx context.Context, owner string, lease time.Duration) (*store.WebhookClaim, error) {
	return inbox.ClaimWebhookDelivery(ctx, owner, lease)
}

func (inbox *pollingInbox) ClaimProvisioningWebhookDelivery(ctx context.Context, owner string, lease time.Duration) (*store.WebhookClaim, error) {
	return inbox.ClaimWebhookDelivery(ctx, owner, lease)
}

func (*pollingInbox) CompleteWebhookDelivery(context.Context, string, string, store.WebhookCompletion) error {
	return nil
}

func (*pollingInbox) ApplyNextPendingNormalizedEvent(context.Context, store.PendingWorkflowEventFactory) (store.WorkflowApplication, bool, error) {
	return store.WorkflowApplication{}, false, nil
}

func (*pollingInbox) CompleteWebhookTransition(context.Context, string, string, json.RawMessage, store.WorkflowLocator, store.WorkflowEventFactory) (store.WorkflowApplication, error) {
	return store.WorkflowApplication{}, nil
}

func (*pollingInbox) CompleteLabelProvisioningTransition(context.Context, string, string, int64, []store.LabelProvisioningRepository, []string, time.Duration) error {
	return nil
}

func (*pollingInbox) RenewWebhookClaim(context.Context, string, string, time.Duration) error {
	return nil
}

func (*pollingInbox) AcknowledgeWebhookDeliveryFailure(context.Context, string, string, int, error, bool) error {
	return nil
}

func (*pollingInbox) AcknowledgeWebhookDeliveryFailureAfter(context.Context, string, string, int, error, bool, time.Duration) error {
	return nil
}

// newLegacyProcessor composes webhook intake with the legacy coordinator,
// both bound to durable.
func newLegacyProcessor(durable workflowevents.Store, config webhook.ProcessorConfig, assignmentRetention time.Duration) (*webhook.Processor, error) {
	coordinator, err := workflowevents.NewCoordinator(durable, assignmentRetention)
	if err != nil {
		return nil, err
	}
	config.Coordinator = coordinator
	return webhook.NewProcessor(workflowevents.NewInbox(durable), config)
}

func newTestCoordinator(t *testing.T, durable workflowevents.Store) *workflowevents.Coordinator {
	t.Helper()
	coordinator, err := workflowevents.NewCoordinator(durable, 30*24*time.Hour)
	if err != nil {
		t.Fatalf("NewCoordinator() error = %v", err)
	}
	return coordinator
}

func newTestProcessor(t *testing.T, inbox workflowevents.Store) *webhook.Processor {
	t.Helper()
	processor, err := newLegacyProcessor(inbox, webhook.ProcessorConfig{
		ClaimOwner:       "processor-a",
		LeaseDuration:    30 * time.Second,
		IdlePollInterval: time.Second,
		RetryDelay:       5 * time.Second,
	}, 30*24*time.Hour)
	if err != nil {
		t.Fatalf("NewProcessor() error = %v", err)
	}
	return processor
}

func newTestProvisioningProcessor(t *testing.T, inbox workflowevents.Store) *webhook.Processor {
	t.Helper()
	processor, err := webhook.NewProvisioningProcessor(workflowevents.NewInbox(inbox), webhook.ProcessorConfig{
		ClaimOwner: "provisioner", LeaseDuration: 30 * time.Second,
		IdlePollInterval: time.Second, RetryDelay: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	return processor
}

func dormantSnapshot() workflow.Snapshot {
	return workflow.Snapshot{
		State:             workflow.StateDormant,
		Revision:          3,
		WorkItem:          workflow.WorkItem{RepositoryID: 9123, IssueID: 456, IssueNumber: 12},
		Assignments:       workflow.Assignments{Status: workflow.AssignmentCompleted, RuntimeState: workflow.RuntimeStateRetained},
		LastAttemptNumber: 1,
	}
}

func reviewingSnapshot() workflow.Snapshot {
	return workflow.Snapshot{
		State:    workflow.StateReviewing,
		Revision: 4,
		WorkItem: workflow.WorkItem{RepositoryID: 9123, IssueID: 456, IssueNumber: 12},
		CurrentAttempt: &workflow.WorkflowAttempt{
			ID: "50000000-0000-4000-8000-000000000001", Number: 1,
			StartedAt: time.Date(2026, time.August, 30, 10, 0, 0, 0, time.UTC), Lifecycle: workflow.AttemptActive,
			CurrentStage: workflow.StageReview, ReviewUsage: map[workflow.StageID]uint8{workflow.StageReview: 1},
			InfrastructureRetryBudget: workflow.AttemptBudget{Limit: 1},
		},
		ChangeProposal:    &workflow.ChangeProposal{ID: 654, Number: 21, HeadSHA: "old-head", Open: true},
		Assignments:       workflow.Assignments{Status: workflow.AssignmentActive, RuntimeState: workflow.RuntimeStateActive},
		LastAttemptNumber: 1,
	}
}

func validDeliveryID() string {
	return "123e4567-e89b-12d3-a456-426614174000"
}
