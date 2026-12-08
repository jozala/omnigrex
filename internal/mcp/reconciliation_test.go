package mcp_test

// Phase-one plan section 13 (capabilities and gateway debt) and phase-two
// plan section 6.4 (F1a): durable reconciliation of mutations left unknown by
// expired execution is capability-neutral, so mutation recovery survives the
// removal of the legacy coordinator.
//
// A capability owns the reconciliation of its own tool through the optional
// MutationReconciler hook of the fixed hook contract. After restart there is
// no live registration: a recovery binding rebuilds the fenced Turn
// execution's credential-free scope and ports from durable owner state, and
// the gateway dispatches each of that execution's reservations to the
// capability registered under the reservation's tool name, passing the same
// Invocation shape as live execution. The gateway never infers an outcome: a
// capability without the hook leaves its mutation unresolved, and a hook
// result that does not prove exactly one well-formed disposition is rejected.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"sync"
	"testing"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/memoryledger"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

const (
	// ticketFile reconciles its own unknown mutations through the hook.
	ticketFile = "ticket_file"
	// beaconSend has no reconciliation hook.
	beaconSend = "beacon_send"
)

var errAmbiguousSend = errors.New("connection reset after the request was sent")

type ticketReconciliation struct {
	invocation  mcp.Invocation
	reservation mcp.MutationReservation
}

// ticketState is the external system behind the reconciling capability.
type ticketState struct {
	mutex  sync.Mutex
	result mcp.MutationReconciliation
	err    error
	calls  []ticketReconciliation
}

func (state *ticketState) answer(result mcp.MutationReconciliation, err error) {
	state.mutex.Lock()
	defer state.mutex.Unlock()
	state.result, state.err = result, err
}

func (state *ticketState) reconciliations() []ticketReconciliation {
	state.mutex.Lock()
	defer state.mutex.Unlock()
	return append([]ticketReconciliation(nil), state.calls...)
}

func ambiguousToolDefinition(name string) mcp.ToolDefinition {
	return mcp.ToolDefinition{
		Name: name, Description: "Send a request whose outcome may stay unknown.", Class: mcp.MutationTool,
		InputSchema: map[string]any{
			"type": "object", "additionalProperties": false, "required": []string{"operation_id", "title"},
			"properties": map[string]any{
				"operation_id": map[string]any{"type": "string", "minLength": 1, "maxLength": 128},
				"title":        map[string]any{"type": "string", "minLength": 1, "maxLength": 64},
			},
		},
	}
}

// ticketCapability files tickets; a lost response leaves the outcome unknown,
// and only a durable external read can prove what happened.
type ticketCapability struct{ state *ticketState }

func (ticketCapability) Definition() mcp.ToolDefinition { return ambiguousToolDefinition(ticketFile) }

func (ticketCapability) PlanMutation(context.Context, mcp.Invocation) (mcp.MutationMetadata, error) {
	return mcp.MutationMetadata{ExternalService: "tickets", ExternalResourceID: "queue-7"}, nil
}

func (ticketCapability) Execute(context.Context, mcp.Invocation) (json.RawMessage, error) {
	return nil, mcp.OutcomeUnknown(errAmbiguousSend)
}

func (capability ticketCapability) ReconcileMutation(_ context.Context, invocation mcp.Invocation, reservation mcp.MutationReservation) (mcp.MutationReconciliation, error) {
	state := capability.state
	state.mutex.Lock()
	defer state.mutex.Unlock()
	state.calls = append(state.calls, ticketReconciliation{invocation: invocation, reservation: reservation})
	return state.result, state.err
}

var _ mcp.MutationReconciler = ticketCapability{}

// beaconCapability has the same ambiguous failure but no reconciliation hook.
type beaconCapability struct{}

func (beaconCapability) Definition() mcp.ToolDefinition { return ambiguousToolDefinition(beaconSend) }

func (beaconCapability) PlanMutation(context.Context, mcp.Invocation) (mcp.MutationMetadata, error) {
	return mcp.MutationMetadata{ExternalService: "beacons", ExternalResourceID: "beacon-3"}, nil
}

