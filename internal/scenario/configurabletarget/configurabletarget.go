// Package configurabletarget plugs the configurable Workflow coordinator
// (internal/coordinator) into the phase-two scenario driver. It is test
// support and never imported by production code.
//
// MemoryObserved composes the coordinator with the memory repositories
// (internal/coordinator/repository/memory) behind internal/scenario/memorytarget:
// the real webhook Handler, the real generic MCP gateway with the GitHub
// group, the generic complete_stage tool, and the clarification group, and
// the turnexecution memory bindings. The coordinator is composed with the
// GitHub provider (Compose), as cmd/omnigrex composes them (F2e-2, plan
// section 3.14): the provider's webhook intake is the webhook.Coordinator of
// the real webhook Processor, which claims the memory target's deliveries
// from an in-memory inbox (intake.go) and admits human answers on the Issue
// through the real webhook.IssueCollaboration into the Work Item
// collaboration. The provider decodes the events into the core's neutral
// triggers, and the core acts on GitHub only through the provider. Its
// Omnigrex Apps are scenario.DeveloperApp and scenario.ReviewerApp.
//
// NewAdapter composes the same coordinator over the ports of any execution
// platform, so the PostgreSQL target (internal/scenario/postgrestarget) runs
// the same scenarios on the production bindings (V1 PostgreSQL part).
package configurabletarget

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/completestage"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/github/webhook"
	"github.com/jozala/omnigrex/internal/gitremote"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/memorytarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/turnexecution/memory"
)

// route is the coordinator's result route on the memory platform.
const route = coordinator.ResultRoute

// Policies is the current Role Policy of V1's coordinator: the built-in
// one, which grants every Role complete_stage. Its error is always nil: the
// built-in catalog is valid by construction.
func Policies() (role.PolicyCatalog, error) {
	return role.BuiltinPolicyCatalog(), nil
}

// Capabilities composes the coordinator's tools over the GitHub capability
// provider of a target: complete_stage and the clarification group
// (githubprovider.Tools).
func Capabilities(github *mcpgithub.Provider) ([]mcp.Capability, error) {
	return githubprovider.Tools(github)
}

// MemoryObserved returns the memory target of the configurable coordinator
// over repositories, which one Run uses alone, recording its webhook intake
// in observed.
func MemoryObserved(repositories repository.Repositories, observed *Intake) scenario.TargetFactory {
	catalog, err := Policies()
	if err != nil {
		return func(scenario.Environment) (scenario.Target, error) { return nil, err }
	}
	return memorytarget.New(memorytarget.Config{
		Routes:       []turnexecution.ResultRoute{route},
		Policies:     catalog,
		Capabilities: Capabilities,
		Coordinator: func(ports memorytarget.Ports) (memorytarget.Coordinator, error) {
			return newTarget(ports, repositories, observed)
		},
	})
}

// Inbox is the webhook inbox of a target: the real webhook Processor claims
// its deliveries, and the GitHub provider's intake completes the deliveries
// whose events the core accepted.
type Inbox interface {
	webhook.Inbox
	githubprovider.Deliveries
}

// Composition is the configurable coordinator composed with the GitHub
// provider, as cmd/omnigrex composes them (F2e-2, plan section 3.14): the
// provider's configuration, which holds GitHub, the Apps' credentials, their
// bot logins, and the webhook deliveries, and the core's, whose Provider
// Compose sets. It is the one switch of every harness that composes the
// coordinator.
type Composition struct {
	Provider githubprovider.Config
	Core     coordinator.Config
	// WrapProvider, if set, wraps the provider that the core acts through,
	// such as a spy of its action requests and projections.
	WrapProvider func(integration.Provider) integration.Provider
	// WrapCore, if set, wraps the core that the provider's intake delivers
	// its triggers to, such as a spy of the triggers.
	WrapCore func(integration.Core) integration.Core
}

// Webhooks is the GitHub provider's webhook intake: the webhook Processor's
// coordinator, which also decides the trigger commands of the Issue
// collaboration.
type Webhooks interface {
	webhook.Coordinator
	webhook.TriggerCommands
	webhook.Conversation
}

