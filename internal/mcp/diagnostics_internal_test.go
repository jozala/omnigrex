package mcp

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDiagnosticPrefixHasNonFailingFallback(t *testing.T) {
	if prefix := newDiagnosticPrefix(strings.NewReader("")); prefix == "" {
		t.Fatal("missing fallback prefix")
	}
}

func TestFinalLogBoundaryDiscardsUntrustedDiagnosticValues(t *testing.T) {
	var logs bytes.Buffer
	gateway := &Gateway{logger: slog.New(slog.NewJSONHandler(&logs, nil))}
	request := withCallDiagnostic(httptest.NewRequest(http.MethodPost, "/mcp", nil), ToolScope{})
	gateway.logCallFailure(request.Context(), "MCP read failed", "secret-tool", readFailure{
		code: "secret-code", stage: "secret-stage", reason: "secret-reason",
		details: []any{"validation_field", "secret-field", "github_request_id", "secret-header", "github_http_status", 999},
	})
	if strings.Contains(logs.String(), "secret-") {
		t.Fatalf("diagnostic values escaped the final allowlist: %s", &logs)
	}
	var entry map[string]any
	if err := json.Unmarshal(logs.Bytes(), &entry); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"failure_code", "failure_stage", "failure_reason"} {
		if entry[key] != "unclassified" {
			t.Fatalf("missing fallback: %s", &logs)
		}
	}
	for _, key := range []string{"tool_name", "validation_field", "github_http_status", "github_request_id"} {
		if _, exists := entry[key]; exists {
			t.Fatalf("untrusted optional field: %s", &logs)
		}
	}
}
