// Package completestage is the generic complete_stage MCP capability of the
// configurable coordinator (phase-two plan section 3.5, Q5, Q18): a Turn
// declares one named outcome of its Stage with a bounded summary. The
// coordinator, through the registration-bound Ports of the Turn, resolves the
// outcome against the Stage of the Attempt's Definition snapshot and the
// Turn's Role, and verifies the outcome kind's evidence contract against
// what is observed on GitHub, never against the agent's claim: the Change
// Proposal through this capability's GitHub provider, and a review through
// the Ports' ReviewPorts, and the clarification state, which holds the
// unassessed human inputs that refuse every declaration (decision 0062) and
// the pending and uncertain ones that refuse a non-waiting outcome, through
// the Ports' ClarificationPorts. The mutation is idempotent by its operation id through
// the gateway's ledger, and the declaration records the operation that made
// it, so a lost execution's declaration reconciles from the coordinator's
// record.
package completestage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
)

// ToolName is the tool's name in Role Policies and grants.
const ToolName = "complete_stage"

// MaxSummaryLength bounds the summary, which is reported text and never
// parsed as a command or trigger (Q18).
const MaxSummaryLength = 4000

// ErrAlreadyDeclared reports a second declaration in one activation.
var ErrAlreadyDeclared = errors.New("the activation already declared its outcome")

// Request is one declaration a Turn makes: the reservation ID of its
// complete_stage operation (mcp.Invocation.OperationID), the outcome, and
// the bounded summary.
type Request struct{ OperationID, Outcome, Summary string }

// Recorded is the declaration recorded on a Turn's activation: the resolved
// Declaration with its verified head, the summary, and the operation that
// recorded it.
type Recorded struct {
	Declaration          definition.Declaration
	Summary, OperationID string
}

// Ports are the coordinator's registration-bound ports of one Turn, and the
// recovery ports of a Turn whose execution ended.
type Ports interface {
	// CompleteStage resolves, verifies, and records request on the Turn's
	// activation, fenced by the Turn's execution authority; the recorded
	// outcome declared again is returned again. Its failures are
	// definition.ErrUnknownOutcome, definition.ErrOutcomeNotAuthorized,
	// definition.ErrOutcomeEvidence, definition.ErrHumanInputUnassessed,
	// definition.ErrHumanInputPending, definition.ErrHumanInputUncertain,
	// ErrAlreadyDeclared, the fence's
	// execution.ErrAuthorityLost, or dependency failures. A record whose
	// commit outcome is unknown is classified with mcp.OutcomeUnknown.
	CompleteStage(ctx context.Context, request Request, evidence definition.Evidence) (definition.Declaration, error)
	// Recorded reads the declaration recorded on the Turn's activation;
	// found is false when it recorded none.
	Recorded(ctx context.Context) (recorded Recorded, found bool, err error)
}

// ReviewPorts are the optional Ports that observe the review evidence of a
// declaration (Q5): the native reviews of the Work Item's Change Proposal by
// Reviewer authority. Ports without them serve no review outcome, so its
// declaration fails closed. An observation that no review can be evidence
// of the declaration, such as one for an activation without a review
// watermark of the associated Change Proposal, wraps
// definition.ErrOutcomeEvidence.
type ReviewPorts interface {
	ObserveReview(ctx context.Context) (definition.ReviewEvidence, error)
}

// BoundPorts are the optional Ports of a Turn bound to a Change Proposal
// (Q20): the reference of the Pull Request the Turn is bound to, with the
// refs it carries, as the coordinator bound it. A Turn of a Work Item
// without an association is bound to the Change Proposal it adopted, with
// the refs of the GitHub read that adopted it, so a declaration that
// publishes it associates them as one that open_pr opened does (decision
// D2, V5 r4 K1). Ports without them leave the refs of a bound Pull Request
// empty.
type BoundPorts interface {
	BoundChangeProposal() (reference PullRequest, bound bool)
}

// ClarificationPorts are the optional Ports that observe the clarification
// evidence of a declaration from the durable clarification state (Q18,
// decision 0062). Ports without them cannot show that every delivered human
// input was assessed, so every declaration fails closed.
type ClarificationPorts interface {
	ObserveClarification(ctx context.Context) (definition.ClarificationEvidence, error)
}

// integration names the GitHub integration in a Change Proposal reference.
const integration = "github"

