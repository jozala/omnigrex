// Package listworkitems is the list_work_items MCP capability of the
// configurable coordinator (M7 plan section 3.4, M7-Q28, Q40): a
// Dispatcher's Turn reads the state of every Work Item that its Work Item
// started through create_work_item, newest first, each time it wakes, so an
// event only wakes it. It reads the coordinator's records, and of GitHub
// only the state of each Change Proposal; it returns no comments, descriptions,
// or agent outputs.
package listworkitems

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jozala/omnigrex/internal/mcp"
)

// ToolName is the tool's name in Role Policies and grants.
const ToolName = "list_work_items"

// The states of a Started Work Item's latest Attempt (M7-Q28).
const (
	// AttemptActive is an ACTIVE Attempt with a Stage running or queued,
	// or one that is completing.
	AttemptActive = "active"
	// AttemptIdle is an ACTIVE Attempt with no Stage running or queued.
	AttemptIdle = "idle"
	// AttemptWaitingForInput is an ACTIVE Attempt whose running Stage
	// waits for a human answer.
	AttemptWaitingForInput = "waiting_for_input"
	// AttemptHumanHandoff is an Attempt in Human Handoff.
	AttemptHumanHandoff = "human_handoff"
	// AttemptCompleted is a completed Attempt.
	AttemptCompleted = "completed"
	// AttemptCancelled is an Attempt that the closure of its Work Item
	// cancelled.
	AttemptCancelled = "cancelled"
)

// WorkItem is one Started Work Item as list_work_items reports it: its key
// within the calling Work Item, its name, such as W-12, its title and
// Workflow, the names of the Work Items it depends on (M7-Q40), whether it is
// open, its latest Attempt, and its Change Proposal, if any.
type WorkItem struct {
	Key            string          `json:"key"`
	WorkItem       string          `json:"work_item"`
	Title          string          `json:"title"`
	Workflow       string          `json:"workflow"`
	DependsOn      []string        `json:"depends_on"`
	State          string          `json:"state"`
	Attempt        *Attempt        `json:"attempt,omitempty"`
	ChangeProposal *ChangeProposal `json:"change_proposal,omitempty"`
}

// The states of a Started Work Item.
const (
	StateOpen   = "open"
	StateClosed = "closed"
)

// Attempt is the latest Attempt of a Started Work Item: its state, the
// cause of its Human Handoff, its active Stage, the one running, waiting
// for an answer, or queued first, or, in Human Handoff, the one that a
// resume restarts, if any, and StateSince, an RFC 3339 time, since when it
// waits for an answer, is in Human Handoff, or is idle, when the
// coordinator recorded it: a second wait or stop of the same Stage has
// another StateSince than the first.
type Attempt struct {
	State        string `json:"state"`
	HandoffCause string `json:"handoff_cause,omitempty"`
	ActiveStage  string `json:"active_stage,omitempty"`
	StateSince   string `json:"state_since,omitempty"`
}

// ChangeProposal is the Change Proposal of a Started Work Item as its
// provider reads it now: its number, its head commit and branch, and its
// state, open, merged, or closed, or replaced when its number names
// another Change Proposal now.
type ChangeProposal struct {
	Number     int64  `json:"number"`
	Head       string `json:"head,omitempty"`
	HeadBranch string `json:"head_branch,omitempty"`
	State      string `json:"state"`
}

// Ports are the coordinator's registration-bound ports of one Turn.
type Ports interface {
	// ListWorkItems returns every Work Item that the Turn's Work Item
	// started, the one started last first.
	ListWorkItems(ctx context.Context) ([]WorkItem, error)
}

// Provider is what list_work_items reads through the integration provider
// whose MCP group serves the Turn's scope.
type Provider interface {
	// ValidateInvocation validates an invocation of the tool against its
	// definition, as the provider's group validates its own tools'.
	ValidateInvocation(invocation mcp.Invocation, tool mcp.ToolDefinition) error
}

// New returns the list_work_items capability.
func New(provider Provider) (mcp.Capability, error) {
	if provider == nil {
		return nil, fmt.Errorf("%w: list_work_items needs the integration provider of its scope", mcp.ErrInvalidConfiguration)
	}
	return tool{provider: provider}, nil
}

type tool struct {
	provider Provider
}

func (tool) Definition() mcp.ToolDefinition {
	return mcp.ToolDefinition{
		Name: ToolName,
		Description: "List the Work Items that the current Work Item started with create_work_item, the one started last first. " +
			"Each shows its key, its name, such as W-12, as work_item, its title, its Workflow, the names of the Work Items it depends on as depends_on, whether it is open or closed as state, " +
			"its latest Attempt's state (active, idle, waiting_for_input, human_handoff with its cause, completed, or cancelled) " +
			"with its active Stage, or in human_handoff the Stage that a resume restarts, and state_since, the RFC 3339 time since when it waits, is in human_handoff, or is idle, which tells a second wait or stop from the first, " +
			"and its Change Proposal's number, head, and state (open, merged, closed, or replaced when its number names another), if any. " +
			"It shows no comments, descriptions, or agent outputs: read the state here each time you wake.",
		InputSchema: mcp.ObjectSchema(map[string]any{}),
		Class:       mcp.ReadTool,
	}
}

func (tool tool) Execute(ctx context.Context, invocation mcp.Invocation) (json.RawMessage, error) {
	if err := tool.provider.ValidateInvocation(invocation, tool.Definition()); err != nil {
		return nil, err
	}
	ports, ok := invocation.Ports.(Ports)
	if !ok {
		return nil, mcp.ErrToolDependency
	}
	listed, err := ports.ListWorkItems(ctx)
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return nil, err
	}
	if err != nil {
		return nil, unavailable{err}
	}
	if listed == nil {
		listed = []WorkItem{}
	}
	return json.Marshal(struct {
		WorkItems []WorkItem `json:"work_items"`
	}{listed})
}

// unavailable is a list that could not be read now, such as on a failed
// read of a Change Proposal: the agent is told to call again. The cause,
// which the coordinator logged, stays out of what the agent reads.
type unavailable struct{ cause error }

func (failure unavailable) Error() string {
	return "list_work_items_unavailable: " + failure.cause.Error()
}
func (failure unavailable) Unwrap() error { return failure.cause }
func (unavailable) ReadFailure() mcp.ReadFailure {
	return mcp.ReadFailure{Code: "list_work_items_unavailable", Stage: "backend_execution", Reason: "dependency_failed"}
}
func (unavailable) ToolMessage() string {
	return "Omnigrex could not read the Work Items that this Work Item started now; call list_work_items again."
}
