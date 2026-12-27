package configurabletarget_test

// V2 review fix round 1: a memory target whose coordinator the test composes
// itself over the memory target's ports, as cmd/omnigrex composes it over
// the production ports, with the GitHub provider (configurabletarget.Compose,
// F2e-2). The test chooses the composition's configuration (the core's
// operator step budget, the provider's GitHub port) and may restart it: a
// restart replaces the coordinator and its provider by new ones over the
// same ports, repositories, and execution platform, as a new process of the
// same deployment would, so nothing survives it but durable state. Every
// worker, the webhook intake, and every newly claimed Turn use the current
// composition. configurabletarget.Adapter describes the admissions and binds
// the intents, unless the test binds them itself.

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/github/webhook"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/memorytarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/turnexecution/memory"
)

// composition is the test's composition of the coordinator on the memory
// target.
type composition struct {
	t *testing.T
	// configure changes the composition's configuration before Compose.
	configure func(*configurabletarget.Composition)
	// turns wraps the platform's Turn requests, if set.
	turns func(turnexecution.TurnRequests) turnexecution.TurnRequests
	// intents binds the intents, if set, instead of the Adapter.
	intents func(adapter *configurabletarget.Adapter) scriptedagent.Binding
	// application wraps the coordinator's application of each claimed
	// Turn, if set.
	application func(turnexecution.TurnApplication) turnexecution.TurnApplication

	repositories repository.Repositories
	items        *recordedWorkItems

	mutex   sync.Mutex
	base    configurabletarget.Composition
	current configurabletarget.Composed
}

// composedRun starts a Run on the composed memory target with the Agent
// Profiles and files, and an Issue.
func composedRun(t *testing.T, composed *composition, files map[string]string) (*scenario.Run, fakegithub.User, int) {
	t.Helper()
	composed.t = t
	if composed.repositories.WorkItems == nil {
		composed.repositories = repositorymemory.New()
	}
	composed.items = &recordedWorkItems{WorkItems: composed.repositories.WorkItems, t: t}
	composed.repositories.WorkItems = composed.items
	catalog, err := configurabletarget.Policies()
	if err != nil {
		t.Fatal(err)
	}
	factory := memorytarget.New(memorytarget.Config{
		Routes: []turnexecution.ResultRoute{coordinator.ResultRoute}, Policies: catalog, Capabilities: configurabletarget.Capabilities,
		Coordinator: func(ports memorytarget.Ports) (memorytarget.Coordinator, error) {
			return composed.compose(ports, catalog)
		},
	})
	all := map[string]string{
		".omnigrex/team/developer.md": developerProfile,
		".omnigrex/team/reviewer.md":  reviewerProfile,
	}
	for path, content := range files {
		all[path] = content
	}
	run := scenario.New(t, scenario.Config{Target: factory, Files: all})
	maintainer := run.User(baseline.Maintainer, fakegithub.Write)
	return run, maintainer, run.OpenIssue(maintainer, "Add a greeting", "Add a file with a friendly greeting for new contributors.")
}

func (composed *composition) compose(ports memorytarget.Ports, catalog role.PolicyCatalog) (memorytarget.Coordinator, error) {
	inbox := &composedInbox{t: composed.t, now: ports.Now}
	turns := ports.Turns
	if composed.turns != nil {
		turns = composed.turns(turns)
	}
	sessions := &composedSessions{ports: ports, provisioned: map[string]string{}}
	adapter, err := configurabletarget.NewAdapter(configurabletarget.Platform{
		Repositories: composed.repositories, Inbox: inbox, Sessions: sessions, Turns: turns, Results: ports.Results,
		Route: coordinator.ResultRoute, Gateway: ports.Gateway, GitHub: ports.GitHub, Credential: ports.Credential, Installed: ports.Installed, Now: ports.Now,
		ProviderCredential: ports.ProviderCredential,
	}, &configurabletarget.Intake{})
	if err != nil {
		return nil, err
	}
	composed.base = configurabletarget.Composition{
		Provider: configurabletarget.ProviderConfig(ports.GitHub, ports.Credential, ports.Installed, inbox),
		Core: coordinator.Config{
			Repositories: composed.repositories, Policies: catalog, Roles: role.BuiltinCatalog(),
			Sessions: sessions, Turns: turns, Results: ports.Results, Route: coordinator.ResultRoute,
			Gateway: ports.Gateway, Now: ports.Now, Redact: turnexecution.AgentTextRedactor(ports.ProviderCredential, nil),
			// The retention duration of a Retention that a test configures.
			ParticipantRetention: 7 * 24 * time.Hour,
		},
	}
	if err := composed.restart(composed.configure); err != nil {
		return nil, err
	}
	collaboration := configurabletarget.Collaboration(composed.repositories.Collaboration, ports.GitHub, ports.Credential)
	collaboration.Conversation = composedWebhooks{composed}
	processor, err := webhook.NewProcessor(inbox, webhook.ProcessorConfig{
		Coordinator:   composedWebhooks{composed},
		Collaboration: collaboration,
		ClaimOwner:    "composed-webhook-processor",
		LeaseDuration: 10 * time.Minute, IdlePollInterval: time.Second, RetryDelay: time.Second,
	})
	if err != nil {
		return nil, err
	}
	return &composedCoordinator{composition: composed, adapter: adapter, inbox: inbox, processor: processor}, nil
}

