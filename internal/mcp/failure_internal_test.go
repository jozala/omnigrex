package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type classifiedTestFailure struct{ failure ReadFailure }

func (classifiedTestFailure) Error() string                    { return "secret-error-text" }
func (failure classifiedTestFailure) ReadFailure() ReadFailure { return failure.failure }
func (classifiedTestFailure) ToolMessage() string              { return "tool call failed" }

// A capability-classified failure is allowlisted by its capability, so the
// gateway keeps well-shaped codes, stages, reasons, and the capability's
// details. It still reduces every malformed token to "unclassified" at the
// final log boundary, so a capability cannot log free text through them.
func TestGatewayKeepsOnlyWellShapedCapabilityClassifiedTokens(t *testing.T) {
	for _, test := range []struct {
		name, code, stage, reason       string
		wantCode, wantStage, wantReason string
	}{
		{name: "well shaped", code: "github_invalid_response", stage: "backend_result_validation", reason: "invalid_state",
			wantCode: "github_invalid_response", wantStage: "backend_result_validation", wantReason: "invalid_state"},
		{name: "free text", code: "secret code", stage: "Secret-Stage", reason: "secret/reason",
			wantCode: "unclassified", wantStage: "unclassified", wantReason: "unclassified"},
		{name: "empty and oversized", code: "", stage: strings.Repeat("s", 65), reason: "UPPER",
			wantCode: "unclassified", wantStage: "unclassified", wantReason: "unclassified"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var logs bytes.Buffer
			gateway := &Gateway{logger: slog.New(slog.NewJSONHandler(&logs, nil))}
			request := withCallDiagnostic(httptest.NewRequest(http.MethodPost, "/mcp", nil), ToolScope{})
			err := errors.Join(errors.New("wrapped"), classifiedTestFailure{failure: ReadFailure{
				Code: test.code, Stage: test.stage, Reason: test.reason, Details: []any{"github_http_status", 422},
			}})
			gateway.logCallFailure(request.Context(), "MCP read failed", "unknown-tool", safeReadFailure(err))
			if strings.Contains(logs.String(), "secret") {
				t.Fatalf("free text escaped the final log boundary: %s", &logs)
			}
			var entry map[string]any
			if err := json.Unmarshal(logs.Bytes(), &entry); err != nil {
				t.Fatal(err)
			}
			if entry["failure_code"] != test.wantCode || entry["failure_stage"] != test.wantStage || entry["failure_reason"] != test.wantReason {
				t.Fatalf("classification = %s", &logs)
			}
			if entry["github_http_status"] != float64(422) {
				t.Fatalf("capability details were dropped: %s", &logs)
			}
		})
	}
}
