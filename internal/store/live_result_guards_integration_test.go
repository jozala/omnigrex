//go:build integration

package store_test

// Result route and publication guards of a live Agent Turn.

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jozala/omnigrex/internal/store"
)

// TestActiveAgentTurnRequiresResultRoute backstops startup route validation:
// once migrated, no Turn can exist without the route bound at admission.
func TestActiveAgentTurnRequiresResultRoute(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	_, lease := prepareLiveResultTurn(t, databases[0], pool, ctx, 1691)
	_, err := pool.Exec(ctx, `UPDATE agent_turns SET result_route = NULL WHERE id = $1`, lease.ID)
	var violation *pgconn.PgError
	if !errors.As(err, &violation) || violation.Code != "23502" || violation.ColumnName != "result_route" {
		t.Fatalf("active Turn without a result route error = %v, want the result_route not-null violation", err)
	}
}

// TestReconcilingAgentTurnNeverPublishes pins that a Turn closed with an
// unresolved mutation stays with recovery even after its live execution
// resolves that mutation: RECONCILING never becomes a publishable result.
func TestReconcilingAgentTurnNeverPublishes(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	lease := acquireGatewayTurn(t, database, pool, seedAgentSession(t, pool, 1693), "reconciling-owner").Lease
	mutation, err := database.ReserveMutation(ctx, lease, store.MutationSpec{
		OperationID: "resolved-after-close", ToolName: "post_message",
		Request: json.RawMessage(`{"body":"ambiguous"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.StartMutation(ctx, lease, mutation.ID); err != nil {
		t.Fatal(err)
	}
	if err := database.MarkMutationUnknown(ctx, lease, mutation.ID, errors.New("response lost")); err != nil {
		t.Fatal(err)
	}
	if err := database.CloseMutationAdmissionWithPromptEvidence(ctx, lease, "completed", ""); err != nil {
		t.Fatal(err)
	}
	if err := database.BeginMutationReconciliation(ctx, lease, mutation.ID); err != nil {
		t.Fatal(err)
	}
	if err := database.FailMutation(ctx, lease, mutation.ID, errors.New("comment was not created")); err != nil {
		t.Fatal(err)
	}
	var turnStatus string
	var unsettled int
	if err := pool.QueryRow(ctx, `
SELECT turn.status, (SELECT count(*) FROM tool_invocations WHERE agent_turn_id = turn.id AND execution_epoch = turn.execution_epoch
    AND kind = 'MUTATION' AND state NOT IN ('SUCCEEDED', 'FAILED'))
FROM agent_turns AS turn WHERE turn.id = $1`, lease.ID).Scan(&turnStatus, &unsettled); err != nil {
		t.Fatal(err)
	}
	if turnStatus != string(store.AgentTurnReconciling) || unsettled != 0 {
		t.Fatalf("resolved Turn = %s with %d unsettled mutations, want RECONCILING with a terminal ledger", turnStatus, unsettled)
	}
	if _, err := database.PublishAgentTurnResult(ctx, lease, completedLiveTechnicalResult()); !errors.Is(err, store.ErrAgentTurnMutationsUnsettled) {
		t.Fatalf("PublishAgentTurnResult() from RECONCILING error = %v, want ErrAgentTurnMutationsUnsettled", err)
	}
	assertNoLiveResult(t, pool, ctx, lease)
}
