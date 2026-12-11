package mcp_test

// V8 fix round 1 (correctness finding 1, orchestrator decision): the MCP
// gateway removes U+0000 from every string of a tool call's arguments once,
// before it validates, reserves, and executes the call, so the ledger
// records exactly the request the tool executes on every store, PostgreSQL
// included, whose jsonb cannot hold NUL. The store itself stays fail-closed.

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
)

func TestTheGatewayRecordsAndExecutesToolArgumentsWithoutNUL(t *testing.T) {
	now := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	durable := &mcptest.Store{}
	backend := &mcptest.RecordingBackend{Result: []byte(`{"comment_id":1}`)}
	gateway, err := mcptest.NewGateway(mcptest.Config{EndpointURL: "https://gateway.internal/mcp", Store: durable, Backend: backend, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	registration, err := gateway.Register(mcptest.ValidScope(now))
	if err != nil {
		t.Fatal(err)
	}
	mcptest.Initialize(t, gateway, registration)
	call := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"comment_on_issue","arguments":{"operation_id":"nul-comment","body":"Ready\u0000 for\u0000 review."}}}`
	response := httptest.NewRecorder()
	gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, call))
	if strings.Contains(response.Body.String(), `"isError":true`) || strings.Contains(response.Body.String(), `"error"`) {
		t.Fatalf("tool call with NUL in its arguments refused: %s", response.Body.String())
	}

	executed := backend.SingleCall(t).Arguments
	if bytes.Contains(executed, []byte(`\u0000`)) || !bytes.Contains(executed, []byte(`"Ready for review."`)) {
		t.Errorf("executed arguments = %s, want the body without NUL", executed)
	}
	if len(durable.Mutations) != 1 {
		t.Fatalf("ledger = %+v, want one reservation", durable.Mutations)
	}
	for _, recorded := range durable.Mutations {
		if bytes.Contains(recorded.Arguments, []byte(`\u0000`)) {
			t.Errorf("recorded arguments = %s, want no NUL", recorded.Arguments)
		}
		var executedValue, recordedValue any
		if json.Unmarshal(executed, &executedValue) != nil || json.Unmarshal(recorded.Arguments, &recordedValue) != nil {
			t.Fatalf("arguments are no JSON: executed %s, recorded %s", executed, recorded.Arguments)
		}
		executedJSON, _ := json.Marshal(executedValue)
		recordedJSON, _ := json.Marshal(recordedValue)
		if !bytes.Equal(executedJSON, recordedJSON) {
			t.Errorf("recorded arguments %s differ from the executed %s", recordedJSON, executedJSON)
		}
	}

	// A replay of the same call, NUL and all, is the recorded request.
	response = httptest.NewRecorder()
	gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, call))
	if strings.Contains(response.Body.String(), `"isError":true`) || backend.Count() != 1 {
		t.Errorf("replay of the call = %s with %d executions, want the recorded result and no second execution", response.Body.String(), backend.Count())
	}
}
