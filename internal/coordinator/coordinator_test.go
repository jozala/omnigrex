package coordinator_test

// Coordinator-level tests of phase-two V1 review fixes C1, C6, C9 and the
// coverage gaps T1, T3, and T5. They drive the coordinator through its
// ports, with the fake GitHub of the scenario driver behind the real GitHub
// API client, the real MCP gateway with the GitHub capability group and
// complete_stage, and the memory repositories.
//
// Expected API of package coordinator after C1 and C9:
//
//	// Deliveries is the webhook inbox as the coordinator completes it.
//	type Deliveries interface {
//		// CompleteDelivery durably completes a claimed delivery, fenced by
//		// its claim token, once the coordinator has accepted its event.
//		CompleteDelivery(ctx context.Context, deliveryID, claimToken string) error
//	}
//
//	// Config gains Deliveries, which New requires.
//	Deliveries Deliveries
//
//	// *Coordinator implements the F1a port webhook.Coordinator and
//	// consumes normalized events; it decodes no raw delivery, so
//	// HandleDelivery goes away.
//	func (*Coordinator) ApplyPending(ctx context.Context) (bool, error)
//	func (*Coordinator) Complete(ctx context.Context, claim webhook.Claim, event webhook.NormalizedEvent, payload json.RawMessage) error
//
// Complete accepts one normalized event and completes its claimed delivery
// once: it applies the event, or records it for ApplyPending, which applies
// at most one pending event per call. The tests do not pin which. An event
// that does not concern the coordinator completes its delivery with no other
// effect. A failure that retrying can fix is returned without completing the
// delivery, and the Processor delivers the claim again. A binding event
// that lacks the sender, repository, or Issue identity can never be applied:
// it fails with webhook.Permanent (C6). New rejects a Config without Apps
// (C9), because the Apps are what keeps Omnigrex's own events from
// triggering (Q16).
//
// F2e-2 moved the webhook intake, the Apps, and the credentials into the
// GitHub provider (plan section 3.14): the harness composes the coordinator
// with it through configurabletarget.Compose, Complete and ApplyPending are
// the provider's webhook intake's, and githubprovider.New rejects a Config
// without Apps or Deliveries.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/completestage"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/github/webhook"
	"github.com/jozala/omnigrex/internal/gitremote"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/runtime/session"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/stepbudget"
	"github.com/jozala/omnigrex/internal/turnconfig"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

const (
	owner        = "acme"
	name         = "widgets"
	developerBot = scenario.DeveloperApp + "[bot]"
	reviewerBot  = scenario.ReviewerApp + "[bot]"
	route        = turnexecution.ResultRoute("CONFIGURABLE_COORDINATOR")

	developerProfile = "---\nname: developer\nrole: DEVELOPER\nruntime: pi-rpc/v2\nmodel: scripted/agent\npermissions:\n  read: allow\n  edit: allow\n  write: allow\n  bash: allow\n---\nAct as the Developer of the scenario repository.\n"
	reviewerProfile  = "---\nname: reviewer\nrole: REVIEWER\nruntime: pi-rpc/v2\nmodel: scripted/agent\npermissions:\n  read: allow\n---\nAct as the Reviewer of the scenario repository.\n"

	walkingSkeleton = `version: 1
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
`
)

// harness is one coordinator over a fake GitHub repository with the
// walking-skeleton Workflow x.
type harness struct {
	t           *testing.T
	github      *fakegithub.Server
	client      *githubapi.APIClient
	maintainer  fakegithub.User
	permissions *permissionGitHub
	turns       *fakeTurns
	sessions    *fakeSessions
	deliveries  *fakeDeliveries
	gateway     *mcp.Gateway
	stage       *stageSpy
	reads       *observedPullRequests
	workItems   *readableWorkItems
	policies    role.PolicyCatalog
	// config is the composition of the coordinator with the GitHub
	// provider (configurabletarget.Compose, F2e-2).
	config      configurabletarget.Composition
	coordinator *coordinator.Coordinator
	// webhooks is the GitHub provider's webhook intake of the composition.
	webhooks configurabletarget.Webhooks
	claims   int
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	server, err := fakegithub.New(fakegithub.Config{
		Owner: owner, Repository: name, RepositoryID: 9123, DefaultBranch: "main",
		Files: map[string]string{
			"README.md":                   "# widgets\n",
			".omnigrex/team/developer.md": developerProfile,
			".omnigrex/team/reviewer.md":  reviewerProfile,
			".omnigrex/workflows/x.yaml":  walkingSkeleton,
		},
		Apps: []fakegithub.App{
			{Slug: scenario.DeveloperApp, ID: 101, InstallationID: 501, Permissions: githubapi.DeveloperAppPermissions()},
			{Slug: scenario.ReviewerApp, ID: 102, InstallationID: 502, Permissions: githubapi.ReviewerAppPermissions()},
		},
		WebhookSecret: []byte("coordinator-test-secret"),
		Now:           time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.Close)
	client, err := githubapi.NewAPIClient(nil, server.URL())
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{
		t: t, github: server, client: client, maintainer: server.AddUser("alice", fakegithub.Write),
		permissions: &permissionGitHub{APIClient: client},
		turns:       &fakeTurns{}, sessions: &fakeSessions{}, deliveries: &fakeDeliveries{},
	}
	h.reads = &observedPullRequests{GitHubAPI: client}
	credentials := appCredentials{harness: h}
	publisher, err := fakegithub.NewPublisher(server)
	if err != nil {
		t.Fatal(err)
	}
	provider, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		GitHub: h.reads, Credentials: credentials, Publisher: publisher, Publications: publisher,
		Policies: role.BuiltinPolicyCatalog(),
	})
	if err != nil {
		t.Fatal(err)
	}
	stage := completeStage(t, provider)
	capabilities := append(provider.Capabilities(), stage)
	h.policies = currentPolicies(t, capabilities)
	provider, err = mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		GitHub: h.reads, Credentials: credentials, Publisher: publisher, Publications: publisher,
		Policies: h.policies,
	})
	if err != nil {
		t.Fatal(err)
	}
	stage = completeStage(t, provider)
	tool, ok := stage.(stageTool)
	if !ok {
		t.Fatalf("complete_stage %T is not the mutation tool the spy wraps", stage)
	}
	h.stage = &stageSpy{stageTool: tool}
	h.gateway, err = mcp.New(mcp.Config{
		Capabilities: append(provider.Capabilities(), h.stage), TurnReleasers: []mcp.TurnReleaser{provider},
		EndpointURL: "https://gateway.test/mcp", ProviderAuth: subscriptionCredentials{},
	})
	if err != nil {
		t.Fatal(err)
	}
	remote, err := gitremote.ParseBaseURL("https://github.test")
	if err != nil {
		t.Fatal(err)
	}
	repositories := repositorymemory.New()
	h.workItems = &readableWorkItems{WorkItems: repositories.WorkItems}
	repositories.WorkItems = h.workItems
	h.config = configurabletarget.Composition{
		Provider: githubprovider.Config{
			GitHub: h.permissions,
			Credential: func(ctx context.Context, _, _ string, _ int64) (string, error) {
				return credentials.token(ctx, scenario.DeveloperApp)
			},
			Installed: func(ctx context.Context) (githubapi.InstalledRepositories, error) {
				return client.InstalledRepositories(ctx, server.AppJWT(scenario.DeveloperApp), nil)
			},
			Apps:           apps(developerBot, reviewerBot),
			DeveloperLogin: login(developerBot),
			Deliveries:     h.deliveries, RemoteBase: remote,
		},
		Core: coordinator.Config{
			Repositories: repositories, Policies: h.policies, Roles: role.BuiltinCatalog(),
			Sessions: h.sessions, Turns: h.turns, Results: noResults{}, Route: route, Gateway: h.gateway,
			Now: time.Now,
		},
	}
	if err := h.recompose(h.config); err != nil {
		t.Fatalf("compose the coordinator with the GitHub provider: %v", err)
	}
	return h
}

