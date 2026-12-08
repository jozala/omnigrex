// Package configurabletarget plugs the configurable Workflow coordinator
// (internal/coordinator) into the phase-two scenario driver. It is test
// support and never imported by production code.
//
// MemoryObserved composes the coordinator with the memory repositories
// (internal/coordinator/repository/memory) behind internal/scenario/memorytarget:
// the real webhook Handler, the real generic MCP gateway with the GitHub
// group and the generic complete_stage tool, and the turnexecution memory
// bindings. The coordinator receives normalized events as the
// webhook.Coordinator of the real webhook Processor, which claims the memory
// target's deliveries from an in-memory inbox (intake.go). Its Omnigrex Apps
// are scenario.DeveloperApp and scenario.ReviewerApp.
//
// NewAdapter composes the same coordinator over the ports of any execution
// platform, so the PostgreSQL target (internal/scenario/postgrestarget) runs
// the same scenarios on the production bindings (V1 PostgreSQL part).
package configurabletarget

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/completestage"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/github/webhook"
	"github.com/jozala/omnigrex/internal/gitremote"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/memorytarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/turnexecution/memory"
)

// route is the coordinator's result route on the memory platform.
const route turnexecution.ResultRoute = "CONFIGURABLE_COORDINATOR"

// unservedTools are the built-in Role Policy's tools that V1 does not
// compose: the clarification group, which V6 composes with its coordinator
// ports. The current Role Policy of V1 is the built-in one without them and
// with complete_stage.
var unservedTools = []string{
	mcp.ToolRequestClarification, mcp.ToolResolveClarification, mcp.ToolAssessHumanInput, mcp.ToolGetCollaborationRecord,
}

// Policies is the current Role Policy of V1's coordinator.
func Policies() (role.PolicyCatalog, error) {
	builtin := role.BuiltinPolicyCatalog()
	var current []role.Policy
	for _, id := range builtin.Roles() {
		policy, _ := builtin.Lookup(id)
		policy.MCPTools = slices.DeleteFunc(policy.MCPTools, func(tool string) bool { return slices.Contains(unservedTools, tool) })
		policy.MCPTools = append(policy.MCPTools, completestage.ToolName)
		for _, tool := range unservedTools {
			delete(policy.ToolCredentialAuthorities, tool)
		}
		current = append(current, policy)
	}
	return role.NewPolicyCatalog(builtin.Roles(), current)
}

