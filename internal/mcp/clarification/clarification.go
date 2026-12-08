// Package clarification is the reusable clarification capability group:
// reading frozen collaboration records, requesting clarification, assessing
// delivered human input, and resolving clarification rounds. It reaches the
// publication channel only through the bound Channel port and its Turn state
// only through registration-bound ports, so it does not depend on GitHub or on
// the legacy Workflow tools.
package clarification

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/mcp"
)

// Scope is the clarification group's view of one Turn's capability context:
// the Workflow that owns its collaboration records and the revision its
// questions are asked against.
type Scope struct {
	WorkflowID string
	HeadSHA    string
}

// ScopeSource is implemented by a capability context that carries a
// clarification Scope.
type ScopeSource interface {
	ClarificationScope() Scope
}

// ScopeOf returns the clarification Scope bound to scope. A capability
// context that carries no clarification Scope, or one without its Workflow
// owner or question revision, is rejected closed with mcp.ErrToolNotAuthorized:
// the group never reads or writes collaboration state without an owner.
func ScopeOf(scope mcp.ToolScope) (Scope, error) {
	source, ok := scope.Context.(ScopeSource)
	if !ok {
		return Scope{}, mcp.ErrToolNotAuthorized
	}
	clarificationScope := source.ClarificationScope()
	if clarificationScope.WorkflowID == "" || clarificationScope.HeadSHA == "" {
		return Scope{}, mcp.ErrToolNotAuthorized
	}
	return clarificationScope, nil
}

// Channel publishes collaboration messages, such as clarification rounds, to
// the Work Item's human-facing channel.
type Channel interface {
	// CollaborationPublisher returns the publisher of one invocation.
	CollaborationPublisher(mcp.Invocation) collaboration.Publisher
	// SignCollaborationArguments renders the channel signature into the
	// arguments to reserve. A *mcp.CallRejection is a safe tool error.
	SignCollaborationArguments(mcp.Invocation) (json.RawMessage, error)
	// ReservedCollaborationArguments normalizes the persisted arguments of a
	// reused reservation, such as a legacy reservation without a signature.
	ReservedCollaborationArguments(mcp.Invocation, json.RawMessage) json.RawMessage
	// CollaborationPublicationFailure classifies a channel delivery failure.
	CollaborationPublicationFailure(error) error
	// FailureRecordMessage renders a durable failure record that the channel
	// authored as an mcp.MutationFailure.
	FailureRecordMessage(record string) (string, bool)
	// RecoveryCollaborationPublisher returns the publisher that recovery
	// reconciles one reserved publication against, bound to the recovered
	// Turn and its reservation. An invalid reservation is
	// mcp.ErrInvalidMutationReconciliation.
	RecoveryCollaborationPublisher(mcp.Invocation, mcp.MutationReservation) (collaboration.Publisher, error)
}

// RecordPorts reads frozen collaboration records of the live Turn.
type RecordPorts interface {
	GetCollaborationRecord(ctx context.Context, workflowID, participant, turn, collection string, index, offset int) (collaboration.RecordPage, error)
}

// RejectionRecordPorts reads the immutable planning rejection receipts of the live Turn.
type RejectionRecordPorts interface {
	GetPlanningRejectionRecord(ctx context.Context, workflowID, participant, turn, rejection string, index, offset int) (collaboration.RecordPage, error)
}

// ArtifactPorts saves rendered publication artifacts of the live Turn.
type ArtifactPorts interface {
	SaveCollaborationArtifact(ctx context.Context, id string, artifact collaboration.RenderedPublication) error
}

// RequestPorts reserves a clarification round under the live Turn's fence and confirms its publication.
type RequestPorts interface {
	RequestClarification(ctx context.Context, operationID string, questions []collaboration.Question, preflight func(collaboration.Round) error) (collaboration.Round, error)
	ConfirmClarificationPublication(ctx context.Context, workflowID, roundID string, source collaboration.Source) error
}

// ResolutionPorts records clarification resolutions under the live Turn's fence.
type ResolutionPorts interface {
	ResolveClarification(ctx context.Context, operationID, roundID string, resolutions []collaboration.Resolution) error
}

// AssessmentPorts records human-input assessments under the live Turn's fence.
type AssessmentPorts interface {
	AssessHumanInput(ctx context.Context, operationID string, assessments []collaboration.Assessment) error
}