// completeStage is the complete_stage tool among the GitHub provider's
// capabilities over github (F2e-3b: the provider supplies the tool its
// evidence, so the core no longer builds it from the GitHub group).
func completeStage(t *testing.T, github *mcpgithub.Provider) mcp.Capability {
	t.Helper()
	capabilities, err := githubprovider.Capabilities(github)
	if err != nil {
		t.Fatal(err)
	}
	for _, capability := range capabilities {
		if capability.Definition().Name == completestage.ToolName {
			return capability
		}
	}
	t.Fatalf("the GitHub provider's capabilities offer no %s tool", completestage.ToolName)
	return nil
}

// compose composes the coordinator with the GitHub provider as cmd/omnigrex
// does (configurabletarget.Compose) and returns the coordinator.
func compose(config configurabletarget.Composition) (*coordinator.Coordinator, error) {
	composed, err := configurabletarget.Compose(config)
	return composed.Coordinator, err
}

// recompose replaces the harness's coordinator and the GitHub provider's
// webhook intake by a new composition of config.
func (h *harness) recompose(config configurabletarget.Composition) error {
	composed, err := configurabletarget.Compose(config)
	if err != nil {
		return err
	}
	h.coordinator, h.webhooks = composed.Coordinator, composed.Webhooks
	return nil
}

// currentPolicies is the built-in Role Policy restricted to the tools the
// gateway composes, with complete_stage for every Role, as V1 configures it.
func currentPolicies(t *testing.T, capabilities []mcp.Capability) role.PolicyCatalog {
	t.Helper()
	var names []string
	for _, capability := range capabilities {
		names = append(names, capability.Definition().Name)
	}
	builtin := role.BuiltinPolicyCatalog()
	var policies []role.Policy
	for _, id := range builtin.Roles() {
		policy, _ := builtin.Lookup(id)
		var removed []string
		policy.MCPTools = slices.DeleteFunc(slices.Clone(policy.MCPTools), func(tool string) bool {
			if !slices.Contains(names, tool) || tool == completestage.ToolName {
				removed = append(removed, tool)
				return true
			}
			return false
		})
		for _, tool := range removed {
			delete(policy.ToolCredentialAuthorities, tool)
		}
		policy.MCPTools = append(policy.MCPTools, completestage.ToolName)
		policies = append(policies, policy)
	}
	catalog, err := role.NewPolicyCatalog(builtin.Roles(), policies)
	if err != nil {
		t.Fatal(err)
	}
	return catalog
}

// openIssue opens an Issue as the maintainer and returns its number.
func (h *harness) openIssue() int {
	h.t.Helper()
	number, err := h.github.CreateIssue(h.maintainer, "Add a greeting", "Add a greeting for new contributors.")
	if err != nil {
		h.t.Fatal(err)
	}
	return number
}

// labelAsUser adds label to the Issue as user and returns the delivery.
func (h *harness) labelAsUser(user fakegithub.User, number int, label string) fakegithub.Delivery {
	h.t.Helper()
	if err := h.github.AddLabel(user, number, label); err != nil {
		h.t.Fatal(err)
	}
	return h.lastDelivery("issues", "labeled")
}

// labelAsApp adds label to the Issue as the bot of App slug, through the
// REST API with its installation token, and returns the delivery.
func (h *harness) labelAsApp(slug string, number int, label string) fakegithub.Delivery {
	h.t.Helper()
	token, err := appCredentials{harness: h}.token(context.Background(), slug)
	if err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.client.AddIssueLabels(context.Background(), token, owner, name, number, []string{label}); err != nil {
		h.t.Fatal(err)
	}
	return h.lastDelivery("issues", "labeled")
}

