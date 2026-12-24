package scenario_test

// The probe coordinator is the minimal non-legacy coordinator of the driver
// self-tests, modelled on the platform contract tests' contractCoordinator.
// It is test code behind the memory target's coordinator seam, never a
// production stub, and it does not anticipate the configurable coordinator.
//
// For each authenticated issues.labeled delivery of omnigrex:run by a human
// it labels the Issue probe:seen, provisions one Agent Session per Issue,
// submits one Turn request whose identity derives from the delivery, and
// schedules a reminder comment due probeReminderDelay later on the scenario
// clock. It consumes each Turn result through the neutral result delivery
// and labels the Issue probe:turn-finished when the prompt completed,
// probe:turn-recovered when platform recovery ended the Turn, or
// probe:turn-<classification> after a published prompt error, such as
// probe:turn-deadline and probe:turn-failure. It records every delivery it
// receives with its sender and every proposed publication tip its Turns'
// registration ports accept. It deliberately does not
// deduplicate deliveries itself, so a replay that reached it would change
// the effects.
//
// The default probe grants only get_work_item and post_message. The
// publishing probe also grants the Developer Role's publish_changes and
// open_pr, binds OpenChangeProposal to both, and PublishChanges to
// publish_changes.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/workitem"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/github/webhook"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/runtime/session"
	"github.com/jozala/omnigrex/internal/runtime/turnlaunch"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/memorytarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/turnexecution/memory"
)

const (
	probeRoute         turnexecution.ResultRoute = "SCENARIO_PROBE"
	probeProfile                                 = "developer"
	probeStage                                   = "probe"
	probeReminderDelay                           = 30 * time.Minute
	probeTriggerLabel                            = "omnigrex:run"
)

func probeTarget() scenario.TargetFactory { return probeTargetOf(false, nil) }

// publishingProbeTarget returns the publishing probe's target and the
// deliveries its coordinator received.
func publishingProbeTarget() (scenario.TargetFactory, func() []string) {
	var probe *probeCoordinator
	return probeTargetOf(true, &probe), func() []string { return probe.receivedDeliveries() }
}

// tipRecordingProbeTarget returns the publishing probe's target and the
// proposed publication tips its Turns' registration ports accepted.
func tipRecordingProbeTarget() (scenario.TargetFactory, func() []string) {
	var probe *probeCoordinator
	return probeTargetOf(true, &probe), func() []string { return probe.proposedTips() }
}

func probeTargetOf(publishing bool, created **probeCoordinator) scenario.TargetFactory {
	grant := []string{mcp.ToolGetWorkItem, mcp.ToolPostMessage}
	if publishing {
		grant = append(grant, mcp.ToolPublishChanges, mcp.ToolOpenPR)
	}
	return memorytarget.New(memorytarget.Config{
		Routes: []turnexecution.ResultRoute{probeRoute}, Policies: role.BuiltinPolicyCatalog(),
		Capabilities: func(provider *mcpgithub.Provider) ([]mcp.Capability, error) { return workitem.Capabilities(provider) },
		Coordinator: func(ports memorytarget.Ports) (memorytarget.Coordinator, error) {
			probe := &probeCoordinator{ports: ports, grant: grant, publishing: publishing, requests: map[string]probeIntent{}, sessions: map[int64]string{}}
			if created != nil {
				*created = probe
			}
			return probe, nil
		},
	})
}

// probeInputs are the input references of a probe Turn on one Issue: the
// Issue alone.
func probeInputs(issueNumber int64) []scenario.Input {
	return []scenario.Input{scenario.IssueInput(int(issueNumber))}
}

func probeWorkflowID(issueNumber int64) string {
	return fmt.Sprintf("70000000-0000-4000-8000-%012d", issueNumber)
}

// probeIntent is the probe's own opaque Turn request intent.
type probeIntent struct {
	RepositoryID int64  `json:"repository_id"`
	Owner        string `json:"owner"`
	Name         string `json:"name"`
	IssueID      int64  `json:"issue_id"`
	IssueNumber  int64  `json:"issue_number"`
	DeliveryID   string `json:"delivery_id"`
}