// Composed is a composed coordinator: the core, and the provider's webhook
// intake bound to it.
type Composed struct {
	Coordinator *coordinator.Coordinator
	Webhooks    Webhooks
}

// Compose composes the coordinator with the GitHub provider as cmd/omnigrex
// does: githubprovider.New over the provider's configuration, coordinator.New
// over the core's with that provider, and the provider's intake bound to
// the core. The core and the provider meet only through the neutral
// contracts of internal/coordinator/integration (plan section 3.14).
func Compose(composition Composition) (Composed, error) {
	provider, err := githubprovider.New(composition.Provider)
	if err != nil {
		return Composed{}, err
	}
	var acting integration.Provider = provider
	if composition.WrapProvider != nil {
		acting = composition.WrapProvider(acting)
	}
	core := composition.Core
	core.Provider = acting
	built, err := coordinator.New(core)
	if err != nil {
		return Composed{}, err
	}
	var receiving integration.Core = built
	if composition.WrapCore != nil {
		receiving = composition.WrapCore(receiving)
	}
	return Composed{Coordinator: built, Webhooks: provider.Intake(receiving)}, nil
}

// Installed lists the repositories that the Developer App is installed on
// (githubprovider.Config.Installed).
type Installed = func(ctx context.Context) (githubapi.InstalledRepositories, error)

// ProviderConfig is the GitHub provider's configuration of a target: the
// GitHub API client, the installation credentials that credential mints for
// the Developer App, the repositories that installed lists as those of that App,
// the Apps' bot logins, and the deliveries the intake completes.
func ProviderConfig(github githubprovider.GitHub, credential func(ctx context.Context, app string, repositoryID int64) (string, error), installed Installed, deliveries githubprovider.Deliveries) githubprovider.Config {
	// The fake GitHub's Git remote base, below which its pages are, too; a
	// scenario's checkouts never fetch from it.
	remote, err := gitremote.ParseBaseURL("https://github.com")
	if err != nil {
		panic(err)
	}
	return githubprovider.Config{
		GitHub: github,
		Credential: func(ctx context.Context, _, _ string, repositoryID int64) (string, error) {
			return credential(ctx, scenario.DeveloperApp, repositoryID)
		},
		Installed: installed,
		Apps: func(context.Context) ([]string, error) {
			return []string{scenario.DeveloperApp + "[bot]", scenario.ReviewerApp + "[bot]"}, nil
		},
		DeveloperLogin: func(context.Context) (string, error) { return scenario.DeveloperApp + "[bot]", nil },
		Deliveries:     deliveries,
		RemoteBase:     remote,
	}
}

// Platform is everything the configurable coordinator of a target acts
// through: its repositories, the target's webhook inbox, and the execution
// platform's ports.
type Platform struct {
	Repositories repository.Repositories
	Inbox        Inbox
	Sessions     coordinator.Sessions
	// Retention is the platform's Participant retention, or nil when it
	// retains none.
	Retention coordinator.Retention
	Turns     turnexecution.TurnRequests
	Results   turnexecution.ResultDeliveries
	// Exhaustions are the platform's exhaustion notices, or nil when it
	// records none.
	Exhaustions turnexecution.Exhaustions
	Route       turnexecution.ResultRoute
	Gateway     *mcp.Gateway
	// GitHub is the API client of the fake GitHub.
	GitHub *githubapi.APIClient
	// Credential mints an installation token of the App slug for the
	// repository with repositoryID.
	Credential func(ctx context.Context, app string, repositoryID int64) (string, error)
	Installed  Installed
	Now        func() time.Time
	// Deployment is the Run's deployment configuration, which the
	// coordinator is configured with as cmd/omnigrex configures it.
	Deployment scenario.Deployment
	// ProviderCredential is the model provider credential bundle of the
	// platform's Turns, which the coordinator leaves out of agent text as
	// cmd/omnigrex does (LL3).
	ProviderCredential json.RawMessage
}