func (h *harness) lastDelivery(event, action string) fakegithub.Delivery {
	h.t.Helper()
	deliveries := h.github.Deliveries()
	for index := len(deliveries) - 1; index >= 0; index-- {
		if deliveries[index].Event == event && deliveries[index].Action == action {
			return deliveries[index]
		}
	}
	h.t.Fatalf("no %s.%s delivery", event, action)
	return fakegithub.Delivery{}
}

// claim is the claimed inbox delivery of a fake GitHub delivery.
func (h *harness) claim(delivery fakegithub.Delivery) webhook.Claim {
	h.claims++
	return webhook.Claim{
		Delivery: webhook.Delivery{
			DeliveryID: delivery.ID, EventName: delivery.Event, Action: delivery.Action,
			RepositoryID: 9123, RepositoryOwner: owner, RepositoryName: name, Payload: delivery.Payload,
		},
		ClaimToken: fmt.Sprintf("claim-%d", h.claims), AttemptCount: 1, ReceivedAt: time.Now(),
	}
}

// normalized is the supported normalized event of a delivery.
func (h *harness) normalized(delivery fakegithub.Delivery) webhook.NormalizedEvent {
	h.t.Helper()
	result, err := webhook.Normalize(webhook.Delivery{DeliveryID: delivery.ID, EventName: delivery.Event, Action: delivery.Action, Payload: delivery.Payload})
	if err != nil || result.Outcome != webhook.NormalizationSupported || result.Event == nil {
		h.t.Fatalf("Normalize(%s.%s) = %#v, %v, want a supported event", delivery.Event, delivery.Action, result, err)
	}
	return *result.Event
}

// complete hands a supported event to the coordinator as the Processor
// does, retrying a retryable failure up to attempts times, and then applies
// every pending event.
func (h *harness) complete(claim webhook.Claim, event webhook.NormalizedEvent, attempts int) error {
	h.t.Helper()
	payload, err := json.Marshal(event)
	if err != nil {
		h.t.Fatal(err)
	}
	ctx := context.Background()
	for attempt := 1; ; attempt++ {
		err = h.webhooks.Complete(ctx, claim, event, payload)
		if err == nil || errors.Is(err, webhook.ErrPermanent) || attempt == attempts {
			break
		}
		claim.ClaimToken, claim.AttemptCount = claim.ClaimToken+"-retry", attempt+1
	}
	if err != nil {
		return err
	}
	return h.applyPending()
}

func (h *harness) applyPending() error {
	h.t.Helper()
	for range 100 {
		applied, err := h.webhooks.ApplyPending(context.Background())
		if err != nil || !applied {
			return err
		}
	}
	h.t.Fatal("ApplyPending never ran out of pending events")
	return nil
}

// bind binds Issue number to Workflow x as the maintainer and returns the
// submitted Turn request.
func (h *harness) bind(number int) turnexecution.TurnRequest {
	h.t.Helper()
	delivery := h.labelAsUser(h.maintainer, number, "omnigrex:workflow:x")
	if err := h.complete(h.claim(delivery), h.normalized(delivery), 1); err != nil {
		h.t.Fatalf("Complete() error = %v", err)
	}
	requests := h.turns.submitted()
	if len(requests) != 1 {
		h.t.Fatalf("submitted Turn requests = %+v, want one", requests)
	}
	return requests[0]
}

// developerMutations are the Omnigrex mutations on GitHub, without
// repository label provisioning.
func (h *harness) omnigrexMutations() []fakegithub.Mutation {
	var mutations []fakegithub.Mutation
	for _, mutation := range h.github.Mutations() {
		if (mutation.Actor == developerBot || mutation.Actor == reviewerBot) &&
			!(mutation.Method == "POST" && mutation.Path == "/repos/acme/widgets/labels") {
			mutations = append(mutations, mutation)
		}
	}
	return mutations
}

// permissionGitHub is the coordinator's GitHub API. The fake GitHub answers
// a collaborator permission read for an App account with 404, so it alone
// keeps App events from triggering; with grantEveryone, every actor,
// including an App, has write permission, so only the coordinator's own
// rule can keep an App event from triggering (Q16). failPermission makes the
// permission read fail as a transient dependency.
type permissionGitHub struct {
	*githubapi.APIClient

	mutex          sync.Mutex
	grantEveryone  bool
	failPermission int
	checked        []string
}

func (github *permissionGitHub) CanDecideWorkItem(ctx context.Context, credential, owner, repository, login string, actorID int64) (bool, error) {
	github.mutex.Lock()
	github.checked = append(github.checked, login)
	grant, fail := github.grantEveryone, github.failPermission > 0
	if fail {
		github.failPermission--
	}
	github.mutex.Unlock()
	if fail {
		return false, &githubapi.APIError{StatusCode: 502}
	}
	if grant {
		return true, nil
	}
	return github.APIClient.CanDecideWorkItem(ctx, credential, owner, repository, login, actorID)
}

type appCredentials struct{ harness *harness }

func (credentials appCredentials) token(ctx context.Context, slug string) (string, error) {
	app, found := credentials.harness.github.App(slug)
	if !found {
		return "", fmt.Errorf("unknown App %s", slug)
	}
	minted, err := credentials.harness.client.CreateInstallationToken(ctx, credentials.harness.github.AppJWT(slug), app.InstallationID)
	return minted.Token, err
}

func (credentials appCredentials) DeveloperCredential(ctx context.Context, _ mcpgithub.RepositoryScope) (string, error) {
	return credentials.token(ctx, scenario.DeveloperApp)
}

