package legacyworkflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/clarification"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/workflow"
)

// advertisementOrder is the stable tools/list order of the composed tool set.
var advertisementOrder = []string{
	mcp.ToolGetCollaborationRecord, mcp.ToolCompletePlanning, mcp.ToolPublishPlanCheckpoint, mcp.ToolRequestClarification,
	mcp.ToolAssessHumanInput, mcp.ToolResolveClarification, mcp.ToolRefreshDefaultBranch, mcp.ToolGetIssue,
	mcp.ToolListIssueComments, mcp.ToolGetPullRequest, mcp.ToolListPullRequestReviews, mcp.ToolListReviewThreads,
	mcp.ToolGetCheckRuns, mcp.ToolGetHandoff, mcp.ToolGetCheckRunDiagnostics, mcp.ToolListCIRuns, mcp.ToolGetCIRun,
	mcp.ToolGetCIJobLogs, mcp.ToolSearchCIJobLogs, mcp.ToolPublishChanges, mcp.ToolOpenPR, mcp.ToolRequestReview,
	mcp.ToolSubmitReview, mcp.ToolCommentOnIssue, mcp.ToolCommentOnPullRequest, mcp.ToolReportBlocked,
	mcp.ToolConfirmPriorTerminalIntent,
}

// CompositionConfig names the tool groups of the legacy Workflow.
type CompositionConfig struct {
	// GitHub provides the GitHub capability providers and the GitHub
	// observations of confirm_prior_terminal_intent.
	GitHub *mcpgithub.Provider
	// Channel publishes collaboration messages for clarification and planning.
	Channel clarification.Channel
}

// Capabilities statically composes every tool of the legacy Workflow in
// advertisement order.
func Capabilities(config CompositionConfig) ([]mcp.Capability, error) {
	if config.GitHub == nil {
		return nil, fmt.Errorf("%w: GitHub capability provider", mcp.ErrInvalidConfiguration)
	}
	byName, err := clarification.Capabilities(clarification.Config{Channel: config.Channel, BindRequestDefinition: BindQuestionLimit})
	if err != nil {
		return nil, err
	}
	for _, capability := range config.GitHub.Capabilities() {
		byName[capability.Definition().Name] = capability
	}
	byName[mcp.ToolPublishPlanCheckpoint] = planningCheckpointTool{channel: config.Channel}
	byName[mcp.ToolCompletePlanning] = completePlanningTool{}
	byName[mcp.ToolReportBlocked] = reportBlockedTool{}
	byName[mcp.ToolConfirmPriorTerminalIntent] = confirmPriorIntentTool{github: config.GitHub}
	if len(byName) != len(advertisementOrder) {
		return nil, fmt.Errorf("%w: legacy Workflow tool composition", mcp.ErrInvalidConfiguration)
	}
	ordered := make([]mcp.Capability, 0, len(advertisementOrder))
	for _, name := range advertisementOrder {
		capability, ok := byName[name]
		if !ok {
			return nil, fmt.Errorf("%w: legacy Workflow tool %q", mcp.ErrInvalidConfiguration, name)
		}
		ordered = append(ordered, capability)
	}
	return ordered, nil
}

// BindQuestionLimit advertises the Role's clarification question limit.
// Pi validates discovered schemas before execute, so a hard count bound would
// mask server-owned actionable admission feedback in retained bridges. Item
// validation stays; the limit is stated in prose and enforced under the
// Store fence.
func BindQuestionLimit(definition mcp.ToolDefinition, scope mcp.ToolScope) mcp.ToolDefinition {
	definition.InputSchema = maps.Clone(definition.InputSchema)
	properties := maps.Clone(definition.InputSchema["properties"].(map[string]any))
	questions := maps.Clone(properties["questions"].(map[string]any))
	delete(questions, "maxItems")
	properties["questions"] = questions
	definition.InputSchema["properties"] = properties
	limit := 50
	if mcpgithub.TurnScopeOf(scope).Role == role.Planner {
		limit = 5
	}
	definition.Description += fmt.Sprintf(" This Role may submit at most %d questions; count mistakes return actionable admission rejection.", limit)
	return definition
}

