// Package createworkitem is the create_work_item MCP capability of the
// configurable coordinator (M7 plan section 3.2, M7-Q6, Q13, Q22): a
// Dispatcher's Turn creates a Work Item in the Source Work Item's
// repository and binds it to a Workflow in one call. The coordinator,
// through the registration-bound Ports of the Turn, checks the call against
// the target Workflow on the default branch, records the link of the
// Started Work Item to its Source Work Item under the call's key, has the
// integration provider create and link the Work Item's subject, and binds
// it. The same key with the same content is the same Started Work Item, so
// a call repeated under a new operation, after a failure or a lost
// response, finishes it and never creates another; with different content
// it is refused.
package createworkitem

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/mcp"
)

// ToolName is the tool's name in Role Policies and grants.
const ToolName = "create_work_item"

const (
	// MaxTitleLength bounds a Started Work Item's title, in characters.
	MaxTitleLength = 256
	// MaxBodyLength bounds its body in bytes of UTF-8: the body renders
	// like a Stage output (M7-Q22), so it has a Stage output's limit, and a
	// longer body is refused, never cut.
	MaxBodyLength = definition.MaxOutputLength
	// MaxLabels bounds its labels, and MaxLabelLength each label, in
	// characters.
	MaxLabels      = 20
	MaxLabelLength = 50
)

// keyPattern is the pattern of a key, which names the work within its
// Source Work Item, such as S3.
const keyPattern = `^[A-Za-z0-9][A-Za-z0-9_.:-]*$`

// Request is one create_work_item call of a Turn: the key, unique within
// the Turn's Work Item, the Workflow to start, the title, body, and labels
// of the new Work Item, the title and body without control characters, the
// body keeping line feeds and tabs, and the keys of the Work Items it
// depends on, which the Turn's Work Item already started, in the call's
// order without repeats, nil for none (M7-Q40).
type Request struct {
	Key, Workflow, Title, Body string
	Labels                     []string
	DependsOn                  []string
}

// Started is a Started Work Item as create_work_item reports it: its key,
// its Workflow, and the provider's name of its subject, such as Issue #12.
type Started struct {
	Key, Workflow, WorkItem string
}

// Ports are the coordinator's registration-bound ports of one Turn.
type Ports interface {
	// CreateWorkItem creates and binds the Started Work Item of request,
	// or returns the one the Turn's Work Item already started under its
	// key with the same content. A call the coordinator refuses before it
	// creates anything, such as one with changed content, is a Refusal;
	// any other failure leaves the key reserved, so the same call again
	// finishes the Work Item.
	CreateWorkItem(ctx context.Context, request Request) (Started, error)
}

// RecordPorts read the Started Work Items of the Turn's Work Item; the
// ports of a live and of a recovered Turn serve them.
type RecordPorts interface {
	// StartedWorkItem returns the Started Work Item that the Turn's Work
	// Item started under the key of request, found once it is bound, or
	// once its link is settled CLOSED because its subject was closed or
	// gone when the coordinator would have bound it. A key that names a
	// Started Work Item of other content is a Refusal.
	StartedWorkItem(ctx context.Context, request Request) (started Started, found bool, err error)
}

// admissionPorts admit a new mutation of the Turn (the coordinator's
// AdmitTurnMutation): a Turn whose activation ended starts no Work Item.
type admissionPorts interface {
	AdmitTurnMutation(ctx context.Context) error
}

// Provider is what create_work_item reads through the integration provider
// whose MCP group serves the Turn's scope.
type Provider interface {
	// ValidateInvocation validates an invocation of the tool against its
	// definition, as the provider's group validates its own tools'.
	ValidateInvocation(invocation mcp.Invocation, tool mcp.ToolDefinition) error
	// WorkItem names the Work Item of a live or a recovered Turn's scope:
	// the Source Work Item of the Work Items the Turn starts.
	WorkItem(scope mcp.ToolScope) string
}

// New returns the create_work_item capability.
func New(provider Provider) (mcp.Capability, error) {
	if provider == nil {
		return nil, fmt.Errorf("%w: create_work_item needs the integration provider of its scope", mcp.ErrInvalidConfiguration)
	}
	return tool{provider: provider}, nil
}