// Config composes the group.
type Config struct {
	Channel Channel
	// BindRequestDefinition optionally adapts the request_clarification
	// definition for one registration, such as an application question limit.
	BindRequestDefinition func(mcp.ToolDefinition, mcp.ToolScope) mcp.ToolDefinition
}

// Capabilities returns the group's tools by name; the composing application orders them.
func Capabilities(config Config) (map[string]mcp.Capability, error) {
	if config.Channel == nil {
		return nil, fmt.Errorf("%w: clarification channel", mcp.ErrInvalidConfiguration)
	}
	return map[string]mcp.Capability{
		mcp.ToolGetCollaborationRecord: recordTool{},
		mcp.ToolRequestClarification:   requestTool{channel: config.Channel, bind: config.BindRequestDefinition},
		mcp.ToolAssessHumanInput:       assessTool{},
		mcp.ToolResolveClarification:   resolveTool{},
	}, nil
}

// PublicationArtifacts returns the artifact saver of one invocation. It fails
// closed only when a publication needs to save an artifact.
func PublicationArtifacts(invocation mcp.Invocation) func(context.Context, string, collaboration.RenderedPublication) error {
	return func(ctx context.Context, id string, artifact collaboration.RenderedPublication) error {
		ports, ok := invocation.Ports.(ArtifactPorts)
		if !ok {
			return mcp.ErrToolDependency
		}
		if err := ports.SaveCollaborationArtifact(ctx, id, artifact); err != nil {
			return mcp.OutcomeUnknown(err)
		}
		return nil
	}
}

// WorkflowMutationMetadata is the internal collaboration resource of a
// mutation. It fails closed as ScopeOf does.
func WorkflowMutationMetadata(scope mcp.ToolScope) (mcp.MutationMetadata, error) {
	clarificationScope, err := ScopeOf(scope)
	if err != nil {
		return mcp.MutationMetadata{}, err
	}
	return mcp.MutationMetadata{ExternalService: "omnigrex", ExternalResourceID: clarificationScope.WorkflowID}, nil
}

type recordTool struct{}

func (recordTool) Definition() mcp.ToolDefinition {
	return mcp.ToolDefinition{Name: mcp.ToolGetCollaborationRecord, Description: "Read a frozen collaboration record in bounded JSON-text chunks. When collaboration_projection.retrieval_required, retrieve all human_input records before interpretation or handoff. Concatenate content chunks using next_offset; then advance next_index. Older input and rounds remain available by collection and index. planning_history counts remain frozen at preparation, even after same-Turn publication; guessed indices do not establish mutation outcome. Exception: planning_rejection reads immutable decision prerequisites by the exact rejection_id returned by publish_plan_checkpoint, including same-Turn receipts. Supply that rejection_id, index and offset; follow all next_offset/next_index links. Other collections reject rejection_id.", InputSchema: mcp.ObjectSchema(map[string]any{"collection": map[string]any{"type": "string", "enum": []string{"human_input", "human_input_history", "clarification_history", "planning_request", "planning_history", "assessment_history", "accepted_plan", "planning_rejection"}}, "rejection_id": mcp.StringSchema(1, 128), "index": mcp.IntegerSchema(0, math.MaxInt32), "offset": mcp.IntegerSchema(0, math.MaxInt32)}, "collection", "index"), Class: mcp.ReadTool}
}

