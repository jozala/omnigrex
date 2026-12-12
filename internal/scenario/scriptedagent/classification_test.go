package scriptedagent_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/runtime/turnlaunch"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/turnexecution"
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
		Intents: func(_ scriptedagent.Turn, intent scriptedagent.Intent) ([]scriptedagent.ToolCall, error) {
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

func TestQueueAcceptsPublishChangesAndEachTerminalIntent(t *testing.T) {
	publish := scriptedagent.PublishChanges("Address review.")
	if publish.Kind != scriptedagent.KindPublishChanges || publish.Body != "Address review." {
		t.Fatalf("PublishChanges() = %+v", publish)
	}
	finish := scriptedagent.Finish("done", "Finished.")
	terminals := map[scriptedagent.Kind]scriptedagent.Intent{
		scriptedagent.KindFinish:     finish,
		scriptedagent.KindHang:       scriptedagent.Hang(),
		scriptedagent.KindCrash:      scriptedagent.Crash(),
		scriptedagent.KindWorkerLost: scriptedagent.WorkerLost(),
	}
	if len(terminals) != 4 {
		t.Fatalf("terminal intent kinds are not distinct: %v", terminals)
	}
	for kind, terminal := range terminals {
		if terminal.Kind != kind {
			t.Fatalf("terminal intent %+v, want kind %q", terminal, kind)
		}
		for name, tc := range map[string]struct {
			intents []scriptedagent.Intent
			valid   bool
		}{
			"ends a script":       {[]scriptedagent.Intent{scriptedagent.Comment("Hello."), publish, terminal}, true},
			"is the whole script": {[]scriptedagent.Intent{terminal}, true},
			"before another":      {[]scriptedagent.Intent{terminal, finish}, false},
			"in the middle":       {[]scriptedagent.Intent{terminal, scriptedagent.Comment("Hello."), terminal}, false},
		} {
			err := scriptedagent.New().Queue("developer", tc.intents)
			if (err == nil) != tc.valid {
				t.Errorf("%s %s: Queue() error = %v, want valid %t", kind, name, err, tc.valid)
			}
		}
	}
	if err := scriptedagent.New().Queue("developer", []scriptedagent.Intent{publish}); err == nil {
		t.Error("Queue() accepted a script without a terminal intent")
	}
}

// promptScript prompts one scripted Turn of intents through the scripted
// runtime over the stub gateway, failing the test if the prompt blocks.
func promptScript(t *testing.T, intents ...scriptedagent.Intent) (*scriptedagent.Agent, agent.Outcome, error) {
	t.Helper()
	scripted := scriptedagent.New()
	if err := scripted.Queue("developer", intents); err != nil {
		t.Fatal(err)
	}
	runtime, err := scripted.Runtime(scriptedagent.RuntimeConfig{
		Gateway: http.HandlerFunc(stubGateway),
		Intents: func(_ scriptedagent.Turn, intent scriptedagent.Intent) ([]scriptedagent.ToolCall, error) {
			if intent.Kind == scriptedagent.KindComment {
				return []scriptedagent.ToolCall{{Name: "comment_tool", Arguments: map[string]any{"body": intent.Body}}}, nil
			}
			return nil, nil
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
	type prompted struct {
		outcome agent.Outcome
		err     error
	}
	done := make(chan prompted, 1)
	go func() {
		outcome, err := connection.Prompt(context.Background(), "prompt", nil)
		done <- prompted{outcome, err}
	}()
	select {
	case result := <-done:
		return scripted, result.outcome, result.err
	case <-time.After(10 * time.Second):
		t.Fatal("the scripted prompt blocked; a scripted ending must return without any wall clock")
		return nil, agent.Outcome{}, nil
	}
}

func TestTerminalIntentsEndThePromptOnTheirOwnWorkerPath(t *testing.T) {
	comment := scriptedagent.Comment("Hello.")
	for _, tc := range []struct {
		name           string
		terminal       scriptedagent.Intent
		classification turnexecution.PromptErrorClassification
		is, isNot      []error
	}{
		{
			name: "hang", terminal: scriptedagent.Hang(), classification: turnexecution.PromptErrorDeadline,
			is: []error{context.DeadlineExceeded}, isNot: []error{execution.ErrAuthorityLost, agent.ErrTransport},
		},
		{
			name: "crash", terminal: scriptedagent.Crash(), classification: turnexecution.PromptErrorFailure,
			is: []error{agent.ErrTransport}, isNot: []error{execution.ErrAuthorityLost, context.DeadlineExceeded},
		},
		{
			name: "worker lost", terminal: scriptedagent.WorkerLost(),
			is: []error{execution.ErrAuthorityLost}, isNot: []error{context.DeadlineExceeded, agent.ErrTransport},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scripted, outcome, err := promptScript(t, comment, tc.terminal)
			if err == nil {
				t.Fatalf("Prompt() = %+v without an error, want the scripted %s ending", outcome, tc.name)
			}
			if outcome.Status == agent.Completed || outcome.Status == agent.Aborted {
				t.Fatalf("Prompt() status = %q, want no terminal response evidence", outcome.Status)
			}
			for _, target := range tc.is {
				if !errors.Is(err, target) {
					t.Errorf("Prompt() error %v does not wrap %v", err, target)
				}
			}
			for _, target := range tc.isNot {
				if errors.Is(err, target) {
					t.Errorf("Prompt() error %v wraps %v", err, target)
				}
			}
			if tc.classification != "" {
				if got := turnexecution.ClassifyPromptError(err); got != tc.classification {
					t.Errorf("ClassifyPromptError(%v) = %q, want %q", err, got, tc.classification)
				}
			}
			want := []scriptedagent.Call{{Profile: "developer", Tool: "comment_tool", Status: scriptedagent.Succeeded}}
			if got := scripted.Calls(); len(got) != 1 || got[0] != want[0] {
				t.Errorf("calls = %+v, want the comment before the ending", got)
			}
			if err := scripted.Err(); err != nil {
				t.Errorf("Err() = %v; a scripted ending is no script failure", err)
			}
		})
	}
}
