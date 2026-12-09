//go:build integration

package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/github/webhook"
	"github.com/jozala/omnigrex/internal/gitremote"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/store/testcoordinator"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// Phase-two plan section 6.6 (V1): the configurable coordinator drives the
// Developer paths of the Pi workflow gate that V1 can express. It binds the
// gate's Issue to the walking-skeleton Workflow through the real webhook
// Handler, the durable webhook inbox, and the webhook Processor, submits the
// Developer Turn on its own result route, and consumes its result. Its
// Turns register on the test coordinator's gateway, so one MCP endpoint
// serves both coordinators, and the production execution worker claims the
// Turns of both through one TurnSource that routes by owner kind.
// testdata/pi-gate-assertion-map.md records which coordinator drives each
// path.

const (
	piGateWorkflow      = "x"
	piGateMaintainer    = "Maintainer"
	piGateMaintainerID  = 42
	piGateWebhookSecret = "pi-gate-webhook-secret"
	piGateWorkflowPath  = ".omnigrex/workflows/" + piGateWorkflow + ".yaml"

	// piGateReviewWorkflow is the V2 Workflow of the review chain.
	piGateReviewWorkflow     = "review"
	piGateReviewWorkflowPath = ".omnigrex/workflows/" + piGateReviewWorkflow + ".yaml"

	// piGateCIWorkflow is the V4 Workflow of the main loop and of the
	// ci-repair gate: the review chain behind the CI gate.
	piGateCIWorkflow     = "ci"
	piGateCIWorkflowPath = ".omnigrex/workflows/" + piGateCIWorkflow + ".yaml"
)

// coordinatedModes are the fixture modes whose Developer path the
// configurable coordinator drives: the main loop and the step-budget gates
// (and the protected-state gate on its Developer Turn), no-pr-target, slow
// bootstrap, and the recovery mode interrupted-publication-capture, whose
// one Developer Turn is recovered and reconciled through the production
// recovery binding and never succeeded. The other modes need Stages or
// tools that the coordinator does not compose yet (clarification, the
// second refresh Turn, a review in the step-budget or recovery modes) or a
// successor Turn in the recovered Session or a restarted owner (the rest of
// the recovery matrix), so they stay on the test coordinator. Since V2 the
// main loop's Reviewer Turn is the configurable coordinator's too: its
// Issue is bound to piGateReviewWorkflow. Since V6 the clarification paths
// are the configurable coordinator's: their Issue is bound to
// piGateClarificationWorkflow (pi_gate_clarification_integration_test.go).
// Since V7 every other mode is the configurable coordinator's too
// (pi_gate_recovery_integration_test.go): the recovery modes whose
// successor is the coordinator's infrastructure retry, concurrent-turns on
// two Work Items, post-publication-cleanup and
// lost-terminal-mutation-response on the review chain, and the refresh gate,
// whose long-idle source Stage ends with the done outcome.
var coordinatedModes = []string{
	"", "no-pr-target", "slow-bootstrap", "interrupted-publication-capture", "clarification", "clarification-restart",
	"restart-during-creation", "restart-during-prompt", "lost-transport", "runtime-exit-137", "resource-exhaustion",
	"lease-expiry", "mcp-expiry", "cleanup-failure", "startup-timeout", "concurrent-turns",
	"post-publication-cleanup", "lost-terminal-mutation-response", "long-idle",
}

// piGateDefinition is the walking-skeleton Workflow of the gate repository.
const piGateDefinition = `version: 1
stages:
  development:
    profile: developer
    instructions: Implement the controlled Issue and open one Change Proposal.
    inputs: [issue]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
`

// piGateReviewDefinition is the V2 development and review chain of the
// gate repository (plan section 4): the published outcome emits
// proposal.published, which activates the review Stage with the Issue and
// the Change Proposal, and the approved outcome, which needs the Reviewer's
// native approval of the current head, ends the Attempt (Q4, Q5).
const piGateReviewDefinition = `version: 1
stages:
  development:
    profile: developer
    instructions: Implement the controlled Issue and open one Change Proposal.
    inputs: [issue]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
  review:
    profile: reviewer
    instructions: Review the controlled Change Proposal and approve it when it is right.
    inputs: [issue, change_proposal]
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      approved:
        kind: review_approved
        ends_attempt: true
`

