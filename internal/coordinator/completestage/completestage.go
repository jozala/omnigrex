// Package completestage is the generic complete_stage MCP capability of the
// configurable coordinator (phase-two plan section 3.5, Q5, Q18): a Turn
// declares one named outcome of its Stage with a bounded summary and,
// optionally, a long Stage output, a Markdown document such as a plan
// (M6-Q5). The
// coordinator, through the registration-bound Ports of the Turn, resolves the
// outcome against the Stage of the Attempt's Definition snapshot and the
// Turn's Role, and verifies the outcome kind's evidence contract against
// what is observed through the integration provider, never against the
// agent's claim: the Change Proposal through this capability's Provider, a
// review through the Ports' ReviewPorts, and the clarification state, which
// holds the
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
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/mcp"
)

// ToolName is the tool's name in Role Policies and grants.
const ToolName = "complete_stage"

// MaxSummaryLength bounds the summary, which is reported text and never
// parsed as a command or trigger (Q18).
const MaxSummaryLength = definition.MaxSummaryLength

// MaxOutputLength bounds the Stage output in bytes of UTF-8 (M6-Q5): a
// longer output is rejected, never cut.
const MaxOutputLength = definition.MaxOutputLength

// ErrAlreadyDeclared reports a second declaration in one activation.
var ErrAlreadyDeclared = errors.New("the activation already declared its outcome")

// ErrDeclaredDifferently reports a new declaration of the outcome that the
// activation already declared, with another summary or Stage output: the
// recorded declaration never changes.
var ErrDeclaredDifferently = errors.New("the activation already declared this outcome with another summary or output")

// Request is one declaration a Turn makes: the reservation ID of its
// complete_stage operation (mcp.Invocation.OperationID), the outcome, the
// bounded summary, and the Stage output, "" for none (M6-Q5), each without
// control characters but line feeds and tabs. Refreshed is the
// default-branch commit that the Turn's latest refresh_default_branch
// installed in its workspace, as the provider observed it, or "" when the
// Turn refreshed none; a plan revision records it as the commit the Turn
// investigated (M6-Q6).
type Request struct{ OperationID, Outcome, Summary, Output, Refreshed string }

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
	// definition.ErrOutcomeEvidence, definition.ErrOutputRequired, a
	// definition.OutputTooLargeError, definition.ErrHumanInputUnassessed,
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

// ClarificationPorts are the optional Ports that observe the clarification
// evidence of a declaration from the durable clarification state (Q18,
// decision 0062). Ports without them cannot show that every delivered human
// input was assessed, so every declaration fails closed.
type ClarificationPorts interface {
	ObserveClarification(ctx context.Context) (definition.ClarificationEvidence, error)
}

// Provider is what complete_stage reads through the integration provider
// whose MCP group serves the Turn's scope.
type Provider interface {
	// ValidateInvocation validates an invocation of the tool against its
	// definition, as the provider's group validates its own tools'.
	ValidateInvocation(invocation mcp.Invocation, tool mcp.ToolDefinition) error
	// WorkItem names the Work Item of a live or a recovered Turn's scope,
	// whose activation a declaration completes.
	WorkItem(scope mcp.ToolScope) string
	// RefreshedDefaultBranch returns the default-branch commit that the
	// latest refresh_default_branch of the Turn of scope installed in its
	// workspace, or "" when it refreshed none (Request.Refreshed).
	RefreshedDefaultBranch(scope mcp.ToolScope) string
	// ObserveChangeProposal observes the Change Proposal evidence of a
	// declaration (Q20): the Change Proposal this Turn's own publications
	// opened or restored, or, for a Turn bound to the Work Item's Change
	// Proposal or to one it adopted, the bound one once the Turn's
	// publications moved its head, with the provider's reference of it, or
	// none.
	ObserveChangeProposal(ctx context.Context, invocation mcp.Invocation) (definition.ChangeProposalEvidence, error)
}

// New returns the complete_stage capability, which observes Change Proposal
// evidence through provider.
func New(provider Provider) (mcp.Capability, error) {
	if provider == nil {
		return nil, fmt.Errorf("%w: complete_stage needs the integration provider of its scope", mcp.ErrInvalidConfiguration)
	}
	return tool{provider: provider}, nil
}