// participantRetention is the targets' retention duration of an ended Work
// Item's Participants: the deployment default.
const participantRetention = 30 * 24 * time.Hour

// Adapter is the configurable coordinator as a scenario target composes it:
// the coordinator, the GitHub provider's webhook intake, the real webhook
// Processor over the target's inbox, the description of accepted Turn
// requests, and the intent binding. Intake.Restart starts the first three again.
type Adapter struct {
	// platform, inbox, and observed are what NewAdapter was given, which a
	// Restart composes again.
	platform Platform
	inbox    Inbox
	observed *Intake
	// running is the composition that runs now, which a Restart replaces.
	running   atomic.Pointer[process]
	workItems repository.WorkItems
	// conversation holds the Reviews that Intake.SubmitReview returns.
	conversation repository.Conversation

	mutex      sync.Mutex
	operations int
	// last is the latest call bound, which Retry sends again.
	last scriptedagent.ToolCall
}

// NewAdapter composes the configurable coordinator over platform with the
// current Role Policy (Policies), recording the deliveries that the
// Processor fails permanently, and the coordinator's log, in observed.
func NewAdapter(platform Platform, observed *Intake) (*Adapter, error) {
	if observed == nil {
		return nil, errors.New("configurabletarget: an observed Intake is required")
	}
	adapter := &Adapter{
		platform: platform, inbox: &observingInbox{Inbox: platform.Inbox, observed: observed, claims: map[string]webhook.Claim{}}, observed: observed,
		workItems: platform.Repositories.WorkItems, conversation: platform.Repositories.Conversation,
	}
	if err := adapter.start(platform.Deployment); err != nil {
		return nil, err
	}
	observed.mutex.Lock()
	defer observed.mutex.Unlock()
	observed.adapter = adapter
	return adapter, nil
}

// process is one process of the deployment: the composed coordinator with the
// GitHub provider, and the webhook Processor over them.
type process struct {
	Composed
	processor *webhook.Processor
}

// start composes the coordinator over the platform with deployment, and runs it
// instead of the one that ran before, if any. Nothing of that one survives but
// what the platform stores.
func (adapter *Adapter) start(deployment scenario.Deployment) error {
	platform := adapter.platform
	catalog, err := Policies()
	if err != nil {
		return err
	}
	provider := ProviderConfig(platform.GitHub, platform.Credential, platform.Installed, adapter.inbox)
	provider.UIAddress = deployment.UIAddress
	composition := Composition{
		Provider: provider,
		Core: coordinator.Config{
			Repositories: platform.Repositories, Policies: catalog, Roles: role.BuiltinCatalog(),
			Sessions:  platform.Sessions,
			Retention: platform.Retention,
			Turns:     platform.Turns, Results: platform.Results, Exhaustions: platform.Exhaustions, Route: platform.Route, Gateway: platform.Gateway,
			Now:                      platform.Now,
			InfrastructureRetryLimit: deployment.InfrastructureRetryLimit,
			ParticipantRetention:     participantRetention,
			Redact:                   turnexecution.AgentTextRedactor(platform.ProviderCredential, nil),
			Logger:                   adapter.observed.logger(),
		},
	}
	setGitHubCollaboration(&composition, !deployment.GitHubCollaborationOff)
	composed, err := Compose(composition)
	if err != nil {
		return err
	}
	processor, err := webhook.NewProcessor(adapter.inbox, webhook.ProcessorConfig{
		Coordinator: composed.Webhooks, Collaboration: collaborationOf(platform, composed.Webhooks),
		ClaimOwner:    "scenario-webhook-processor",
		LeaseDuration: 10 * time.Minute, IdlePollInterval: time.Second, RetryDelay: time.Second,
	})
	if err != nil {
		return err
	}
	adapter.running.Store(&process{Composed: composed, processor: processor})
	// cmd/omnigrex lists them again later, too, which the scenarios that miss an
	// event do with a restart.
	if err := composed.Coordinator.FindRepositories(context.Background()); err != nil {
		adapter.observed.logger().Warn("find the installed repositories", "error", err)
	}
	return nil
}