// PullRequest is the GitHub reference of a Work Item's Change Proposal,
// which a change_proposal_published declaration associates with the Work
// Item (Q20). HeadRef, BaseRef, and BaseRepositoryID are the head and base
// branches and the base repository the Pull Request was opened with
// (open_pr), the durable values every read of its checks verifies it
// against (decision D2); a reference of a Pull Request that the Turn did
// not open carries those of the reference it was bound to (BoundPorts),
// and leaves them empty without one.
type PullRequest struct {
	ID               int64  `json:"pull_request_id"`
	Number           int64  `json:"number"`
	HeadRef          string `json:"head_ref,omitempty"`
	BaseRef          string `json:"base_ref,omitempty"`
	BaseRepositoryID int64  `json:"base_repository_id,omitempty"`
}

type pullRequestReference struct {
	Integration string `json:"integration"`
	PullRequest
}

// EncodePullRequest returns the Change Proposal reference of a Pull Request.
func EncodePullRequest(pullRequest PullRequest) ([]byte, error) {
	return json.Marshal(pullRequestReference{Integration: integration, PullRequest: pullRequest})
}

// DecodePullRequest reads a Change Proposal reference of the GitHub
// integration.
func DecodePullRequest(reference []byte) (PullRequest, error) {
	var decoded pullRequestReference
	if err := json.Unmarshal(reference, &decoded); err != nil || decoded.Integration != integration || decoded.ID <= 0 || decoded.Number <= 0 {
		return PullRequest{}, fmt.Errorf("the Change Proposal reference %s is not a GitHub Pull Request", reference)
	}
	return decoded.PullRequest, nil
}

// New returns the complete_stage capability, which observes Change Proposal
// evidence through github.
func New(github *mcpgithub.Provider) (mcp.Capability, error) {
	if github == nil {
		return nil, fmt.Errorf("%w: complete_stage needs the GitHub capability provider", mcp.ErrInvalidConfiguration)
	}
	return tool{github: github}, nil
}

type tool struct {
	github *mcpgithub.Provider
}

func (tool) Definition() mcp.ToolDefinition {
	return mcp.ToolDefinition{
		Name: ToolName,
		Description: "Complete the current Stage by declaring one of its named outcomes, as the Stage instructions list them, " +
			"with a short summary of the work. Omnigrex checks the outcome against your Role and verifies its evidence, " +
			"such as the published Change Proposal; declare it only after that evidence exists. Declare at most one outcome per Turn.",
		InputSchema: mcp.ObjectSchema(map[string]any{
			"operation_id": mcp.OperationIDSchema(),
			"outcome":      map[string]any{"type": "string", "minLength": 1, "maxLength": 64, "pattern": `^[a-z][a-z0-9_]*$`},
			"summary":      mcp.StringSchema(1, MaxSummaryLength),
		}, "operation_id", "outcome", "summary"),
		Class: mcp.MutationTool,
	}
}

// metadata is the internal coordinator resource of a declaration: the Work
// Item whose activation it completes. A live Turn's scope names it as its
// GitHub WorkflowID, and a recovered Turn's scope as its GitHub Recovery's.
func metadata(scope mcp.ToolScope) mcp.MutationMetadata {
	workItem := mcpgithub.TurnScopeOf(scope).WorkflowID
	if recovery, recovered := mcpgithub.RecoveryOf(scope); recovered {
		workItem = recovery.WorkflowID
	}
	return mcp.MutationMetadata{ExternalService: "omnigrex", ExternalResourceID: workItem}
}

func (tool tool) PlanMutation(_ context.Context, invocation mcp.Invocation) (mcp.MutationMetadata, error) {
	if err := tool.github.ValidateInvocation(invocation, tool.Definition()); err != nil {
		return mcp.MutationMetadata{}, err
	}
	return metadata(invocation.Scope), nil
}

// RestoreMutationReplay validates the ancestor declaration; a declaration
// restores no capability state.
func (tool tool) RestoreMutationReplay(_ context.Context, invocation mcp.Invocation, source mcp.MutationReservation) error {
	if err := tool.github.ValidateInvocation(invocation, tool.Definition()); err != nil {
		return err
	}
	return mcp.ValidateReplaySource(invocation, source, metadata(invocation.Scope), false)
}

