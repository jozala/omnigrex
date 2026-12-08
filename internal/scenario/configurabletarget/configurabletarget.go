// Package configurabletarget plugs the configurable Workflow coordinator
// (internal/coordinator) into the phase-two scenario driver. It is test
// support like internal/scenario/legacytarget and never imported by
// production code.
//
// Memory composes the coordinator with the memory repositories
// (internal/coordinator/repository/memory) behind internal/scenario/memorytarget:
// the real webhook Handler, the real generic MCP gateway with the GitHub
// group and the generic complete_stage tool, and the turnexecution memory
// bindings. The coordinator receives normalized events as the
// webhook.Coordinator of the real webhook Processor, which claims the memory
// target's deliveries from an in-memory inbox (intake.go). Its Omnigrex Apps
// are scenario.DeveloperApp and scenario.ReviewerApp.
package configurabletarget

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/completestage"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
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
// compose: the legacy-only tools that leave with the legacy coordinator
// (F1b), and the clarification group, which V6 composes with its
// coordinator ports. The current Role Policy of V1 is the built-in one
// without them and with complete_stage.
var unservedTools = []string{
	mcp.ToolReportBlocked, mcp.ToolConfirmPriorTerminalIntent, mcp.ToolCompletePlanning, mcp.ToolPublishPlanCheckpoint,
	mcp.ToolRequestClarification, mcp.ToolResolveClarification, mcp.ToolAssessHumanInput, mcp.ToolGetCollaborationRecord,
}

// policies is the current Role Policy of V1's coordinator.
func policies() (role.PolicyCatalog, error) {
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

// Memory returns the memory target of the configurable coordinator; each
// target it builds has new memory repositories of its own.
func Memory() scenario.TargetFactory {
	return func(environment scenario.Environment) (scenario.Target, error) {
		return MemoryWith(repositorymemory.New())(environment)
	}
}

// MemoryWith returns the memory target of the configurable coordinator over
// repositories, which one Run uses alone.
func MemoryWith(repositories repository.Repositories) scenario.TargetFactory {
	catalog, err := policies()
	if err != nil {
		return func(scenario.Environment) (scenario.Target, error) { return nil, err }
	}
	return memorytarget.New(memorytarget.Config{
		Routes:   []turnexecution.ResultRoute{route},
		Policies: catalog,
		Capabilities: func(github *mcpgithub.Provider) ([]mcp.Capability, error) {
			capability, err := completestage.New(github)
			return []mcp.Capability{capability}, err
		},
		Coordinator: func(ports memorytarget.Ports) (memorytarget.Coordinator, error) {
			return newTarget(ports, repositories, catalog)
		},
	})
}

// target adapts the coordinator to the memory target's coordinator seam.
type target struct {
	coordinator *coordinator.Coordinator
	intake      *intake
	processor   *webhook.Processor

	mutex      sync.Mutex
	operations int
}

func newTarget(ports memorytarget.Ports, repositories repository.Repositories, catalog role.PolicyCatalog) (*target, error) {
	remote, err := gitremote.ParseBaseURL("https://github.test")
	if err != nil {
		return nil, err
	}
	deliveries := &intake{claims: map[string]webhook.Claim{}}
	built, err := coordinator.New(coordinator.Config{
		Repositories: repositories, Policies: catalog, Roles: role.BuiltinCatalog(), GitHub: ports.GitHub,
		Credential: func(ctx context.Context, _, _ string) (string, error) {
			return ports.Credential(ctx, scenario.DeveloperApp)
		},
		Apps:       []string{scenario.DeveloperApp + "[bot]", scenario.ReviewerApp + "[bot]"},
		Deliveries: deliveries,
		Sessions:   &sessions{ports: ports, provisioned: map[string]string{}},
		Turns:      ports.Turns, Results: ports.Results, Route: route, Gateway: ports.Gateway,
		Publications: publicationTips{}, RemoteBase: remote, Now: ports.Now,
	})
	if err != nil {
		return nil, err
	}
	processor, err := webhook.NewProcessor(deliveries, webhook.ProcessorConfig{
		Coordinator: built, ClaimOwner: "scenario-webhook-processor",
		LeaseDuration: 10 * time.Minute, IdlePollInterval: time.Second, RetryDelay: time.Second,
	})
	if err != nil {
		return nil, err
	}
	return &target{coordinator: built, intake: deliveries, processor: processor}, nil
}

// HandleDelivery queues a delivery of the memory target for the webhook
// Processor.
func (target *target) HandleDelivery(_ context.Context, delivery webhook.Delivery) error {
	target.intake.add(delivery)
	return nil
}

func (target *target) Bind(claimed memory.Execution) (turnexecution.TurnApplication, error) {
	return target.coordinator.BindTurn(coordinator.ClaimedTurn{
		Request: claimed.Request, Key: claimed.Key, Runtime: claimed.Runtime, Ledger: claimed.Ledger, Session: claimed.Session,
	})
}

func (target *target) Workers() []scenario.Worker {
	return []scenario.Worker{target.processor, scenario.WorkerFunc(target.coordinator.ConsumeResult)}
}

// Admission describes an accepted Turn request: the Stage's Agent Profile
// and its Role, the Stage, and the Stage's inputs.
func (target *target) Admission(request turnexecution.TurnRequest) (scenario.Admission, error) {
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
func (target *target) Intents() scriptedagent.Binding {
	return func(_ scriptedagent.Turn, intent scriptedagent.Intent) ([]scriptedagent.ToolCall, error) {
		switch intent.Kind {
		case scriptedagent.KindComment:
			return []scriptedagent.ToolCall{target.call(mcp.ToolCommentOnIssue, map[string]any{"body": intent.Body})}, nil
		case scriptedagent.KindOpenChangeProposal:
			return []scriptedagent.ToolCall{
				target.call(mcp.ToolPublishChanges, map[string]any{"message": intent.Title}),
				target.call(mcp.ToolOpenPR, map[string]any{"title": intent.Title, "body": intent.Body}),
			}, nil
		case scriptedagent.KindPublishChanges:
			return []scriptedagent.ToolCall{target.call(mcp.ToolPublishChanges, map[string]any{"message": intent.Body})}, nil
		case scriptedagent.KindFinish:
			return []scriptedagent.ToolCall{target.call(completestage.ToolName, map[string]any{"outcome": intent.Outcome, "summary": intent.Summary})}, nil
		default:
			return nil, fmt.Errorf("the configurable coordinator binds no %s intent in V1", intent.Kind)
		}
	}
}

func (target *target) call(tool string, arguments map[string]any) scriptedagent.ToolCall {
	target.mutex.Lock()
	target.operations++
	operation := fmt.Sprintf("scenario-operation-%d", target.operations)
	target.mutex.Unlock()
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
