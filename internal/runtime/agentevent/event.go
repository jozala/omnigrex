package agentevent

import (
	"context"
	"encoding/json"
	"github.com/jozala/omnigrex/internal/stepbudget"
	"time"
)

type Kind string

// TurnEnded is the last event of a Turn execution, however that ended. It has no
// metadata, and no error of a Sink changes anything then.
const TurnEnded Kind = "turn_ended"

type Context struct {
	WorkflowID      string
	RetryOfTurnID   string
	AssignmentID    string
	AgentSessionID  string
	TurnID          string
	ExecutionEpoch  uint64
	ControlRevision uint64
}

type AgentEvent struct {
	WorkflowID      string
	RetryOfTurnID   string
	AssignmentID    string
	AgentSessionID  string
	TurnID          string
	ExecutionEpoch  uint64
	ControlRevision uint64
	Kind            Kind
	ObservedAt      time.Time
	Metadata        OperationalMetadata
}

// StepBudgetObservation is the neutral budget evidence shared by live Agent
// Events and terminal outcomes. The alias preserves one validated schema;
// consumers do not translate it or maintain a second counter.
type StepBudgetObservation = stepbudget.Observation

// ModelUsage is what one finished model call used, a summary included, as the
// agent runtime reports it (UI-Q34, decision 0112). It never holds what was said.
type ModelUsage struct {
	// StartedAt and DurationMS are the runtime's call start and whole-call
	// duration, including first-token wait. Nil means unknown, not zero.
	StartedAt  *time.Time
	DurationMS *int64
	// Call identifies the call within its Turn, so that a call that is
	// observed again counts once.
	Call string
	// Model is the model with its provider, as an Agent Profile selects it.
	Model string
	// No token is in two of the counts. A call that used none is not observed.
	InputTokens, OutputTokens, CacheReadTokens, CacheWriteTokens uint64
	// CostUSD is the runtime's estimate in US dollars, exactly as it reports
	// it, as a decimal number without an exponent, such as 0.0123, or "" for a
	// model without a price.
	CostUSD string
}

type OperationalMetadata struct {
	ModelUsage            *ModelUsage
	ToolObservation       *ToolObservation
	TemporaryFilesystems  []TemporaryFilesystem
	StepBudget            *StepBudgetObservation
	MessageID             string
	ToolCallID            string
	ToolName              string
	ToolKind              string
	Status                string
	FailureClass          string
	ModeID                string
	AvailableCommandCount *uint64
	Runtime               json.RawMessage
}

// Sink receives bounded operational metadata. Temporary-filesystem observations
// may be delivered concurrently with ordinary events and may finish after the
// originating Prompt returns. Implementations must be concurrency-safe, respect
// context cancellation where possible, and must not relabel late observations
// with a later Turn's context. Critical events retain their serial delivery and
// error semantics; optional filesystem rejection is ignored.
type Sink interface {
	Emit(context.Context, AgentEvent) error
}

type NoopSink struct{}

func (NoopSink) Emit(context.Context, AgentEvent) error {
	return nil
}