type tool struct {
	provider Provider
}

func (tool) Definition() mcp.ToolDefinition {
	return mcp.ToolDefinition{
		Name: ToolName,
		Description: "Complete the current Stage by declaring one of its named outcomes, as the Stage instructions list them, " +
			"with a short summary of the work and, when the Stage produces a document such as a plan or a report, that document as the output. " +
			"Omnigrex checks the outcome against your Role and verifies its evidence, " +
			"such as the published Change Proposal; declare it only after that evidence exists. Declare at most one outcome per Turn.",
		InputSchema: mcp.ObjectSchema(map[string]any{
			"operation_id": mcp.OperationIDSchema(),
			"outcome":      map[string]any{"type": "string", "minLength": 1, "maxLength": 64, "pattern": `^[a-z][a-z0-9_]*$`},
			"summary":      mcp.StringSchema(1, MaxSummaryLength),
			"output": map[string]any{
				"type": "string",
				"description": fmt.Sprintf("The Stage's output: a Markdown document of at most %d bytes of UTF-8, which the outcome's actions may publish whole, "+
					"such as a plan; required by a plan_published outcome. A longer output, or one too large to publish once rendered, is rejected, never cut.", MaxOutputLength),
			},
		}, "operation_id", "outcome", "summary"),
		Class: mcp.MutationTool,
	}
}

// metadata is the internal coordinator resource of a declaration: the Work
// Item whose activation it completes, as the provider names it from a live
// or a recovered Turn's scope.
func (tool tool) metadata(scope mcp.ToolScope) mcp.MutationMetadata {
	return mcp.MutationMetadata{ExternalService: "omnigrex", ExternalResourceID: tool.provider.WorkItem(scope)}
}

func (tool tool) PlanMutation(_ context.Context, invocation mcp.Invocation) (mcp.MutationMetadata, error) {
	if err := tool.provider.ValidateInvocation(invocation, tool.Definition()); err != nil {
		return mcp.MutationMetadata{}, err
	}
	return tool.metadata(invocation.Scope), nil
}

// RestoreMutationReplay validates the ancestor declaration; a declaration
// restores no capability state.
func (tool tool) RestoreMutationReplay(_ context.Context, invocation mcp.Invocation, source mcp.MutationReservation) error {
	if err := tool.provider.ValidateInvocation(invocation, tool.Definition()); err != nil {
		return err
	}
	return mcp.ValidateReplaySource(invocation, source, tool.metadata(invocation.Scope), false)
}

func (tool tool) Execute(ctx context.Context, invocation mcp.Invocation) (json.RawMessage, error) {
	if err := tool.provider.ValidateInvocation(invocation, tool.Definition()); err != nil {
		return nil, err
	}
	ports, ok := invocation.Ports.(Ports)
	if !ok {
		return nil, mcp.ErrToolDependency
	}
	var arguments struct {
		Outcome string `json:"outcome"`
		Summary string `json:"summary"`
		Output  string `json:"output"`
	}
	if json.Unmarshal(invocation.Arguments, &arguments) != nil {
		return nil, mcp.ErrInvalidInvocation
	}
	summary := sanitized(arguments.Summary)
	if strings.TrimSpace(summary) == "" {
		return nil, mcp.ErrInvalidInvocation
	}
	if len(arguments.Output) > MaxOutputLength {
		return nil, classify(errOutputTooLong)
	}
	request := Request{
		OperationID: invocation.OperationID, Outcome: arguments.Outcome, Summary: summary, Output: sanitized(arguments.Output),
		Refreshed: tool.provider.RefreshedDefaultBranch(invocation.Scope),
	}
	declaration, err := ports.CompleteStage(ctx, request, evidence{provider: tool.provider, invocation: invocation, ports: ports})
	if err != nil {
		return nil, classify(err)
	}
	return result(declaration)
}

