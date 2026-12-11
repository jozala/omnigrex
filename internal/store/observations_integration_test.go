//go:build integration

package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/store"
)

// TestDurableObservationsExcludeScheduledAndClaimedWork covers pending-work
// eligibility: only due, available, unclaimed work counts. A scheduled job
// and a cancelled job are excluded, the oldest age is measured from the due
// job's availability, a fresh Store reads the same durable state, claimed
// work leaves the backlog, and a failed observation is an error rather than
// an empty, healthy state.
func TestDurableObservationsExcludeScheduledAndClaimedWork(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 2)
	ctx := context.Background()
	state, err := databases[0].ObserveDurableState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if state.ActiveTurns != 0 || state.UnresolvedMutations != 0 || len(state.Pending) != 0 {
		t.Fatalf("nonempty state: %+v", state)
	}
	turns := map[string]store.AgentTurn{}
	for number, key := range map[int]string{905: "due", 906: "scheduled", 907: "cancelled"} {
		fixture := seedAgentSession(t, pool, number)
		turn, err := prepareFixtureAgentTurn(t, databases[0], pool, ctx, fixture.turnSpec())
		if err != nil {
			t.Fatal(err)
		}
		turns[key] = turn
	}
	if _, err := pool.Exec(ctx, `
UPDATE jobs SET available_at = clock_timestamp() + CASE WHEN agent_turn_id = $1 THEN interval '1 hour' ELSE interval '-10 minutes' END
WHERE kind = 'RUN_AGENT_TURN'`, turns["scheduled"].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE jobs SET status = 'CANCELLED' WHERE agent_turn_id = $1 AND kind = 'RUN_AGENT_TURN'`, turns["cancelled"].ID); err != nil {
		t.Fatal(err)
	}
	for _, database := range databases { // Fresh process/store reads the same durable state.
		state, err = database.ObserveDurableState(ctx)
		if err != nil {
			t.Fatal(err)
		}
		pending := state.Pending["execution"]
		if pending.Count != 1 || pending.OldestSeconds < 599 || pending.OldestSeconds > 610 {
			t.Fatalf("pending: %+v", pending)
		}
	}
	lease, acquired, err := databases[0].ClaimAndAcquireAgentTurn(ctx, "observer-test", time.Minute, 8)
	if err != nil || !acquired || lease.ID != turns["due"].ID {
		t.Fatalf("claim = (%s, %t, %v), want the due Turn %s", lease.ID, acquired, err, turns["due"].ID)
	}
	state, err = databases[0].ObserveDurableState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if state.Pending["execution"].Count != 0 || state.Pending["execution"].OldestSeconds != 0 || state.ActiveTurns != 1 {
		t.Fatalf("claimed/future work counted: %+v", state)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := databases[0].ObserveDurableState(cancelled); err == nil {
		t.Fatal("failed observation reported as healthy")
	}
}

func TestDurableObservationsTrackExecutionAndUnknownMutations(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx := context.Background()
	fixture := seedAgentSession(t, pool, 901)
	turn, err := prepareFixtureAgentTurn(t, database, pool, ctx, fixture.turnSpec())
	if err != nil {
		t.Fatal(err)
	}
	state, err := database.ObserveDurableState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if state.Pending["execution"].Count != 1 || state.ActiveTurns != 0 {
		t.Fatalf("queued: %+v", state)
	}
	for _, payload := range []string{`{"control_revision":999}`, `{"unrecognized_field":true}`} {
		if _, err := pool.Exec(ctx, `UPDATE jobs SET payload = payload || $2::jsonb WHERE agent_turn_id = $1 AND kind = 'RUN_AGENT_TURN'`, turn.ID, payload); err != nil {
			t.Fatal(err)
		}
		state, err = database.ObserveDurableState(ctx)
		if err != nil || state.Pending["execution"].Count != 0 {
			t.Fatalf("invalid payload counted: %+v, %v", state, err)
		}
		if _, err := pool.Exec(ctx, `UPDATE jobs SET payload = (payload - 'unrecognized_field') || jsonb_build_object('control_revision', $2::bigint) WHERE agent_turn_id = $1 AND kind = 'RUN_AGENT_TURN'`, turn.ID, turn.ControlRevision); err != nil {
			t.Fatal(err)
		}
	}
	lease, acquired, err := database.ClaimAndAcquireAgentTurn(ctx, "observation", time.Minute, 1)
	if err != nil || !acquired || lease.ID != turn.ID {
		t.Fatalf("acquire: %v", err)
	}
	state, err = database.ObserveDurableState(ctx)
	if err != nil || state.Pending["execution"].Count != 0 || state.ActiveTurns != 1 {
		t.Fatalf("acquired: %+v, %v", state, err)
	}
	if err := database.OpenMutationAdmission(ctx, lease); err != nil {
		t.Fatal(err)
	}
	mutation, err := database.ReserveMutation(ctx, lease, store.MutationSpec{OperationID: "observed-mutation", ToolName: "comment_on_issue", Request: json.RawMessage(`{"body":"test"}`), ExternalService: "github"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.StartMutation(ctx, lease, mutation.ID); err != nil {
		t.Fatal(err)
	}
	state, err = database.ObserveDurableState(ctx)
	if err != nil || state.UnresolvedMutations != 0 {
		t.Fatalf("ordinary in-flight mutation is recovery backlog: %+v, %v", state, err)
	}
	if err := database.MarkMutationUnknown(ctx, lease, mutation.ID, errors.New("unknown")); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE tool_invocations SET started_at = clock_timestamp() - interval '5 minutes', updated_at = clock_timestamp() WHERE id = $1`, mutation.ID); err != nil {
		t.Fatal(err)
	}
	state, err = database.ObserveDurableState(ctx)
	if err != nil || state.UnresolvedMutations != 1 || state.OldestUnresolvedSeconds < 299 {
		t.Fatalf("unknown: %+v, %v", state, err)
	}
	if err := database.BeginMutationReconciliation(ctx, lease, mutation.ID); err != nil {
		t.Fatal(err)
	}
	state, err = database.ObserveDurableState(ctx)
	if err != nil || state.OldestUnresolvedSeconds < 299 {
		t.Fatalf("retry reset unresolved age: %+v, %v", state, err)
	}
	if err := database.CompleteMutation(ctx, lease, mutation.ID, json.RawMessage(`{"ok":true}`)); err != nil {
		t.Fatal(err)
	}
	state, err = database.ObserveDurableState(ctx)
	if err != nil || state.UnresolvedMutations != 0 || state.OldestUnresolvedSeconds != 0 {
		t.Fatalf("resolved: %+v, %v", state, err)
	}
}