func (credentials appCredentials) ReviewerCredential(ctx context.Context, _ mcpgithub.RepositoryScope) (string, error) {
	return credentials.token(ctx, scenario.ReviewerApp)
}

func (appCredentials) ReviewerLogin(context.Context) (string, error) {
	return scenario.ReviewerApp + "[bot]", nil
}

type fakeTurns struct {
	mutex    sync.Mutex
	requests []turnexecution.TurnRequest
}

func (turns *fakeTurns) Submit(_ context.Context, request turnexecution.TurnRequest) (turnexecution.TurnAcceptance, error) {
	turns.mutex.Lock()
	defer turns.mutex.Unlock()
	for _, accepted := range turns.requests {
		if accepted.ID == request.ID {
			return turnexecution.TurnAcceptance{RequestID: request.ID, AgentTurnID: "turn-" + request.ID, Existing: true}, nil
		}
	}
	turns.requests = append(turns.requests, request)
	return turnexecution.TurnAcceptance{RequestID: request.ID, AgentTurnID: "turn-" + request.ID}, nil
}

func (turns *fakeTurns) Cancel(context.Context, string) (turnexecution.TurnCancellation, error) {
	return turnexecution.TurnCancellation{}, errors.New("no cancellation in these tests")
}

// Queued has every accepted Turn queued, since these tests claim none here.
func (turns *fakeTurns) Queued(_ context.Context, requestIDs []string) (map[string]bool, error) {
	queued := map[string]bool{}
	for _, accepted := range turns.submitted() {
		queued[accepted.ID] = slices.Contains(requestIDs, accepted.ID)
	}
	return queued, nil
}

func (turns *fakeTurns) submitted() []turnexecution.TurnRequest {
	turns.mutex.Lock()
	defer turns.mutex.Unlock()
	return slices.Clone(turns.requests)
}

type fakeSessions struct {
	mutex       sync.Mutex
	provisioned map[string]string
}

func (sessions *fakeSessions) ProvisionSession(_ context.Context, session coordinator.ParticipantSession) error {
	sessions.mutex.Lock()
	defer sessions.mutex.Unlock()
	if sessions.provisioned == nil {
		sessions.provisioned = map[string]string{}
	}
	sessions.provisioned[session.Session] = session.Participant
	return nil
}

func (sessions *fakeSessions) participant(sessionID string) string {
	sessions.mutex.Lock()
	defer sessions.mutex.Unlock()
	return sessions.provisioned[sessionID]
}

func (sessions *fakeSessions) count() int {
	sessions.mutex.Lock()
	defer sessions.mutex.Unlock()
	return len(sessions.provisioned)
}

type fakeDeliveries struct {
	mutex     sync.Mutex
	completed []string
}

func (deliveries *fakeDeliveries) CompleteDelivery(_ context.Context, deliveryID, claimToken string) error {
	deliveries.mutex.Lock()
	defer deliveries.mutex.Unlock()
	deliveries.completed = append(deliveries.completed, deliveryID+" "+claimToken)
	return nil
}

func (deliveries *fakeDeliveries) list() []string {
	deliveries.mutex.Lock()
	defer deliveries.mutex.Unlock()
	return slices.Clone(deliveries.completed)
}

type noResults struct{}

func (noResults) ClaimResult(context.Context, turnexecution.ResultRoute, string, time.Duration) (turnexecution.ResultDelivery, bool, error) {
	return nil, false, nil
}

// fakePorts are a live execution's platform ports, which accept every
// proposed publication tip.
type fakePorts struct{ authority execution.TurnAuthority }

func (ports fakePorts) Authority() execution.TurnAuthority { return ports.authority }

func (fakePorts) RecordProposedPublicationTip(context.Context, string, string) error { return nil }

// fakeLedger is a live execution's ledger whose authority always validates.
type fakeLedger struct{ authority execution.TurnAuthority }

func (ledger fakeLedger) Authority() execution.TurnAuthority { return ledger.authority }
func (fakeLedger) Validate(context.Context) error            { return nil }
func (fakeLedger) ReserveMutation(context.Context, mcp.MutationRequest) (mcp.MutationReservation, error) {
	return mcp.MutationReservation{}, errors.New("no mutations in these tests")
}
func (fakeLedger) AcknowledgeReplay(context.Context, string, mcp.MutationRequest) error { return nil }
func (fakeLedger) StartMutation(context.Context, string) error                          { return nil }
func (fakeLedger) CompleteMutation(context.Context, string, json.RawMessage) error      { return nil }
func (fakeLedger) FailMutation(context.Context, string, error) error                    { return nil }
func (fakeLedger) MarkMutationUnknown(context.Context, string, error) error             { return nil }
func (fakeLedger) RecordRead(context.Context, mcp.ReadEvidence) error                   { return nil }

// claimed is the claimed execution of a submitted Turn request.
func (h *harness) claimed(request turnexecution.TurnRequest) coordinator.ClaimedTurn {
	participant := h.sessions.participant(request.SessionID)
	if participant == "" {
		h.t.Fatalf("the Session %s of request %s was not provisioned", request.SessionID, request.ID)
	}
	key := execution.Key{
		AssignmentID: participant, AgentSessionID: request.SessionID, AgentTurnID: "turn-" + request.ID,
		ExecutionEpoch: 1, RuntimeProfileName: "scripted", RuntimeProfileVersion: "1",
	}
	authority := execution.TurnAuthority{Key: key, ControlRevision: 1}
	return coordinator.ClaimedTurn{
		Request: request, Key: key, Ledger: fakeLedger{authority: authority}, Ports: fakePorts{authority: authority},
		Session: func(context.Context) (session.Record, error) {
			return session.Record{ID: request.SessionID, ParticipantID: participant}, nil
		},
	}
}