// Collaboration is the human answer intake of a target: the real
// webhook.IssueCollaboration over the Work Item collaboration of store, which
// checks the answering actor's permission and publishes each receipt with the
// Developer App's credential that credential mints.
func Collaboration(store webhook.CollaborationStore, github *githubapi.APIClient, credential func(ctx context.Context, app string, repositoryID int64) (string, error)) *webhook.IssueCollaboration {
	return &webhook.IssueCollaboration{Store: store, API: github, Credentials: developerCredentials(credential)}
}

// collaborationOf is the target's Collaboration with the trigger command
// subscriptions that the provider's intake reads from the core.
func collaborationOf(platform Platform, webhooks Webhooks) *webhook.IssueCollaboration {
	collaboration := Collaboration(platform.Repositories.Collaboration, platform.GitHub, platform.Credential)
	collaboration.Triggers, collaboration.Conversation = webhooks, webhooks
	return collaboration
}

// developerCredentials mints the Developer App's credential of every
// repository.
type developerCredentials func(ctx context.Context, app string, repositoryID int64) (string, error)

func (credential developerCredentials) RepositoryCredential(ctx context.Context, _, _ string, repositoryID int64) (string, error) {
	return credential(ctx, scenario.DeveloperApp, repositoryID)
}

// Coordinator is the composed coordinator.
func (adapter *Adapter) Coordinator() *coordinator.Coordinator {
	return adapter.running.Load().Coordinator
}

// AgentEvents gives what a target observes of its Turns to the coordinator that
// runs at that moment, as cmd/omnigrex gives it to its own.
func (adapter *Adapter) AgentEvents() agentevent.Sink { return agentEvents{adapter} }

type agentEvents struct{ adapter *Adapter }

func (events agentEvents) Emit(ctx context.Context, event agentevent.AgentEvent) error {
	return events.adapter.Coordinator().AgentEvents().Emit(ctx, event)
}

// Webhooks is the composed GitHub provider's webhook intake.
func (adapter *Adapter) Webhooks() Webhooks { return adapter.running.Load().Webhooks }

// BindTurn binds the trusted hooks of a claimed Turn.
func (adapter *Adapter) BindTurn(claimed coordinator.ClaimedTurn) (turnexecution.TurnApplication, error) {
	return adapter.Coordinator().BindTurn(claimed)
}

// Workers are the webhook Processor and the coordinator's workers, as
// cmd/omnigrex runs them, but the mirroring, for which nothing waits, does all
// that is due before the effects go on (Mirrored). Each works for the process
// that runs at that moment (Intake.Restart).
func (adapter *Adapter) Workers() []scenario.Worker {
	core := func(work func(*coordinator.Coordinator, context.Context) (bool, error)) scenario.WorkerFunc {
		return func(ctx context.Context) (bool, error) { return work(adapter.Coordinator(), ctx) }
	}
	return []scenario.Worker{
		scenario.WorkerFunc(func(ctx context.Context) (bool, error) { return adapter.running.Load().processor.ProcessNext(ctx) }),
		core((*coordinator.Coordinator).ConsumeResult), Mirrored(core((*coordinator.Coordinator).Mirror)),
		core((*coordinator.Coordinator).ProcessEffects), core((*coordinator.Coordinator).ReportExhaustions),
	}
}

// Mirrored is the mirroring as a worker that does all that is due, so that the
// Issue of a Work Item that a Workflow started has its number before the first
// Turn of the Work Item, whose admission names it.
func Mirrored(mirror func(context.Context) (bool, error)) scenario.Worker {
	return scenario.WorkerFunc(func(ctx context.Context) (bool, error) {
		for tries := 0; ; tries++ {
			if handled, err := mirror(ctx); err != nil || !handled || tries == 100 {
				return tries != 0, err
			}
		}
	})
}

// target adapts the coordinator to the memory target's coordinator seam.
type target struct {
	*Adapter
	intake *intake
}