type tool struct {
	provider Provider
}

func (tool) Definition() mcp.ToolDefinition {
	return mcp.ToolDefinition{
		Name: ToolName,
		Description: "Create a Work Item in this repository and start a Workflow on it in one call, as a Started Work Item of the current Work Item. " +
			"The key names the work within the current Work Item, such as S3: calling again with the same key and content returns the same Work Item " +
			"and never creates another, while the same key with a different Workflow, title, body, labels, or depends_on is refused. " +
			"The Workflow must admit the current Workflow in its started_by. The body is Markdown, published like a Stage output: " +
			"it mentions only the current Issue's human participants and is never cut, so a body too large is refused. " +
			"Labels must not be binding labels, omnigrex:run, or the Workflow's indicator labels; Omnigrex adds the binding label itself. " +
			"depends_on names the keys of Work Items that the current Work Item already started and that this one depends on: " +
			"Omnigrex records them and shows them as \"Depends on #N\" lines in the new Issue, but starts nothing by them.",
		InputSchema: mcp.ObjectSchema(map[string]any{
			"operation_id": mcp.OperationIDSchema(),
			"key": map[string]any{
				"type": "string", "minLength": 1, "maxLength": repository.MaxStartKeyLength, "pattern": keyPattern,
				"description": "The work's key within the current Work Item, such as S3.",
			},
			"workflow": map[string]any{
				"type": "string", "minLength": 1, "maxLength": definition.MaxWorkflowNameLength,
				"description": "The Workflow to start on the new Work Item.",
			},
			"title": mcp.StringSchema(1, MaxTitleLength),
			"body": map[string]any{
				"type":        "string",
				"description": fmt.Sprintf("The new Work Item's description: Markdown of at most %d bytes of UTF-8, never cut.", MaxBodyLength),
			},
			"labels": map[string]any{
				"type": "array", "maxItems": MaxLabels, "uniqueItems": true,
				"items":       mcp.StringSchema(1, MaxLabelLength),
				"description": "Further labels of the new Work Item.",
			},
			"depends_on": map[string]any{
				"type": "array", "maxItems": repository.MaxDependsOn, "uniqueItems": true,
				"items": map[string]any{
					"type": "string", "minLength": 1, "maxLength": repository.MaxStartKeyLength, "pattern": keyPattern,
				},
				"description": "The keys of Work Items that the current Work Item already started and that this one depends on.",
			},
		}, "operation_id", "key", "workflow", "title", "body"),
		Class: mcp.MutationTool,
	}
}

// metadata is the internal coordinator resource of a call: the Source Work
// Item, as the provider names it from a live or a recovered Turn's scope.
func (tool tool) metadata(scope mcp.ToolScope) mcp.MutationMetadata {
	return mcp.MutationMetadata{ExternalService: "omnigrex", ExternalResourceID: tool.provider.WorkItem(scope)}
}

func (tool tool) PlanMutation(_ context.Context, invocation mcp.Invocation) (mcp.MutationMetadata, error) {
	if err := tool.provider.ValidateInvocation(invocation, tool.Definition()); err != nil {
		return mcp.MutationMetadata{}, err
	}
	return tool.metadata(invocation.Scope), nil
}

// AdmitMutation refuses a new call of a Turn whose activation no longer
// runs it, before it is reserved.
func (tool) AdmitMutation(ctx context.Context, invocation mcp.Invocation) error {
	ports, ok := invocation.Ports.(admissionPorts)
	if !ok {
		return mcp.ErrToolDependency
	}
	if err := ports.AdmitTurnMutation(ctx); err != nil {
		var rejection *mcp.CallRejection
		if errors.As(err, &rejection) && rejection.Message != "" {
			return rejection
		}
		return mcp.ErrToolDependency
	}
	return nil
}