// piGateCIDefinition is the V4 change loop of the gate repository (plan
// section 4): the published Change Proposal activates the github_checks
// Stage ci, which polls the gate GitHub's build status on the Change
// Proposal head. passed starts review with the CI result as its event
// input; failed starts ci_fix in the Developer's Participant and Session
// with the failing checks as its event input, once per Attempt, and its
// published fix re-triggers ci (Q10, Q11, Q17, Q22).
const piGateCIDefinition = `version: 1
stages:
  development:
    profile: developer
    instructions: Implement the controlled Issue and open one Change Proposal.
    inputs: [issue]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
  ci:
    kind: github_checks
    checks:
      - name: build
    deadline: 30m
    triggers:
      - omnigrex_event: proposal.published
      - omnigrex_event: fix.published
    outcomes:
      passed:
        actions:
          - omnigrex_event: ci.passed
      failed:
        actions:
          - omnigrex_event: ci.failed
  ci_fix:
    profile: developer
    instructions: Repair the failing checks of the controlled Change Proposal.
    inputs: [issue, change_proposal, event]
    triggers:
      - omnigrex_event: ci.failed
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: fix.published
  review:
    profile: reviewer
    instructions: Review the controlled Change Proposal and approve it when it is right.
    inputs: [issue, change_proposal, event]
    triggers:
      - omnigrex_event: ci.passed
    outcomes:
      approved:
        kind: review_approved
        ends_attempt: true
`

// pollCI lets the configurable coordinator read the checks again: it moves
// the coordinator's own clock past the next poll and runs its effect worker
// until nothing is due. The fault clock, which the MCP gateway shares,
// stays put, or the next Turn's capabilities would outlive its lease.
func (f *piWorkflowFixture) pollCI(t *testing.T) {
	t.Helper()
	f.checksClock.Add(int64(time.Minute))
	for range 100 {
		processed, err := f.configurable.ProcessEffects(f.ctx)
		if err != nil {
			t.Fatalf("ProcessEffects() error = %v", err)
		}
		if !processed {
			return
		}
	}
	t.Fatal("the configurable coordinator's effect worker never became idle")
}