func newTarget(ports memorytarget.Ports, repositories repository.Repositories, observed *Intake) (*target, error) {
	deliveries := &intake{now: ports.Now, claims: map[string]webhook.Claim{}}
	adapter, err := NewAdapter(Platform{
		Repositories: repositories, Inbox: deliveries,
		Sessions: &sessions{ports: ports, provisioned: map[string]string{}},
		Turns:    ports.Turns, Results: ports.Results, Exhaustions: ports.Exhaustions, Route: route, Gateway: ports.Gateway,
		GitHub: ports.GitHub, Credential: ports.Credential, Installed: ports.Installed, Now: ports.Now,
		Deployment: ports.Deployment, ProviderCredential: ports.ProviderCredential,
	}, observed)
	if err != nil {
		return nil, err
	}
	return &target{Adapter: adapter, intake: deliveries}, nil
}

// HandleDelivery queues a delivery of the memory target for the webhook
// Processor.
func (target *target) HandleDelivery(_ context.Context, delivery webhook.Delivery) error {
	target.intake.add(delivery)
	return nil
}

func (target *target) Bind(claimed memory.Execution) (turnexecution.TurnApplication, error) {
	return target.BindTurn(coordinator.ClaimedTurn{
		Request: claimed.Request, Key: claimed.Key, Runtime: claimed.Runtime, Ledger: claimed.Ledger, Ports: claimed.Ports, Session: claimed.Session,
	})
}

// Admission describes an accepted Turn request: the Stage's Agent Profile
// and its Role, with the Profile content hash the request records as
// profile_sha256, the Stage, and the Stage's inputs in their Definition order:
// the Issue, the Change Proposal at the head the Turn works on, the
// triggering event with its source Stage and revision, the triggering
// review, and the triggering command's comment, except the Change Proposal
// of a resumed Turn that works on none and an optional input that the
// trigger did not supply; a literal input is the Definition's text, which
// references nothing. A Turn resumed on a new Participant identity then
// receives the Change Proposal and the Human Handoff record; then the
// answers that a continued Turn's request delivers, by the answering Issue
// comment, if any.
func (adapter *Adapter) Admission(request turnexecution.TurnRequest) (scenario.Admission, error) {
	turn, err := coordinator.DecodeTurn(request.Intent)
	if err != nil {
		return scenario.Admission{}, err
	}
	admission := scenario.Admission{Profile: turn.Profile, Role: string(turn.Role), Stage: turn.Stage}
	// The Profile provenance the Turn request records (LL7).
	var provenance struct {
		ProfileSHA256 string `json:"profile_sha256"`
	}
	if err := json.Unmarshal(request.Intent, &provenance); err != nil {
		return scenario.Admission{}, err
	}
	admission.ProfileSHA256 = provenance.ProfileSHA256
	trigger, err := integration.DecodeTriggerInput(turn.TriggerInput)
	if err != nil {
		return scenario.Admission{}, err
	}
	// The Change Proposal's Pull Request, from the GitHub provider's
	// reference that the Turn intent carries.
	var pullRequest githubprovider.PullRequest
	if turn.ChangeProposal != nil {
		if pullRequest, err = githubprovider.DecodePullRequest(turn.ChangeProposal.Reference); err != nil {
			return scenario.Admission{}, err
		}
	}
	// Each input adds the reference that the Turn carries for it, and
	// nothing when the Turn carries none, so an admission shows a Turn
	// that lost an input without it. A literal is text, not a reference.
	takesChangeProposal := false
	for _, input := range turn.Inputs {
		switch input.Source {
		case definition.InputWorkItem:
			admission.Inputs = append(admission.Inputs, scenario.IssueInput(int(turn.Issue.Number)))
		case definition.InputChangeProposal:
			takesChangeProposal = true
			if turn.ChangeProposal != nil {
				admission.Inputs = append(admission.Inputs, scenario.PullRequestInput(int(pullRequest.Number), turn.ChangeProposal.Head))
			}
		case definition.InputEvent:
			if turn.Event != nil {
				admission.Inputs = append(admission.Inputs, scenario.EventInput(turn.Event.Name, turn.Event.SourceStage, turn.Event.Revision))
			}
		case definition.InputReview:
			if trigger.Review != "" {
				// A Review that a person gave in Omnigrex has no GitHub ID.
				id, _ := strconv.ParseInt(strings.TrimPrefix(trigger.Review, "github-review-"), 10, 64)
				admission.Inputs = append(admission.Inputs, scenario.ReviewInput(id))
			}
		case definition.InputComment:
			if trigger.Command != nil {
				admission.Inputs = append(admission.Inputs, scenario.CommentInput(trigger.Command.Comment))
			}
		case definition.InputLiteral:
		default:
			return scenario.Admission{}, fmt.Errorf("the Turn request has the input source %s, which the harness does not know", input.Source)
		}
	}
	// A Turn resumed on a new Participant identity receives the Change
	// Proposal and the Human Handoff record of the interrupted Attempt
	// (decision 8 of the V5 tests); one on its earlier Participant
	// receives the Human Handoff in its prompt, with what Users wrote
	// since (LL5), but no further reference.
	if turn.Handoff != nil && turn.Handoff.NewSession {
		if turn.ChangeProposal != nil && !takesChangeProposal {
			admission.Inputs = append(admission.Inputs, scenario.PullRequestInput(int(pullRequest.Number), turn.ChangeProposal.Head))
		}
		admission.Inputs = append(admission.Inputs, scenario.HandoffInput(turn.Handoff.Attempt))
	}
	for _, answer := range turn.Answers {
		if answer.Source == "" {
			return scenario.Admission{}, fmt.Errorf("the answer %s has no source", answer.Reference)
		}
		// An answer through the core has a source that is no comment, which
		// the admission shows as the comment 0 (M8 S4).
		comment, err := strconv.ParseInt(answer.Source, 10, 64)
		if err != nil {
			comment = 0
		}
		admission.Inputs = append(admission.Inputs, scenario.AnswerInput(comment))
	}
	return admission, nil
}

