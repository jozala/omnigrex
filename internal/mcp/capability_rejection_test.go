package mcp_test

// Phase-one plan sections 8 and 8.1 (slice S7a guard): moving the GitHub
// providers out of the generic gateway keeps the hook ordering and the
// agent-visible rejection shapes that every capability relies on. Call
// authorization, argument normalization/signing, and mutation planning run
// before reservation, so their failures leave no reservation and no effect;
// the reserved request is exactly the signed canonical request that executes;
// and only a definite ledger rejection proves non-admission, while an
// ambiguous persistence failure keeps the drain unresolved. The guard uses
// only the S5 generic contract (mcp.Capability hooks, mcp.Ledger, and the
// memory ledger binding), so it is independent of where the GitHub providers
// live.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/memoryledger"
)

const signedMutation = "signed_mutation"

// hookFailures selects the hook phase at which the signed test capability fails.
type hookFailures struct {
	authorize, prepare, plan error

	mutex      sync.Mutex
	executions []mcp.Invocation
}

func (failures *hookFailures) executed() []mcp.Invocation {
	failures.mutex.Lock()
	defer failures.mutex.Unlock()
	return append([]mcp.Invocation(nil), failures.executions...)
}

// signedMutationCapability is a publication-like mutation: it replaces
// untrusted signing input with a server-owned signature before reservation,
// as the GitHub publication providers do.
type signedMutationCapability struct{ failures *hookFailures }

func (signedMutationCapability) Definition() mcp.ToolDefinition {
	return mcp.ToolDefinition{
		Name: signedMutation, Description: "Publish a signed test message.", Class: mcp.MutationTool,
		InputSchema: map[string]any{
			"type": "object", "additionalProperties": false, "required": []string{"operation_id", "body"},
			"properties": map[string]any{
				"operation_id": map[string]any{"type": "string", "minLength": 1, "maxLength": 128},
				"body":         map[string]any{"type": "string", "minLength": 1, "maxLength": 1024},
			},
		},
	}
}

func (capability signedMutationCapability) AuthorizeCall(mcp.Invocation) error {
	return capability.failures.authorize
}

func (capability signedMutationCapability) PrepareArguments(invocation mcp.Invocation) (json.RawMessage, error) {
	if capability.failures.prepare != nil {
		return nil, capability.failures.prepare
	}
	var arguments map[string]any
	if err := json.Unmarshal(invocation.Arguments, &arguments); err != nil {
		return nil, err
	}
	arguments["signature"] = "server-owned signature for " + invocation.Scope.AgentTurnID
	return json.Marshal(arguments)
}

func (capability signedMutationCapability) PlanMutation(context.Context, mcp.Invocation) (mcp.MutationMetadata, error) {
	return mcp.MutationMetadata{ExternalService: "test", ExternalResourceID: "message-1"}, capability.failures.plan
}

func (capability signedMutationCapability) Execute(_ context.Context, invocation mcp.Invocation) (json.RawMessage, error) {
	capability.failures.mutex.Lock()
	defer capability.failures.mutex.Unlock()
	capability.failures.executions = append(capability.failures.executions, invocation)
	return json.RawMessage(`{"published":true}`), nil
}

// observedLedger is the real memory ledger binding with reservation attempts
// observed and, optionally, a ledger-side reservation outcome injected.
type observedLedger struct {
	mcp.Ledger

	mutex      sync.Mutex
	reserveErr error
	requests   []mcp.MutationRequest
}

func (ledger *observedLedger) ReserveMutation(ctx context.Context, request mcp.MutationRequest) (mcp.MutationReservation, error) {
	ledger.mutex.Lock()
	ledger.requests = append(ledger.requests, request)
	reserveErr := ledger.reserveErr
	ledger.mutex.Unlock()
	if reserveErr != nil {
		return mcp.MutationReservation{}, reserveErr
	}
	return ledger.Ledger.ReserveMutation(ctx, request)
}

func (ledger *observedLedger) reservations() []mcp.MutationRequest {
	ledger.mutex.Lock()
	defer ledger.mutex.Unlock()
	return append([]mcp.MutationRequest(nil), ledger.requests...)
}