// launch binds, prepares, and launches a claimed Turn as the Launcher does
// and returns its hooks.
func (h *harness) launch(claimed coordinator.ClaimedTurn) (turnexecution.LaunchHooks, error) {
	h.t.Helper()
	application, err := h.coordinator.BindTurn(claimed)
	if err != nil {
		return nil, fmt.Errorf("BindTurn: %w", err)
	}
	if _, err := application.Prerequisites(context.Background(), func(string) {}); err != nil {
		return nil, fmt.Errorf("Prerequisites: %w", err)
	}
	intent, err := application.Launch(context.Background())
	if err != nil {
		return nil, fmt.Errorf("Launch: %w", err)
	}
	return intent.Hooks, nil
}

// C9: the Apps are the coordinator's only defense against its own events
// triggering when GitHub reports an App as a collaborator. The GitHub
// provider's New rejects a Config without them, and a binding is never applied while they do not
// resolve to complete logins. R4: a login of only whitespace names no App.
func TestTheOmnigrexAppsAreRequired(t *testing.T) {
	h := newHarness(t)
	config := h.config.Provider
	config.Apps = nil
	if _, err := githubprovider.New(config); err == nil {
		t.Error("githubprovider.New() accepted a configuration without Apps")
	}
	config = h.config.Provider
	config.Deliveries = nil
	if _, err := githubprovider.New(config); err == nil {
		t.Error("githubprovider.New() accepted a configuration without Deliveries")
	}
	unresolved := func(context.Context) ([]string, error) { return nil, errors.New("GitHub is unavailable") }
	for name, logins := range map[string]func(context.Context) ([]string, error){
		"no Apps": apps(), "blank App": apps(""), "whitespace App": apps(" \t"),
		"whitespace App beside the Apps": apps(developerBot, " ", reviewerBot), "unresolved Apps": unresolved,
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.permissions.grantEveryone = true
			config := h.config
			config.Provider.Apps = logins
			if err := h.recompose(config); err != nil {
				t.Fatalf("Compose() error = %v", err)
			}
			delivery := h.labelAsUser(h.maintainer, h.openIssue(), "omnigrex:workflow:x")
			claim := h.claim(delivery)
			if err := h.complete(claim, h.normalized(delivery), 1); err == nil || errors.Is(err, webhook.ErrPermanent) {
				t.Errorf("Complete() error = %v, want a retryable failure", err)
			}
			if requests := h.turns.submitted(); len(requests) != 0 {
				t.Errorf("submitted Turn requests = %+v, want none", requests)
			}
			if completed := h.deliveries.list(); len(completed) != 0 {
				t.Errorf("completed deliveries = %q, want none", completed)
			}
		})
	}
}

// apps resolves to logins.
func apps(logins ...string) func(context.Context) ([]string, error) {
	return func(context.Context) ([]string, error) { return slices.Clone(logins), nil }
}

// login resolves one Omnigrex App's bot login.
func login(name string) func(context.Context) (string, error) {
	return func(context.Context) (string, error) { return name, nil }
}

// T1, Q16: a binding label added by an Omnigrex App is ignored by the
// coordinator's own rule, even when GitHub would report the App with write
// permission. A human's binding label is the control: under the same
// permission answer it starts the Attempt.
func TestBindingByAnOmnigrexAppIsIgnoredWhateverItsPermission(t *testing.T) {
	for _, slug := range []string{scenario.DeveloperApp, scenario.ReviewerApp} {
		t.Run(slug, func(t *testing.T) {
			h := newHarness(t)
			h.permissions.grantEveryone = true
			issue := h.openIssue()
			delivery := h.labelAsApp(slug, issue, "omnigrex:workflow:x")
			claim := h.claim(delivery)
			before := len(h.omnigrexMutations())
			if err := h.complete(claim, h.normalized(delivery), 1); err != nil {
				t.Fatalf("Complete() error = %v", err)
			}
			if requests := h.turns.submitted(); len(requests) != 0 {
				t.Errorf("submitted Turn requests = %+v, want none", requests)
			}
			if h.sessions.count() != 0 {
				t.Error("an Agent Session was provisioned for an App's binding label")
			}
			if mutations := h.omnigrexMutations(); len(mutations) != before {
				t.Errorf("Omnigrex mutations after the App's label = %+v, want none", mutations[before:])
			}
			if got, want := h.deliveries.list(), []string{claim.DeliveryID + " " + claim.ClaimToken}; !slices.Equal(got, want) {
				t.Errorf("completed deliveries = %q, want %q", got, want)
			}

			// The control: a maintainer's label binds under the same answer.
			if err := h.github.RemoveLabel(h.maintainer, issue, "omnigrex:workflow:x"); err != nil {
				t.Fatal(err)
			}
			request := h.bind(issue)
			if turn, err := coordinator.DecodeTurn(request.Intent); err != nil || turn.Profile != "developer" || turn.Stage != "development" || turn.Workflow != "x" {
				t.Errorf("submitted Turn = %+v, %v, want the development Stage of Workflow x", turn, err)
			}
		})
	}
}