func (beaconCapability) Execute(context.Context, mcp.Invocation) (json.RawMessage, error) {
	return nil, mcp.OutcomeUnknown(errAmbiguousSend)
}

// recoveryContext is the application capability context a recovery binding
// rebuilds for the fenced Turn execution.
type recoveryContext struct{ Queue string }

func (bound recoveryContext) CloneCapabilityContext() mcp.CapabilityContext { return bound }

// recoveryPorts is the recovery-bound application adapter.
type recoveryPorts struct{ authority execution.TurnAuthority }

func (ports *recoveryPorts) Authority() execution.TurnAuthority { return ports.authority }

func newReconciliationGateway(t *testing.T, state *ticketState) *mcp.Gateway {
	t.Helper()
	gateway, err := mcp.New(mcp.Config{
		EndpointURL:  "https://gateway.internal/mcp",
		Capabilities: []mcp.Capability{ticketCapability{state: state}, beaconCapability{}},
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return gateway
}

// fencedRecovery is the recovery scope of the expired execution of authority.
func fencedRecovery(authority execution.TurnAuthority) mcp.MutationRecovery {
	key := authority.Key
	return mcp.MutationRecovery{
		Scope: mcp.ToolScope{
			RuntimeProfileName: key.RuntimeProfileName, RuntimeProfileVersion: key.RuntimeProfileVersion,
			AgentParticipantID: key.AssignmentID, AgentSessionID: key.AgentSessionID, AgentTurnID: key.AgentTurnID, ExecutionEpoch: key.ExecutionEpoch,
			Correlation: mcp.Correlation{Owner: mcp.Label{Key: "owner_id", Value: "owner-1"}},
			Context:     recoveryContext{Queue: "queue-7"},
		},
		Ports:        &recoveryPorts{authority: authority},
		AllowedTools: []string{ticketFile, beaconSend},
	}
}

func sameJSON(t *testing.T, got, want json.RawMessage) bool {
	t.Helper()
	gotCanonical, err := mcp.CanonicalJSON(got)
	if err != nil {
		return false
	}
	wantCanonical, err := mcp.CanonicalJSON(want)
	if err != nil {
		t.Fatal(err)
	}
	return bytes.Equal(gotCanonical, wantCanonical)
}

func TestGatewayDispatchesRecoveredUnknownMutationsToTheOwningCapabilityHook(t *testing.T) {
	state := &ticketState{}
	live := newReconciliationGateway(t, state)
	ledgers := memoryledger.New()
	ledger := admitCounterTurn(t, ledgers, "session-r", "turn-r", "")
	authority := ledger.Authority()
	registration := registerCounter(t, live, ledger, ticketFile, beaconSend)

	for _, tool := range []string{ticketFile, beaconSend} {
		if text, isError := callCounter(t, live, registration, tool, map[string]any{"operation_id": tool + "-1", "title": "disk full"}); !isError {
			t.Fatalf("%s with a lost response = %s, want a tool error", tool, text)
		}
	}
	unsettled := ledgers.Unsettled(authority.Key)
	if len(unsettled) != 2 || unsettled[0].ToolName != ticketFile || unsettled[1].ToolName != beaconSend ||
		unsettled[0].State != mcp.MutationUnknown || unsettled[1].State != mcp.MutationUnknown {
		t.Fatalf("unsettled reservations = %#v, want UNKNOWN %s then %s", unsettled, ticketFile, beaconSend)
	}

	// The execution expires and the process restarts: recovery has no live
	// registration and uses a new gateway with the same static capabilities.
	live.Revoke(registration)
	if err := ledgers.Revoke(authority.Key); err != nil {
		t.Fatal(err)
	}
	restarted := newReconciliationGateway(t, state)
	recovery := fencedRecovery(authority)

	found := mcp.MutationReconciliation{Disposition: mcp.ReconciliationFound, Result: json.RawMessage(`{"ticket":42}`)}
	state.answer(found, nil)
	got, err := restarted.ReconcileMutation(context.Background(), recovery, unsettled[0])
	if err != nil || got.Disposition != mcp.ReconciliationFound || !sameJSON(t, got.Result, found.Result) || got.LastError != "" {
		t.Fatalf("ReconcileMutation(%s) = %#v, %v; want the hook's FOUND outcome", ticketFile, got, err)
	}
	calls := state.reconciliations()
	if len(calls) != 1 {
		t.Fatalf("reconciliation hook calls = %d, want 1", len(calls))
	}
	invocation, reservation := calls[0].invocation, calls[0].reservation
	if !reflect.DeepEqual(reservation, unsettled[0]) {
		t.Fatalf("hook reservation = %#v, want the durable reservation %#v", reservation, unsettled[0])
	}
	if invocation.Name != ticketFile || invocation.Class != mcp.MutationTool || invocation.OperationID != unsettled[0].ID ||
		!bytes.Equal(invocation.Arguments, unsettled[0].Arguments) || invocation.Mutation != unsettled[0].Metadata {
		t.Fatalf("hook invocation = %#v, want the reservation's tool, reserved arguments, durable identity, and metadata", invocation)
	}
	if !reflect.DeepEqual(invocation.Scope, recovery.Scope) || invocation.Ports != recovery.Ports {
		t.Fatalf("hook invocation scope = %#v with ports %#v, want the recovery-bound scope and ports", invocation.Scope, invocation.Ports)
	}

	// A capability without the hook proves nothing, so its mutation stays
	// unresolved instead of being rejected or guessed.
	got, err = restarted.ReconcileMutation(context.Background(), recovery, unsettled[1])
	if err != nil || got.Disposition != mcp.ReconciliationUnresolved || len(got.Result) != 0 || got.LastError != "" {
		t.Fatalf("ReconcileMutation(%s) = %#v, %v; want UNRESOLVED", beaconSend, got, err)
	}
	if calls := state.reconciliations(); len(calls) != 1 {
		t.Fatalf("reconciliation hook calls = %d, want only the owning capability's", len(calls))
	}
}

func TestGatewayAcceptsOnlyReconciliationsThatProveOneDisposition(t *testing.T) {
	authority := counterAuthority("session-v", "turn-v")
	recovery := fencedRecovery(authority)
	unknown := mcp.MutationReservation{
		ID: "reservation-v", Provenance: mcp.MutationProvenance{AgentTurnID: "turn-v", ExecutionEpoch: 1},
		OperationID: "ticket-v", ToolName: ticketFile, Arguments: json.RawMessage(`{"operation_id":"ticket-v","title":"disk full"}`),
		Metadata: mcp.MutationMetadata{ExternalService: "tickets", ExternalResourceID: "queue-7"}, State: mcp.MutationUnknown,
	}
	for _, tc := range []struct {
		name   string
		result mcp.MutationReconciliation
		valid  bool
	}{
		{"found with a result", mcp.MutationReconciliation{Disposition: mcp.ReconciliationFound, Result: json.RawMessage(`{"ticket":7}`)}, true},
		{"definitely failed with a cause", mcp.MutationReconciliation{Disposition: mcp.ReconciliationDefinitelyFailed, LastError: "queue rejected the ticket"}, true},
		{"unresolved", mcp.MutationReconciliation{Disposition: mcp.ReconciliationUnresolved}, true},
		{"found without a result", mcp.MutationReconciliation{Disposition: mcp.ReconciliationFound}, false},
		{"found with a malformed result", mcp.MutationReconciliation{Disposition: mcp.ReconciliationFound, Result: json.RawMessage(`{"ticket":`)}, false},
		{"found with a failure", mcp.MutationReconciliation{Disposition: mcp.ReconciliationFound, Result: json.RawMessage(`{"ticket":7}`), LastError: "also failed"}, false},
		{"definitely failed without a cause", mcp.MutationReconciliation{Disposition: mcp.ReconciliationDefinitelyFailed}, false},
		{"definitely failed with a blank cause", mcp.MutationReconciliation{Disposition: mcp.ReconciliationDefinitelyFailed, LastError: "  "}, false},
		{"definitely failed with a result", mcp.MutationReconciliation{Disposition: mcp.ReconciliationDefinitelyFailed, Result: json.RawMessage(`{"ticket":7}`), LastError: "rejected"}, false},
		{"unresolved with a result", mcp.MutationReconciliation{Disposition: mcp.ReconciliationUnresolved, Result: json.RawMessage(`{"ticket":7}`)}, false},
		{"unresolved with a failure", mcp.MutationReconciliation{Disposition: mcp.ReconciliationUnresolved, LastError: "rejected"}, false},
		{"no disposition", mcp.MutationReconciliation{}, false},
		{"an unknown disposition", mcp.MutationReconciliation{Disposition: "PROBABLY_FOUND", Result: json.RawMessage(`{"ticket":7}`)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := &ticketState{}
			state.answer(tc.result, nil)
			got, err := newReconciliationGateway(t, state).ReconcileMutation(context.Background(), recovery, unknown)
			if tc.valid {
				if err != nil || got.Disposition != tc.result.Disposition || got.LastError != tc.result.LastError ||
					(len(tc.result.Result) != 0) != (len(got.Result) != 0) || (len(got.Result) != 0 && !sameJSON(t, got.Result, tc.result.Result)) {
					t.Fatalf("ReconcileMutation() = %#v, %v; want %#v", got, err, tc.result)
				}
				return
			}
			if !errors.Is(err, mcp.ErrInvalidMutationReconciliation) || !reflect.DeepEqual(got, mcp.MutationReconciliation{}) {
				t.Fatalf("ReconcileMutation() = %#v, %v; want ErrInvalidMutationReconciliation and no outcome", got, err)
			}
		})
	}

	t.Run("hook failure", func(t *testing.T) {
		state := &ticketState{}
		state.answer(mcp.MutationReconciliation{}, errors.New("ticket search unavailable"))
		got, err := newReconciliationGateway(t, state).ReconcileMutation(context.Background(), recovery, unknown)
		if err == nil || !reflect.DeepEqual(got, mcp.MutationReconciliation{}) {
			t.Fatalf("ReconcileMutation() = %#v, %v; want the external read failure and no outcome", got, err)
		}
	})
}

// Reconciliation is bound to exactly one fenced execution and one registered
// mutating capability: the gateway rejects any other reservation before a
// hook can read external state for it.
func TestGatewayRejectsReconciliationOutsideTheRecoveredExecution(t *testing.T) {
	recovery := fencedRecovery(counterAuthority("session-x", "turn-x"))
	reservation := func(change func(*mcp.MutationReservation)) mcp.MutationReservation {
		value := mcp.MutationReservation{
			ID: "reservation-x", Provenance: mcp.MutationProvenance{AgentTurnID: "turn-x", ExecutionEpoch: 1},
			OperationID: "ticket-x", ToolName: ticketFile, Arguments: json.RawMessage(`{"operation_id":"ticket-x","title":"disk full"}`),
			Metadata: mcp.MutationMetadata{ExternalService: "tickets", ExternalResourceID: "queue-7"}, State: mcp.MutationUnknown,
		}
		change(&value)
		return value
	}
	for _, tc := range []struct {
		name        string
		reservation mcp.MutationReservation
	}{
		{"an unregistered tool", reservation(func(value *mcp.MutationReservation) { value.ToolName = "ticket_close" })},
		{"another Turn", reservation(func(value *mcp.MutationReservation) { value.Provenance.AgentTurnID = "turn-y" })},
		{"another execution epoch", reservation(func(value *mcp.MutationReservation) { value.Provenance.ExecutionEpoch = 2 })},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := &ticketState{}
			state.answer(mcp.MutationReconciliation{Disposition: mcp.ReconciliationFound, Result: json.RawMessage(`{"ticket":7}`)}, nil)
			got, err := newReconciliationGateway(t, state).ReconcileMutation(context.Background(), recovery, tc.reservation)
			if !errors.Is(err, mcp.ErrInvalidMutationReconciliation) || !reflect.DeepEqual(got, mcp.MutationReconciliation{}) {
				t.Fatalf("ReconcileMutation() = %#v, %v; want ErrInvalidMutationReconciliation", got, err)
			}
			if calls := state.reconciliations(); len(calls) != 0 {
				t.Fatalf("reconciliation hook calls = %d, want none", len(calls))
			}
		})
	}
}