// reviewEvents are the native review events of the portable review
// verdicts, which a Finish submits before it declares the verdict.
var reviewEvents = map[string]string{baseline.OutcomeApproved: "APPROVE", baseline.OutcomeChangesRequested: "REQUEST_CHANGES"}

// askingOutcomes are the waiting outcomes that Finish asks a question for:
// the portable needs_input, and asks, the needs_human_input outcome of the
// M7 slice Workflows (M7-Q63). Any other outcome of that kind declares
// without asking, which the coordinator refuses.
var askingOutcomes = map[string]bool{baseline.OutcomeNeedsInput: true, "asks": true}

// AsksOnFinish reports whether Finish with outcome asks its summary as a
// question before it declares (askingOutcomes), so a scenario that declares
// another needs_human_input outcome asks with Ask first.
func AsksOnFinish(outcome string) bool { return askingOutcomes[outcome] }

// Intents binds the portable intents to the coordinator's tools, each call
// with a fresh operation id. Finish with an asking outcome (askingOutcomes)
// asks its summary as the one question of a clarification round before it
// declares; Ask asks its one question without declaring;
// AssessInput assesses every human input that the Turn's prompt delivers and
// resolves the questions of the rounds they answer, unless it assesses them
// as uncertain.
func (adapter *Adapter) Intents() scriptedagent.Binding {
	return func(turn scriptedagent.Turn, intent scriptedagent.Intent) ([]scriptedagent.ToolCall, error) {
		switch intent.Kind {
		case scriptedagent.KindComment:
			return []scriptedagent.ToolCall{adapter.call(mcp.ToolPostMessage, map[string]any{"body": intent.Body})}, nil
		case scriptedagent.KindOpenChangeProposal:
			return []scriptedagent.ToolCall{
				adapter.call(mcp.ToolPublishChanges, map[string]any{"message": intent.Title}),
				adapter.call(mcp.ToolOpenPR, map[string]any{"title": intent.Title, "body": intent.Body}),
			}, nil
		case scriptedagent.KindPublishChanges:
			return []scriptedagent.ToolCall{adapter.call(mcp.ToolPublishChanges, map[string]any{"message": intent.Body})}, nil
		case scriptedagent.KindFinish:
			arguments := map[string]any{"outcome": intent.Outcome, "summary": intent.Summary}
			if intent.Output != "" {
				arguments["output"] = intent.Output
			}
			declare := adapter.call(completestage.ToolName, arguments)
			if event, verdict := reviewEvents[intent.Outcome]; verdict {
				return []scriptedagent.ToolCall{adapter.call(mcp.ToolSubmitReview, map[string]any{"event": event, "body": intent.Summary}), declare}, nil
			}
			if askingOutcomes[intent.Outcome] {
				questions := []any{map[string]any{"id": "question-1", "body": intent.Summary}}
				return []scriptedagent.ToolCall{adapter.call(mcp.ToolRequestClarification, map[string]any{"questions": questions}), declare}, nil
			}
			return []scriptedagent.ToolCall{declare}, nil
		case scriptedagent.KindAsk:
			questions := []any{}
			if intent.Question != "" {
				questions = append(questions, map[string]any{"id": intent.Question, "body": intent.Body})
			}
			return []scriptedagent.ToolCall{adapter.call(mcp.ToolRequestClarification, map[string]any{"questions": questions})}, nil
		case scriptedagent.KindAssessInput:
			return adapter.assess(turn.Prompt, intent.Body, intent.Disposition)
		case scriptedagent.KindReview:
			event, verdict := reviewEvents[intent.Outcome]
			if !verdict {
				return nil, fmt.Errorf("no review verdict for outcome %q", intent.Outcome)
			}
			return []scriptedagent.ToolCall{adapter.call(mcp.ToolSubmitReview, map[string]any{"event": event, "body": intent.Body})}, nil
		case scriptedagent.KindRetry:
			adapter.mutex.Lock()
			defer adapter.mutex.Unlock()
			if adapter.last.Name == "" {
				return nil, errors.New("no previous call to retry")
			}
			return []scriptedagent.ToolCall{adapter.last}, nil
		case scriptedagent.KindRead:
			call := scriptedagent.ToolCall{Name: intent.Tool, Arguments: maps.Clone(intent.Arguments)}
			adapter.mutex.Lock()
			adapter.last = call
			adapter.mutex.Unlock()
			return []scriptedagent.ToolCall{call}, nil
		case scriptedagent.KindInvoke:
			return []scriptedagent.ToolCall{adapter.invoke(intent.Tool, intent.Arguments)}, nil
		case scriptedagent.KindDeclare:
			return []scriptedagent.ToolCall{adapter.call(completestage.ToolName, map[string]any{"outcome": intent.Outcome, "summary": intent.Summary})}, nil
		default:
			return nil, fmt.Errorf("the configurable coordinator binds no %s intent", intent.Kind)
		}
	}
}