// restart replaces the coordinator and its provider by new ones, with the
// base configuration changed by configure.
func (composed *composition) restart(configure func(*configurabletarget.Composition)) error {
	composed.mutex.Lock()
	defer composed.mutex.Unlock()
	config := composed.base
	if configure != nil {
		configure(&config)
	}
	restarted, err := configurabletarget.Compose(config)
	if err != nil {
		return err
	}
	composed.current = restarted
	return nil
}

func (composed *composition) coordinator() *coordinator.Coordinator {
	composed.mutex.Lock()
	defer composed.mutex.Unlock()
	return composed.current.Coordinator
}

// webhooks is the current provider's webhook intake.
func (composed *composition) webhooks() configurabletarget.Webhooks {
	composed.mutex.Lock()
	defer composed.mutex.Unlock()
	return composed.current.Webhooks
}

// composedCoordinator is the memory target's coordinator seam.
type composedCoordinator struct {
	composition *composition
	adapter     *configurabletarget.Adapter
	inbox       *composedInbox
	processor   *webhook.Processor
}

func (seam *composedCoordinator) Bind(claimed memory.Execution) (turnexecution.TurnApplication, error) {
	application, err := seam.composition.coordinator().BindTurn(coordinator.ClaimedTurn{
		Request: claimed.Request, Key: claimed.Key, Runtime: claimed.Runtime, Ledger: claimed.Ledger, Ports: claimed.Ports, Session: claimed.Session,
	})
	if err != nil || seam.composition.application == nil {
		return application, err
	}
	return seam.composition.application(application), nil
}

// AgentEvents gives the coordinator what the target observes of its Turns.
func (seam *composedCoordinator) AgentEvents() agentevent.Sink {
	return seam.composition.coordinator().AgentEvents()
}

func (seam *composedCoordinator) HandleDelivery(_ context.Context, delivery webhook.Delivery) error {
	seam.inbox.add(delivery)
	return nil
}

func (seam *composedCoordinator) Workers() []scenario.Worker {
	return []scenario.Worker{
		seam.processor,
		scenario.WorkerFunc(func(ctx context.Context) (bool, error) { return seam.composition.coordinator().ConsumeResult(ctx) }),
		configurabletarget.Mirrored(func(ctx context.Context) (bool, error) { return seam.composition.coordinator().Mirror(ctx) }),
		scenario.WorkerFunc(func(ctx context.Context) (bool, error) { return seam.composition.coordinator().ProcessEffects(ctx) }),
	}
}

func (seam *composedCoordinator) Admission(request turnexecution.TurnRequest) (scenario.Admission, error) {
	return seam.adapter.Admission(request)
}

func (seam *composedCoordinator) Intents() scriptedagent.Binding {
	if seam.composition.intents != nil {
		return seam.composition.intents(seam.adapter)
	}
	return seam.adapter.Intents()
}

// composedWebhooks hands the webhook intake's events to the current
// provider's intake.
type composedWebhooks struct{ composition *composition }

func (webhooks composedWebhooks) ApplyPending(ctx context.Context) (bool, error) {
	return webhooks.composition.webhooks().ApplyPending(ctx)
}

func (webhooks composedWebhooks) Complete(ctx context.Context, claim webhook.Claim, event webhook.NormalizedEvent, payload json.RawMessage) error {
	return webhooks.composition.webhooks().Complete(ctx, claim, event, payload)
}

func (webhooks composedWebhooks) IngestComment(ctx context.Context, event webhook.CommentEvent) (bool, error) {
	return webhooks.composition.webhooks().IngestComment(ctx, event)
}