type probeReminder struct {
	intent probeIntent
	due    time.Time
	posted bool
}

type probeCoordinator struct {
	ports      memorytarget.Ports
	grant      []string
	publishing bool

	mutex     sync.Mutex
	requests  map[string]probeIntent
	sessions  map[int64]string
	reminders []*probeReminder
	received  []string
	tips      []string
}

// proposedTips returns every proposed publication tip the probe's
// registration ports accepted, in order.
func (probe *probeCoordinator) proposedTips() []string {
	probe.mutex.Lock()
	defer probe.mutex.Unlock()
	return slices.Clone(probe.tips)
}

// receivedDeliveries returns "event.action sender/type" of every delivery
// the target handed to the probe, in order.
func (probe *probeCoordinator) receivedDeliveries() []string {
	probe.mutex.Lock()
	defer probe.mutex.Unlock()
	return slices.Clone(probe.received)
}

// comment comments on the Issue of intent with the marker of operation.
func (probe *probeCoordinator) comment(ctx context.Context, intent probeIntent, operation, text string) error {
	marker, err := githubapi.RenderMarker(githubapi.Marker{WorkflowID: probeWorkflowID(intent.IssueNumber), OperationID: operation})
	if err != nil {
		return err
	}
	token, err := probe.token(ctx)
	if err != nil {
		return err
	}
	_, err = probe.ports.GitHub.CreateIssueComment(ctx, token, intent.Owner, intent.Name, int(intent.IssueNumber), githubapi.CommentRequest{Body: text, Marker: marker})
	return err
}

func (probe *probeCoordinator) token(ctx context.Context) (string, error) {
	return probe.ports.Credential(ctx, scenario.DeveloperApp, 0)
}

func (probe *probeCoordinator) HandleDelivery(ctx context.Context, delivery webhook.Delivery) error {
	var envelope struct {
		Sender struct {
			Login string `json:"login"`
			Type  string `json:"type"`
		} `json:"sender"`
	}
	if err := json.Unmarshal(delivery.Payload, &envelope); err != nil {
		return fmt.Errorf("decode delivery %s: %w", delivery.DeliveryID, err)
	}
	probe.mutex.Lock()
	probe.received = append(probe.received, fmt.Sprintf("%s.%s %s/%s", delivery.EventName, delivery.Action, envelope.Sender.Login, envelope.Sender.Type))
	probe.mutex.Unlock()
	normalized, err := webhook.Normalize(delivery)
	if err != nil {
		return fmt.Errorf("normalize delivery %s (%s.%s): %w", delivery.DeliveryID, delivery.EventName, delivery.Action, err)
	}
	event := normalized.Event
	if normalized.Outcome != webhook.NormalizationSupported || event.EventName != "issues" || event.Action != "labeled" || event.Label != probeTriggerLabel {
		return nil
	}
	if event.Sender == nil || strings.HasSuffix(event.Sender.Login, "[bot]") {
		return nil
	}
	intent := probeIntent{
		RepositoryID: event.Repository.ID, Owner: event.Repository.Owner, Name: event.Repository.Name,
		IssueID: event.Issue.ID, IssueNumber: event.Issue.Number, DeliveryID: delivery.DeliveryID,
	}
	token, err := probe.token(ctx)
	if err != nil {
		return err
	}
	if _, err := probe.ports.GitHub.AddIssueLabels(ctx, token, intent.Owner, intent.Name, int(intent.IssueNumber), []string{"probe:seen"}); err != nil {
		return err
	}
	sessionID, err := probe.session(intent.IssueNumber)
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(intent)
	if err != nil {
		return err
	}
	requestID := "probe-" + delivery.DeliveryID
	probe.mutex.Lock()
	probe.requests[requestID] = intent
	probe.reminders = append(probe.reminders, &probeReminder{intent: intent, due: probe.ports.Now().Add(probeReminderDelay)})
	probe.mutex.Unlock()
	_, err = probe.ports.Turns.Submit(ctx, turnexecution.TurnRequest{
		ID: requestID, SessionID: sessionID, Intent: encoded,
		Capabilities: slices.Clone(probe.grant), Route: probeRoute,
	})
	return err
}