// deliveredInput is one human input line of a Turn's prompt: the input's
// ID, and the ID and quoted questions of the round it answers, if it answers
// one, such as an answer and unlike a steering message. An amendment has the ID
// of its round, if it has one, and no questions.
var (
	deliveredInput  = regexp.MustCompile(`(?m)^- Human input \S+ \(id (\S+)\)(?: answers round \S+ \(id (\S+), questions (".+")\)| amends \S+(?: of round \S+ \(id (\S+)\))?)?\.$`)
	quotedQuestions = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
)

// assess binds AssessInput: one assess_human_input of every human input the
// prompt delivers, each with disposition (changed when "") and explanation,
// and, unless the disposition is uncertain, one resolve_clarification of each
// answered round, whose every question the round's answers and their
// amendments resolve.
func (adapter *Adapter) assess(prompt, explanation, disposition string) ([]scriptedagent.ToolCall, error) {
	matches := deliveredInput.FindAllStringSubmatch(prompt, -1)
	if len(matches) == 0 {
		return nil, errors.New("the Turn's prompt delivers no human input to assess")
	}
	resolve := disposition != "uncertain" && disposition != scriptedagent.DispositionChangedUnresolved
	if disposition == "" || disposition == scriptedagent.DispositionChangedUnresolved {
		disposition = "changed"
	}
	var assessments []any
	var rounds []string
	answers := map[string][]any{}
	questions := map[string][]string{}
	for _, match := range matches {
		input, round := match[1], match[2]+match[4]
		assessments = append(assessments, map[string]any{"input_id": input, "evidence_ids": []any{input}, "disposition": disposition, "explanation": explanation})
		if round == "" || !resolve {
			continue
		}
		if match[3] != "" && questions[round] == nil {
			rounds = append(rounds, round)
			for _, quoted := range quotedQuestions.FindAllString(match[3], -1) {
				question, err := strconv.Unquote(quoted)
				if err != nil {
					return nil, fmt.Errorf("read the question %s of the prompt: %w", quoted, err)
				}
				questions[round] = append(questions[round], question)
			}
		}
		answers[round] = append(answers[round], input)
	}
	calls := []scriptedagent.ToolCall{adapter.call(mcp.ToolAssessHumanInput, map[string]any{"assessments": assessments})}
	for _, round := range rounds {
		var resolutions []any
		for _, question := range questions[round] {
			resolutions = append(resolutions, map[string]any{"question_id": question, "response_ids": answers[round], "explanation": explanation})
		}
		calls = append(calls, adapter.call(mcp.ToolResolveClarification, map[string]any{"round_id": round, "resolutions": resolutions}))
	}
	return calls, nil
}