// workflowMutation is the shared hook set of Workflow-owned internal mutations.
type workflowMutation struct{}

func (workflowMutation) PlanMutation(_ context.Context, invocation mcp.Invocation) (mcp.MutationMetadata, error) {
	return clarification.WorkflowMutationMetadata(invocation.Scope)
}

func (workflowMutation) RestoreMutationReplay(_ context.Context, invocation mcp.Invocation, source mcp.MutationReservation) error {
	expected, err := clarification.WorkflowMutationMetadata(invocation.Scope)
	if err != nil {
		return err
	}
	return mcp.ValidateReplaySource(invocation, source, expected, false)
}

type planningPorts interface {
	ReservePlanningCheckpoint(ctx context.Context, operationID string, content collaboration.PlanningContent) (collaboration.PlanningRevision, error)
	ConfirmPlanningPublication(ctx context.Context, workflowID, id string, source collaboration.Source) error
}

// planningRejectionPorts durably rejects a checkpoint that cannot be published.
type planningRejectionPorts interface {
	RejectPlanningPublication(ctx context.Context, id, reason string) error
}

type planningCompletionPorts interface {
	CompletePlanning(ctx context.Context, operationID, revision, commit, evidence string, resolved bool) error
}

type planningCheckpointTool struct {
	workflowMutation
	channel clarification.Channel
}

func (planningCheckpointTool) Definition() mcp.ToolDefinition {
	return mcp.ToolDefinition{Name: mcp.ToolPublishPlanCheckpoint, Description: "Publish one complete immutable requirements brief / technical plan pair at a substantial milestone, revised direction, human request, or final review, not after every answer or Turn. Lead with a concise summary, changes and material unresolved decisions; both full documents remain one comment. Every delivered input needs an explicit assessment before proposed status. Proposed is not a human decision. Preserve decision response IDs and repository evidence. Structural presence is not semantic completeness. Inspect the result: input_pending/not_applied is not publication. For late_input, request_clarification with empty questions and a fresh operation ID, then end the Turn without report_blocked; for unread_input, complete scoped human_input retrieval first; for historical_decisions_unresolved, read the returned scoped historical round/question/input references and every remaining prerequisite via the returned planning_rejection retrieval instructions, then explicitly reconcile every affected interpretation, reaffirming unchanged decisions with existing original/correction evidence without repeating settled human questions, then publish with a new operation ID; for payload_too_large, rewrite the complete pair concisely without losing commitments and use a new operation ID. Identical-operation replay returns the recorded result, not a fresh attempt. Use a new ID for revised content after delivery, never to bypass uncertain-publication reconciliation. Current-operation results, not frozen planning_history indices, establish outcome.", InputSchema: mcp.ObjectSchema(map[string]any{"operation_id": mcp.OperationIDSchema(), "content": mcp.ObjectSchema(map[string]any{"title": mcp.StringSchema(1, 512), "summary": mcp.StringSchema(1, 8192), "unresolved_decisions": map[string]any{"type": "array", "maxItems": 100, "items": mcp.StringSchema(1, 8192)}, "status": map[string]any{"type": "string", "enum": []string{"draft", "proposed"}}, "changes": mcp.StringSchema(1, 8192), "requirements_brief": mcp.StringSchema(1, 32768), "technical_plan": mcp.StringSchema(1, 32768), "investigated_commit": mcp.StringSchema(40, 64), "evidence": map[string]any{"type": "array", "minItems": 1, "items": mcp.StringSchema(1, 8192)}, "decision_response_ids": map[string]any{"type": "array", "items": mcp.StringSchema(1, 128)}}, "title", "summary", "unresolved_decisions", "status", "changes", "requirements_brief", "technical_plan", "investigated_commit", "evidence")}, "operation_id", "content"), Class: mcp.MutationTool}
}

