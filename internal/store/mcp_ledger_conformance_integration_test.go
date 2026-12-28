//go:build integration

package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/store"
)

// The PostgreSQL binding of mcp.Ledger is the ledger TurnSource binds to a
// claimed execution. It translates to the Store mutation ledger while
// enforcing its composite fences. The fixture provisions an owner that is not
// a Workflow; the suite sees only the neutral port. The binding has no retry
// lineage, so the lineage cases run on the memory binding only.
func TestPostgresMCPLedgerConformance(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	runLedgerConformance(t, &postgresLedgerHarness{database: databases[0], pool: pool, next: 870})
}

// A Turn execution has no replay ancestor: replay acknowledgment under live
// authority is an operation conflict that records nothing.
func TestPostgresMCPLedgerHasNoReplayAncestor(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	turn := (&postgresLedgerHarness{database: databases[0], pool: pool, next: 880}).NewLineage(t).(*postgresLedgerTurn)
	ctx := context.Background()
	request := conformanceRequest("op-1", `{"operation_id":"op-1"}`)
	reserved := reserve(t, turn.Ledger(), request)
	if err := turn.Ledger().AcknowledgeReplay(ctx, reserved.ID, request); !errors.Is(err, mcp.ErrMutationOperationConflict) {
		t.Fatalf("AcknowledgeReplay() error = %v, want ErrMutationOperationConflict", err)
	}
	var invocations int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM tool_invocations WHERE agent_turn_id = $1`, turn.lease.ID).Scan(&invocations); err != nil || invocations != 1 {
		t.Fatalf("durable invocations = %d, %v, want only the reservation", invocations, err)
	}
}

// Phase-one plan WP3: the real generic gateway runs a trivial non-GitHub
// capability, including a mutation, against the PostgreSQL ledger binding
// too. The registration carries no Workflow, Role, raw Profile, or GitHub
// identity; the bound ledger is its only authority.
func TestPostgresLedgerBacksTrivialCapabilityThroughGenericGateway(t *testing.T) {
	t.Parallel()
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
	gatewayRPC(t, gateway, registration, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+mcp.ProtocolVersion+`","capabilities":{},"clientInfo":{"name":"integration","version":"1"}}}`)
	gatewayRPC(t, gateway, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`)

	first := postgresCounterResult(t, callGatewayTool(t, gateway, registration, postgresCounterTool, map[string]any{"operation_id": "increment-1", "amount": 2}, false))
	replayed := postgresCounterResult(t, callGatewayTool(t, gateway, registration, postgresCounterTool, map[string]any{"operation_id": "increment-1", "amount": 2}, false))
	if !jsonEqual(t, first, json.RawMessage(`{"value":2}`)) || !jsonEqual(t, replayed, first) || counter.count() != 1 {
		t.Fatalf("mutation results = %s / %s with %d executions, want one execution replayed from the ledger", first, replayed, counter.count())
	}
	conflict := callGatewayTool(t, gateway, registration, postgresCounterTool, map[string]any{"operation_id": "increment-1", "amount": 3}, true)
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
	ctx := context.Background()
	turn, err := prepareFixtureAgentTurn(t, harness.database, harness.pool, ctx, fixture.turnSpec())
	if err != nil {
		t.Fatal(err)
	}
	// Independent lineages stay live together, so use a capacity above one.
	lease, err := acquireFixtureAgentTurn(t, harness.database, harness.pool, ctx, agentTurnExecutionJob(t, harness.pool, ctx, turn),
		turn.ControlRevision, fmt.Sprintf("ledger-conformance-%d-%s", harness.next, turn.ID[:8]), time.Minute, 64)
	if err != nil {
		t.Fatal(err)
	}
	claimed, execution, err := harness.database.BindTurnExecution(ctx, lease)
	if err != nil {
		t.Fatal(err)
	}
	if err := claimed.OpenMutationAdmission(ctx); err != nil {
		t.Fatal(err)
	}
	return &postgresLedgerTurn{harness: harness, lease: lease, ledger: execution.Ledger}
}

type postgresLedgerTurn struct {
	harness *postgresLedgerHarness
	lease   store.AgentTurnLease
	ledger  mcp.Ledger
}

func (turn *postgresLedgerTurn) Ledger() mcp.Ledger { return turn.ledger }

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