func (webhooks composedWebhooks) IngestReview(ctx context.Context, event webhook.ReviewEvent) error {
	return webhooks.composition.webhooks().IngestReview(ctx, event)
}

func (webhooks composedWebhooks) IngestEdit(ctx context.Context, event webhook.IssueEdit) error {
	return webhooks.composition.webhooks().IngestEdit(ctx, event)
}

func (webhooks composedWebhooks) RecordInput(ctx context.Context, workItem string, comment githubapi.IssueComment, command string, receipt collaboration.Receipt) error {
	return webhooks.composition.webhooks().RecordInput(ctx, workItem, comment, command, receipt)
}

// composedInbox is the in-memory webhook inbox of the composed target. A
// retryable failure queues the delivery again; a permanent one fails the
// test. A delivery is received when it queues, on the scenario clock.
type composedInbox struct {
	t   *testing.T
	now func() time.Time

	mutex   sync.Mutex
	queued  []webhook.Claim
	claimed map[string]webhook.Claim // the held claims by delivery ID
	claims  int
}

func (inbox *composedInbox) add(delivery webhook.Delivery) {
	inbox.mutex.Lock()
	defer inbox.mutex.Unlock()
	inbox.queued = append(inbox.queued, webhook.Claim{Delivery: delivery, AttemptCount: 1, ReceivedAt: inbox.now()})
}

func (inbox *composedInbox) ClaimDelivery(context.Context, string, time.Duration) (*webhook.Claim, error) {
	inbox.mutex.Lock()
	defer inbox.mutex.Unlock()
	if len(inbox.queued) == 0 {
		return nil, nil
	}
	claim := inbox.queued[0]
	inbox.queued = inbox.queued[1:]
	inbox.claims++
	claim.ClaimToken = fmt.Sprintf("composed-claim-%d", inbox.claims)
	if inbox.claimed == nil {
		inbox.claimed = map[string]webhook.Claim{}
	}
	inbox.claimed[claim.DeliveryID] = claim
	return &claim, nil
}

// release ends the held claim of a delivery and returns it.
func (inbox *composedInbox) release(deliveryID, claimToken string) (webhook.Claim, error) {
	inbox.mutex.Lock()
	defer inbox.mutex.Unlock()
	claim, held := inbox.claimed[deliveryID]
	if !held || claim.ClaimToken != claimToken {
		return webhook.Claim{}, fmt.Errorf("delivery %s is not held by claim %s", deliveryID, claimToken)
	}
	delete(inbox.claimed, deliveryID)
	return claim, nil
}

func (inbox *composedInbox) CompleteDelivery(_ context.Context, deliveryID, claimToken string) error {
	_, err := inbox.release(deliveryID, claimToken)
	return err
}

func (inbox *composedInbox) CompleteIgnored(_ context.Context, deliveryID, claimToken string) error {
	_, err := inbox.release(deliveryID, claimToken)
	return err
}

func (inbox *composedInbox) AcknowledgeFailure(_ context.Context, deliveryID, claimToken string, attemptCount int, cause error, retryable bool, _ time.Duration) error {
	claim, err := inbox.release(deliveryID, claimToken)
	if err != nil {
		return err
	}
	if !retryable {
		inbox.t.Errorf("delivery %s failed permanently: %v", deliveryID, cause)
		return nil
	}
	inbox.mutex.Lock()
	defer inbox.mutex.Unlock()
	inbox.queued = append(inbox.queued, webhook.Claim{Delivery: claim.Delivery, AttemptCount: attemptCount + 1, ReceivedAt: claim.ReceivedAt})
	return nil
}

// composedSessions provisions each Agent Session once on the memory
// platform.
type composedSessions struct {
	ports memorytarget.Ports

	mutex       sync.Mutex
	provisioned map[string]string
}

func (sessions *composedSessions) ProvisionSession(_ context.Context, session coordinator.ParticipantSession) error {
	sessions.mutex.Lock()
	defer sessions.mutex.Unlock()
	if participant, found := sessions.provisioned[session.Session]; found {
		if participant != session.Participant {
			return fmt.Errorf("session %s belongs to another Participant", session.Session)
		}
		return nil
	}
	if err := sessions.ports.ProvisionSession(memory.Session{WorkItem: session.WorkItem, ParticipantID: session.Participant, SessionID: session.Session, Runtime: sessions.ports.Runtime}); err != nil {
		return err
	}
	sessions.provisioned[session.Session] = session.Participant
	return nil
}