func (recordTool) Execute(ctx context.Context, invocation mcp.Invocation) (json.RawMessage, error) {
	var args struct {
		Collection  string `json:"collection"`
		RejectionID string `json:"rejection_id"`
		Index       int    `json:"index"`
		Offset      int    `json:"offset"`
	}
	if json.Unmarshal(invocation.Arguments, &args) != nil {
		return nil, mcp.ErrInvalidInvocation
	}
	clarificationScope, err := ScopeOf(invocation.Scope)
	if err != nil {
		return nil, err
	}
	scope, workflowID := invocation.Scope, clarificationScope.WorkflowID
	var page collaboration.RecordPage
	if args.Collection == "planning_rejection" {
		ports, ok := invocation.Ports.(RejectionRecordPorts)
		if !ok {
			return nil, mcp.ErrToolDependency
		}
		if args.RejectionID == "" {
			return nil, mcp.ErrInvalidInvocation
		}
		page, err = ports.GetPlanningRejectionRecord(ctx, workflowID, scope.AgentParticipantID, scope.AgentTurnID, args.RejectionID, args.Index, args.Offset)
	} else {
		ports, ok := invocation.Ports.(RecordPorts)
		if !ok {
			return nil, mcp.ErrToolDependency
		}
		if args.RejectionID != "" {
			return nil, mcp.ErrInvalidInvocation
		}
		page, err = ports.GetCollaborationRecord(ctx, workflowID, scope.AgentParticipantID, scope.AgentTurnID, args.Collection, args.Index, args.Offset)
	}
	if errors.Is(err, collaboration.ErrInvalid) {
		return nil, mcp.ErrInvalidInvocation
	}
	if err != nil {
		return nil, mcp.ErrToolDependency
	}
	return json.Marshal(page)
}

// workflowMutation is the shared hook set of the internal collaboration mutations.
type workflowMutation struct{}

func (workflowMutation) PlanMutation(_ context.Context, invocation mcp.Invocation) (mcp.MutationMetadata, error) {
	return WorkflowMutationMetadata(invocation.Scope)
}

func (workflowMutation) RestoreMutationReplay(_ context.Context, invocation mcp.Invocation, source mcp.MutationReservation) error {
	expected, err := WorkflowMutationMetadata(invocation.Scope)
	if err != nil {
		return err
	}
	return mcp.ValidateReplaySource(invocation, source, expected, false)
}

type requestTool struct {
	channel Channel
	bind    func(mcp.ToolDefinition, mcp.ToolScope) mcp.ToolDefinition
}

func (requestTool) Definition() mcp.ToolDefinition {
	return mcp.ToolDefinition{Name: mcp.ToolRequestClarification, Description: "Publish a new immutable clarification round on the Work Item and end this Turn in expected waiting. Use introduction for short acknowledgment/consequential implications, not a full draft. Use the returned short reference in human-facing prose and the internal round_id only in tools. Supply stable question IDs; carry unresolved questions forward and use new IDs for materially revised questions. Use empty questions only to yield to already queued human input after a handoff fence or await exact-revision confirmation of a published proposed plan. Inspect the result: status rejected / publication not_applied is nonterminal, not CLARIFICATION_WAIT. For correct_arguments_new_operation, repair the request using existing evidence and a fresh identity; keep the exact original body and explain it in introduction, or use a new ID with replaces. Identical-operation replay stays rejected. For reconcile_prior_operation, reconcile the earlier unsettled publication exactly; a fresh request cannot bypass it. Unknown effects remain on exact-operation recovery. Do not repeat sufficient human answers or post internal-error comments. This does not create a Human Handoff or authorize implementation.", InputSchema: mcp.ObjectSchema(map[string]any{"operation_id": mcp.OperationIDSchema(), "introduction": mcp.StringSchema(0, 8192), "questions": map[string]any{"type": "array", "maxItems": 50, "items": mcp.ObjectSchema(map[string]any{"id": mcp.StringSchema(1, 128), "body": mcp.StringSchema(1, 8192), "replaces": mcp.StringSchema(1, 128)}, "id", "body")}}, "operation_id", "questions"), Class: mcp.MutationTool}
}

func (tool requestTool) BindDefinition(scope mcp.ToolScope) mcp.ToolDefinition {
	if tool.bind == nil {
		return tool.Definition()
	}
	return tool.bind(tool.Definition(), scope)
}

func (tool requestTool) PrepareArguments(invocation mcp.Invocation) (json.RawMessage, error) {
	return tool.channel.SignCollaborationArguments(invocation)
}

// The reservation also binds the revision the questions were asked against.
func (requestTool) PlanMutation(_ context.Context, invocation mcp.Invocation) (mcp.MutationMetadata, error) {
	clarificationScope, err := ScopeOf(invocation.Scope)
	if err != nil {
		return mcp.MutationMetadata{}, err
	}
	return mcp.MutationMetadata{ExternalService: "omnigrex", ExternalResourceID: clarificationScope.WorkflowID, ExpectedSHA: clarificationScope.HeadSHA}, nil
}

