//go:build integration

package store_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/legacyworkflow"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/workflow"
)

// The PostgreSQL binding of mcp.Ledger translates to the existing Store
// mutation ledger while enforcing its composite fences. The fixture provisions
// real legacy owner records; the suite sees only the neutral port.
func TestPostgresMCPLedgerConformance(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	runLedgerConformance(t, &postgresLedgerHarness{database: databases[0], pool: pool, next: 870})
}

// Phase-one plan WP3: the real generic gateway runs a trivial non-GitHub
// capability, including a mutation, against the PostgreSQL ledger binding
// too. The registration carries no Workflow, Role, raw Profile, or GitHub
// identity; the bound ledger is its only authority.
func TestPostgresLedgerBacksTrivialCapabilityThroughGenericGateway(t *testing.T) {
	databases, pool := openPhaseFiveStores(t, 1)
	harness := &postgresLedgerHarness{database: databases[0], pool: pool, next: 890}
	turn := harness.NewLineage(t).(*postgresLedgerTurn)
	counter := &postgresCounterCapability{}
	gateway, err := mcp.New(mcp.Config{
		EndpointURL: "https://gateway.internal/mcp", Capabilities: []mcp.Capability{counter},
		MutationFenceCheckInterval: time.Hour,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	registration, err := gateway.Register(mcp.TokenScope{
		Ledger: turn.Ledger(), AllowedTools: []string{postgresCounterTool}, ExpiresAt: time.Now().Add(30 * time.Second),
	})
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	replayGatewayRPC(t, gateway, registration, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+mcp.ProtocolVersion+`","capabilities":{},"clientInfo":{"name":"integration","version":"1"}}}`)
	replayGatewayRPC(t, gateway, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`)

	first := postgresCounterResult(t, callReplayGatewayTool(t, gateway, registration, postgresCounterTool, map[string]any{"operation_id": "increment-1", "amount": 2}, false))
	replayed := postgresCounterResult(t, callReplayGatewayTool(t, gateway, registration, postgresCounterTool, map[string]any{"operation_id": "increment-1", "amount": 2}, false))
	if !jsonEqual(t, first, json.RawMessage(`{"value":2}`)) || !jsonEqual(t, replayed, first) || counter.count() != 1 {
		t.Fatalf("mutation results = %s / %s with %d executions, want one execution replayed from the ledger", first, replayed, counter.count())
	}
	conflict := callReplayGatewayTool(t, gateway, registration, postgresCounterTool, map[string]any{"operation_id": "increment-1", "amount": 3}, true)
	if !strings.Contains(conflict, "mutation operation identity conflict") || counter.count() != 1 {
		t.Fatalf("conflicting operation = %s with %d executions", conflict, counter.count())
	}
	if err := gateway.CloseAndDrain(context.Background(), registration); err != nil {
		t.Fatalf("CloseAndDrain() error = %v", err)
	}

	var state, toolName string
	var result json.RawMessage
	if err := pool.QueryRow(context.Background(), `
SELECT state, tool_name, result FROM tool_invocations
WHERE agent_turn_id = $1 AND execution_epoch = $2 AND kind = 'MUTATION' AND operation_id = 'increment-1'`,
		turn.lease.ID, turn.lease.ExecutionEpoch).Scan(&state, &toolName, &result); err != nil {
		t.Fatalf("read durable mutation: %v", err)
	}
	if state != string(store.MutationSucceeded) || toolName != postgresCounterTool || !jsonEqual(t, result, json.RawMessage(`{"value":2}`)) {
		t.Fatalf("durable mutation = %s %s %s, want SUCCEEDED counter result", state, toolName, result)
	}
}

type postgresLedgerHarness struct {
	database *store.Store
	pool     *pgxpool.Pool
	next     int
}

func (harness *postgresLedgerHarness) NewLineage(t *testing.T) ledgerTurn {
	t.Helper()
	harness.next++
	fixture := seedAgentSession(t, harness.pool, harness.next)
	return harness.acquire(t, fixture, store.AgentTurn{})
}

func (harness *postgresLedgerHarness) acquire(t *testing.T, fixture agentFixture, retryOf store.AgentTurn) *postgresLedgerTurn {
	t.Helper()
	ctx := context.Background()
	spec := fixture.turnSpec()
	if retryOf.ID != "" {
		spec.Purpose = workflow.TurnPurposeRetry
		spec.RetryOfTurnID = retryOf.ID
	}
	turn, err := prepareFixtureAgentTurn(t, harness.database, harness.pool, ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	// Independent lineages stay live together, so use a capacity above one.
	lease, err := acquireFixtureAgentTurn(t, harness.database, harness.pool, ctx, agentTurnExecutionJob(t, harness.pool, ctx, turn),
		turn.ControlRevision, fmt.Sprintf("ledger-conformance-%d-%s", harness.next, turn.ID[:8]), time.Minute, 64)
	if err != nil {
		t.Fatal(err)
	}
	if err := harness.database.OpenMutationAdmission(ctx, lease); err != nil {
		t.Fatal(err)
	}
	ledger, err := legacyworkflow.NewLedger(harness.database, lease)
	if err != nil {
		t.Fatalf("legacyworkflow.NewLedger() error = %v", err)
	}
	return &postgresLedgerTurn{harness: harness, fixture: fixture, turn: turn, lease: lease, ledger: ledger}
}

type postgresLedgerTurn struct {
	harness *postgresLedgerHarness
	fixture agentFixture
	turn    store.AgentTurn
	lease   store.AgentTurnLease
	ledger  mcp.Ledger
}

func (turn *postgresLedgerTurn) Ledger() mcp.Ledger { return turn.ledger }

func (turn *postgresLedgerTurn) Retry(t *testing.T) ledgerTurn {
	t.Helper()
	ctx := context.Background()
	if err := turn.harness.database.CloseMutationAdmission(ctx, turn.lease); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishLiveAgentTurnForTest(ctx, turn.harness.database, turn.lease, store.AgentTurnCompletion{Status: store.AgentTurnFailed, LastError: "Agent prompt failed"}); err != nil {
		t.Fatal(err)
	}
	return turn.harness.acquire(t, turn.fixture, turn.turn)
}

func (turn *postgresLedgerTurn) CloseAdmission(t *testing.T) {
	t.Helper()
	if err := turn.harness.database.CloseMutationAdmission(context.Background(), turn.lease); err != nil {
		t.Fatal(err)
	}
}

func (turn *postgresLedgerTurn) Revoke(t *testing.T) {
	t.Helper()
	if _, err := turn.harness.pool.Exec(context.Background(), `
UPDATE agent_turn_slots SET lease_expires_at = clock_timestamp() - interval '1 second'
WHERE agent_turn_id = $1 AND execution_epoch = $2`, turn.lease.ID, turn.lease.ExecutionEpoch); err != nil {
		t.Fatal(err)
	}
}

func (turn *postgresLedgerTurn) Reads(t *testing.T) []mcp.ReadEvidence {
	t.Helper()
	rows, err := turn.harness.pool.Query(context.Background(), `
SELECT tool_name, request, result, COALESCE(last_error, ''), started_at, finished_at
FROM tool_invocations
WHERE agent_turn_id = $1 AND execution_epoch = $2 AND kind = 'READ'
ORDER BY invocation_number`, turn.lease.ID, turn.lease.ExecutionEpoch)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var reads []mcp.ReadEvidence
	for rows.Next() {
		var read mcp.ReadEvidence
		if err := rows.Scan(&read.ToolName, &read.Request, &read.Result, &read.LastError, &read.StartedAt, &read.FinishedAt); err != nil {
			t.Fatal(err)
		}
		reads = append(reads, read)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return reads
}

const postgresCounterTool = "counter_increment"

// postgresCounterResult extracts the tool result text from a JSON-RPC tools/call response.
func postgresCounterResult(t *testing.T, response string) json.RawMessage {
	t.Helper()
	var payload struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(response), &payload); err != nil || len(payload.Result.Content) != 1 {
		t.Fatalf("tools/call response = %s", response)
	}
	return json.RawMessage(payload.Result.Content[0].Text)
}

type postgresCounterCapability struct {
	mutex      sync.Mutex
	value      int64
	executions int
}

func (*postgresCounterCapability) Definition() mcp.ToolDefinition {
	return mcp.ToolDefinition{
		Name: postgresCounterTool, Description: "Increment the test counter.", Class: mcp.MutationTool,
		InputSchema: map[string]any{
			"type": "object", "additionalProperties": false, "required": []string{"operation_id", "amount"},
			"properties": map[string]any{
				"operation_id": map[string]any{"type": "string", "minLength": 1, "maxLength": 128},
				"amount":       map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
			},
		},
	}
}

func (counter *postgresCounterCapability) Execute(_ context.Context, invocation mcp.Invocation) (json.RawMessage, error) {
	var arguments struct {
		Amount int64 `json:"amount"`
	}
	if err := json.Unmarshal(invocation.Arguments, &arguments); err != nil {
		return nil, err
	}
	counter.mutex.Lock()
	defer counter.mutex.Unlock()
	counter.executions++
	counter.value += arguments.Amount
	return json.Marshal(map[string]int64{"value": counter.value})
}

func (counter *postgresCounterCapability) count() int {
	counter.mutex.Lock()
	defer counter.mutex.Unlock()
	return counter.executions
}
