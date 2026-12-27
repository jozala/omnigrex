package mcp_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
)

func TestReadResultsWithNULMatchWhatTheLedgerRecordsAndTheAgentReceives(t *testing.T) {
	for _, tc := range []struct{ name, result, want string }{
		{"nested", `{"text":"a\u0000b\u0000","array":["雪\n\t\u0000",{"literal":"\\u0000","mixed":"\\u0000\u0000"},true,false,null,9007199254740993]}`, `{"text":"ab","array":["雪\n\t",{"literal":"\\u0000","mixed":"\\u0000"},true,false,null,9007199254740993]}`},
		{"string", `"\u0000hello\u0000"`, `"hello"`},
		{"array", `["a\u0000",["b\u0000"]]`, `["a",["b"]]`},
		{"no NUL", `{"n":9007199254740993,"text":"雪\n\t"}`, `{"n":9007199254740993,"text":"雪\n\t"}`},
		{"literal", `"\\u0000"`, `"\\u0000"`},
		{"member names unchanged", `{"key\u0000":"value\u0000"}`, `{"key\u0000":"value"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now()
			durable := &mcptest.Store{}
			backend := &mcptest.RecordingBackend{Result: []byte(tc.result)}
			gateway, err := mcptest.NewGateway(mcptest.Config{EndpointURL: "https://gateway.internal/mcp", Store: durable, Backend: backend, Now: func() time.Time { return now }})
			if err != nil {
				t.Fatal(err)
			}
			registration, err := gateway.Register(mcptest.ValidScope(now))
			if err != nil {
				t.Fatal(err)
			}
			mcptest.Initialize(t, gateway, registration)
			for i := 0; i < 2; i++ {
				response := httptest.NewRecorder()
				gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_work_item","arguments":{}}}`))
				var rpc struct {
					Error  any
					Result struct {
						IsError bool
						Content []struct{ Type, Text string }
					}
				}
				if err := json.Unmarshal(response.Body.Bytes(), &rpc); err != nil {
					t.Fatal(err)
				}
				if rpc.Error != nil || rpc.Result.IsError || len(rpc.Result.Content) != 1 || rpc.Result.Content[0].Type != "text" {
					t.Fatalf("unsuccessful response: %s", response.Body.String())
				}
				if len(durable.Reads) != i+1 || backend.Count() != i+1 {
					t.Fatalf("want one record and execution per invocation: reads=%d executions=%d", len(durable.Reads), backend.Count())
				}
				record := durable.Reads[i]
				if record.ToolName != "get_work_item" || string(record.Request) != "{}" || record.LastError != "" {
					t.Fatalf("unexpected read: %+v", record)
				}
				agent := decodeNULResult(t, []byte(rpc.Result.Content[0].Text))
				recorded := decodeNULResult(t, record.Result)
				expected := decodeNULResult(t, []byte(tc.want))
				if !reflect.DeepEqual(agent, recorded) {
					t.Fatalf("agent %#v != recorded %#v", agent, recorded)
				}
				if !reflect.DeepEqual(agent, expected) || !reflect.DeepEqual(recorded, expected) {
					t.Fatalf("agent %#v and recorded %#v, want %#v", agent, recorded, expected)
				}
			}
		})
	}
}

func decodeNULResult(t *testing.T, raw []byte) any {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		t.Fatal(err)
	}
	return value
}

func TestReadResultFailuresStayFailClosed(t *testing.T) {
	for _, tc := range []struct {
		name, result          string
		backendErr, ledgerErr error
	}{
		{name: "empty"},
		{name: "invalid", result: `{"body":"\u0000"`},
		{name: "capability error", result: `{"body":"\u0000"}`, backendErr: errors.New("failed")},
		{name: "recording error", result: `{"body":"\u0000"}`, ledgerErr: errors.New("failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backend := &mcptest.RecordingBackend{Result: []byte(tc.result), Err: tc.backendErr}
			ledger := &mcptest.RecordingLedger{Err: tc.ledgerErr}
			var logs bytes.Buffer
			gateway, registration := mcptest.DiagnosticGateway(t, backend, &mcptest.Store{}, ledger, &logs)
			response := httptest.NewRecorder()
			gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, mcptest.DiagnosticCall))
			var rpc struct{ Result struct{ IsError bool } }
			if err := json.Unmarshal(response.Body.Bytes(), &rpc); err != nil {
				t.Fatal(err)
			}
			if !rpc.Result.IsError {
				t.Fatalf("unexpected success: %s", response.Body.String())
			}
		})
	}
}
