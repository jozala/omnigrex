package mcp_test

// Phase-two plan section 6.4 (F1a): Role-tool authority on recovery is
// enforced by the gateway and fails closed. The recovery binding rebuilds the
// recovered Turn's explicit tool grant from Role Policy, including the
// retired-Role recovery exception, and carries it in MutationRecovery; the
// scope itself stays free of Role. The gateway dispatches a reservation to
// its capability hook only when the reservation's tool is in that grant. A
// nil or empty grant never expands to full authority (phase-one S2).

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/jozala/omnigrex/internal/mcp"
)

func grantedReservation() mcp.MutationReservation {
	return mcp.MutationReservation{
		ID: "reservation-g", Provenance: mcp.MutationProvenance{AgentTurnID: "turn-g", ExecutionEpoch: 1},
		OperationID: "ticket-g", ToolName: ticketFile, Arguments: json.RawMessage(`{"operation_id":"ticket-g","title":"disk full"}`),
		Metadata: mcp.MutationMetadata{ExternalService: "tickets", ExternalResourceID: "queue-7"}, State: mcp.MutationUnknown,
	}
}

func TestGatewayReconcilesOnlyToolsInTheRecoveredGrant(t *testing.T) {
	found := mcp.MutationReconciliation{Disposition: mcp.ReconciliationFound, Result: json.RawMessage(`{"ticket":7}`)}
	for _, tc := range []struct {
		name    string
		grant   []string
		granted bool
	}{
		{name: "tool in the grant", grant: []string{beaconSend, ticketFile}, granted: true},
		{name: "tool not in the grant", grant: []string{beaconSend}},
		{name: "nil grant", grant: nil},
		{name: "empty grant", grant: []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := &ticketState{}
			state.answer(found, nil)
			recovery := fencedRecovery(counterAuthority("session-g", "turn-g"))
			recovery.AllowedTools = tc.grant

			got, err := newReconciliationGateway(t, state).ReconcileMutation(context.Background(), recovery, grantedReservation())
			calls := state.reconciliations()
			if tc.granted {
				if err != nil || got.Disposition != mcp.ReconciliationFound || !sameJSON(t, got.Result, found.Result) {
					t.Fatalf("ReconcileMutation() = %#v, %v; want the hook's FOUND outcome", got, err)
				}
				if len(calls) != 1 || calls[0].reservation.ID != "reservation-g" {
					t.Fatalf("reconciliation hook calls = %#v, want exactly the granted reservation", calls)
				}
				return
			}
			if !errors.Is(err, mcp.ErrInvalidMutationReconciliation) || !reflect.DeepEqual(got, mcp.MutationReconciliation{}) {
				t.Fatalf("ReconcileMutation() = %#v, %v; want ErrInvalidMutationReconciliation and no outcome", got, err)
			}
			if len(calls) != 0 {
				t.Fatalf("reconciliation hook calls = %d, want none for an ungranted tool", len(calls))
			}
		})
	}
}
