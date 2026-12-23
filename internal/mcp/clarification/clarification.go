// Package clarification is the reusable clarification capability group:
// reading frozen collaboration records, requesting clarification, assessing
// delivered human input, and resolving clarification rounds. It reaches the
// publication channel only through the bound Channel port and its Turn state
// only through registration-bound ports, so it does not depend on GitHub.
package clarification

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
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

// ArtifactPorts saves rendered publication artifacts of the live Turn.
type ArtifactPorts interface {
	SaveCollaborationArtifact(ctx context.Context, id string, artifact collaboration.RenderedPublication) error
}

// RequestPorts reserves a clarification round under the live Turn's fence and confirms its publication.
type RequestPorts interface {
	RequestClarification(ctx context.Context, operationID, introduction string, questions []collaboration.Question, preflight func(collaboration.Round) error) (collaboration.Round, error)
	ConfirmClarificationPublication(ctx context.Context, workflowID, roundID string, source collaboration.Source) error
}

// TurnAdmissionPorts are the optional Ports through which the composing
// coordinator refuses a new clarification request of a Turn whose work it
// no longer admits, such as one of an activation that a Human Handoff
// ended (V5 r2 E2), before the request is reserved, so a refused request is
// never published. A refusal is a *mcp.CallRejection with the
// coordinator's agent-visible message; any other error is a dependency
// failure. Ports without them admit every request.
type TurnAdmissionPorts interface {
	AdmitTurnMutation(context.Context) error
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

// QuestionLimit is the platform bound of one clarification round that the
// collaboration model and its stores enforce.
const QuestionLimit = 50

// BindQuestionLimit advertises QuestionLimit in prose instead of as a schema
// bound, as a Config.BindRequestDefinition. Pi validates discovered schemas
// before execute, so a hard count bound would mask the server-owned
// actionable admission rejection of a count mistake. Item validation stays;
// the limit is enforced under the Turn's fence.
func BindQuestionLimit(definition mcp.ToolDefinition, _ mcp.ToolScope) mcp.ToolDefinition {
	definition.InputSchema = maps.Clone(definition.InputSchema)
	properties := maps.Clone(definition.InputSchema["properties"].(map[string]any))
	questions := maps.Clone(properties["questions"].(map[string]any))
	delete(questions, "maxItems")
	properties["questions"] = questions
	definition.InputSchema["properties"] = properties
	definition.Description += fmt.Sprintf(" This Role may submit at most %d questions; count mistakes return actionable admission rejection.", QuestionLimit)
	return definition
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
	return mcp.ToolDefinition{Name: mcp.ToolGetCollaborationRecord, Description: "Read a frozen collaboration record in bounded JSON-text chunks. When collaboration_projection.retrieval_required, retrieve all human_input records before interpretation or handoff. Concatenate content chunks using next_offset; then advance next_index. Older input, rounds and assessments remain available by collection and index. Counts remain frozen at preparation, even after same-Turn publication; guessed indices do not establish mutation outcome.", InputSchema: mcp.ObjectSchema(map[string]any{"collection": map[string]any{"type": "string", "enum": []string{"human_input", "human_input_history", "clarification_history", "assessment_history"}}, "index": mcp.IntegerSchema(0, math.MaxInt32), "offset": mcp.IntegerSchema(0, math.MaxInt32)}, "collection", "index"), Class: mcp.ReadTool}
}

func (recordTool) Execute(ctx context.Context, invocation mcp.Invocation) (json.RawMessage, error) {
	var args struct {
		Collection string `json:"collection"`
		Index      int    `json:"index"`
		Offset     int    `json:"offset"`
	}
	if json.Unmarshal(invocation.Arguments, &args) != nil {
		return nil, mcp.ErrInvalidInvocation
	}
	clarificationScope, err := ScopeOf(invocation.Scope)
	if err != nil {
		return nil, err
	}
	ports, ok := invocation.Ports.(RecordPorts)
	if !ok {
		return nil, mcp.ErrToolDependency
	}
	scope := invocation.Scope
	page, err := ports.GetCollaborationRecord(ctx, clarificationScope.WorkflowID, scope.AgentParticipantID, scope.AgentTurnID, args.Collection, args.Index, args.Offset)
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
	return mcp.ToolDefinition{Name: mcp.ToolRequestClarification, Description: "Publish a new immutable clarification round on the Work Item to ask a human. After it is published, end the Stage by declaring its needs_human_input outcome with complete_stage; the Stage continues in a new Turn of this Session once a human answers, with the answers delivered to that Turn. Use introduction for short acknowledgment/consequential implications, not a full draft. Use the returned short reference in human-facing prose and the internal round_id only in tools. Supply stable question IDs; carry unresolved questions forward unchanged in body, options with their order, and recommendation, and give a question with any change a new ID with replaces. When a question has a few known answers, offer them as its options, and name the one you recommend, if any, in recommended; the human may choose one, write something else, or leave the question open, and a recommendation is never an answer. A request without questions is always rejected: to yield to human input that arrived after this Turn started, declare the Stage's needs_human_input outcome with complete_stage instead, and the Stage continues at once in a new Turn of this Session with that input delivered. A request in a Stage that defines no needs_human_input outcome is rejected, because that Stage cannot pause for answers. Inspect the result: status rejected / publication not_applied is nonterminal: nothing was asked, so no answer will come for it. For correct_arguments_new_operation, repair the request using existing evidence and a fresh identity; keep the exact original body, options, and recommendation and explain it in introduction, or use a new ID with replaces. Identical-operation replay stays rejected. For yield_with_complete_stage_needs_human_input, ask a question or declare needs_human_input. For continue_without_asking, go on without asking, or finish the Stage with one of its outcomes. For reconcile_prior_operation, reconcile the earlier unsettled publication exactly; a fresh request cannot bypass it. Unknown effects remain on exact-operation recovery. Do not repeat sufficient human answers or post internal-error comments. This does not create a Human Handoff.", InputSchema: mcp.ObjectSchema(map[string]any{"operation_id": mcp.OperationIDSchema(), "introduction": mcp.StringSchema(0, 8192), "questions": map[string]any{"type": "array", "maxItems": 50, "items": questionSchema()}}, "operation_id", "questions"), Class: mcp.MutationTool}
}

// questionSchema is the schema of one question. The bounds of the options are
// in prose, because a bound in the schema would mask the rejection that names
// the question to correct (BindQuestionLimit).
func questionSchema() map[string]any {
	text := map[string]any{"type": "string"}
	return mcp.ObjectSchema(map[string]any{
		"id": mcp.StringSchema(1, 128), "body": mcp.StringSchema(1, 8192), "replaces": mcp.StringSchema(1, 128),
		"options": map[string]any{
			"type": "array", "items": mcp.ObjectSchema(map[string]any{"id": text, "label": text}, "id", "label"),
			"description": fmt.Sprintf("The answers to choose from, at most %d. Each id has 1 to %d characters and each label, which the human sees exactly as written and not as Markdown, is one line of at most %d characters; both are unique in the question.",
				collaboration.MaxOptions, collaboration.MaxOptionIDLength, collaboration.MaxOptionLabelLength),
		},
		"recommended": map[string]any{"type": "string", "description": "The id of the option you recommend. Say why in the body."},
	}, "id", "body")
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

// AdmitMutation asks the coordinator to admit the Turn's new clarification
// request (TurnAdmissionPorts).
func (requestTool) AdmitMutation(ctx context.Context, invocation mcp.Invocation) error {
	turn, ok := invocation.Ports.(TurnAdmissionPorts)
	if !ok {
		return nil
	}
	if err := turn.AdmitTurnMutation(ctx); err != nil {
		var rejection *mcp.CallRejection
		if errors.As(err, &rejection) && rejection.Message != "" {
			return rejection
		}
		return mcp.ErrToolDependency
	}
	return nil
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
	reserved, err := ports.RequestClarification(ctx, invocation.OperationID, request.Introduction, request.Questions, func(round collaboration.Round) error {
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
	return mcp.ToolDefinition{Name: mcp.ToolAssessHumanInput, Description: "Record an explicit assessment of every delivered human input before declaring any Stage outcome with complete_stage, which refuses while a delivered input is unassessed. Explain changed understanding, no change, or unresolved uncertainty. Link natural corrections to the exact earlier input without rewriting it. Preserve incompatible human evidence and mark uncertainty until reconciled. Reading or delivery alone is not assessment.", InputSchema: mcp.ObjectSchema(map[string]any{"operation_id": mcp.OperationIDSchema(), "assessments": map[string]any{"type": "array", "minItems": 1, "maxItems": 100, "items": mcp.ObjectSchema(map[string]any{"input_id": mcp.StringSchema(1, 128), "evidence_ids": map[string]any{"type": "array", "minItems": 1, "maxItems": 100, "items": mcp.StringSchema(1, 128)}, "disposition": map[string]any{"type": "string", "enum": []string{"changed", "unchanged", "uncertain"}}, "explanation": mcp.StringSchema(1, 8192), "corrects": map[string]any{"type": "array", "maxItems": 100, "items": mcp.StringSchema(1, 128)}}, "input_id", "evidence_ids", "disposition", "explanation")}}, "operation_id", "assessments"), Class: mcp.MutationTool}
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
