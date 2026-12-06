//go:build integration

package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/workflow"
)

// A request cancelled before its claim never launched, so its Session is
// still CREATING: its cancelled result must still be consumable, and the
// Session must then admit the next request.
func TestCancelledRequestOfANeverLaunchedSessionIsConsumable(t *testing.T) {
	harness := newPostgresPlatformHarness(t).(*postgresPlatformHarness)
	ctx := context.Background()
	fixture := seedCreatingAgentSession(t, harness.pool, 1)
	if _, err := harness.pool.Exec(ctx, `
UPDATE workflows SET status = $2, state_revision = GREATEST(state_revision, 1),
    desired_assignment_status = 'ACTIVE', desired_runtime_state = 'ACTIVE'
WHERE id = $1`, fixture.workflowID, string(workflow.StateDeveloping)); err != nil {
		t.Fatal(err)
	}
	if _, err := harness.pool.Exec(ctx, `UPDATE workflow_attempts SET current_stage = $2 WHERE id = $1`, fixture.attemptID, workflow.StageImplementation); err != nil {
		t.Fatal(err)
	}
	session := platformSession{ID: fixture.sessionID, Requests: harness.database.TurnRequests(fixture.turnSpec())}
	request := platformRequest(session, "request-"+uuid.NewString(), "count")
	acceptance := submitPlatform(t, session, request)
	if _, err := session.Requests.Cancel(ctx, request.ID); err != nil {
		t.Fatalf("Cancel() error = %v", err)
	}
	delivery := requireDelivery(t, harness, conformanceRoute, "consumer-1", time.Minute)
	if err := delivery.Acknowledge(ctx, turnexecution.ConsumptionReceipt{ID: "receipt-" + uuid.NewString()}); err != nil {
		t.Fatalf("Acknowledge() of a never-launched cancelled Turn error = %v", err)
	}
	var status string
	if err := harness.pool.QueryRow(ctx, `SELECT status FROM agent_turns WHERE id = $1`, acceptance.AgentTurnID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != string(store.AgentTurnInterrupted) {
		t.Fatalf("consumed cancelled Turn status = %s, want INTERRUPTED", status)
	}
	next := platformRequest(session, "request-"+uuid.NewString(), "next")
	if accepted := submitPlatform(t, session, next); accepted.Existing || accepted.AgentTurnID == acceptance.AgentTurnID {
		t.Fatalf("Submit() after consumption = %#v, want a new Turn", accepted)
	}
}