// sanitized returns a summary or an output without its control characters
// but line feeds and tabs (Q18, M6-Q19): it is reported text, which no
// terminal, log, or rendering interprets. Mentions, commands, and markup
// stay as written; whoever publishes the text neutralizes them.
func sanitized(summary string) string {
	return strings.Map(func(character rune) rune {
		if unicode.IsControl(character) && character != '\n' && character != '\t' {
			return -1
		}
		return character
	}, summary)
}

// ReconcileMutation implements mcp.MutationReconciler. It reads the
// declaration the coordinator recorded on the Turn's activation and never
// declares: the operation is FOUND when it recorded the declaration, and
// DEFINITELY_FAILED when the activation recorded another operation's
// declaration or none, because the lost execution's write is fenced by its
// authority and can no longer commit. A record that cannot be read proves
// nothing and is returned as an error.
func (tool tool) ReconcileMutation(ctx context.Context, invocation mcp.Invocation, reservation mcp.MutationReservation) (mcp.MutationReconciliation, error) {
	if reservation.ID != invocation.OperationID || reservation.Metadata != tool.metadata(invocation.Scope) {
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
	if failure, known := parseOutputTooLarge(record); known {
		return failure.ToolMessage(), true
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
	{ErrDeclaredDifferently, "stage_outcome_declared_differently", "This Turn already declared this outcome with a different summary or output; " +
		"the recorded declaration never changes, so nothing new was recorded or published."},
	{definition.ErrOutputRequired, "stage_output_required", "This outcome requires an output: write the document it declares, such as the plan, " +
		"as Markdown in the output argument and declare again."},
	{errOutputTooLong, "stage_output_too_long", fmt.Sprintf("The output exceeds %d bytes of UTF-8 text, the limit of a Stage output; nothing was declared. "+
		"Shorten the output and declare again; Omnigrex never cuts it.", MaxOutputLength)},
}

// errOutputTooLong refuses an output over MaxOutputLength before anything
// is declared (M6-Q5).
var errOutputTooLong = errors.New("the Stage output exceeds its limit")

// outputTooLarge refuses an output that an action of the declared outcome
// could not publish whole once rendered (M6-Q24). Its durable record
// carries the action and the sizes, so an identical retry renders the
// same message.
type outputTooLarge struct{ definition.OutputTooLargeError }

const outputTooLargeCode = "stage_output_too_large"

var outputTooLargeRecord = regexp.MustCompile(`^` + outputTooLargeCode + `:([a-z][a-z0-9_]{0,63}):([0-9]{1,9}):([0-9]{1,9})$`)

func (failure outputTooLarge) Error() string {
	return fmt.Sprintf("%s:%s:%d:%d", outputTooLargeCode, failure.Action, failure.Size, failure.Limit)
}
func (outputTooLarge) FailureCode() string   { return outputTooLargeCode }
func (outputTooLarge) FailureDetails() []any { return nil }
func (failure outputTooLarge) ToolMessage() string {
	return fmt.Sprintf("The output would not fit once published: the outcome's %s action would publish it, with its own text, in %d bytes, "+
		"over the provider's limit of %d bytes, such as GitHub's body limit. Nothing was declared. "+
		"Shorten the output by at least %d bytes and declare again; Omnigrex never cuts it.",
		failure.Action, failure.Size, failure.Limit, failure.Size-failure.Limit)
}

// parseOutputTooLarge reads the durable record of an outputTooLarge.
func parseOutputTooLarge(record string) (outputTooLarge, bool) {
	match := outputTooLargeRecord.FindStringSubmatch(record)
	if match == nil {
		return outputTooLarge{}, false
	}
	size, _ := strconv.Atoi(match[2])
	limit, _ := strconv.Atoi(match[3])
	return outputTooLarge{definition.OutputTooLargeError{Action: match[1], Size: size, Limit: limit}}, true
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
	var tooLarge definition.OutputTooLargeError
	if errors.As(err, &tooLarge) {
		return outputTooLarge{tooLarge}
	}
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
	provider   Provider
	invocation mcp.Invocation
	ports      Ports
}

// ChangeProposal observes the Change Proposal evidence through the
// Provider.
func (evidence evidence) ChangeProposal(ctx context.Context) (definition.ChangeProposalEvidence, error) {
	return evidence.provider.ObserveChangeProposal(ctx, evidence.invocation)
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