func (tool planningCheckpointTool) PrepareArguments(invocation mcp.Invocation) (json.RawMessage, error) {
	return tool.channel.SignCollaborationArguments(invocation)
}

func (tool planningCheckpointTool) ReservedArguments(invocation mcp.Invocation, reserved json.RawMessage) json.RawMessage {
	return tool.channel.ReservedCollaborationArguments(invocation, reserved)
}

func (tool planningCheckpointTool) FailureRecordMessage(record string) (string, bool) {
	return tool.channel.FailureRecordMessage(record)
}

func (tool planningCheckpointTool) Execute(ctx context.Context, invocation mcp.Invocation) (json.RawMessage, error) {
	ports, ok := invocation.Ports.(planningPorts)
	if !ok {
		return nil, mcp.ErrToolDependency
	}
	var args struct {
		Content   collaboration.PlanningContent `json:"content"`
		Signature string                        `json:"signature"`
	}
	if json.Unmarshal(invocation.Arguments, &args) != nil {
		return nil, mcp.ErrInvalidInvocation
	}
	clarificationScope, err := clarification.ScopeOf(invocation.Scope)
	if err != nil {
		return nil, err
	}
	workflowID := clarificationScope.WorkflowID
	operation := collaboration.Publication{WorkflowID: workflowID, Publisher: tool.channel.CollaborationPublisher(invocation), SaveArtifact: clarification.PublicationArtifacts(invocation), RejectCheckpoint: func(ctx context.Context, id, reason string) error {
		rejections, ok := invocation.Ports.(planningRejectionPorts)
		if !ok {
			return mcp.ErrToolDependency
		}
		if err := rejections.RejectPlanningPublication(ctx, id, reason); err != nil {
			return mcp.OutcomeUnknown(err)
		}
		return nil
	}, Confirm: func(ctx context.Context, id string, source collaboration.Source) error {
		if err := ports.ConfirmPlanningPublication(ctx, workflowID, id, source); err != nil {
			return mcp.OutcomeUnknown(err)
		}
		return nil
	}}
	revision, err := operation.PublishCheckpoint(ctx, func(ctx context.Context) (collaboration.PlanningRevision, error) {
		revision, err := ports.ReservePlanningCheckpoint(ctx, invocation.OperationID, args.Content)
		var rejection *collaboration.CheckpointNotApplied
		if err != nil && !errors.Is(err, collaboration.ErrInvalid) && !errors.As(err, &rejection) {
			err = mcp.OutcomeUnknown(err)
		}
		return revision, err
	}, args.Signature)
	if mcp.IsOutcomeUnknown(err) {
		return nil, err
	}
	var rejection *collaboration.CheckpointNotApplied
	if errors.As(err, &rejection) {
		result, err := collaboration.CheckpointNotAppliedResult(rejection)
		if err != nil {
			return nil, mcp.ErrInvalidInvocation
		}
		return result, nil
	}
	if errors.Is(err, collaboration.ErrInvalid) {
		return nil, mcp.ErrInvalidInvocation
	}
	if err != nil {
		return nil, tool.channel.CollaborationPublicationFailure(err)
	}
	return collaboration.PlanningRevisionResult(revision)
}

type completePlanningTool struct{ workflowMutation }

func (completePlanningTool) Definition() mcp.ToolDefinition {
	return mcp.ToolDefinition{Name: mcp.ToolCompletePlanning, Description: "Finish planning only after exact current-pair human confirmation, pending input delivery, and a fresh current repository snapshot with evidence-based relevance revalidation. Changed material commitments require a new pair and renewed confirmation. Does not itself grant implementation authority: only a separately recorded exact implement command can let the Orchestrator queue development at fenced settlement.", InputSchema: mcp.ObjectSchema(map[string]any{"operation_id": mcp.OperationIDSchema(), "revision_id": mcp.StringSchema(1, 128), "repository_commit": mcp.StringSchema(40, 64), "evidence": mcp.StringSchema(1, 32768), "material_decisions_resolved": map[string]any{"type": "boolean"}}, "operation_id", "revision_id", "repository_commit", "evidence", "material_decisions_resolved"), Class: mcp.MutationTool}
}

