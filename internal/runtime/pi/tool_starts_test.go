package pi_test

import (
	"net"
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/runtime/pi"
)

// running-tool-shown-live (UI-Q23; decision 0039; M9 slice U6): the start of a tool
// reaches the orchestrator with the name under which its end does, so that people see
// which tool runs, and nothing of a tool that Omnigrex does not know.
func TestToolStartsNameTheTool(t *testing.T) {
	c, ctx := fixture(t, pi.Options{}, func(runtime net.Conn, id string) {
		admit(runtime, id)
		for _, event := range []map[string]any{
			{"type": "tool_execution_start", "toolName": "bash", "toolCallId": "first", "args": map[string]any{"command": "SENTINEL_SECRET"}},
			{"type": "tool_execution_end", "toolName": "bash", "toolCallId": "first", "isError": false},
			{"type": "tool_execution_start", "toolName": "omnigrex_get_work_item", "toolCallId": "SENTINEL SECRET"},
			{"type": "tool_execution_start", "toolName": "SENTINEL_SECRET", "toolCallId": "third"},
			{"type": "tool_execution_start", "toolName": "omnigrex_SENTINEL_SECRET", "toolCallId": "fourth"},
			{"type": "tool_execution_start"},
			{"type": "tool_execution_start", "toolName": 17},
		} {
			writeRecord(runtime, event)
		}
		settle(runtime, "stop")
	})
	type start struct{ name, call, status string }
	var starts []start
	outcome, err := c.Prompt(ctx, "tools", eventSinkFunc(func(event agentevent.AgentEvent) {
		if event.Metadata.ToolName != "" && event.Metadata.ToolObservation == nil {
			starts = append(starts, start{event.Metadata.ToolName, event.Metadata.ToolCallID, event.Metadata.Status})
		}
	}))
	if err != nil || outcome.Status != agent.Completed {
		t.Fatal(outcome, err)
	}
	if want := []start{{"bash", "first", "running"}, {"get_work_item", "", "running"}}; !slices.Equal(starts, want) {
		t.Errorf("the tools that started = %+v, want %+v", starts, want)
	}
}