func (tool tool) Execute(ctx context.Context, invocation mcp.Invocation) (json.RawMessage, error) {
	if err := tool.github.ValidateInvocation(invocation, tool.Definition()); err != nil {
		return nil, err
	}
	ports, ok := invocation.Ports.(Ports)
	if !ok {
		return nil, mcp.ErrToolDependency
	}
	var arguments struct {
		Outcome string `json:"outcome"`
		Summary string `json:"summary"`
	}
	if json.Unmarshal(invocation.Arguments, &arguments) != nil {
		return nil, mcp.ErrInvalidInvocation
	}
	request := Request{OperationID: invocation.OperationID, Outcome: arguments.Outcome, Summary: arguments.Summary}
	declaration, err := ports.CompleteStage(ctx, request, evidence{github: tool.github, invocation: invocation, ports: ports})
	if err != nil {
		return nil, classify(err)
	}
	return result(declaration)
}

// ReconcileMutation implements mcp.MutationReconciler. It reads the
// declaration the coordinator recorded on the Turn's activation and never
// declares: the operation is FOUND when it recorded the declaration, and
// DEFINITELY_FAILED when the activation recorded another operation's
// declaration or none, because the lost execution's write is fenced by its
// authority and can no longer commit. A record that cannot be read proves
// nothing and is returned as an error.
func (tool tool) ReconcileMutation(ctx context.Context, invocation mcp.Invocation, reservation mcp.MutationReservation) (mcp.MutationReconciliation, error) {
	if reservation.ID != invocation.OperationID || reservation.Metadata != metadata(invocation.Scope) {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidInvocation
	}
	ports, ok := invocation.Ports.(Ports)
	if !ok {
		return mcp.MutationReconciliation{}, mcp.ErrToolDependency
	}
	recorded, found, err := ports.Recorded(ctx)
	if err != nil {
		return mcp.MutationReconciliation{}, fmt.Errorf("read the recorded Stage declaration: %w", err)
	}
	switch {
	case !found:
		return mcp.MutationReconciliation{Disposition: mcp.ReconciliationDefinitelyFailed, LastError: "the activation recorded no declaration"}, nil
	case recorded.OperationID != invocation.OperationID:
		return mcp.MutationReconciliation{Disposition: mcp.ReconciliationDefinitelyFailed, LastError: "the activation recorded another operation's declaration"}, nil
	}
	encoded, err := result(recorded.Declaration)
	if err != nil {
		return mcp.MutationReconciliation{}, err
	}
	return mcp.MutationReconciliation{Disposition: mcp.ReconciliationFound, Result: encoded}, nil
}

// result is the tool result of a declaration.
func result(declaration definition.Declaration) (json.RawMessage, error) {
	return json.Marshal(struct {
		Outcome     string `json:"outcome"`
		Kind        string `json:"kind"`
		EndsAttempt bool   `json:"ends_attempt"`
	}{declaration.Outcome, declaration.Kind, declaration.EndsAttempt})
}

func (tool) FailureRecordMessage(record string) (string, bool) {
	for _, known := range failures {
		if record == known.code {
			return known.message, true
		}
	}
	return "", false
}

// failure is a definite declaration failure with a fixed agent-visible
// message; its durable record is its code.
type failure struct {
	cause         error
	code, message string
}

func (failure failure) Error() string         { return failure.code }
func (failure failure) FailureCode() string   { return failure.code }
func (failure failure) ToolMessage() string   { return failure.message }
func (failure failure) FailureDetails() []any { return nil }

var failures = []failure{
	{definition.ErrUnknownOutcome, "stage_outcome_unknown", "The current Stage defines no such outcome; declare one of the outcomes its instructions list."},
	{definition.ErrOutcomeNotAuthorized, "stage_outcome_not_authorized", "Your Role may not declare this outcome."},
	{definition.ErrOutcomeEvidence, "stage_outcome_evidence_missing", "The outcome's evidence does not hold yet, such as an open Change Proposal at the head you published; establish it and declare again."},
	{definition.ErrHumanInputUnassessed, "stage_human_input_unassessed", "A human input delivered to you is not assessed yet; assess every delivered input with assess_human_input and declare again."},
	{definition.ErrHumanInputPending, "stage_human_input_pending", "Human input for you arrived during this Turn and is not delivered to you yet; yield to it by declaring the Stage's needs_human_input outcome, which continues at once with the input delivered."},
	{definition.ErrHumanInputUncertain, "stage_human_input_uncertain", "Your assessment of a human input is uncertain; resolve it before declaring this outcome: ask with request_clarification and wait, or assess the input again with assess_human_input."},
	{ErrAlreadyDeclared, "stage_outcome_already_declared", "This Turn already declared its Stage outcome."},
}