// session provisions one Agent Session per Issue with deterministic
// identities.
func (probe *probeCoordinator) session(issueNumber int64) (string, error) {
	probe.mutex.Lock()
	defer probe.mutex.Unlock()
	if sessionID, found := probe.sessions[issueNumber]; found {
		return sessionID, nil
	}
	participantID := fmt.Sprintf("50000000-0000-4000-8000-%012d", issueNumber)
	sessionID := fmt.Sprintf("60000000-0000-4000-8000-%012d", issueNumber)
	if err := probe.ports.ProvisionSession(memory.Session{ParticipantID: participantID, SessionID: sessionID, Runtime: probe.ports.Runtime}); err != nil {
		return "", err
	}
	probe.sessions[issueNumber] = sessionID
	return sessionID, nil
}

func (probe *probeCoordinator) Workers() []scenario.Worker {
	return []scenario.Worker{scenario.WorkerFunc(probe.consumeResult), scenario.WorkerFunc(probe.remind)}
}

func (probe *probeCoordinator) consumeResult(ctx context.Context) (bool, error) {
	delivery, claimed, err := probe.ports.Results.ClaimResult(ctx, probeRoute, "probe-consumer", time.Minute)
	if err != nil || !claimed {
		return false, err
	}
	result := delivery.Result()
	probe.mutex.Lock()
	intent, found := probe.requests[result.RequestID]
	probe.mutex.Unlock()
	if !found {
		return false, fmt.Errorf("result of unknown request %s", result.RequestID)
	}
	label := "probe:turn-failed"
	if response := result.Technical.PromptResponse; response != nil && response.Status == agent.Completed {
		label = "probe:turn-finished"
	} else if result.Technical.Recovery != nil {
		label = "probe:turn-recovered"
	} else if classification := result.Technical.PromptError; classification != "" {
		label = "probe:turn-" + strings.ToLower(string(classification))
	}
	token, err := probe.token(ctx)
	if err != nil {
		return false, err
	}
	if _, err := probe.ports.GitHub.AddIssueLabels(ctx, token, intent.Owner, intent.Name, int(intent.IssueNumber), []string{label}); err != nil {
		return false, err
	}
	if err := delivery.Acknowledge(ctx, turnexecution.ConsumptionReceipt{ID: "probe-consumed-" + result.RequestID}); err != nil {
		return false, err
	}
	return true, nil
}

func (probe *probeCoordinator) remind(ctx context.Context) (bool, error) {
	probe.mutex.Lock()
	var due *probeReminder
	for _, reminder := range probe.reminders {
		if !reminder.posted && !probe.ports.Now().Before(reminder.due) {
			due = reminder
			break
		}
	}
	probe.mutex.Unlock()
	if due == nil {
		return false, nil
	}
	if err := probe.comment(ctx, due.intent, "probe-reminder", "Probe reminder."); err != nil {
		return false, err
	}
	probe.mutex.Lock()
	due.posted = true
	probe.mutex.Unlock()
	return true, nil
}

func (probe *probeCoordinator) Admission(request turnexecution.TurnRequest) (scenario.Admission, error) {
	var intent probeIntent
	if err := json.Unmarshal(request.Intent, &intent); err != nil {
		return scenario.Admission{}, err
	}
	return scenario.Admission{Profile: probeProfile, Role: string(role.Developer), Stage: probeStage, Inputs: probeInputs(intent.IssueNumber)}, nil
}

