package legacyworkflow

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/workflow"
)

func TestReportBlockedReturnsTurnSettlementIntent(t *testing.T) {
	result, err := reportBlockedTool{}.Execute(context.Background(), mcp.Invocation{
		Name: mcp.ToolReportBlocked, Class: mcp.MutationTool, OperationID: "blocked-1",
		Arguments: json.RawMessage(`{"operation_id":"blocked-1","reason":"missing access","details":"deployment unavailable"}`),
	})
	if err != nil || !strings.Contains(string(result), `"outcome":"BLOCKED"`) || !strings.Contains(string(result), `"reason":"missing access"`) {
		t.Fatalf("report_blocked = %s, %v", result, err)
	}
	if _, err := ReportBlockedResult(json.RawMessage(`{"operation_id":"blocked-2","reason":"  "}`)); err == nil {
		t.Fatal("blank blocking reason recorded as success")
	}
}

func TestBlockedLedgerContextAndEncodedLimit(t *testing.T) {
	c := &workflow.HandoffContext{Explanation: "Fix published.\n\nQualification incomplete.", Intervention: "Maintainer:\n- rerun CI", Evidence: "reported logs"}
	request := func(c *workflow.HandoffContext) json.RawMessage {
		encoded, err := json.Marshal(map[string]any{"operation_id": "context", "reason": "Unavailable", "context": c})
		if err != nil {
			t.Fatal(err)
		}
		return encoded
	}
	result, err := ReportBlockedResult(request(c))
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Context *workflow.HandoffContext `json:"context"`
	}
	if json.Unmarshal(result, &decoded) != nil || decoded.Context == nil || *decoded.Context != *c {
		t.Fatalf("context not round-tripped: %s", result)
	}
	c.Evidence = strings.Repeat("x", 6000)
	if _, err := ReportBlockedResult(request(c)); err == nil {
		t.Fatal("oversize context recorded as success")
	}
}
