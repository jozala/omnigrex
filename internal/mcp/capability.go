package mcp

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// Capability is one statically composed tool: its approved definition and its
// credential-free execution. The gateway owns transport, authentication, grant
// enforcement, per-Session serialization, reservation order, deadlines, and
// the durable operation state machine; a capability owns the tool's meaning.
//
// A capability may implement the optional hooks below. They form a fixed Go
// hook contract, applied by the gateway in this order: definition binding at
// registration, call authorization, argument preparation, mutation planning,
// admission of a new operation, reservation, replay restoration or
// reserved-argument restoration, and execution.
type Capability interface {
	Definition() ToolDefinition
	Execute(context.Context, Invocation) (json.RawMessage, error)
}

// DefinitionBinder supplies the definition approved for one registration,
// for example an application-specific schema change, without mutating the
// shared definition. The bound definition must keep the tool name and class.
type DefinitionBinder interface {
	BindDefinition(ToolScope) ToolDefinition
}

// CallAuthorizer validates resource-specific eligibility against the bound
// scope before admission. A *CallRejection becomes a safe tool error.
type CallAuthorizer interface {
	AuthorizeCall(Invocation) error
}

// ArgumentPreparer replaces untrusted input, such as signing identity, and
// returns the canonical arguments that are reserved and later executed. A
// *CallRejection becomes a safe tool error; any other error rejects the call
// as invalid arguments.
type ArgumentPreparer interface {
	PrepareArguments(Invocation) (json.RawMessage, error)
}

// MutationPlanner supplies external resource metadata for the reservation.
// A *CallRejection becomes a safe tool error, and the call is not reserved.
type MutationPlanner interface {
	PlanMutation(context.Context, Invocation) (MutationMetadata, error)
}

// MutationAdmitter admits an operation that the Turn's lineage has not
// reserved yet, after planning and before its reservation. The gateway asks
// it only when the ledger finds no reservation of the operation
// (MutationFinder), so an exact retry of a reserved or completed operation
// returns what the ledger recorded. A *CallRejection becomes a safe tool
// error, and the call is not reserved.
type MutationAdmitter interface {
	AdmitMutation(context.Context, Invocation) error
}

// MutationReplayRestorer validates a terminal ancestor reservation of the same
// operation and restores permitted capability state without repeating its effect.
type MutationReplayRestorer interface {
	RestoreMutationReplay(context.Context, Invocation, MutationReservation) error
}

// ReservedArgumentsRestorer normalizes the persisted arguments of a reused
// RESERVED reservation before execution.
type ReservedArgumentsRestorer interface {
	ReservedArguments(Invocation, json.RawMessage) json.RawMessage
}

// TurnReleaser optionally retires capability state once a registration is closed and drained.
type TurnReleaser interface {
	ReleaseTurn(ToolScope)
}

// TurnPorts is the application adapter bound to one registration. The gateway
// hands it unchanged to every invocation of that registration and never
// interprets it. Capability groups declare the narrow operation-specific port
// interfaces they need and assert them, failing closed when the composing
// application did not bind them. It is bound to exactly the registration's
// ledger authority.
type TurnPorts interface {
	Authority() execution.TurnAuthority
}

// ReplayReservationPorts are the TurnPorts of a platform whose ledger keeps
// no publication evidence beyond its reservations: ReplayReservation returns
// a reservation that the registration's ledger returned, its own or one of
// its retry lineage, from which a replay of a settled mutation restores its
// result. A capability group that needs richer replay sources adapts it.
type ReplayReservationPorts interface {
	ReplayReservation(id string) (MutationReservation, bool)
}

// CallRejection rejects a call before admission with a safe, agent-visible message
// (MaxToolMessageLength).
type CallRejection struct{ Message string }

func (rejection *CallRejection) Error() string { return rejection.Message }

// ValidateReplaySource checks that a terminal ancestor reservation offered for
// replay is exactly this invocation's successful operation, with its recorded
// metadata, a non-empty object result, and the external resource the
// capability plans now. When
// ignoreExpectedSHA is set, a historical expected revision is not compared,
// for a definite request rejection that grants no freshness. Capabilities
// without replayable state use it as their whole replay restoration.
func ValidateReplaySource(invocation Invocation, source MutationReservation, expected MutationMetadata, ignoreExpectedSHA bool) error {
	if source.State != MutationSucceeded || source.ID == "" || invocation.OperationID != source.ID ||
		source.Provenance.AgentTurnID == "" || source.Provenance.AgentTurnID == invocation.Scope.AgentTurnID ||
		source.Provenance.ExecutionEpoch <= 0 || source.ToolName != invocation.Name || !ValidOperationID(source.OperationID) {
		return ErrInvalidInvocation
	}
	operationID, err := OperationIDArgument(invocation.Arguments)
	if err != nil || operationID != source.OperationID {
		return ErrInvalidInvocation
	}
	request, err := CanonicalJSON(source.Arguments)
	if err != nil || !bytes.Equal(request, source.Arguments) || !bytes.Equal(request, invocation.Arguments) {
		return ErrInvalidInvocation
	}
	result, err := CanonicalJSON(source.Result)
	var object map[string]json.RawMessage
	if err != nil || json.Unmarshal(result, &object) != nil || len(object) == 0 {
		return ErrToolPrecondition
	}
	if invocation.Mutation != source.Metadata || source.Metadata.ExternalService != expected.ExternalService || source.Metadata.ExternalResourceID != expected.ExternalResourceID ||
		!ignoreExpectedSHA && source.Metadata.ExpectedSHA != expected.ExpectedSHA {
		return ErrToolPrecondition
	}
	return nil
}