func newSignedMutationGateway(t *testing.T, failures *hookFailures, reserveErr error, turn string) (*mcp.Gateway, mcp.Registration, *observedLedger) {
	t.Helper()
	gateway, err := mcp.New(mcp.Config{
		EndpointURL:  "https://gateway.internal/mcp",
		Capabilities: []mcp.Capability{signedMutationCapability{failures: failures}},
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	ledger := &observedLedger{Ledger: admitCounterTurn(t, memoryledger.New(), "session-"+turn, turn, ""), reserveErr: reserveErr}
	return gateway, registerCounter(t, gateway, ledger, signedMutation), ledger
}

func TestCapabilityHookFailuresBeforeReservationLeaveNoReservationOrEffect(t *testing.T) {
	for _, tc := range []struct {
		name     string
		failures *hookFailures
		message  string
	}{
		{"authorization rejection", &hookFailures{authorize: &mcp.CallRejection{Message: "pull request scope is required"}}, "pull request scope is required"},
		{"authorization failure", &hookFailures{authorize: errors.New("resource relationship is unavailable")}, "tool is unavailable in this turn"},
		{"signing rejection", &hookFailures{prepare: &mcp.CallRejection{Message: "agent profile identity is unavailable for signing"}}, "agent profile identity is unavailable for signing"},
		{"signing failure", &hookFailures{prepare: errors.New("signature cannot be rendered")}, "invalid tool arguments"},
		{"planning failure", &hookFailures{plan: errors.New("publication target is unavailable")}, "mutation planning failed"},
		// V6 integrity review round 3 (D4): a planning rejection, such as the
		// coordinator's human input fence of submit_review, reaches the agent
		// with its own message and reserves nothing.
		{"planning rejection", &hookFailures{plan: &mcp.CallRejection{Message: "assess A1 before submitting a review"}}, "assess A1 before submitting a review"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gateway, registration, ledger := newSignedMutationGateway(t, tc.failures, nil, "turn-1")
			text, isError := callCounter(t, gateway, registration, signedMutation, map[string]any{"operation_id": "message-1", "body": "Hello"})
			if !isError || text != tc.message {
				t.Fatalf("tools/call = %q (error %t), want safe tool error %q", text, isError, tc.message)
			}
			if reserved := ledger.reservations(); len(reserved) != 0 {
				t.Fatalf("ledger reservations = %#v, want none before the hook succeeds", reserved)
			}
			if executed := tc.failures.executed(); len(executed) != 0 {
				t.Fatalf("capability executed %d times, want no effect", len(executed))
			}
			if err := gateway.CloseAndDrain(context.Background(), registration); err != nil {
				t.Fatalf("CloseAndDrain() error = %v, want a resolved drain without any admitted mutation", err)
			}
		})
	}
}

func TestCapabilityReservesAndExecutesTheSameSignedCanonicalRequest(t *testing.T) {
	failures := &hookFailures{}
	gateway, registration, ledger := newSignedMutationGateway(t, failures, nil, "turn-1")
	text, isError := callCounter(t, gateway, registration, signedMutation, map[string]any{"operation_id": "message-1", "body": "Hello"})
	if isError || text != `{"published":true}` {
		t.Fatalf("tools/call = %q (error %t)", text, isError)
	}
	reserved := ledger.reservations()
	executed := failures.executed()
	if len(reserved) != 1 || len(executed) != 1 {
		t.Fatalf("reservations %d and executions %d, want one each", len(reserved), len(executed))
	}
	want := `{"body":"Hello","operation_id":"message-1","signature":"server-owned signature for turn-1"}`
	if string(reserved[0].Arguments) != want || string(executed[0].Arguments) != want {
		t.Fatalf("reserved %s and executed %s, want the same signed canonical request %s", reserved[0].Arguments, executed[0].Arguments, want)
	}
	if reserved[0].Metadata != (mcp.MutationMetadata{ExternalService: "test", ExternalResourceID: "message-1"}) || reserved[0].OperationID != "message-1" {
		t.Fatalf("reservation request = %#v, want the planned metadata and caller operation", reserved[0])
	}
	if err := gateway.CloseAndDrain(context.Background(), registration); err != nil {
		t.Fatalf("CloseAndDrain() error = %v", err)
	}
}

func TestLedgerReservationRejectionKeepsDefiniteAndAmbiguousShapes(t *testing.T) {
	for _, tc := range []struct {
		name       string
		reserveErr error
		text       string
		isError    bool
		ambiguous  bool
	}{
		{"definite rejection with safe message", &mcp.MutationRejection{Cause: errors.New("pending human input"), Message: "human input is pending"}, "human input is pending", true, false},
		{"definite rejection with actionable result", &mcp.MutationRejection{Cause: errors.New("question limit"), Result: json.RawMessage(`{"status":"rejected"}`)}, `{"status":"rejected"}`, false, false},
		{"definite rejection without message", &mcp.MutationRejection{Cause: errors.New("not admitted")}, "mutation was not admitted", true, false},
		{"admission closed", &mcp.MutationRejection{Cause: mcp.ErrMutationAdmissionClosed}, "mutation admission is closed", true, false},
		{"operation identity conflict", &mcp.MutationRejection{Cause: mcp.ErrMutationOperationConflict}, "mutation operation identity conflict", true, false},
		{"ambiguous persistence failure", errors.New("lost commit acknowledgment"), "mutation was not admitted", true, true},
		{"ambiguous rejection-shaped failure", mcp.OutcomeUnknown(&mcp.MutationRejection{Cause: errors.New("commit"), Message: "must not be shown"}), "mutation was not admitted", true, true},
		{"ambiguous wrapped conflict", fmt.Errorf("persist: %w", mcp.ErrMutationOperationConflict), "mutation operation identity conflict", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			failures := &hookFailures{}
			gateway, registration, ledger := newSignedMutationGateway(t, failures, tc.reserveErr, "turn-1")
			text, isError := callCounter(t, gateway, registration, signedMutation, map[string]any{"operation_id": "message-1", "body": "Hello"})
			if text != tc.text || isError != tc.isError {
				t.Fatalf("tools/call = %q (error %t), want %q (error %t)", text, isError, tc.text, tc.isError)
			}
			if len(ledger.reservations()) != 1 || len(failures.executed()) != 0 {
				t.Fatalf("reservation attempts %d and executions %d, want one attempt and no effect", len(ledger.reservations()), len(failures.executed()))
			}
			err := gateway.CloseAndDrain(context.Background(), registration)
			if tc.ambiguous && !errors.Is(err, mcp.ErrMutationDrainUnresolved) || !tc.ambiguous && err != nil {
				t.Fatalf("CloseAndDrain() error = %v, want unresolved only after an ambiguous reservation failure", err)
			}
		})
	}
}
