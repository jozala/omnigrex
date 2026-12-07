package scriptedagent_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/runtime/turnlaunch"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// stubGateway answers MCP like the real gateway: a refused tool call is a
// JSON-RPC error in a 200 response. The broken tool instead fails at the
// transport, as a revoked or malformed bearer token does.
func stubGateway(response http.ResponseWriter, request *http.Request) {
	body, _ := io.ReadAll(request.Body)
	var message struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			Name string `json:"name"`
		} `json:"params"`
	}
	_ = json.Unmarshal(body, &message)
	response.Header().Set("Content-Type", "application/json")
	switch {
	case message.Method == "initialize":
		_, _ = io.WriteString(response, `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-11-25","capabilities":{},"serverInfo":{"name":"stub","version":"1"}}}`)
	case message.ID == nil:
		response.WriteHeader(http.StatusAccepted)
	case message.Params.Name == "refused_tool":
		_, _ = io.WriteString(response, `{"jsonrpc":"2.0","id":`+string(message.ID)+`,"error":{"code":-32602,"message":"invalid tool call"}}`)
	case message.Params.Name == "broken_tool":
		http.Error(response, "invalid bearer token", http.StatusUnauthorized)
	default:
		_, _ = io.WriteString(response, `{"jsonrpc":"2.0","id":`+string(message.ID)+`,"result":{"content":[{"type":"text","text":"{}"}]}}`)
	}
}

func TestGatewayRefusalIsDistinguishedFromTransportFailure(t *testing.T) {
	scripted := scriptedagent.New()
	if err := scripted.Queue("developer", []scriptedagent.Intent{
		scriptedagent.Comment("refuse"), scriptedagent.Comment("break"), scriptedagent.Finish("done", "Finished."),
	}); err != nil {
		t.Fatal(err)
	}
	runtime, err := scripted.Runtime(scriptedagent.RuntimeConfig{
		Gateway: http.HandlerFunc(stubGateway),
		Intents: func(intent scriptedagent.Intent) ([]scriptedagent.ToolCall, error) {
			switch {
			case intent.Kind == scriptedagent.KindComment && intent.Body == "refuse":
				return []scriptedagent.ToolCall{{Name: "refused_tool", Arguments: map[string]any{}}}, nil
			case intent.Kind == scriptedagent.KindComment:
				return []scriptedagent.ToolCall{{Name: "broken_tool", Arguments: map[string]any{}}}, nil
			default:
				return nil, nil
			}
		},
		Profile: func(execution.Key) (string, error) { return "developer", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	key := execution.Key{AssignmentID: "participant", AgentSessionID: "session", AgentTurnID: "turn", ExecutionEpoch: 1}
	connect, err := runtime.Configure(context.Background(), turnlaunch.Preparation{
		Key: key, MCP: agent.MCPEndpoint{Name: "omnigrex", URL: "https://mcp.scenario.test/mcp", Headers: []agent.Header{{Name: "Authorization", Value: "Bearer stub"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	connection, err := connect(context.Background(), agent.SessionIdentity{RuntimeSessionID: "runtime-session"})
	if err != nil {
		t.Fatal(err)
	}
	_, promptErr := connection.Prompt(context.Background(), "prompt", nil)

	calls := scripted.Calls()
	if len(calls) == 0 || calls[0] != (scriptedagent.Call{Profile: "developer", Tool: "refused_tool", Status: scriptedagent.Rejected}) {
		t.Fatalf("calls = %+v, want the gateway's JSON-RPC refusal recorded as Rejected first", calls)
	}
	reported := promptErr != nil || scripted.Err() != nil
	for _, call := range calls[1:] {
		switch {
		case call.Tool != "broken_tool":
			t.Fatalf("unexpected call %+v", call)
		case call.Status == scriptedagent.Rejected || call.Status == scriptedagent.Succeeded || call.Status == scriptedagent.ToolError:
			t.Fatalf("transport failure recorded as %q; it must not pass for a gateway answer", call.Status)
		default:
			reported = true
		}
	}
	if !reported {
		t.Fatal("the transport failure of broken_tool was neither reported nor recorded with a distinct status")
	}
}

func TestQueueAcceptsPublishChangesAndATerminalHang(t *testing.T) {
	publish := scriptedagent.PublishChanges("Address review.")
	if publish.Kind != scriptedagent.KindPublishChanges || publish.Body != "Address review." {
		t.Fatalf("PublishChanges() = %+v", publish)
	}
	if hang := scriptedagent.Hang(); hang.Kind != scriptedagent.KindHang {
		t.Fatalf("Hang() = %+v", hang)
	}
	finish := scriptedagent.Finish("done", "Finished.")
	for name, tc := range map[string]struct {
		intents []scriptedagent.Intent
		valid   bool
	}{
		"publish then finish":   {[]scriptedagent.Intent{scriptedagent.OpenChangeProposal("T", "B"), publish, finish}, true},
		"hang ends a script":    {[]scriptedagent.Intent{scriptedagent.Comment("Hello."), scriptedagent.Hang()}, true},
		"hang before finish":    {[]scriptedagent.Intent{scriptedagent.Hang(), finish}, false},
		"hang in the middle":    {[]scriptedagent.Intent{scriptedagent.Hang(), scriptedagent.Comment("Hello."), scriptedagent.Hang()}, false},
		"publish without close": {[]scriptedagent.Intent{publish}, false},
	} {
		err := scriptedagent.New().Queue("developer", tc.intents)
		if (err == nil) != tc.valid {
			t.Errorf("%s: Queue() error = %v, want valid %t", name, err, tc.valid)
		}
	}
}