// Intents binds the scenario intent vocabulary to the probe's tools.
// Finish ends the prompt without a tool call: the probe has no outcome tool.
func (probe *probeCoordinator) Intents() scriptedagent.Binding {
	return func(_ scriptedagent.Turn, intent scriptedagent.Intent) ([]scriptedagent.ToolCall, error) {
		switch intent.Kind {
		case scriptedagent.KindComment:
			return []scriptedagent.ToolCall{{Name: mcp.ToolPostMessage, Arguments: map[string]any{
				"operation_id": probeOperationID("comment", intent.Body), "body": intent.Body,
			}}}, nil
		case scriptedagent.KindOpenChangeProposal:
			open := scriptedagent.ToolCall{Name: mcp.ToolOpenPR, Arguments: map[string]any{
				"operation_id": probeOperationID("open-pr", intent.Title), "title": intent.Title, "body": intent.Body,
			}}
			if !probe.publishing {
				return []scriptedagent.ToolCall{open}, nil
			}
			return []scriptedagent.ToolCall{probePublish(intent.Title), open}, nil
		case scriptedagent.KindPublishChanges:
			return []scriptedagent.ToolCall{probePublish(intent.Body)}, nil
		case scriptedagent.KindFinish:
			return nil, nil
		default:
			return nil, fmt.Errorf("the probe coordinator does not bind intent %q", intent.Kind)
		}
	}
}

func probePublish(message string) scriptedagent.ToolCall {
	return scriptedagent.ToolCall{Name: mcp.ToolPublishChanges, Arguments: map[string]any{
		"operation_id": probeOperationID("publish", message), "message": message,
	}}
}

func probeOperationID(kind, text string) string {
	digest := sha256.Sum256([]byte(text))
	return kind + "-" + hex.EncodeToString(digest[:6])
}

// Bind implements memory.Applications: the probe's trusted hooks of one
// claimed Turn.
func (probe *probeCoordinator) Bind(claimed memory.Execution) (turnexecution.TurnApplication, error) {
	var intent probeIntent
	if err := json.Unmarshal(claimed.Request.Intent, &intent); err != nil {
		return nil, fmt.Errorf("decode the probe's own intent: %w", err)
	}
	return &probeApplication{probe: probe, claimed: claimed, intent: intent}, nil
}

type probeApplication struct {
	probe   *probeCoordinator
	claimed memory.Execution
	intent  probeIntent

	mutex    sync.Mutex
	revision string
}

func (application *probeApplication) branch() string {
	return fmt.Sprintf("omnigrex/w-%d", application.intent.IssueNumber)
}

func (application *probeApplication) Describe(context.Context) (turnexecution.Description, error) {
	return turnexecution.Description{Role: string(role.Developer)}, nil
}

func (application *probeApplication) Prerequisites(ctx context.Context, redact func(string)) (turnexecution.Repository, error) {
	token, err := application.probe.token(ctx)
	if err != nil {
		return turnexecution.Repository{}, err
	}
	redact(token)
	branch, err := application.probe.ports.GitHub.ResolveDefaultBranch(ctx, token, application.intent.Owner, application.intent.Name)
	if err != nil {
		return turnexecution.Repository{}, err
	}
	application.mutex.Lock()
	application.revision = branch.CommitSHA
	application.mutex.Unlock()
	return turnexecution.Repository{
		URL:        fmt.Sprintf("https://github.test/%s/%s.git", application.intent.Owner, application.intent.Name),
		Credential: token, DefaultBranch: branch.Name, DefaultRevision: branch.CommitSHA, InitialBranch: application.branch(),
	}, nil
}

func (application *probeApplication) Launch(ctx context.Context) (turnexecution.LaunchIntent, error) {
	record, err := application.claimed.Session(ctx)
	if err != nil {
		return turnexecution.LaunchIntent{}, err
	}
	return turnexecution.LaunchIntent{
		Key: application.claimed.Key, Runtime: application.claimed.Runtime, SessionRuntime: application.claimed.Runtime,
		Session: record, Hooks: &probeHooks{application: application},
	}, nil
}

