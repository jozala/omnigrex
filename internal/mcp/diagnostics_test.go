package mcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

func TestAuthenticatedRejectionDiagnostics(t *testing.T) {
	for _, test := range []struct {
		name, body, stage, reason, tool string
		status                          int
		modify                          func(*http.Request)
		fence                           error
	}{
		{name: "malformed", body: `{"private-sentinel":`, stage: "request_validation", reason: "invalid_json", status: 400},
		{name: "trailing", body: mcptest.DiagnosticCall + `{}`, stage: "request_validation", reason: "trailing_json", status: 400},
		{name: "version", body: `{"jsonrpc":"1.0","method":"tools/call"}`, stage: "request_validation", reason: "invalid_jsonrpc_version", status: 400},
		{name: "missing method", body: `{"jsonrpc":"2.0"}`, stage: "request_validation", reason: "missing_method", status: 400},
		{name: "invalid ID", body: `{"jsonrpc":"2.0","id":{},"method":"tools/call"}`, stage: "request_validation", reason: "invalid_request_id", status: 200},
		{name: "missing ID", body: `{"jsonrpc":"2.0","method":"tools/call"}`, stage: "request_validation", reason: "missing_request_id", status: 400},
		{name: "unknown tool", body: `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"private-sentinel","arguments":{}}}`, stage: "tool_authorization", reason: "unknown_tool", status: 200},
		{name: "disallowed tool", body: `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"submit_review","arguments":{}}}`, stage: "tool_authorization", reason: "disallowed_tool", tool: "submit_review", status: 200},
		{name: "unknown parameter", body: `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_work_item","private-sentinel":true}}`, stage: "request_validation", reason: "invalid_call_parameters", status: 200},
		{name: "metadata", body: `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_work_item","_meta":null}}`, stage: "request_validation", reason: "invalid_metadata", tool: "get_work_item", status: 200},
		{name: "arguments", body: `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_work_item","arguments":{"private-sentinel":true}}}`, stage: "argument_validation", reason: "invalid_arguments", tool: "get_work_item", status: 200},
		{name: "context", body: `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"comment_on_pull_request","arguments":{"operation_id":"context","body":"test"}}}`, stage: "tool_authorization", reason: "missing_turn_context", tool: "comment_on_pull_request", status: 200},
		{name: "protocol", stage: "initialization", reason: "invalid_protocol_version", status: 400, modify: func(r *http.Request) { r.Header.Set("MCP-Protocol-Version", "private-sentinel") }},
		{name: "accept", stage: "request_validation", reason: "invalid_accept", status: 406, modify: func(r *http.Request) { r.Header.Set("Accept", "private-sentinel") }},
		{name: "content type", stage: "request_validation", reason: "invalid_content_type", status: 415, modify: func(r *http.Request) { r.Header.Set("Content-Type", "private-sentinel") }},
		{name: "path", stage: "request_validation", reason: "invalid_path", status: 404, modify: func(r *http.Request) { r.URL.Path = "/private-sentinel" }},
		{name: "method", stage: "request_validation", reason: "unsupported_method", status: 405, modify: func(r *http.Request) { r.Method = "PUT" }},
		{name: "fence lost", stage: "turn_fence", reason: "stale_authorization", status: 401, fence: execution.ErrAuthorityLost},
		{name: "fence dependency", stage: "turn_fence", reason: "dependency_failed", status: 401, fence: errors.New("private-sentinel")},
		{name: "fence cancellation", stage: "turn_fence", reason: "canceled", status: 401, fence: context.Canceled},
		{name: "fence deadline", stage: "turn_fence", reason: "deadline_exceeded", status: 401, fence: context.DeadlineExceeded},
	} {
		t.Run(test.name, func(t *testing.T) {
			var logs bytes.Buffer
			backend := &mcptest.RecordingBackend{}
			ledger := &mcptest.RecordingLedger{}
			durable := &mcptest.Store{}
			gateway, registration := mcptest.DiagnosticGateway(t, backend, durable, ledger, &logs)
			durable.SetValidateError(test.fence)
			body := test.body
			if body == "" {
				body = mcptest.DiagnosticCall
			}
			request := mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, body)
			if test.modify != nil {
				test.modify(request)
			}
			response := httptest.NewRecorder()
			gateway.ServeHTTP(response, request)
			if response.Code != test.status || backend.Count() != 0 || ledger.Count() != 0 {
				t.Fatalf("response=%d backend=%d ledger=%d", response.Code, backend.Count(), ledger.Count())
			}
			entries := mcptest.DiagnosticEntries(t, &logs)
			if len(entries) != 1 {
				t.Fatalf("entries = %v", entries)
			}
			entry := entries[0]
			if entry["msg"] != "MCP request rejected" || entry["failure_stage"] != test.stage || entry["failure_reason"] != test.reason || entry["diagnostic_call_id"] == "" || entry["agent_turn_id"] != "turn-1" {
				t.Fatalf("entry = %v", entry)
			}
			if test.tool == "" {
				if _, ok := entry["tool_name"]; ok {
					t.Fatalf("unexpected tool: %v", entry)
				}
			} else if entry["tool_name"] != test.tool {
				t.Fatalf("tool: %v", entry)
			}
			if _, ok := entry["github_http_status"]; ok {
				t.Fatalf("unknown HTTP status emitted: %v", entry)
			}
		})
	}
}

