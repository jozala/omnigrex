package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

// ErrInvalidMutationReconciliation reports a reconciliation request outside
// the recovered execution or its registered mutating tools, or a
// reconciliation outcome that does not prove exactly one disposition.
var ErrInvalidMutationReconciliation = errors.New("invalid mutation reconciliation")

// ReconciliationDisposition is what a durable external read proved about one
// mutation whose outcome was unknown.
type ReconciliationDisposition string

const (
	// ReconciliationFound proves that the effect happened; Result is its tool result.
	ReconciliationFound ReconciliationDisposition = "FOUND"
	// ReconciliationDefinitelyFailed proves that the effect did not and will
	// not happen; LastError is its safe cause.
	ReconciliationDefinitelyFailed ReconciliationDisposition = "DEFINITELY_FAILED"
	// ReconciliationUnresolved proves nothing; the mutation stays unknown.
	ReconciliationUnresolved ReconciliationDisposition = "UNRESOLVED"
)

// MutationReconciliation is the proven outcome of one reconciled mutation.
type MutationReconciliation struct {
	Disposition ReconciliationDisposition
	Result      json.RawMessage
	LastError   string
}

// MutationReconciler is the optional capability hook that reconciles the
// capability's own mutation after its execution ended without a known
// outcome. It reads durable external state only and never repeats the
// effect. The Invocation has the shape of live execution, bound to the
// recovery scope and ports. The gateway calls the hook only for a tool in the
// recovered Turn's grant, so a hook need not re-check the Role's authority to
// use its tool.
type MutationReconciler interface {
	ReconcileMutation(context.Context, Invocation, MutationReservation) (MutationReconciliation, error)
}

// PublishedMutation is a platform's persisted publication evidence of one
// mutation reservation beyond the reservation itself, such as the GitHub
// group's PublicationRecord, from which the capability group that published
// the mutation reconciles it. A recovery binding passes it through
// unread.
type PublishedMutation interface {
	PublishedReservation() MutationReservation
}

// MutationRecovery is the credential-free scope and application ports that a
// recovery binding rebuilds from durable owner state for one fenced Turn
// execution, in place of a live registration.
type MutationRecovery struct {
	Scope ToolScope
	Ports TurnPorts
	// AllowedTools is the recovered Turn's explicit recovery grant, which the
	// recovery binding supplies from the owner's policy at recovery time; it
	// may differ from the grant the live registration held. The gateway
	// enforces it: a reservation of a tool outside the grant is never
	// reconciled, and a nil or empty grant authorizes nothing.
	AllowedTools []string
}

// ReconcileMutation dispatches one reservation of the recovered execution to
// the capability registered under its tool name, provided the recovered grant
// includes that tool; otherwise it fails closed with
// ErrInvalidMutationReconciliation before any hook runs. A capability without the
// MutationReconciler hook leaves the mutation unresolved. The gateway never
// infers an outcome: a hook result that does not prove exactly one
// well-formed disposition is rejected.
func (gateway *Gateway) ReconcileMutation(ctx context.Context, recovery MutationRecovery, reservation MutationReservation) (MutationReconciliation, error) {
	capability, registered := gateway.capabilities[reservation.ToolName]
	if !registered || capability.Definition().Class != MutationTool ||
		reservation.Provenance.AgentTurnID != recovery.Scope.AgentTurnID ||
		reservation.Provenance.ExecutionEpoch != recovery.Scope.ExecutionEpoch {
		return MutationReconciliation{}, ErrInvalidMutationReconciliation
	}
	if !slices.Contains(recovery.AllowedTools, reservation.ToolName) {
		return MutationReconciliation{}, ErrInvalidMutationReconciliation
	}
	reconciler, ok := capability.(MutationReconciler)
	if !ok {
		return MutationReconciliation{Disposition: ReconciliationUnresolved}, nil
	}
	reconciliation, err := reconciler.ReconcileMutation(ctx, Invocation{
		Name: reservation.ToolName, Arguments: reservation.Arguments, Scope: recovery.Scope, Class: MutationTool,
		OperationID: reservation.ID, Mutation: reservation.Metadata, Ports: recovery.Ports,
	}, reservation)
	if err != nil {
		return MutationReconciliation{}, err
	}
	if !reconciliation.proves() {
		return MutationReconciliation{}, ErrInvalidMutationReconciliation
	}
	return reconciliation, nil
}

func (reconciliation MutationReconciliation) proves() bool {
	switch reconciliation.Disposition {
	case ReconciliationFound:
		return len(reconciliation.Result) != 0 && json.Valid(reconciliation.Result) && reconciliation.LastError == ""
	case ReconciliationDefinitelyFailed:
		return len(reconciliation.Result) == 0 && strings.TrimSpace(reconciliation.LastError) != ""
	case ReconciliationUnresolved:
		return len(reconciliation.Result) == 0 && reconciliation.LastError == ""
	}
	return false
}