func (application *probeApplication) CurrentSession(ctx context.Context) (session.Record, error) {
	return application.claimed.Session(ctx)
}

func (application *probeApplication) Refresh(context.Context, turnexecution.PromptRefresh) (turnexecution.PromptRenderer, error) {
	return probeRenderer{prompt: string(application.claimed.Request.Intent)}, nil
}

type probeRenderer struct{ prompt string }

func (renderer probeRenderer) Render() (string, error) { return renderer.prompt, nil }

type probeHooks struct{ application *probeApplication }

func (hooks *probeHooks) Checkout(repository turnexecution.Repository) (string, error) {
	return repository.DefaultRevision, nil
}

// RegisterCapabilities registers exactly the request's own grant with the
// real gateway, under the execution's registration-bound ledger and the
// GitHub capability context of the Issue.
func (hooks *probeHooks) RegisterCapabilities(expiresAt time.Time) (turnexecution.CapabilityRegistration, error) {
	application := hooks.application
	application.mutex.Lock()
	revision := application.revision
	application.mutex.Unlock()
	if revision == "" {
		return turnexecution.CapabilityRegistration{}, errors.New("capabilities registered before the repository prerequisite")
	}
	intent := application.intent
	grant := slices.Clone(application.claimed.Request.Capabilities)
	scope := mcpgithub.Scope{
		WorkflowID: probeWorkflowID(intent.IssueNumber), Role: role.Developer,
		AgentProfileName: probeProfile, RoleDisplayName: "Developer",
		Repository: mcpgithub.RepositoryScope{ID: intent.RepositoryID, Owner: intent.Owner, Name: intent.Name},
		Issue:      mcpgithub.IssueScope{ID: intent.IssueID, Number: intent.IssueNumber},
		Branch:     application.branch(), DefaultBranch: "main", HeadSHA: revision,
		TurnCreatedAt: application.probe.ports.Now(),
	}
	registration, err := application.probe.ports.Gateway.Register(mcp.TokenScope{
		Ledger: application.claimed.Ledger, AllowedTools: grant, ExpiresAt: expiresAt, Context: scope,
		Ports: probeTurnPorts{authority: application.claimed.Ledger.Authority(), probe: application.probe, intent: application.intent},
	})
	return turnexecution.CapabilityRegistration{Registration: registration, Grant: grant}, err
}

func (hooks *probeHooks) RepositoryCredential(ctx context.Context) (string, error) {
	return hooks.application.probe.token(ctx)
}

func (hooks *probeHooks) Materialize(_ context.Context, materialization turnexecution.LaunchMaterialization) (turnlaunch.Inputs, error) {
	return turnlaunch.Inputs{
		Selection: agent.ModelSelection{Model: "test/model"}, Tools: []string{"read"},
		Instructions: "Probe coordinator guidance.", MCPTools: slices.Clone(materialization.Grant),
	}, nil
}

// probeTurnPorts are the registration ports the GitHub group needs for
// publish_changes and post_message. The probe keeps no publication recovery
// state: it accepts every proposed tip and only remembers it for assertions.
// It keeps no conversation either: it posts a message on the Issue at once,
// as the coordinator does later.
type probeTurnPorts struct {
	authority execution.TurnAuthority
	probe     *probeCoordinator
	intent    probeIntent
}

func (ports probeTurnPorts) Authority() execution.TurnAuthority { return ports.authority }

func (ports probeTurnPorts) RecordProposedPublicationTip(_ context.Context, _ string, tip string) error {
	ports.probe.mutex.Lock()
	defer ports.probe.mutex.Unlock()
	ports.probe.tips = append(ports.probe.tips, tip)
	return nil
}

func (ports probeTurnPorts) RecordNativeReview(context.Context, string, githubapi.ReviewRequest, int64) error {
	return nil
}

func (ports probeTurnPorts) RecordMessage(ctx context.Context, operation, text string, _ int64) error {
	return ports.probe.comment(ctx, ports.intent, operation, text)
}