// A definite request rejection is historical request evidence, not an effect
// bound to the retry checkout, so its revision is not compared.
func (tool requestTool) RestoreMutationReplay(ctx context.Context, invocation mcp.Invocation, source mcp.MutationReservation) error {
	expected, err := tool.PlanMutation(ctx, invocation)
	if err != nil {
		return err
	}
	return mcp.ValidateReplaySource(invocation, source, expected, collaboration.IsRequestRejection(source.Result))
}

func (tool requestTool) ReservedArguments(invocation mcp.Invocation, reserved json.RawMessage) json.RawMessage {
	return tool.channel.ReservedCollaborationArguments(invocation, reserved)
}

func (tool requestTool) FailureRecordMessage(record string) (string, bool) {
	return tool.channel.FailureRecordMessage(record)
}

func (tool requestTool) Execute(ctx context.Context, invocation mcp.Invocation) (json.RawMessage, error) {
	ports, ok := invocation.Ports.(RequestPorts)
	if !ok {
		return nil, mcp.ErrToolDependency
	}
	var request struct {
		Introduction string                   `json:"introduction"`
		Questions    []collaboration.Question `json:"questions"`
		Signature    string                   `json:"signature"`
	}
	if json.Unmarshal(invocation.Arguments, &request) != nil {
		return nil, mcp.ErrInvalidInvocation
	}
	clarificationScope, err := ScopeOf(invocation.Scope)
	if err != nil {
		return nil, err
	}
	publisher, workflowID := tool.channel.CollaborationPublisher(invocation), clarificationScope.WorkflowID
	operation := collaboration.Publication{WorkflowID: workflowID, Publisher: publisher, SaveArtifact: PublicationArtifacts(invocation), Confirm: func(ctx context.Context, id string, source collaboration.Source) error {
		if err := ports.ConfirmClarificationPublication(ctx, workflowID, id, source); err != nil {
			return mcp.OutcomeUnknown(err)
		}
		return nil
	}}
	// Authoritative question validation precedes side-effect-free rendering,
	// but failed preflight must not commit question identities or references.
	reserved, err := ports.RequestClarification(ctx, invocation.OperationID, request.Questions, func(round collaboration.Round) error {
		return publisher.Validate(collaboration.PublicationMessage{WorkflowID: workflowID, Round: round, Signature: request.Signature})
	})
	if err != nil {
		if mcp.IsOutcomeUnknown(err) {
			return nil, err
		}
		var rejection *collaboration.RequestValidationError
		if errors.As(err, &rejection) {
			return collaboration.RequestRejectionResult(rejection)
		}
		if errors.Is(err, collaboration.ErrInvalid) {
			return nil, mcp.ErrInvalidInvocation
		}
		return nil, mcp.OutcomeUnknown(err)
	}
	round, err := operation.Publish(ctx, func(context.Context) (collaboration.Round, error) { return reserved, nil }, reserved, request.Signature)
	if err != nil {
		if errors.Is(err, collaboration.ErrInvalid) {
			return nil, mcp.ErrInvalidInvocation
		}
		return nil, tool.channel.CollaborationPublicationFailure(err)
	}
	return json.Marshal(map[string]any{"outcome": "CLARIFICATION_WAIT", "round_id": round.ID, "reference": round.Reference})
}

type assessTool struct{ workflowMutation }

func (assessTool) Definition() mcp.ToolDefinition {
	return mcp.ToolDefinition{Name: mcp.ToolAssessHumanInput, Description: "Record an explicit assessment of every delivered human input before proposing a plan or completing work. Explain changed understanding, no change, or unresolved uncertainty. Link natural corrections to the exact earlier input without rewriting it. Preserve incompatible human evidence and mark uncertainty until reconciled. Set invalidate_confirmation for withdrawal or a material objection/change affecting accepted commitments. Only confirmed assessments of exact confirm-plan or implement input support planning completion; changed/qualified confirmations require a replacement pair and fresh confirmation. Reading or delivery alone is not assessment.", InputSchema: mcp.ObjectSchema(map[string]any{"operation_id": mcp.OperationIDSchema(), "assessments": map[string]any{"type": "array", "minItems": 1, "maxItems": 100, "items": mcp.ObjectSchema(map[string]any{"input_id": mcp.StringSchema(1, 128), "evidence_ids": map[string]any{"type": "array", "minItems": 1, "maxItems": 100, "items": mcp.StringSchema(1, 128)}, "disposition": map[string]any{"type": "string", "enum": []string{"changed", "unchanged", "uncertain", "confirmed"}}, "explanation": mcp.StringSchema(1, 8192), "corrects": map[string]any{"type": "array", "maxItems": 100, "items": mcp.StringSchema(1, 128)}, "invalidate_confirmation": map[string]any{"type": "boolean"}}, "input_id", "evidence_ids", "disposition", "explanation")}}, "operation_id", "assessments"), Class: mcp.MutationTool}
}