// R3, Q16: GitHub logins are case-insensitive, so a binding label whose
// sender is an Omnigrex App is ignored whatever the casing of the login the
// event reports, even when GitHub would report the App with write
// permission.
func TestBindingByAnOmnigrexAppIsIgnoredWhateverTheCasingOfItsLogin(t *testing.T) {
	for name, casing := range map[string]func(string) string{
		"upper case": strings.ToUpper,
		"title case": func(login string) string { return strings.ToUpper(login[:1]) + login[1:] },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.permissions.grantEveryone = true
			issue := h.openIssue()
			delivery := h.labelAsApp(scenario.DeveloperApp, issue, "omnigrex:workflow:x")
			event := h.normalized(delivery)
			if event.Sender == nil || event.Sender.Login != developerBot {
				t.Fatalf("sender = %+v, want %s", event.Sender, developerBot)
			}
			event.Sender.Login = casing(developerBot)
			if event.Sender.Login == developerBot {
				t.Fatalf("login %s keeps its casing", event.Sender.Login)
			}
			claim := h.claim(delivery)
			if err := h.complete(claim, event, 1); err != nil {
				t.Fatalf("Complete() error = %v", err)
			}
			if requests := h.turns.submitted(); len(requests) != 0 {
				t.Errorf("submitted Turn requests = %+v, want none", requests)
			}
			if h.sessions.count() != 0 {
				t.Error("an Agent Session was provisioned for an App's binding label")
			}
			if got, want := h.deliveries.list(), []string{claim.DeliveryID + " " + claim.ClaimToken}; !slices.Equal(got, want) {
				t.Errorf("completed deliveries = %q, want %q", got, want)
			}
		})
	}
}

// C1: a human below write permission binds nothing and the delivery
// completes; an event that is no binding completes with no effect.
func TestCompleteIgnoresWhatDoesNotBind(t *testing.T) {
	h := newHarness(t)
	issue := h.openIssue()
	reader := h.github.AddUser("rob", fakegithub.Read)
	readerLabel := h.labelAsUser(reader, issue, "omnigrex:workflow:x")
	runLabel := h.labelAsUser(h.maintainer, issue, "omnigrex:run")
	var want []string
	for _, delivery := range []fakegithub.Delivery{readerLabel, runLabel} {
		claim := h.claim(delivery)
		if err := h.complete(claim, h.normalized(delivery), 1); err != nil {
			t.Fatalf("Complete(%s) error = %v", delivery.ID, err)
		}
		want = append(want, claim.DeliveryID+" "+claim.ClaimToken)
	}
	if requests := h.turns.submitted(); len(requests) != 0 {
		t.Errorf("submitted Turn requests = %+v, want none", requests)
	}
	if mutations := h.omnigrexMutations(); len(mutations) != 0 {
		t.Errorf("Omnigrex mutations = %+v, want none", mutations)
	}
	if got := h.deliveries.list(); !slices.Equal(got, want) {
		t.Errorf("completed deliveries = %q, want %q", got, want)
	}
}

// C1: a binding event completes its delivery exactly once and starts the
// development Turn of the Workflow it names.
func TestCompleteBindsAndCompletesTheDelivery(t *testing.T) {
	h := newHarness(t)
	issue := h.openIssue()
	delivery := h.labelAsUser(h.maintainer, issue, "omnigrex:workflow:x")
	claim := h.claim(delivery)
	if err := h.complete(claim, h.normalized(delivery), 1); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if got, want := h.deliveries.list(), []string{claim.DeliveryID + " " + claim.ClaimToken}; !slices.Equal(got, want) {
		t.Errorf("completed deliveries = %q, want %q", got, want)
	}
	requests := h.turns.submitted()
	if len(requests) != 1 {
		t.Fatalf("submitted Turn requests = %+v, want one", requests)
	}
	turn, err := coordinator.DecodeTurn(requests[0].Intent)
	if err != nil {
		t.Fatal(err)
	}
	if turn.Workflow != "x" || turn.Stage != "development" || turn.Profile != "developer" || turn.Role != role.Developer ||
		turn.Attempt != 1 || turn.Number != 1 || turn.Issue.Number != int64(issue) || turn.RepositoryID != 9123 {
		t.Errorf("submitted Turn = %+v", turn)
	}
	if requests[0].Route != route || requests[0].SessionID == "" || h.sessions.participant(requests[0].SessionID) == "" {
		t.Errorf("Turn request = %+v, want the coordinator's route and a provisioned Session", requests[0])
	}
}

// C1: a failure retrying can fix leaves the delivery for the Processor to
// deliver again, and the retry binds.
func TestCompleteLeavesARetryableFailureToTheProcessor(t *testing.T) {
	h := newHarness(t)
	issue := h.openIssue()
	h.permissions.failPermission = 1
	delivery := h.labelAsUser(h.maintainer, issue, "omnigrex:workflow:x")
	claim := h.claim(delivery)
	event := h.normalized(delivery)
	payload, _ := json.Marshal(event)
	err := h.webhooks.Complete(context.Background(), claim, event, payload)
	if err == nil {
		err = h.applyPending()
	}
	if err == nil || errors.Is(err, webhook.ErrPermanent) {
		t.Fatalf("Complete() and ApplyPending() error = %v, want a retryable failure", err)
	}
	if requests := h.turns.submitted(); len(requests) != 0 {
		t.Errorf("submitted Turn requests = %+v, want none before the retry", requests)
	}
	// The Processor delivers the claim again unless the coordinator kept the
	// event pending; either way the binding applies once.
	if len(h.deliveries.list()) == 0 {
		claim.ClaimToken = "claim-retry"
		if err := h.complete(claim, event, 1); err != nil {
			t.Fatalf("retried Complete() error = %v", err)
		}
	} else if err := h.applyPending(); err != nil {
		t.Fatalf("retried ApplyPending() error = %v", err)
	}
	if requests := h.turns.submitted(); len(requests) != 1 {
		t.Errorf("submitted Turn requests after the retry = %+v, want one", requests)
	}
	if completed := h.deliveries.list(); len(completed) != 1 {
		t.Errorf("completed deliveries = %q, want one", completed)
	}
}