// invoke binds an Invoke: the call of tool with a copy of arguments, under
// the operation they name or a fresh one.
func (adapter *Adapter) invoke(tool string, arguments map[string]any) scriptedagent.ToolCall {
	arguments = maps.Clone(arguments)
	if arguments == nil {
		arguments = map[string]any{}
	}
	if _, named := arguments["operation_id"]; !named {
		return adapter.call(tool, arguments)
	}
	call := scriptedagent.ToolCall{Name: tool, Arguments: arguments}
	adapter.mutex.Lock()
	adapter.last = call
	adapter.mutex.Unlock()
	return call
}

func (adapter *Adapter) call(tool string, arguments map[string]any) scriptedagent.ToolCall {
	adapter.mutex.Lock()
	adapter.operations++
	operation := fmt.Sprintf("scenario-operation-%d", adapter.operations)
	adapter.mutex.Unlock()
	arguments["operation_id"] = operation
	call := scriptedagent.ToolCall{Name: tool, Arguments: arguments}
	adapter.mutex.Lock()
	adapter.last = call
	adapter.mutex.Unlock()
	return call
}

// sessions provisions each Agent Session once on the memory platform with
// the scripted runtime's binding, with the Session's repository environment
// folded in when it has one.
type sessions struct {
	ports memorytarget.Ports

	mutex       sync.Mutex
	provisioned map[string]string
}

func (sessions *sessions) ProvisionSession(ctx context.Context, session coordinator.ParticipantSession) error {
	sessions.mutex.Lock()
	defer sessions.mutex.Unlock()
	if participant, found := sessions.provisioned[session.Session]; found {
		if participant != session.Participant {
			return fmt.Errorf("session %s belongs to another Participant", session.Session)
		}
		return nil
	}
	runtime := sessions.ports.Runtime
	environment, err := session.Environment(ctx)
	if err != nil {
		return err
	}
	if environment != nil {
		if runtime, err = sessions.ports.Environment(*environment); err != nil {
			return err
		}
	}
	if err := sessions.ports.ProvisionSession(memory.Session{WorkItem: session.WorkItem, ParticipantID: session.Participant, SessionID: session.Session, Runtime: runtime}); err != nil {
		return err
	}
	sessions.provisioned[session.Session] = session.Participant
	return nil
}