// HumanInputRefusal returns the agent-visible message with which
// complete_stage refuses a declaration for err, when err is one of the
// human input fences of definition.ClarificationEvidence, so another verdict
// fenced by the same evidence, such as a native review, is refused in the
// same words.
func HumanInputRefusal(err error) (string, bool) {
	for _, known := range failures {
		if (known.cause == definition.ErrHumanInputUnassessed || known.cause == definition.ErrHumanInputPending || known.cause == definition.ErrHumanInputUncertain) && errors.Is(err, known.cause) {
			return known.message, true
		}
	}
	return "", false
}

func classify(err error) error {
	for _, known := range failures {
		if errors.Is(err, known.cause) {
			return known
		}
	}
	// A record whose outcome is unknown may have been stored: it stays
	// unresolved, so the gateway keeps the reservation UNKNOWN for
	// reconciliation instead of failing it definitely.
	if mcp.IsOutcomeUnknown(err) || errors.Is(err, mcp.ErrToolPrecondition) || errors.Is(err, mcp.ErrInvalidInvocation) || errors.Is(err, mcp.ErrToolNotAuthorized) {
		return err
	}
	return mcp.ErrToolDependency
}

// evidence observes the evidence of one declaration.
type evidence struct {
	github     *mcpgithub.Provider
	invocation mcp.Invocation
	ports      Ports
}

// ChangeProposal observes the Change Proposal this Turn's own publications
// opened or restored, or, for a Turn bound to the Work Item's Change
// Proposal, such as a fix after a change request, or to one it adopted, the
// bound one once the Turn's publications moved its head (Q20): its current
// state through the Role Policy's credential for complete_stage, and the
// head Omnigrex published for the Turn. Its reference carries the refs
// open_pr verified, or the bound reference's (BoundPorts).
func (evidence evidence) ChangeProposal(ctx context.Context) (definition.ChangeProposalEvidence, error) {
	scope := evidence.invocation.Scope
	published := evidence.github.PublishedPullRequest(scope)
	reference := PullRequest{}
	if published != nil {
		// open_pr opened it from the Turn's branch onto the default branch
		// of the Turn's repository, and verified both.
		turn := mcpgithub.TurnScopeOf(scope)
		reference.HeadRef, reference.BaseRef, reference.BaseRepositoryID = turn.Branch, turn.DefaultBranch, turn.Repository.ID
	}
	if bound := mcpgithub.TurnScopeOf(scope); published == nil && bound.PullRequest != nil && evidence.github.PublishedHead(scope) != bound.HeadSHA {
		pullRequest := *bound.PullRequest
		published = &pullRequest
		if ports, ok := evidence.ports.(BoundPorts); ok {
			if bound, found := ports.BoundChangeProposal(); found && bound.ID == pullRequest.ID && bound.Number == pullRequest.Number {
				reference.HeadRef, reference.BaseRef, reference.BaseRepositoryID = bound.HeadRef, bound.BaseRef, bound.BaseRepositoryID
			}
		}
	}
	if published == nil {
		return definition.ChangeProposalEvidence{}, nil
	}
	observation, err := evidence.github.Observe(ctx, evidence.invocation)
	if err != nil {
		return definition.ChangeProposalEvidence{}, err
	}
	pullRequest, err := observation.PullRequest(ctx, published.Number)
	if err != nil {
		return definition.ChangeProposalEvidence{}, err
	}
	if pullRequest.ID != published.ID {
		return definition.ChangeProposalEvidence{}, nil
	}
	reference.ID, reference.Number = published.ID, published.Number
	encoded, err := EncodePullRequest(reference)
	if err != nil {
		return definition.ChangeProposalEvidence{}, err
	}
	return definition.ChangeProposalEvidence{
		Associated: true, Open: pullRequest.State == "open" && !pullRequest.Merged,
		Head: pullRequest.Head.SHA, PublishedHead: evidence.github.PublishedHead(evidence.invocation.Scope), Reference: encoded,
	}, nil
}

// Review observes the review evidence through the Ports' ReviewPorts.
func (evidence evidence) Review(ctx context.Context) (definition.ReviewEvidence, error) {
	reviews, ok := evidence.ports.(ReviewPorts)
	if !ok {
		return definition.ReviewEvidence{}, mcp.ErrToolDependency
	}
	return reviews.ObserveReview(ctx)
}

// Clarification observes the clarification evidence through the Ports'
// ClarificationPorts.
func (evidence evidence) Clarification(ctx context.Context) (definition.ClarificationEvidence, error) {
	clarification, ok := evidence.ports.(ClarificationPorts)
	if !ok {
		return definition.ClarificationEvidence{}, mcp.ErrToolDependency
	}
	return clarification.ObserveClarification(ctx)
}