// RestoreMutationReplay validates the ancestor call; a call restores no
// capability state.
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
	request, err := decode(invocation.Arguments)
	if err != nil {
		return nil, err
	}
	if len(request.Body) > MaxBodyLength {
		return nil, Refusal{Reason: fmt.Sprintf("the body is %d bytes of UTF-8, over the limit of %d bytes; shorten it by at least %d bytes, since Omnigrex never cuts it",
			len(request.Body), MaxBodyLength, len(request.Body)-MaxBodyLength)}
	}
	started, err := ports.CreateWorkItem(ctx, request)
	if err != nil {
		return nil, classify(err)
	}
	return result(started)
}

// decode reads the request of a validated invocation.
func decode(arguments json.RawMessage) (Request, error) {
	var decoded struct {
		Key       string   `json:"key"`
		Workflow  string   `json:"workflow"`
		Title     string   `json:"title"`
		Body      string   `json:"body"`
		Labels    []string `json:"labels"`
		DependsOn []string `json:"depends_on"`
	}
	if json.Unmarshal(arguments, &decoded) != nil {
		return Request{}, mcp.ErrInvalidInvocation
	}
	request := Request{
		Key: decoded.Key, Workflow: decoded.Workflow, Title: strings.TrimSpace(stripped(decoded.Title, false)), Body: stripped(decoded.Body, true),
		Labels: decoded.Labels,
	}
	if request.Title == "" || !validKey(request.Key) || len(decoded.DependsOn) > repository.MaxDependsOn {
		return Request{}, mcp.ErrInvalidInvocation
	}
	for _, key := range decoded.DependsOn {
		if !validKey(key) {
			return Request{}, mcp.ErrInvalidInvocation
		}
		if !slices.Contains(request.DependsOn, key) {
			request.DependsOn = append(request.DependsOn, key)
		}
	}
	return request, nil
}

// validKey reports whether key matches keyPattern; the gateway's schema
// validation does not check patterns.
func validKey(key string) bool {
	if key == "" || len(key) > repository.MaxStartKeyLength {
		return false
	}
	for index, character := range key {
		alphanumeric := character < unicode.MaxASCII && (unicode.IsLetter(character) || unicode.IsDigit(character))
		if !alphanumeric && (index == 0 || !strings.ContainsRune("_.:-", character)) {
			return false
		}
	}
	return true
}

// stripped returns text without its control characters, but line feeds and
// tabs when multiline: it is published text, which no terminal, log, or
// rendering interprets.
func stripped(text string, multiline bool) string {
	return strings.Map(func(character rune) rune {
		if unicode.IsControl(character) && !(multiline && (character == '\n' || character == '\t')) {
			return -1
		}
		return character
	}, text)
}

// ReconcileMutation implements mcp.MutationReconciler from the links the
// coordinator recorded, and never creates: the operation is FOUND when the
// Turn's Work Item started a Work Item of the call's content under its key
// and either bound it or settled its link CLOSED, as for a subject that
// was closed or gone before the binding, which returns the same Started
// Work Item that a call again would. Otherwise it DEFINITELY_FAILED: with
// the refusal of changed content when the key names other content, and
// else with the record of an unavailable call, which says that Omnigrex
// binds an Issue the lost execution created by itself and tells the agent
// to call again with the same key and content, which returns the Work
// Item, or creates it if no Issue was created. A record that cannot be
// read proves nothing and is returned as an error.
func (tool tool) ReconcileMutation(ctx context.Context, invocation mcp.Invocation, reservation mcp.MutationReservation) (mcp.MutationReconciliation, error) {
	if reservation.ID != invocation.OperationID || reservation.Metadata != tool.metadata(invocation.Scope) {
		return mcp.MutationReconciliation{}, mcp.ErrInvalidInvocation
	}
	ports, ok := invocation.Ports.(RecordPorts)
	if !ok {
		return mcp.MutationReconciliation{}, mcp.ErrToolDependency
	}
	request, err := decode(invocation.Arguments)
	if err != nil {
		return mcp.MutationReconciliation{}, err
	}
	started, found, err := ports.StartedWorkItem(ctx, request)
	var refusal Refusal
	if errors.As(err, &refusal) {
		return mcp.MutationReconciliation{Disposition: mcp.ReconciliationDefinitelyFailed, LastError: refusal.Error()}, nil
	}
	if err != nil {
		return mcp.MutationReconciliation{}, fmt.Errorf("read the Started Work Item %s: %w", request.Key, err)
	}
	if !found {
		return mcp.MutationReconciliation{Disposition: mcp.ReconciliationDefinitelyFailed, LastError: unavailableCode}, nil
	}
	encoded, err := result(started)
	if err != nil {
		return mcp.MutationReconciliation{}, err
	}
	return mcp.MutationReconciliation{Disposition: mcp.ReconciliationFound, Result: encoded}, nil
}