func TestReadFailureCorrelationAndEventCounts(t *testing.T) {
	for _, test := range []struct {
		name               string
		result             json.RawMessage
		cause, ledgerError error
		code               string
	}{
		{"backend and ledger", nil, errors.New("private-sentinel"), errors.New("private-sentinel"), "backend_read_failed"},
		{"canceled", nil, context.Canceled, nil, "canceled"},
		{"deadline", nil, context.DeadlineExceeded, nil, "deadline_exceeded"},
		{"malformed", json.RawMessage(`{"private-sentinel":`), nil, nil, "backend_result_invalid"},
		{"empty", nil, nil, nil, "backend_result_invalid"},
		{"recording only", json.RawMessage(`{}`), nil, errors.New("private-sentinel"), "read_recording_failed"},
		{"success", json.RawMessage(`{}`), nil, nil, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			var logs bytes.Buffer
			backend := &mcptest.RecordingBackend{Result: test.result, Err: test.cause}
			ledger := &mcptest.RecordingLedger{Err: test.ledgerError}
			gateway, registration := mcptest.DiagnosticGateway(t, backend, &mcptest.Store{}, ledger, &logs)
			gateway.ServeHTTP(httptest.NewRecorder(), mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, mcptest.DiagnosticCall))
			entries := mcptest.DiagnosticEntries(t, &logs)
			wantCount := 1
			if test.code == "" {
				wantCount = 0
			}
			if test.cause != nil && test.ledgerError != nil {
				wantCount++
			}
			if len(entries) != wantCount {
				t.Fatalf("entries=%v", entries)
			}
			for i, entry := range entries {
				if entry["msg"] != "MCP read failed" || entry["diagnostic_call_id"] == "" || entry["diagnostic_call_id"] != entries[0]["diagnostic_call_id"] {
					t.Fatalf("uncorrelated: %v", entries)
				}
				if i == 0 && entry["failure_code"] != test.code {
					t.Fatalf("classification: %v", entry)
				}
				if i > 0 && (entry["failure_stage"] != "read_recording" || entry["duration_ms"].(float64) < entries[0]["duration_ms"].(float64)) {
					t.Fatalf("recording: %v", entry)
				}
				if _, ok := entry["github_http_status"]; ok {
					t.Fatalf("unknown status: %v", entry)
				}
			}
		})
	}
}

func TestConcurrentCallsHaveDistinctDiagnosticIDs(t *testing.T) {
	var logs bytes.Buffer // slog's JSON handler serializes writes.
	gateway, registration := mcptest.DiagnosticGateway(t, &mcptest.RecordingBackend{Err: context.Canceled}, &mcptest.Store{}, nil, &logs)
	var group sync.WaitGroup
	for range 20 {
		request := mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, mcptest.DiagnosticCall)
		group.Go(func() { gateway.ServeHTTP(httptest.NewRecorder(), request) })
	}
	group.Wait()
	entries := mcptest.DiagnosticEntries(t, &logs)
	ids := make(map[any]bool)
	for _, entry := range entries {
		if entry["diagnostic_call_id"] == "" || ids[entry["diagnostic_call_id"]] {
			t.Fatalf("duplicate ID: %v", entry)
		}
		ids[entry["diagnostic_call_id"]] = true
	}
	if len(ids) != 20 {
		t.Fatalf("got %d IDs", len(ids))
	}
}

func TestAuthenticationBlindSpotRemainsQuiet(t *testing.T) {
	var logs bytes.Buffer
	gateway, registration := mcptest.DiagnosticGateway(t, &mcptest.RecordingBackend{}, &mcptest.Store{}, nil, &logs)
	gateway.Revoke(registration)
	response := httptest.NewRecorder()
	gateway.ServeHTTP(response, mcptest.RPCRequest(t, registration, mcp.ProtocolVersion, mcptest.DiagnosticCall))
	if response.Code != 401 || logs.Len() != 0 {
		t.Fatalf("response=%d logs=%s", response.Code, &logs)
	}
}
