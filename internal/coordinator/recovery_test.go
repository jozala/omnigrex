package coordinator_test

// V1 PostgreSQL part (carried from the V1 memory review): complete_stage in
// production recovery.
//
//   - A declaration whose fenced write has an unknown commit outcome
//     (repository.ErrOutcomeUnknown) may have been recorded: complete_stage
//     leaves its reservation UNKNOWN for reconciliation, never FAILED as a
//     definite dependency failure.
//   - Recovery rebuilds the mutation recovery scope of a lost execution from
//     what the platform persisted, its Turn request and execution key, not
//     from the registration of the live Turn. Its GitHub context names the
//     Turn's Work Item as its WorkflowID, so complete_stage's mutation
//     metadata matches the reservation, and reconciliation through the
//     gateway reaches the coordinator's record: FOUND when the declaration
//     was committed, DEFINITELY_FAILED when it was not.
//
// Expected API, written before it exists:
//
//	package repository // internal/coordinator/repository
//
//	// ErrOutcomeUnknown reports a write whose commit outcome is unknown:
//	// it may or may not have been stored. A durable binding wraps it, for
//	// example, when the connection is lost during COMMIT.
//	var ErrOutcomeUnknown error
//
//	package coordinator // internal/coordinator
//
//	// RecoveredTurn is a Turn execution of the coordinator that lost its
//	// authority, as the execution platform persisted it: the submitted Turn
//	// request and the execution key. The platform binding may add the
//	// persisted evidence of the reservation being reconciled.
//	type RecoveredTurn struct {
//		Request turnexecution.TurnRequest
//		Key     execution.Key
//	}
//
//	// Recovery rebuilds the credential-free mutation recovery scope of a
//	// recovered Turn for reservation: the scope with the Turn's GitHub
//	// context (its Work Item as WorkflowID, Role, repository, and Issue),
//	// the recovery ports, which read the coordinator's record of the Turn's
//	// activation, and the recovery grant of the Turn's Role. The production
//	// platform binding (store.MutationRecoveries) delegates to it.
//	func (*Coordinator) Recovery(ctx context.Context, recovered RecoveredTurn, reservation mcp.MutationReservation) (mcp.MutationRecovery, error)

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/mcp"
)

func TestAnUnknownDeclarationCommitIsReconciledThroughTheCoordinatorsRecovery(t *testing.T) {
	for name, tc := range map[string]struct {
		committed bool
		want      mcp.ReconciliationDisposition
	}{
		"committed":     {committed: true, want: mcp.ReconciliationFound},
		"not committed": {committed: false, want: mcp.ReconciliationDefinitelyFailed},
	} {
		t.Run(name, func(t *testing.T) {
			turn := newLiveTurn(t)
			turn.openChangeProposal(t)
			turn.h.workItems.setAmbiguous(true, tc.committed)
			if text, failed := turn.declare(t, "declare-1"); !failed {
				t.Fatalf("complete_stage with an unknown commit outcome = %s, want a tool error", text)
			}
			reservation := turn.ledger.reservation(t, "declare-1")
			if reservation.State != mcp.MutationUnknown {
				t.Fatalf("declare-1 = %+v, want it UNKNOWN: the declaration may have been recorded", reservation)
			}
			turn.h.workItems.setAmbiguous(false, false)
			if activation := turn.recordedOutcome(t); (activation.Outcome != "") != tc.committed {
				t.Fatalf("activation = %+v, want a recorded declaration exactly when the write committed", activation)
			}

			recovery, err := turn.h.coordinator.Recovery(context.Background(), coordinator.RecoveredTurn{
				Request: turn.claimed.Request, Key: turn.claimed.Key,
			}, reservation)
			if err != nil {
				t.Fatalf("Recovery() error = %v", err)
			}
			reconciliation, err := turn.h.gateway.ReconcileMutation(context.Background(), recovery, reservation)
			if err != nil || reconciliation.Disposition != tc.want {
				t.Fatalf("ReconcileMutation() of the rebuilt recovery = %+v, %v, want %s", reconciliation, err, tc.want)
			}
			if tc.committed {
				var result map[string]any
				if json.Unmarshal(reconciliation.Result, &result) != nil || result["outcome"] != "published" || result["ends_attempt"] != true {
					t.Errorf("reconciled result = %s, want the published declaration", reconciliation.Result)
				}
			}
		})
	}
}

// The recovered scope is rebuilt from the Turn request, not taken from the
// live registration: a recovery for a request that is not the coordinator's
// Turn is refused.
func TestRecoveryRefusesARequestThatIsNotACoordinatorTurn(t *testing.T) {
	turn := newLiveTurn(t)
	turn.openChangeProposal(t)
	if text, failed := turn.declare(t, "declare-1"); failed {
		t.Fatalf("complete_stage failed: %s", text)
	}
	request := turn.claimed.Request
	request.Intent = json.RawMessage(`{"fixture":true}`)
	if _, err := turn.h.coordinator.Recovery(context.Background(), coordinator.RecoveredTurn{Request: request, Key: turn.claimed.Key}, turn.ledger.reservation(t, "declare-1")); err == nil {
		t.Error("Recovery() of a request that is no coordinator Turn succeeded, want an error")
	}
}