// result is the tool result of a Started Work Item.
func result(started Started) (json.RawMessage, error) {
	return json.Marshal(struct {
		Key      string `json:"key"`
		Workflow string `json:"workflow"`
		WorkItem string `json:"work_item"`
	}{started.Key, started.Workflow, started.WorkItem})
}

const (
	refusedCode     = "create_work_item_refused"
	pendingCode     = "create_work_item_pending"
	unavailableCode = "create_work_item_unavailable"
)

// Refusal is a refused call: Reason, which the agent reads, says why. A
// call refused before its key was reserved created and bound nothing. A
// Pending refusal is of a key that an earlier call reserved, which may
// already have created the Work Item's subject without binding it, which
// the coordinator then binds by itself: the agent must neither believe
// that nothing exists nor start the work again under a new key, but call
// again with the same key once the reason is resolved, or ask a human. Its
// durable record carries the reason, so an identical retry renders the
// same message.
type Refusal struct {
	Reason  string
	Pending bool
}

func (refusal Refusal) Error() string       { return refusal.FailureCode() + ": " + refusal.Reason }
func (Refusal) FailureDetails() []any       { return nil }
func (refusal Refusal) ToolMessage() string { return refusalMessage(refusal.Reason, refusal.Pending) }
func (refusal Refusal) FailureCode() string {
	if refusal.Pending {
		return pendingCode
	}
	return refusedCode
}

func refusalMessage(reason string, pending bool) string {
	if pending {
		return "Omnigrex did not finish the Work Item that an earlier create_work_item call with this key began, whose Issue may already exist: " + reason +
			". Nothing was bound now; if the earlier call already created the Issue, Omnigrex binds it by itself. " +
			"Call create_work_item again with the same key and content once that is resolved, or ask a human; " +
			"a new key would start the same work a second time."
	}
	return "Omnigrex created no Work Item: " + reason + "."
}

func (unavailable) FailureCode() string   { return unavailableCode }
func (unavailable) FailureDetails() []any { return nil }
func (unavailable) Error() string         { return unavailableCode }
func (unavailable) ToolMessage() string   { return unavailableMessage }
func (tool) FailureRecordMessage(record string) (string, bool) {
	if record == unavailableCode {
		return unavailableMessage, true
	}
	if reason, refused := strings.CutPrefix(record, refusedCode+": "); refused && reason != "" {
		return refusalMessage(reason, false), true
	}
	if reason, pending := strings.CutPrefix(record, pendingCode+": "); pending && reason != "" {
		return refusalMessage(reason, true), true
	}
	return "", false
}

// unavailable is a call that failed after its key was reserved, such as on
// a failed GitHub request: the Work Item may be partly created, and the
// same call again finishes it.
type unavailable struct{}

const unavailableMessage = "Omnigrex could not finish create_work_item now, so the Work Item may be partly created; Omnigrex binds an Issue that it already created by itself. " +
	"Call create_work_item again with the same key and content under a new operation_id to get the Work Item, or to create it if its Issue was never created: it never creates a second."

func classify(err error) error {
	var refusal Refusal
	if errors.As(err, &refusal) {
		return refusal
	}
	var rejection *mcp.CallRejection
	if errors.As(err, &rejection) && rejection.Message != "" {
		return Refusal{Reason: strings.TrimSuffix(rejection.Message, ".")}
	}
	// A call cut short may have done anything a call again finishes: the
	// gateway keeps it unresolved for reconciliation.
	if mcp.IsOutcomeUnknown(err) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, mcp.ErrToolPrecondition) || errors.Is(err, mcp.ErrInvalidInvocation) || errors.Is(err, mcp.ErrToolNotAuthorized) {
		return err
	}
	return unavailable{}
}