// Capabilities composes the coordinator's own tools over the GitHub
// capability provider of a target: complete_stage.
func Capabilities(github *mcpgithub.Provider) ([]mcp.Capability, error) {
	capability, err := completestage.New(github)
	return []mcp.Capability{capability}, err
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
// its deliveries, and the coordinator completes the deliveries whose events
// it accepted.
type Inbox interface {
	webhook.Inbox
	coordinator.Deliveries
}

// Platform is everything the configurable coordinator of a target acts
// through: its repositories, the target's webhook inbox, and the execution
// platform's ports.
type Platform struct {
	Repositories repository.Repositories
	Inbox        Inbox
	Sessions     coordinator.Sessions
	Turns        turnexecution.TurnRequests
	Results      turnexecution.ResultDeliveries
	Route        turnexecution.ResultRoute
	Gateway      *mcp.Gateway
	// GitHub is the API client of the fake GitHub.
	GitHub *githubapi.APIClient
	// Credential mints an installation token of the App slug.
	Credential   func(ctx context.Context, app string) (string, error)
	Publications coordinator.PublicationTips
	Now          func() time.Time
}

// Adapter is the configurable coordinator as a scenario target composes it:
// the coordinator, the real webhook Processor over the target's inbox, the
// description of accepted Turn requests, and the intent binding.
type Adapter struct {
	coordinator *coordinator.Coordinator
	processor   *webhook.Processor

	mutex      sync.Mutex
	operations int
}

// NewAdapter composes the configurable coordinator over platform with the
// current Role Policy (Policies), recording the deliveries that the
// Processor fails permanently in observed.
func NewAdapter(platform Platform, observed *Intake) (*Adapter, error) {
	if observed == nil {
		return nil, errors.New("configurabletarget: an observed Intake is required")
	}
	catalog, err := Policies()
	if err != nil {
		return nil, err
	}
	remote, err := gitremote.ParseBaseURL("https://github.test")
	if err != nil {
		return nil, err
	}
	inbox := &observingInbox{Inbox: platform.Inbox, observed: observed, claims: map[string]webhook.Claim{}}
	built, err := coordinator.New(coordinator.Config{
		Repositories: platform.Repositories, Policies: catalog, Roles: role.BuiltinCatalog(), GitHub: platform.GitHub,
		Credential: func(ctx context.Context, _, _ string) (string, error) {
			return platform.Credential(ctx, scenario.DeveloperApp)
		},
		Apps:       []string{scenario.DeveloperApp + "[bot]", scenario.ReviewerApp + "[bot]"},
		Deliveries: inbox,
		Sessions:   platform.Sessions,
		Turns:      platform.Turns, Results: platform.Results, Route: platform.Route, Gateway: platform.Gateway,
		Publications: platform.Publications, RemoteBase: remote, Now: platform.Now,
	})
	if err != nil {
		return nil, err
	}
	processor, err := webhook.NewProcessor(inbox, webhook.ProcessorConfig{
		Coordinator: built, ClaimOwner: "scenario-webhook-processor",
		LeaseDuration: 10 * time.Minute, IdlePollInterval: time.Second, RetryDelay: time.Second,
	})
	if err != nil {
		return nil, err
	}
	return &Adapter{coordinator: built, processor: processor}, nil
}

// Coordinator is the composed coordinator.
func (adapter *Adapter) Coordinator() *coordinator.Coordinator { return adapter.coordinator }

// BindTurn binds the trusted hooks of a claimed Turn.
func (adapter *Adapter) BindTurn(claimed coordinator.ClaimedTurn) (turnexecution.TurnApplication, error) {
	return adapter.coordinator.BindTurn(claimed)
}

// Workers are the webhook Processor and the coordinator's result consumer.
func (adapter *Adapter) Workers() []scenario.Worker {
	return []scenario.Worker{adapter.processor, scenario.WorkerFunc(adapter.coordinator.ConsumeResult)}
}

// target adapts the coordinator to the memory target's coordinator seam.
type target struct {
	*Adapter
	intake *intake
}

func newTarget(ports memorytarget.Ports, repositories repository.Repositories, observed *Intake) (*target, error) {
	deliveries := &intake{claims: map[string]webhook.Claim{}}
	adapter, err := NewAdapter(Platform{
		Repositories: repositories, Inbox: deliveries,
		Sessions: &sessions{ports: ports, provisioned: map[string]string{}},
		Turns:    ports.Turns, Results: ports.Results, Route: route, Gateway: ports.Gateway,
		GitHub: ports.GitHub, Credential: ports.Credential, Publications: publicationTips{}, Now: ports.Now,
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
		Request: claimed.Request, Key: claimed.Key, Runtime: claimed.Runtime, Ledger: claimed.Ledger, Session: claimed.Session,
	})
}

// Admission describes an accepted Turn request: the Stage's Agent Profile
// and its Role, the Stage, and the Stage's inputs.
func (adapter *Adapter) Admission(request turnexecution.TurnRequest) (scenario.Admission, error) {
	turn, err := coordinator.DecodeTurn(request.Intent)
	if err != nil {
		return scenario.Admission{}, err
	}
	admission := scenario.Admission{Profile: turn.Profile, Role: string(turn.Role), Stage: turn.Stage}
	for _, input := range turn.Inputs {
		if input != definition.InputIssue {
			return scenario.Admission{}, fmt.Errorf("input source %s has no scenario input", input)
		}
		admission.Inputs = append(admission.Inputs, scenario.IssueInput(int(turn.Issue.Number)))
	}
	return admission, nil
}

// Intents binds the portable intents to the coordinator's tools, each call
// with a fresh operation id.
func (adapter *Adapter) Intents() scriptedagent.Binding {
	return func(_ scriptedagent.Turn, intent scriptedagent.Intent) ([]scriptedagent.ToolCall, error) {
		switch intent.Kind {
		case scriptedagent.KindComment:
			return []scriptedagent.ToolCall{adapter.call(mcp.ToolCommentOnIssue, map[string]any{"body": intent.Body})}, nil
		case scriptedagent.KindOpenChangeProposal:
			return []scriptedagent.ToolCall{
				adapter.call(mcp.ToolPublishChanges, map[string]any{"message": intent.Title}),
				adapter.call(mcp.ToolOpenPR, map[string]any{"title": intent.Title, "body": intent.Body}),
			}, nil
		case scriptedagent.KindPublishChanges:
			return []scriptedagent.ToolCall{adapter.call(mcp.ToolPublishChanges, map[string]any{"message": intent.Body})}, nil
		case scriptedagent.KindFinish:
			return []scriptedagent.ToolCall{adapter.call(completestage.ToolName, map[string]any{"outcome": intent.Outcome, "summary": intent.Summary})}, nil
		default:
			return nil, fmt.Errorf("the configurable coordinator binds no %s intent in V1", intent.Kind)
		}
	}
}

func (adapter *Adapter) call(tool string, arguments map[string]any) scriptedagent.ToolCall {
	adapter.mutex.Lock()
	adapter.operations++
	operation := fmt.Sprintf("scenario-operation-%d", adapter.operations)
	adapter.mutex.Unlock()
	arguments["operation_id"] = operation
	return scriptedagent.ToolCall{Name: tool, Arguments: arguments}
}

// sessions provisions each Agent Session once on the memory platform with
// the scripted runtime's binding.
type sessions struct {
	ports memorytarget.Ports

	mutex       sync.Mutex
	provisioned map[string]string
}

func (sessions *sessions) ProvisionSession(_ context.Context, participantID, sessionID string) error {
	sessions.mutex.Lock()
	defer sessions.mutex.Unlock()
	if participant, found := sessions.provisioned[sessionID]; found {
		if participant != participantID {
			return fmt.Errorf("session %s belongs to another Participant", sessionID)
		}
		return nil
	}
	if err := sessions.ports.ProvisionSession(memory.Session{ParticipantID: participantID, SessionID: sessionID, Runtime: sessions.ports.Runtime}); err != nil {
		return err
	}
	sessions.provisioned[sessionID] = participantID
	return nil
}

// publicationTips accepts every proposed publication tip: the memory target
// keeps no publication recovery state.
type publicationTips struct{}

func (publicationTips) RecordProposedPublicationTip(context.Context, execution.Key, string, string) error {
	return nil
}