func (assessTool) Execute(ctx context.Context, invocation mcp.Invocation) (json.RawMessage, error) {
	ports, ok := invocation.Ports.(AssessmentPorts)
	if !ok {
		return nil, mcp.ErrToolDependency
	}
	var args struct {
		Assessments []collaboration.Assessment `json:"assessments"`
	}
	if json.Unmarshal(invocation.Arguments, &args) != nil {
		return nil, mcp.ErrInvalidInvocation
	}
	if err := ports.AssessHumanInput(ctx, invocation.OperationID, args.Assessments); err != nil {
		if errors.Is(err, collaboration.ErrInvalid) {
			return nil, mcp.ErrInvalidInvocation
		}
		return nil, mcp.OutcomeUnknown(err)
	}
	return json.Marshal(map[string]any{"recorded": true})
}

type resolveTool struct{ workflowMutation }

func (resolveTool) Definition() mcp.ToolDefinition {
	return mcp.ToolDefinition{Name: mcp.ToolResolveClarification, Description: "Record explicit interpretation of delivered human responses for individual questions. Evidence must be delivered, owned by this Participant, and scoped to the exact question through its round or an explicit permitted correction relationship. For materially revised questions use the governing current answer; older answers to replaced question IDs remain history, not automatic approval. Preserve explicit assessment/correction links for historical changes. Inspect recorded: false / application: not_applied as definite batch rejection, not a resolution. Correct arguments under a fresh operation identity without asking the human to repeat a sufficient answer. Identical-operation replay returns the rejection, not a repaired attempt. Unknown outcomes require exact-operation reconciliation, never a fresh-ID bypass; frozen history absence is not outcome proof. Leave incomplete, ambiguous or conflicting questions unresolved and ask again before dependent action.", InputSchema: mcp.ObjectSchema(map[string]any{"operation_id": mcp.OperationIDSchema(), "round_id": mcp.StringSchema(1, 128), "resolutions": map[string]any{"type": "array", "minItems": 1, "maxItems": 50, "items": mcp.ObjectSchema(map[string]any{"question_id": mcp.StringSchema(1, 128), "response_ids": map[string]any{"type": "array", "maxItems": 100, "items": mcp.StringSchema(1, 128)}, "explanation": mcp.StringSchema(1, 8192), "obsolete": map[string]any{"type": "boolean"}}, "question_id", "response_ids", "explanation")}}, "operation_id", "round_id", "resolutions"), Class: mcp.MutationTool}
}

func (resolveTool) Execute(ctx context.Context, invocation mcp.Invocation) (json.RawMessage, error) {
	ports, ok := invocation.Ports.(ResolutionPorts)
	if !ok {
		return nil, mcp.ErrToolDependency
	}
	var request struct {
		RoundID     string                     `json:"round_id"`
		Resolutions []collaboration.Resolution `json:"resolutions"`
	}
	if json.Unmarshal(invocation.Arguments, &request) != nil {
		return nil, mcp.ErrInvalidInvocation
	}
	if err := ports.ResolveClarification(ctx, invocation.OperationID, request.RoundID, request.Resolutions); err != nil {
		if mcp.IsOutcomeUnknown(err) {
			return nil, err
		}
		var rejection *collaboration.ResolutionValidationError
		if errors.As(err, &rejection) {
			return collaboration.ResolutionRejectionResult(rejection)
		}
		if errors.Is(err, collaboration.ErrInvalid) {
			return nil, mcp.ErrInvalidInvocation
		}
		return nil, mcp.OutcomeUnknown(err)
	}
	return json.Marshal(map[string]any{"round_id": request.RoundID, "recorded": true})
}