// TestDurableObservationsMeasureWebhookRetryDelay covers the webhook backlog
// of deliveries whose retry was deferred: a delivery whose retry is still
// scheduled is not pending, and a due retry's age is measured from its retry
// time, not from when the delivery was received.
func TestDurableObservationsMeasureWebhookRetryDelay(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database, ctx := databases[0], t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO webhook_deliveries (delivery_id, event_name, payload, status, received_at, retry_at)
VALUES (gen_random_uuid(), 'push', '{}'::bytea, 'PENDING', clock_timestamp() - interval '1 hour', clock_timestamp() + interval '1 hour'),
       (gen_random_uuid(), 'push', '{}'::bytea, 'PENDING', clock_timestamp() - interval '1 hour', clock_timestamp() - interval '10 seconds')`); err != nil {
		t.Fatal(err)
	}
	state, err := database.ObserveDurableState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if webhooks := state.Pending["webhooks"]; webhooks.Count != 1 || webhooks.OldestSeconds < 9 || webhooks.OldestSeconds > 20 {
		t.Fatalf("webhook retry backlog = %+v, want one due retry about 10 seconds old", webhooks)
	}
}

func TestDurableObservationsIncludeReservedCreatingSession(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database, ctx := databases[0], t.Context()
	fixture := seedCreatingAgentSession(t, pool, 939)
	turn, err := prepareFixtureAgentTurn(t, database, pool, ctx, fixture.turnSpec())
	if err != nil {
		t.Fatal(err)
	}
	// A runtime reservation made before an interrupted activation keeps the Session eligible.
	if _, err := pool.Exec(ctx, `UPDATE agent_sessions SET runtime_session_id = id::text WHERE id = $1`, fixture.sessionID); err != nil {
		t.Fatal(err)
	}
	state, err := database.ObserveDurableState(ctx)
	if err != nil || state.Pending["execution"].Count != 1 {
		t.Fatalf("reserved Creating Session is not observable as eligible: %+v %v", state, err)
	}
	lease, acquired, err := database.ClaimAndAcquireAgentTurn(ctx, "reserved-observation", time.Minute, 1)
	if err != nil || !acquired || lease.ID != turn.ID {
		t.Fatalf("observed execution is not actually eligible: %+v %t %v", lease, acquired, err)
	}
	state, err = database.ObserveDurableState(ctx)
	if err != nil || state.Pending["execution"].Count != 0 || state.ActiveTurns != 1 {
		t.Fatalf("claimed execution remained pending: %+v %v", state, err)
	}
}

func TestDurableObservationsWaitForCleanupBeforeMutationRecovery(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	database := databases[0]
	ctx := context.Background()
	fixture := seedAgentSession(t, pool, 903)
	if _, err := prepareFixtureAgentTurn(t, database, pool, ctx, fixture.turnSpec()); err != nil {
		t.Fatal(err)
	}
	lease, acquired, err := database.ClaimAndAcquireAgentTurn(ctx, "observer", time.Minute, 1)
	if err != nil || !acquired {
		t.Fatalf("acquire: %v", err)
	}
	if err := database.OpenMutationAdmission(ctx, lease); err != nil {
		t.Fatal(err)
	}
	mutation, err := database.ReserveMutation(ctx, lease, store.MutationSpec{OperationID: "recovery-observation", ToolName: "comment_on_issue", Request: json.RawMessage(`{"body":"test"}`), ExternalService: "github"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.StartMutation(ctx, lease, mutation.ID); err != nil {
		t.Fatal(err)
	}
	if err := database.MarkMutationUnknown(ctx, lease, mutation.ID, errors.New("unknown")); err != nil {
		t.Fatal(err)
	}
	if err := database.CloseMutationAdmission(ctx, lease); err != nil {
		t.Fatal(err)
	}
	if _, err := database.BeginAgentTurnRecovery(ctx, lease); err != nil {
		t.Fatal(err)
	}
	state, err := database.ObserveDurableState(ctx)
	if err != nil || state.Pending["runtime_cleanup"].Count != 1 || state.Pending["mutation_recovery"].Count != 0 {
		t.Fatalf("before cleanup: %+v, %v", state, err)
	}
	stop, err := database.ClaimJobKind(ctx, store.AgentTurnRecoveryQueue, store.StopStaleRuntimeJobKind, "observer-stop", time.Minute)
	if err != nil || stop == nil {
		t.Fatalf("claim stop: %v", err)
	}
	if _, err := database.AcknowledgeRecoveredRuntimeStopped(ctx, *stop); err != nil {
		t.Fatal(err)
	}
	state, err = database.ObserveDurableState(ctx)
	if err != nil || state.Pending["runtime_cleanup"].Count != 0 || state.Pending["mutation_recovery"].Count != 1 {
		t.Fatalf("after cleanup: %+v, %v", state, err)
	}
}

func TestDurableObservationQueryPlanWithRetainedHistory(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	ctx := context.Background()
	fixture := seedAgentSession(t, pool, 904)
	turn, err := prepareFixtureAgentTurn(t, databases[0], pool, ctx, fixture.turnSpec())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO jobs (id, queue, kind, status, max_attempts, completed_at)
SELECT gen_random_uuid(), 'participant-retention', 'COLLECT_PARTICIPANTS', 'SUCCEEDED', 3, clock_timestamp() FROM generate_series(1, 20000)`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO tool_invocations (id, agent_turn_id, execution_epoch, invocation_number, tool_name, kind, state, finished_at)
SELECT gen_random_uuid(), turn.id, turn.execution_epoch, item, 'comment_on_issue', 'MUTATION', 'SUCCEEDED', clock_timestamp()
FROM generate_series(1, 20000) item CROSS JOIN agent_turns turn WHERE turn.id = $1`, turn.ID); err != nil {
		t.Fatal(err)
	}
	// Retained processed webhook history surrounds a pending delivery, a
	// delivery due for retry, and one whose retry is still in the future.
	if _, err := pool.Exec(ctx, `
INSERT INTO webhook_deliveries (delivery_id, event_name, action, repository_id, issue_id, issue_number, payload, status, processed_at)
SELECT gen_random_uuid(), 'issues', 'reopened', 1, item, item, '{}'::bytea, 'PROCESSED', clock_timestamp() FROM generate_series(1, 20000) item`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO webhook_deliveries (delivery_id, event_name, action, repository_id, issue_id, issue_number, payload, status, attempt_count, retry_at)
VALUES (gen_random_uuid(), 'issues', 'reopened', 1, 30001, 30001, '{}'::bytea, 'PENDING', 0, NULL),
       (gen_random_uuid(), 'push', '', 1, 30002, 30002, '{}'::bytea, 'PENDING', 1, clock_timestamp() - interval '1 second'),
       (gen_random_uuid(), 'push', '', 1, 30003, 30003, '{}'::bytea, 'PENDING', 1, clock_timestamp() + interval '1 hour')`); err != nil {
		t.Fatal(err)
	}
	// V13 r1 (correctness nit 5): 20,000 retained closed configurable
	// coordinator Work Items, each with a handed-off Attempt and a completed
	// one, an ended activation of each, and three finished effects of each,
	// one of the handed-off Attempt FAILED, surround one active Work Item
	// with a due effect and an effect queued behind it.
	if _, err := pool.Exec(ctx, `
INSERT INTO coordinator_definition_snapshots (hash, canonical) VALUES (encode(sha256('{}'::bytea), 'hex'), '{}'::bytea);
INSERT INTO coordinator_work_items (id, subject, workflow, revision, closed)
SELECT 'retained-' || item, '{}'::jsonb, 'retained', 3, true FROM generate_series(1, 20000) item;
INSERT INTO coordinator_attempts (work_item_id, number, definition_hash, source_commit, state,
    handoff_cause, handoff_activation_id, handoff_detail, completed_label, handoff_label)
SELECT 'retained-' || item, attempt, encode(sha256('{}'::bytea), 'hex'), 'retained-commit',
       CASE attempt WHEN 1 THEN 'HUMAN_HANDOFF' ELSE 'COMPLETED' END,
       CASE attempt WHEN 1 THEN 'NO_OUTCOME' END,
       CASE attempt WHEN 1 THEN 'retained-' || item || '.1.1' END,
       CASE attempt WHEN 1 THEN 'retained' END,
       'omnigrex:done', 'omnigrex:human-handoff'
FROM generate_series(1, 20000) item CROSS JOIN generate_series(1, 2) attempt;
INSERT INTO coordinator_activations (work_item_id, attempt_number, "position", id, stage, trigger, state)
SELECT 'retained-' || item, attempt, 0, 'retained-' || item || '.' || attempt || '.1', 'development', 'workflow.started', 'ENDED'
FROM generate_series(1, 20000) item CROSS JOIN generate_series(1, 2) attempt;
INSERT INTO coordinator_effects (work_item_id, "position", id, attempt_number, activation_id, kind, value, state, tries, finished_at)
SELECT 'retained-' || item, (attempt - 1) * 3 + effect - 1, 'retained-' || item || '.' || attempt || '.' || effect, attempt,
       'retained-' || item || '.' || attempt || '.1', 'github_label_add', 'retained',
       CASE WHEN attempt = 1 AND effect = 3 THEN 'FAILED' ELSE 'DONE' END, 1, clock_timestamp()
FROM generate_series(1, 20000) item CROSS JOIN generate_series(1, 2) attempt CROSS JOIN generate_series(1, 3) effect;
INSERT INTO coordinator_work_items (id, subject, workflow, revision) VALUES ('live', '{}'::jsonb, 'retained', 1);
INSERT INTO coordinator_attempts (work_item_id, number, definition_hash, source_commit, state, completed_label, handoff_label)
VALUES ('live', 1, encode(sha256('{}'::bytea), 'hex'), 'retained-commit', 'ACTIVE', 'omnigrex:done', 'omnigrex:human-handoff');
INSERT INTO coordinator_activations (work_item_id, attempt_number, "position", id, stage, trigger, state)
VALUES ('live', 1, 0, 'live.1.1', 'development', 'workflow.started', 'ACTIVE');
INSERT INTO coordinator_effects (work_item_id, "position", id, attempt_number, activation_id, kind, value, state, tries, finished_at)
VALUES ('live', 0, 'live.1', 1, 'live.1.1', 'github_label_add', 'live', 'DONE', 1, clock_timestamp()),
       ('live', 1, 'live.2', 1, 'live.1.1', 'github_label_add', 'live', 'PENDING', 0, NULL),
       ('live', 2, 'live.3', 1, 'live.1.1', 'github_comment', 'live', 'PENDING', 0, NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `ANALYZE jobs; ANALYZE tool_invocations; ANALYZE webhook_deliveries;
ANALYZE coordinator_work_items; ANALYZE coordinator_attempts; ANALYZE coordinator_activations; ANALYZE coordinator_effects`); err != nil {
		t.Fatal(err)
	}
	state, err := databases[0].ObserveDurableState(ctx)
	if err != nil || state.Pending["execution"].Count != 1 || state.UnresolvedMutations != 0 {
		t.Fatalf("retained history: %+v, %v", state, err)
	}
	if state.Pending["webhooks"].Count != 2 {
		t.Fatalf("due webhook count: %+v", state.Pending)
	}
	if state.Pending["coordinator_effects"].Count != 1 {
		t.Fatalf("due coordinator effect count: %+v", state.Pending)
	}
	if want := map[string]int64{"COMPLETED": 20000, "ACTIVE": 1}; !maps.Equal(state.Attempts, want) {
		t.Fatalf("latest Attempts by state = %v, want %v", state.Attempts, want)
	}
	query, err := os.ReadFile("observations.sql")
	if err != nil {
		t.Fatal(err)
	}
	bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var plan json.RawMessage
	if err := pool.QueryRow(bounded, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+string(query)).Scan(&plan); err != nil {
		t.Fatal(err)
	}
	t.Logf("aggregate plan with 20,000 retained rows in each history table and 20,000 retained closed Work Items: %s", plan)
}
