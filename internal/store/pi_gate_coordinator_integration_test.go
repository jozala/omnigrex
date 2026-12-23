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
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// Phase-two plan section 6.6: the configurable coordinator drives every
// path of the Pi workflow and recovery gates. It binds the gate's Issue to
// the gate repository's Workflow through the real webhook Handler, the
// durable webhook inbox, and the webhook Processor, submits its Turns on its
// own result route, and consumes their results. Its Turns register on the
// MCP gateway that the fixture composes as cmd/omnigrex does, and the
// production execution worker claims them through the production binding
// store.CoordinatorExecutions. testdata/pi-gate-assertion-map.md records
// where each assertion lives.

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

// piGateDefinition is the walking-skeleton Workflow of the gate repository.
const piGateDefinition = `version: 1
states:
  completed: {github_label: omnigrex:completed}
  human_handoff: {github_label: omnigrex:human-handoff}
  waiting_for_input: {github_label: omnigrex:waiting-for-input}
stages:
  development:
    profile: developer
    instructions: Implement the controlled Issue and open one Change Proposal.
    inputs: [work_item]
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
states:
  completed: {github_label: omnigrex:completed}
  human_handoff: {github_label: omnigrex:human-handoff}
  waiting_for_input: {github_label: omnigrex:waiting-for-input}
stages:
  development:
    profile: developer
    instructions: Implement the controlled Issue and open one Change Proposal.
    inputs: [work_item]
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
    inputs: [work_item, change_proposal]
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
states:
  completed: {github_label: omnigrex:completed}
  human_handoff: {github_label: omnigrex:human-handoff}
  waiting_for_input: {github_label: omnigrex:waiting-for-input}
stages:
  development:
    profile: developer
    instructions: Implement the controlled Issue and open one Change Proposal.
    inputs: [work_item]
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
    inputs: [work_item, change_proposal, event]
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
    inputs: [work_item, change_proposal, event]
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
			participant: piGateParticipant{ID: participant.ID, SessionID: participant.SessionID, Profile: participant.Profile, Role: requested.Role},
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
// fixture's Store and its MCP gateway, with the GitHub provider over the
// gate's GitHub, and the real webhook Handler and Processor over the durable
// inbox. The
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
	// F2e-2: the coordinator is composed with the GitHub provider as
	// cmd/omnigrex composes them (plan section 3.14): the provider holds
	// GitHub, the Apps' credentials and bot logins, and the inbox's
	// deliveries, and its webhook intake is the Processor's coordinator.
	provider, err := githubprovider.New(githubprovider.Config{
		GitHub: prerequisiteResolutions{f.github},
		Credential: func(context.Context, string, string, int64) (string, error) {
			return "developer-token", nil
		},
		// V2: the Reviewer App's installation credential, the Reviewer
		// credential authority of submit_review.
		ReviewerCredential: func(context.Context, string, string, int64) (string, error) {
			return "reviewer-token", nil
		},
		Apps: func(context.Context) ([]string, error) {
			return []string{"omnigrex-developer[bot]", "omnigrex-reviewer[bot]"}, nil
		},
		DeveloperLogin: func(context.Context) (string, error) { return "omnigrex-developer[bot]", nil },
		ReviewerLogin:  func(context.Context) (string, error) { return "omnigrex-reviewer[bot]", nil },
		Deliveries:     inbox,
		RemoteBase:     remote,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.configurable, err = coordinator.New(coordinator.Config{
		Repositories: f.database.CoordinatorRepositories(), Policies: role.BuiltinPolicyCatalog(), Roles: role.BuiltinCatalog(),
		Provider: provider,
		Sessions: f.database.CoordinatorSessions(f.runtime),
		Turns:    f.database.TurnRequests(), Results: f.results, Route: coordinator.ResultRoute,
		Gateway: f.gateway, PathEnvironmentAllowlist: allowedPaths,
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
		Coordinator:   provider.Intake(f.configurable),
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
	turn := f.bindFirstStage(t, role.Developer)
	f.developer = &turn
	return turn
}

// bindFirstStage binds the gate's Issue and returns the Turn of the
// Workflow's first Stage, which runs in a Participant of want's Role.
func (f *piWorkflowFixture) bindFirstStage(t *testing.T, want role.ID) piGateTurn {
	t.Helper()
	f.postBinding(t, f.issue.ID, f.issue.Number)
	var turnID string
	var intent json.RawMessage
	if err := f.pool(t).QueryRow(f.ctx, `SELECT agent_turn_id, intent FROM agent_turn_requests WHERE route=$1`, string(coordinator.ResultRoute)).Scan(&turnID, &intent); err != nil {
		t.Fatalf("read the coordinator's %s Turn request: %v", want, err)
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
	if !found || requested.Role != want {
		t.Fatalf("Work Item %s has no %s Participant %s: %+v", item.ID, want, requested.Profile, item.Participants)
	}
	return piGateTurn{
		participant: piGateParticipant{ID: participant.ID, SessionID: participant.SessionID, Profile: participant.Profile, Role: requested.Role},
		turnID:      turnID, route: coordinator.ResultRoute, workItem: item.ID,
	}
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
		participant: piGateParticipant{ID: participant.ID, SessionID: participant.SessionID, Profile: participant.Profile, Role: requested.Role},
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

// observedBearers records the MCP bearer token of every gateway request and
// of every registration issued to a launched Turn, whether or not its agent
// ever presented it, so the gate requires that none entered a Session.
type observedBearers struct {
	mutex  sync.Mutex
	tokens []string
	issued []string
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

// issue records the bearer token of a registration the configurable
// coordinator issued to a launched Turn.
func (bearers *observedBearers) issue(registration mcp.Registration) {
	bearers.mutex.Lock()
	defer bearers.mutex.Unlock()
	for _, header := range registration.Server.Headers {
		if token, ok := strings.CutPrefix(header.Value, "Bearer "); ok && token != "" && !slices.Contains(bearers.issued, token) {
			bearers.issued = append(bearers.issued, token)
		}
	}
}

// issuedTokens are the bearer tokens of every registration issued to a
// launched Turn, in issue order.
func (bearers *observedBearers) issuedTokens() []string {
	bearers.mutex.Lock()
	defer bearers.mutex.Unlock()
	return slices.Clone(bearers.issued)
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

// UpdateIssueBody is not modeled: the Pi gate's Definitions replace no
// Issue description.
func (g *workflowQualificationGitHub) UpdateIssueBody(context.Context, string, string, string, int, githubapi.CommentRequest) (githubapi.Issue, error) {
	return githubapi.Issue{}, errors.New("the Pi gate fake does not model Issue description updates")
}

// UpdateIssue is not modeled: nobody edits the gate's Work Item in Omnigrex.
func (g *workflowQualificationGitHub) UpdateIssue(context.Context, string, string, string, int, githubapi.IssueUpdate) (githubapi.Issue, error) {
	return githubapi.Issue{}, errors.New("the Pi gate fake does not model Issue updates")
}

// MergePullRequest and DeleteBranch are not modeled: the Pi gate's
// Definitions merge no Change Proposal.
func (g *workflowQualificationGitHub) MergePullRequest(context.Context, string, string, string, int, string, string) (string, error) {
	return "", errors.New("the Pi gate fake does not model merges")
}

func (g *workflowQualificationGitHub) DeleteBranch(context.Context, string, string, string, string) error {
	return errors.New("the Pi gate fake does not model branch deletion")
}

func (g *workflowQualificationGitHub) AddSubIssue(context.Context, string, string, string, int, int64) error {
	return errors.New("the Pi gate fake does not model sub-issues")
}

func (g *workflowQualificationGitHub) CommitsBehind(context.Context, string, string, string, string, string) (int, error) {
	return 0, errors.New("the Pi gate fake does not model comparisons")
}

func (g *workflowQualificationGitHub) CreateBranch(context.Context, string, string, string, string, string) error {
	return errors.New("the Pi gate fake does not model branch creation")
}

func (g *workflowQualificationGitHub) CreateFileCommit(context.Context, string, string, string, githubapi.CommitFileRequest) (string, error) {
	return "", errors.New("the Pi gate fake does not model commits")
}

func (g *workflowQualificationGitHub) UpdateBranch(context.Context, string, string, string, string, string) error {
	return errors.New("the Pi gate fake does not model branch updates")
}

func (g *workflowQualificationGitHub) OpenSidePullRequest(context.Context, string, string, string, githubapi.SidePullRequestRequest) (githubapi.PullRequest, error) {
	return githubapi.PullRequest{}, errors.New("the Pi gate fake does not model Side Pull Requests")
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
