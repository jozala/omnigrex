package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// MutationState is the neutral durable state of one reserved mutation.
type MutationState string

const (
	MutationReserved    MutationState = "RESERVED"
	MutationInFlight    MutationState = "IN_FLIGHT"
	MutationUnknown     MutationState = "UNKNOWN"
	MutationSucceeded   MutationState = "SUCCEEDED"
	MutationFailed      MutationState = "FAILED"
	MutationReconciling MutationState = "RECONCILING"
)

var (
	// ErrMutationOperationConflict reports that an operation identity is already bound to a different request.
	ErrMutationOperationConflict = errors.New("mutation operation identity conflict")
	// ErrMutationAdmissionClosed reports that the Turn no longer admits new mutations.
	ErrMutationAdmissionClosed = errors.New("mutation admission is closed")
	// ErrMutationStateConflict reports a conditional transition that did not match the durable state.
	ErrMutationStateConflict = errors.New("mutation state conflict")
)

// MutationRejection proves that admission stopped before a reservation was
// allocated or committed. Only a ledger binding may establish it from its own
// transaction outcome; persistence and commit failures never use this type.
type MutationRejection struct {
	Cause error
	// Message is an optional safe, agent-visible explanation that the binding
	// supplies for an explicit business rejection (MaxToolMessageLength).
	Message string
	// Result is an optional successful tool result that the binding supplies
	// for a business rejection the agent must act on, such as a count-only
	// admission rejection. The gateway returns it instead of a tool error.
	Result json.RawMessage
}

func (err *MutationRejection) Error() string {
	if err.Cause == nil {
		return "mutation was not admitted"
	}
	return err.Cause.Error()
}

func (err *MutationRejection) Unwrap() error { return err.Cause }

// MutationRequest is one canonical mutation offered for reservation.
type MutationRequest struct {
	OperationID string
	ToolName    string
	Arguments   json.RawMessage
	Metadata    MutationMetadata
}

// MutationProvenance names the Turn execution that admitted a reservation.
type MutationProvenance struct {
	AgentTurnID    string
	ExecutionEpoch int64
}

// MutationReservation is the neutral durable record of one mutation.
type MutationReservation struct {
	ID          string
	Provenance  MutationProvenance
	OperationID string
	ToolName    string
	Arguments   json.RawMessage
	Metadata    MutationMetadata
	State       MutationState
	Result      json.RawMessage
	LastError   string
}

// ReadEvidence is one terminal read-tool outcome. A failed read carries only
// its safe LastError and no result.
type ReadEvidence struct {
	ToolName   string
	Request    json.RawMessage
	Result     json.RawMessage
	LastError  string
	StartedAt  time.Time
	FinishedAt time.Time
}

// MutationFinder is an optional Ledger port that reports the existing
// reservation of an operation in this lineage, as ReserveMutation would
// return it, without admitting one. Without it, every call of a
// MutationAdmitter capability is admitted as a new operation.
type MutationFinder interface {
	FindMutation(context.Context, MutationRequest) (MutationReservation, bool, error)
}

// Ledger is the registration-bound neutral persistence port of one live Turn
// execution. Every mutating operation re-checks the complete bound authority
// inside its own transaction and reports definite loss as
// execution.ErrAuthorityLost; Validate is only for standalone checks.
type Ledger interface {
	execution.AuthorityFence
	// ReserveMutation returns the existing reservation of the operation in
	// this lineage, or admits a new RESERVED one. Definite non-admission is
	// a *MutationRejection.
	ReserveMutation(context.Context, MutationRequest) (MutationReservation, error)
	// AcknowledgeReplay records, idempotently, that this Turn replayed the
	// identified terminal ancestor reservation of the same operation.
	AcknowledgeReplay(context.Context, string, MutationRequest) error
	StartMutation(context.Context, string) error
	CompleteMutation(context.Context, string, json.RawMessage) error
	FailMutation(context.Context, string, error) error
	MarkMutationUnknown(context.Context, string, error) error
	// RecordRead durably records read evidence before the result is returned.
	RecordRead(context.Context, ReadEvidence) error
}