// C6: a binding event the coordinator can never apply fails permanently,
// without completing the delivery and without any effect.
func TestCompleteFailsAnIncompleteBindingPermanently(t *testing.T) {
	h := newHarness(t)
	issue := h.openIssue()
	delivery := h.labelAsUser(h.maintainer, issue, "omnigrex:workflow:x")
	complete := h.normalized(delivery)
	if complete.WorkflowBinding == nil {
		t.Fatalf("normalized event %+v has no Workflow binding", complete)
	}
	for name, mutate := range map[string]func(*webhook.NormalizedEvent){
		"no sender":            func(event *webhook.NormalizedEvent) { event.Sender = nil },
		"sender without ID":    func(event *webhook.NormalizedEvent) { event.Sender = &webhook.Actor{Login: "alice"} },
		"no Issue":             func(event *webhook.NormalizedEvent) { event.Issue = nil },
		"Issue without number": func(event *webhook.NormalizedEvent) { event.Issue = &webhook.Issue{ID: complete.Issue.ID} },
		"no repository":        func(event *webhook.NormalizedEvent) { event.Repository = webhook.Repository{} },
	} {
		event := complete
		mutate(&event)
		payload, _ := json.Marshal(event)
		err := h.webhooks.Complete(context.Background(), h.claim(delivery), event, payload)
		if err == nil {
			err = h.applyPending()
		}
		if !errors.Is(err, webhook.ErrPermanent) {
			t.Errorf("%s: error = %v, want a permanent failure", name, err)
		}
	}
	if completed := h.deliveries.list(); len(completed) != 0 {
		t.Errorf("completed deliveries = %q, want none", completed)
	}
	if requests := h.turns.submitted(); len(requests) != 0 {
		t.Errorf("submitted Turn requests = %+v, want none", requests)
	}
	if mutations := h.omnigrexMutations(); len(mutations) != 0 {
		t.Errorf("Omnigrex mutations = %+v, want none", mutations)
	}
}

// T3: the grant of a Turn request must still be exactly its Role's tools in
// the current Role Policy when the Turn launches; a grant that is narrower
// or wider fails closed in the launch prerequisites with
// ErrPrerequisiteConflict, which no infrastructure retry repeats (V7,
// decision 2), and registers nothing. The exact grant is the control.
func TestRegisterCapabilitiesFailsClosedOnAGrantThatIsNotTheRolePolicy(t *testing.T) {
	h := newHarness(t)
	request := h.bind(h.openIssue())
	policy, _ := h.policies.Lookup(role.Developer)
	if !slices.Equal(slices.Sorted(slices.Values(request.Capabilities)), slices.Sorted(slices.Values(policy.MCPTools))) {
		t.Fatalf("submitted grant %q is not the Developer Role Policy %q", request.Capabilities, policy.MCPTools)
	}
	reviewer, _ := h.policies.Lookup(role.Reviewer)
	wider := slices.DeleteFunc(slices.Clone(reviewer.MCPTools), func(tool string) bool { return slices.Contains(policy.MCPTools, tool) })
	if len(wider) == 0 {
		t.Fatal("the Reviewer Role Policy has no tool the Developer's lacks")
	}
	for name, grant := range map[string][]string{
		"narrower": slices.DeleteFunc(slices.Clone(request.Capabilities), func(tool string) bool { return tool == completestage.ToolName }),
		"wider":    append(slices.Clone(request.Capabilities), wider[0]),
	} {
		t.Run(name, func(t *testing.T) {
			tampered := request
			tampered.Capabilities = grant
			if _, err := h.launch(h.claimed(tampered)); !errors.Is(err, turnexecution.ErrPrerequisiteConflict) {
				t.Errorf("launch error = %v, want ErrPrerequisiteConflict", err)
			}
			// The conflict registers nothing, even when a launcher went on
			// to the Launch and the registration after it (V7 r3 T7).
			application, err := h.coordinator.BindTurn(h.claimed(tampered))
			if err != nil {
				t.Fatalf("BindTurn error = %v", err)
			}
			if _, err := application.Prerequisites(context.Background(), func(string) {}); !errors.Is(err, turnexecution.ErrPrerequisiteConflict) {
				t.Fatalf("Prerequisites error = %v, want ErrPrerequisiteConflict", err)
			}
			intent, err := application.Launch(context.Background())
			if err != nil {
				t.Fatalf("Launch error = %v", err)
			}
			registration, err := intent.Hooks.RegisterCapabilities(time.Now().Add(time.Hour))
			if !errors.Is(err, turnexecution.ErrRuntimeBinding) {
				t.Errorf("RegisterCapabilities() after the prerequisite conflict error = %v, want ErrRuntimeBinding", err)
			}
			if h.gateway.Revoke(registration.Registration) {
				t.Error("RegisterCapabilities() registered a grant that is not the Role Policy")
			}
		})
	}
	hooks, err := h.launch(h.claimed(request))
	if err != nil {
		t.Fatalf("launch error = %v", err)
	}
	registration, err := hooks.RegisterCapabilities(time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("RegisterCapabilities() of the exact grant error = %v", err)
	}
	if !h.gateway.Revoke(registration.Registration) {
		t.Error("RegisterCapabilities() of the exact grant registered nothing")
	}
	if !slices.Equal(slices.Sorted(slices.Values(registration.Grant)), slices.Sorted(slices.Values(policy.MCPTools))) {
		t.Errorf("registered grant = %q, want the Role Policy %q", registration.Grant, policy.MCPTools)
	}
}