func (completePlanningTool) Execute(ctx context.Context, invocation mcp.Invocation) (json.RawMessage, error) {
	ports, ok := invocation.Ports.(planningCompletionPorts)
	if !ok {
		return nil, mcp.ErrToolDependency
	}
	var args struct {
		RevisionID string `json:"revision_id"`
		Commit     string `json:"repository_commit"`
		Evidence   string `json:"evidence"`
		Resolved   bool   `json:"material_decisions_resolved"`
	}
	if json.Unmarshal(invocation.Arguments, &args) != nil {
		return nil, mcp.ErrInvalidInvocation
	}
	if err := ports.CompletePlanning(ctx, invocation.OperationID, args.RevisionID, args.Commit, args.Evidence, args.Resolved); err != nil {
		if errors.Is(err, collaboration.ErrInvalid) {
			return nil, mcp.ErrInvalidInvocation
		}
		return nil, mcp.OutcomeUnknown(err)
	}
	return json.Marshal(map[string]any{"outcome": "PLANNING_READY", "revision_id": args.RevisionID, "repository_commit": args.Commit})
}

type reportBlockedTool struct{ workflowMutation }

func (reportBlockedTool) Definition() mcp.ToolDefinition {
	return mcp.ToolDefinition{Name: mcp.ToolReportBlocked, Description: "Stop autonomous work with a Human Handoff. Supply context for a concise action-first explanation; omit unknown facts. Context is reported communication only, not authority to resume.", InputSchema: mcp.ObjectSchema(map[string]any{
		"operation_id": mcp.OperationIDSchema(), "reason": mcp.StringSchema(1, 4096), "details": mcp.StringSchema(1, 65536),
		"context": mcp.ObjectSchema(map[string]any{
			"explanation": mcp.StringSchema(1, 3000), "intervention": mcp.StringSchema(1, 3000),
			"completed_work": mcp.StringSchema(1, 3000), "observations": mcp.StringSchema(1, 3000),
			"uncertainty": mcp.StringSchema(1, 3000), "evidence": mcp.StringSchema(1, 3000),
		}),
	}, "operation_id", "reason"), Class: mcp.MutationTool}
}

// The blocking outcome is recorded by the durable mutation itself; the
// orchestrator settles the Human Handoff from it.
func (reportBlockedTool) Execute(_ context.Context, invocation mcp.Invocation) (json.RawMessage, error) {
	result, err := ReportBlockedResult(invocation.Arguments)
	if err != nil {
		return nil, mcp.ErrInvalidInvocation
	}
	return result, nil
}

// ReportBlockedResult is the durable result of one report_blocked request. Live
// execution and recovery share it, so a recovered operation returns exactly
// the live result.
func ReportBlockedResult(request json.RawMessage) (json.RawMessage, error) {
	var arguments struct {
		Context *workflow.HandoffContext `json:"context,omitempty"`
		Reason  string                   `json:"reason"`
		Details string                   `json:"details"`
	}
	if json.Unmarshal(request, &arguments) != nil || strings.TrimSpace(arguments.Reason) == "" || arguments.Context.Validate() != nil {
		return nil, mcp.ErrInvalidInvocation
	}
	return json.Marshal(struct {
		Outcome string                   `json:"outcome"`
		Reason  string                   `json:"reason"`
		Details string                   `json:"details,omitempty"`
		Context *workflow.HandoffContext `json:"context,omitempty"`
	}{"BLOCKED", arguments.Reason, arguments.Details, arguments.Context})
}