// coordinatorTurnsInOrder returns the Turn requests on the configurable
// coordinator's result route, oldest first.
func (f *piWorkflowFixture) coordinatorTurnsInOrder(t *testing.T) []piGateTurn {
	t.Helper()
	rows, err := f.pool(t).Query(f.ctx, `SELECT agent_turn_id, intent FROM agent_turn_requests WHERE route=$1 ORDER BY accepted_at, agent_turn_id`, string(coordinator.ResultRoute))
	if err != nil {
		t.Fatalf("read the coordinator's Turn requests: %v", err)
	}
	defer rows.Close()
	var turns []piGateTurn
	for rows.Next() {
		var turnID string
		var intent json.RawMessage
		if err := rows.Scan(&turnID, &intent); err != nil {
			t.Fatal(err)
		}
		requested, err := coordinator.DecodeTurn(intent)
		if err != nil {
			t.Fatal(err)
		}
		item, err := f.database.CoordinatorRepositories().WorkItems.Get(f.ctx, requested.WorkItem)
		if err != nil {
			t.Fatal(err)
		}
		participant, found := item.Participant(requested.Profile)
		if !found {
			t.Fatalf("Work Item %s has no Participant of %s: %+v", item.ID, requested.Profile, item.Participants)
		}
		turns = append(turns, piGateTurn{
			participant: testcoordinator.Participant{ID: participant.ID, SessionID: participant.SessionID, Profile: participant.Profile, Role: requested.Role},
			turnID:      turnID, route: coordinator.ResultRoute, workItem: item.ID,
		})
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return turns
}

// requireCIWaitAdmitsNothing requires that the CI gate, while it waits for
// the checks, admitted no Turn after the ones the gate already ran
// (legacy "Pending CI does not admit the Reviewer and allocates no runtime
// work"): no further Turn request, no Reviewer Participant, no Turn for the
// execution worker, and the Attempt's one active activation is ci's, with
// no Participant (Q15).
func (f *piWorkflowFixture) requireCIWaitAdmitsNothing(t *testing.T, ran int) {
	t.Helper()
	if turns := f.coordinatorTurnsInOrder(t); len(turns) != ran {
		t.Fatalf("the coordinator requested %d Turns while CI is pending, want the %d that already ran", len(turns), ran)
	}
	if next, err := f.worker.ProcessNext(f.ctx); err != nil || next {
		t.Fatalf("the execution worker ran work while CI is pending: %t %v", next, err)
	}
	item, err := f.database.CoordinatorRepositories().WorkItems.Get(f.ctx, f.developer.workItem)
	if err != nil {
		t.Fatal(err)
	}
	if _, found := item.Participant("reviewer"); found {
		t.Fatalf("Participants = %+v while CI is pending, want no Reviewer", item.Participants)
	}
	attempt, found := item.ActiveAttempt()
	if !found {
		t.Fatalf("Attempts = %+v while CI is pending, want one active", item.Attempts)
	}
	var active []string
	for _, activation := range attempt.Activations {
		if activation.State != repository.ActivationEnded {
			active = append(active, activation.Stage)
			if activation.Stage == "ci" && activation.Participant != "" {
				t.Errorf("ci activation %+v holds a Participant, want none", activation)
			}
		}
	}
	if !slices.Equal(active, []string{"ci"}) {
		t.Fatalf("active activations while CI is pending = %q, want ci alone", active)
	}
}

// composeConfigurable composes the configurable coordinator over the
// fixture's Store, the test coordinator's gateway, and the gate's GitHub,
// with the real webhook Handler and Processor over the durable inbox. The
// Processor's collaboration handler is the production one (V6):
// webhook.IssueCollaboration over the Store, the gate's GitHub, and the
// Developer App's credential, as cmd/omnigrex composes it.
func (f *piWorkflowFixture) composeConfigurable(t *testing.T, allowedPaths []string) {
	t.Helper()
	remote, err := gitremote.ParseBaseURL("https://github.com")
	if err != nil {
		t.Fatal(err)
	}
	f.results = &observedResults{ResultDeliveries: f.database.ResultDeliveries()}
	inbox := f.database.WebhookInbox()
	f.configurable, err = coordinator.New(coordinator.Config{
		Repositories: f.database.CoordinatorRepositories(), Policies: role.BuiltinPolicyCatalog(), Roles: role.BuiltinCatalog(),
		GitHub: prerequisiteResolutions{f.github},
		Credential: func(context.Context, string, string) (string, error) {
			return "developer-token", nil
		},
		// V2: the Reviewer App's installation credential, the Reviewer
		// credential authority of submit_review.
		ReviewerCredential: func(context.Context, string, string) (string, error) {
			return "reviewer-token", nil
		},
		Apps: func(context.Context) ([]string, error) {
			return []string{"omnigrex-developer[bot]", "omnigrex-reviewer[bot]"}, nil
		},
		DeveloperLogin: func(context.Context) (string, error) { return "omnigrex-developer[bot]", nil },
		ReviewerLogin:  func(context.Context) (string, error) { return "omnigrex-reviewer[bot]", nil },
		Deliveries:     inbox, Sessions: f.database.CoordinatorSessions(f.runtime),
		Turns: f.database.TurnRequests(), Results: f.results, Route: coordinator.ResultRoute,
		Gateway: f.coordinator.Gateway(), Publications: f.database.PublicationTips(),
		PathEnvironmentAllowlist: allowedPaths, RemoteBase: remote,
		Now: func() time.Time { return f.fault.now().Add(time.Duration(f.checksClock.Load())) },
		// V7: the deployment-owned infrastructure retry limit (Q11). One
		// retry is the legacy limit and the recovery matrix's successor
		// Turn; the gates whose Turn must not be retried (step budget,
		// unreconciled mutations, a recovered waiting declaration) check
		// that no retry is requested under it.
		InfrastructureRetryLimit: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.webhooks, err = webhook.NewHandler([]byte(piGateWebhookSecret), inbox, func(err error) { t.Errorf("webhook Handler error: %v", err) })
	if err != nil {
		t.Fatal(err)
	}
	f.processor, err = webhook.NewProcessor(inbox, webhook.ProcessorConfig{
		Coordinator:   f.configurable,
		Collaboration: &webhook.IssueCollaboration{Store: f.database.CoordinatorRepositories().Collaboration, API: f.github, Credentials: piGateCredentials{}},
		ClaimOwner:    "pi-gate-webhooks", LeaseDuration: time.Minute,
		IdlePollInterval: time.Millisecond, RetryDelay: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
}

// bind labels the gate's Issue with the Workflow's binding label as its
// maintainer, which the configurable coordinator applies from the durable
// inbox: it binds the Work Item, provisions the Developer's Participant and
// Session, and submits the Developer Turn of the Workflow's first Stage.
func (f *piWorkflowFixture) bind(t *testing.T) piGateTurn {
	t.Helper()
	if f.developer != nil {
		t.Fatal("the configurable coordinator already bound the gate's Issue")
	}
	f.postBinding(t, f.repository.IssueID, f.repository.IssueNumber)
	var turnID string
	var intent json.RawMessage
	if err := f.pool(t).QueryRow(f.ctx, `SELECT agent_turn_id, intent FROM agent_turn_requests WHERE route=$1`, string(coordinator.ResultRoute)).Scan(&turnID, &intent); err != nil {
		t.Fatalf("read the coordinator's Developer Turn request: %v", err)
	}
	requested, err := coordinator.DecodeTurn(intent)
	if err != nil {
		t.Fatal(err)
	}
	item, err := f.database.CoordinatorRepositories().WorkItems.Get(f.ctx, requested.WorkItem)
	if err != nil {
		t.Fatal(err)
	}
	participant, found := item.Participant(requested.Profile)
	if !found || requested.Role != role.Developer {
		t.Fatalf("Work Item %s has no Developer Participant %s: %+v", item.ID, requested.Profile, item.Participants)
	}
	turn := piGateTurn{
		participant: testcoordinator.Participant{ID: participant.ID, SessionID: participant.SessionID, Profile: participant.Profile, Role: requested.Role},
		turnID:      turnID, route: coordinator.ResultRoute, workItem: item.ID,
	}
	f.developer = &turn
	return turn
}

// postBinding labels the Issue with the Workflow's binding label as its
// maintainer through the real webhook Handler, and has the webhook Processor
// apply it from the durable inbox.
func (f *piWorkflowFixture) postBinding(t *testing.T, issueID, issueNumber int64) {
	t.Helper()
	delivery := uuid.NewString()
	payload := map[string]any{
		"action":       "labeled",
		"installation": map[string]any{"id": 77},
		"sender":       map[string]any{"id": piGateMaintainerID, "login": piGateMaintainer},
		"repository":   map[string]any{"id": piGateRepository, "name": "repo", "owner": map[string]any{"login": "owner"}},
		"issue":        map[string]any{"id": issueID, "number": issueNumber, "state": "open", "title": "Scoped controlled Work Item"},
		"label":        map[string]any{"name": webhook.WorkflowBindingLabelPrefix + f.boundWorkflow()},
	}
	if status := postSignedWebhook(t, f.webhooks, []byte(piGateWebhookSecret), delivery, "issues", payload); status != http.StatusAccepted {
		t.Fatalf("binding delivery status = %d, want 202", status)
	}
	if processed, err := f.processor.ProcessNext(f.ctx); err != nil || !processed {
		t.Fatalf("webhook Processor: %t %v", processed, err)
	}
	var status string
	if err := f.pool(t).QueryRow(f.ctx, `SELECT status FROM webhook_deliveries WHERE delivery_id=$1`, delivery).Scan(&status); err != nil || status != "PROCESSED" {
		t.Fatalf("binding delivery = %s, %v; want PROCESSED by the configurable coordinator", status, err)
	}
}

// boundWorkflow is the Workflow the repository holds, which bind binds.
func (f *piWorkflowFixture) boundWorkflow() string {
	if f.github.workflow != "" {
		return f.github.workflow
	}
	return piGateWorkflow
}

// chained returns the Reviewer Turn that the configurable coordinator
// requested when it consumed the Developer's published result (V2): the
// review Stage's activation, on the coordinator's result route, in the
// reviewer Participant of the same Work Item with its own Session (Q22),
// distinct from the Developer's.
func (f *piWorkflowFixture) chained(t *testing.T) piGateTurn {
	t.Helper()
	if f.developer == nil {
		t.Fatal("no Developer Turn of the configurable coordinator precedes the review Stage")
	}
	if f.reviewer != nil {
		t.Fatal("the configurable coordinator already requested the Reviewer Turn")
	}
	var turnID string
	var intent json.RawMessage
	if err := f.pool(t).QueryRow(f.ctx, `SELECT agent_turn_id, intent FROM agent_turn_requests WHERE route=$1 AND agent_turn_id<>$2`,
		string(coordinator.ResultRoute), f.developer.turnID).Scan(&turnID, &intent); err != nil {
		t.Fatalf("read the coordinator's Reviewer Turn request: %v", err)
	}
	requested, err := coordinator.DecodeTurn(intent)
	if err != nil {
		t.Fatal(err)
	}
	if requested.WorkItem != f.developer.workItem || requested.Role != role.Reviewer {
		t.Fatalf("the second Turn request = %+v, want the Reviewer's of Work Item %s", requested, f.developer.workItem)
	}
	item, err := f.database.CoordinatorRepositories().WorkItems.Get(f.ctx, requested.WorkItem)
	if err != nil {
		t.Fatal(err)
	}
	participant, found := item.Participant(requested.Profile)
	if !found || participant.ID == f.developer.participant.ID || participant.SessionID == f.developer.participant.SessionID {
		t.Fatalf("Work Item %s Participants = %+v, want a reviewer Participant with its own Session", item.ID, item.Participants)
	}
	turn := piGateTurn{
		participant: testcoordinator.Participant{ID: participant.ID, SessionID: participant.SessionID, Profile: participant.Profile, Role: requested.Role},
		turnID:      turnID, route: coordinator.ResultRoute, workItem: item.ID,
	}
	f.reviewer = &turn
	return turn
}

// consume has the configurable coordinator consume the next result on its
// route and returns the result it consumed.
func (f *piWorkflowFixture) consume(t *testing.T, turn piGateTurn) turnexecution.PublishedResult {
	t.Helper()
	consumed, err := f.configurable.ConsumeResult(f.ctx)
	result := f.results.last()
	if err != nil || !consumed || result.AgentTurnID != turn.turnID || result.Route != coordinator.ResultRoute {
		t.Fatalf("ConsumeResult() = (%t, %v) of %#v, want the result of Turn %s", consumed, err, result, turn.turnID)
	}
	return result
}

// observedResults records the result each claim hands to the configurable
// coordinator, so the gate inspects the result that the coordinator
// consumed.
type observedResults struct {
	turnexecution.ResultDeliveries
	mutex    sync.Mutex
	observed turnexecution.PublishedResult
}

func (results *observedResults) ClaimResult(ctx context.Context, route turnexecution.ResultRoute, owner string, lease time.Duration) (turnexecution.ResultDelivery, bool, error) {
	delivery, claimed, err := results.ResultDeliveries.ClaimResult(ctx, route, owner, lease)
	if err == nil && claimed {
		results.mutex.Lock()
		results.observed = delivery.Result()
		results.mutex.Unlock()
	}
	return delivery, claimed, err
}

func (results *observedResults) last() turnexecution.PublishedResult {
	results.mutex.Lock()
	defer results.mutex.Unlock()
	return results.observed
}

// piGateApplications routes each claimed execution, and each mutation
// recovery, to the coordinator of its owner's kind.
type piGateApplications struct {
	test         *testcoordinator.Coordinator
	configurable store.CoordinatorExecutions
}

func (applications piGateApplications) Bind(claimed store.TurnExecution) (turnexecution.TurnApplication, error) {
	if claimed.Owner.Kind == coordinator.OwnerKind {
		return applications.configurable.Bind(claimed)
	}
	return applications.test.Bind(claimed)
}

func (applications piGateApplications) Recovery(ctx context.Context, recovered store.RecoveredExecution, reservation mcp.MutationReservation) (mcp.MutationRecovery, error) {
	if recovered.Owner.Kind == coordinator.OwnerKind {
		return applications.configurable.Recovery(ctx, recovered, reservation)
	}
	return applications.test.Recovery(ctx, recovered, reservation)
}

// observedBearers records the MCP bearer token of every gateway request, so
// the gate requires that no token of either coordinator entered a Session.
type observedBearers struct {
	mutex  sync.Mutex
	tokens []string
}

func (bearers *observedBearers) record(request *http.Request) {
	token, ok := strings.CutPrefix(request.Header.Get("Authorization"), "Bearer ")
	if !ok || token == "" {
		return
	}
	bearers.mutex.Lock()
	defer bearers.mutex.Unlock()
	if !slices.Contains(bearers.tokens, token) {
		bearers.tokens = append(bearers.tokens, token)
	}
}

func (bearers *observedBearers) list() []string {
	bearers.mutex.Lock()
	defer bearers.mutex.Unlock()
	return slices.Clone(bearers.tokens)
}

// The configurable coordinator's GitHub reads of the gate repository: the
// maintainer decides the Work Item, and the Issue's labels are kept so the
// COMPLETED projection is level-based.

func (g *workflowQualificationGitHub) CanDecideWorkItem(_ context.Context, credential, _, _, login string, actorID int64) (bool, error) {
	if credential != "developer-token" {
		return false, errors.New("wrong permission authority")
	}
	return login == piGateMaintainer && actorID == piGateMaintainerID, nil
}

// ResolveBranchHead reads the head of branch from the gate's bare remote; a
// branch the remote does not hold is a 404, as GitHub reports it.
func (g *workflowQualificationGitHub) ResolveBranchHead(ctx context.Context, credential, _, _, branch string) (string, error) {
	if credential != "developer-token" {
		return "", errors.New("wrong permission authority")
	}
	head, err := exec.CommandContext(ctx, "/usr/bin/git", "--git-dir", g.bare, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch).Output()
	if err != nil {
		return "", &githubapi.APIError{StatusCode: http.StatusNotFound}
	}
	return strings.TrimSpace(string(head)), nil
}

func (g *workflowQualificationGitHub) RepositoryRole(_ context.Context, credential, _, _, login string, actorID int64) (string, error) {
	if credential != "developer-token" {
		return "", errors.New("wrong permission authority")
	}
	if login == piGateMaintainer && actorID == piGateMaintainerID {
		return githubapi.RoleMaintain, nil
	}
	return githubapi.RoleNone, nil
}

func (g *workflowQualificationGitHub) ListIssueLabels(_ context.Context, credential, _, _ string, issue int) ([]githubapi.Label, error) {
	if credential != "developer-token" || int64(issue) != g.issueNumber {
		return nil, errors.New("wrong label authority or Issue")
	}
	g.mutex.Lock()
	defer g.mutex.Unlock()
	labels := make([]githubapi.Label, 0, len(g.labels))
	for _, name := range g.labels {
		labels = append(labels, githubapi.Label{Name: name})
	}
	return labels, nil
}

func (g *workflowQualificationGitHub) AddIssueLabels(ctx context.Context, credential, owner, repository string, issue int, labels []string) ([]githubapi.Label, error) {
	if credential != "developer-token" || int64(issue) != g.issueNumber {
		return nil, errors.New("wrong label authority or Issue")
	}
	g.mutex.Lock()
	for _, label := range labels {
		if !slices.Contains(g.labels, label) {
			g.labels = append(g.labels, label)
		}
	}
	g.mutex.Unlock()
	return g.ListIssueLabels(ctx, credential, owner, repository, issue)
}

func (g *workflowQualificationGitHub) RemoveIssueLabel(_ context.Context, credential, _, _ string, issue int, label string) error {
	if credential != "developer-token" || int64(issue) != g.issueNumber {
		return errors.New("wrong label authority or Issue")
	}
	g.mutex.Lock()
	defer g.mutex.Unlock()
	index := slices.Index(g.labels, label)
	if index < 0 {
		return &githubapi.APIError{StatusCode: http.StatusNotFound, Message: fmt.Sprintf("label %s not found", label)}
	}
	g.labels = slices.Delete(g.labels, index, index+1)
	return nil
}