// T5, Q8 and Q19: the Turn launches with the Agent Profile of the commit its
// Attempt's Definition was loaded from, whatever the default branch holds
// at launch, where the Profile now has other instructions.
func TestLaunchUsesTheAgentProfileOfTheAttemptsSourceCommit(t *testing.T) {
	h := newHarness(t)
	source := h.github.DefaultBranchHead()
	request := h.bind(h.openIssue())
	changed := strings.Replace(developerProfile, "Act as the Developer", "Act as someone else", 1)
	head, err := h.github.CommitDefaultBranch(h.maintainer, map[string]string{".omnigrex/team/developer.md": changed})
	if err != nil {
		t.Fatal(err)
	}
	if head == source {
		t.Fatal("the default branch did not move")
	}
	hooks, err := h.launch(h.claimed(request))
	if err != nil {
		t.Fatalf("launch with the source commit's Profile error = %v", err)
	}
	inputs, err := hooks.Materialize(context.Background(), turnexecution.LaunchMaterialization{Grant: request.Capabilities})
	if err != nil {
		t.Fatalf("Materialize() error = %v", err)
	}
	if !strings.Contains(inputs.Instructions, "Act as the Developer of the scenario repository.") || strings.Contains(inputs.Instructions, "Act as someone else") {
		t.Errorf("launch instructions do not hold the source commit's Profile:\n%s", inputs.Instructions)
	}
}

var _ repository.Repositories = repositorymemory.New()

// The step budget of a Turn is its Agent Profile's max_steps, or the
// operator's fallback when the Profile omits it. It is resolved when the
// Turn is requested and fixed in the request, so the Turn launches with it.
func TestTheStepBudgetIsTheProfilesOrTheOperatorFallback(t *testing.T) {
	fallback, err := stepbudget.Parse("7")
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		profile string
		want    string
	}{
		"the Profile omits max_steps": {profile: developerProfile, want: "7"},
		"the Profile sets max_steps":  {profile: strings.Replace(developerProfile, "model: scripted/agent\n", "model: scripted/agent\nmax_steps: 3\n", 1), want: "3"},
		"the Profile is unlimited":    {profile: strings.Replace(developerProfile, "model: scripted/agent\n", "model: scripted/agent\nmax_steps: unlimited\n", 1), want: "unlimited"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			if tc.profile != developerProfile {
				if _, err := h.github.CommitDefaultBranch(h.maintainer, map[string]string{".omnigrex/team/developer.md": tc.profile}); err != nil {
					t.Fatal(err)
				}
			}
			config := h.config
			config.Core.StepBudget = fallback
			if err = h.recompose(config); err != nil {
				t.Fatal(err)
			}
			request := h.bind(h.openIssue())
			turn, err := coordinator.DecodeTurn(request.Intent)
			if err != nil || turn.StepBudget.String() != tc.want {
				t.Fatalf("requested step budget = %s, %v, want %s", turn.StepBudget, err, tc.want)
			}
			application, err := h.coordinator.BindTurn(h.claimed(request))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := application.Prerequisites(context.Background(), func(string) {}); err != nil {
				t.Fatal(err)
			}
			intent, err := application.Launch(context.Background())
			if err != nil {
				t.Fatalf("Launch() error = %v", err)
			}
			var configuration turnconfig.Configuration
			if err := json.Unmarshal(intent.TurnConfiguration, &configuration); err != nil || configuration.StepBudget == nil || configuration.StepBudget.String() != tc.want {
				t.Errorf("launched Turn configuration = %s, %v, want the step budget %s", intent.TurnConfiguration, err, tc.want)
			}
		})
	}
}

// A Turn launches with the repository Turn configuration of its Attempt's
// commit, as its Agent Profile does, under the operator's path environment
// allowlist; a later default-branch change does not reach the Attempt.
func TestTheTurnLaunchesWithTheTurnConfigurationOfItsAttempt(t *testing.T) {
	const attempted = `version: 1
environment-paths:
  directories:
    build-tmp:
      lifecycle: turn
    go-build-cache:
      lifecycle: assignment
  environment:
    - name: TMPDIR
      directory: build-tmp
    - name: GOCACHE
      directory: go-build-cache
`
	const later = `version: 1
environment-paths:
  directories:
    build-tmp:
      lifecycle: turn
  environment:
    - name: TMPDIR
      directory: build-tmp
`
	h := newHarness(t)
	if _, err := h.github.CommitDefaultBranch(h.maintainer, map[string]string{turnconfig.Path: attempted}); err != nil {
		t.Fatal(err)
	}
	config := h.config
	config.Core.PathEnvironmentAllowlist = []string{"TMPDIR", "GOCACHE"}
	var err error
	if err = h.recompose(config); err != nil {
		t.Fatal(err)
	}
	request := h.bind(h.openIssue())
	if _, err := h.github.CommitDefaultBranch(h.maintainer, map[string]string{turnconfig.Path: later}); err != nil {
		t.Fatal(err)
	}
	application, err := h.coordinator.BindTurn(h.claimed(request))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := application.Prerequisites(context.Background(), func(string) {}); err != nil {
		t.Fatal(err)
	}
	intent, err := application.Launch(context.Background())
	if err != nil {
		t.Fatalf("Launch() error = %v", err)
	}
	var configuration turnconfig.Configuration
	if err := json.Unmarshal(intent.TurnConfiguration, &configuration); err != nil {
		t.Fatal(err)
	}
	wantDirectories := map[string]turnconfig.Lifecycle{"build-tmp": turnconfig.Turn, "go-build-cache": turnconfig.Assignment}
	wantEnvironment := map[string]string{"TMPDIR": "build-tmp", "GOCACHE": "go-build-cache"}
	if !maps.Equal(configuration.Directories, wantDirectories) || !maps.Equal(configuration.Environment, wantEnvironment) || configuration.StepBudget == nil {
		t.Fatalf("launched Turn configuration = %s, want the Attempt commit's directories %v and environment %v with the step budget", intent.TurnConfiguration, wantDirectories, wantEnvironment)
	}
}
