package scriptedagent_test

// A target stopping a live Turn (F0b review). In production a coordinator
// that stops a live Turn, such as the legacy closure stop worker, removes
// its Runtime Process; Pi's transport then closes and the agent issues no
// further tool call. The scripted runtime does the same: once the target
// calls EnsureKeyStopped or EnsureKeyAbsent for the key of a live Turn,
// such as from a hook that lets the target act while the Turn is live, the
// prompt performs none of its remaining intents and ends with ErrStopped,
// which wraps agent.ErrTransport like a crash. A stopped prompt is a
// scripted ending, never a script failure: Err stays nil and
// OnlyScriptedEnding holds. Stopping another key changes nothing.

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/runtime/turnlaunch"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

var liveKey = execution.Key{AssignmentID: "participant", AgentSessionID: "session", AgentTurnID: "turn", ExecutionEpoch: 1}

// promptStoppedBy prompts one Turn of liveKey whose script comments, runs a
// hook that stops key with stop, and comments again.
func promptStoppedBy(t *testing.T, key execution.Key, stop func(*scriptedagent.Runtime, context.Context, execution.Key) error) (*scriptedagent.Agent, agent.Outcome, error) {
	t.Helper()
	scripted := scriptedagent.New()
	binding := &commentBinding{}
	runtime, err := scripted.Runtime(scriptedagent.RuntimeConfig{
		Gateway: http.HandlerFunc(stubGateway), Intents: binding.bind,
		Profile: func(execution.Key) (string, error) { return "developer", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := scripted.Queue("developer", []scriptedagent.Intent{
		scriptedagent.Comment("before the stop"),
		scriptedagent.Hook(func(ctx context.Context) error { return stop(runtime, ctx, key) }),
		scriptedagent.Comment("after the stop"),
		scriptedagent.Finish("done", "Finished."),
	}); err != nil {
		t.Fatal(err)
	}
	connect, err := runtime.Configure(context.Background(), turnlaunch.Preparation{
		Key: liveKey, MCP: agent.MCPEndpoint{Name: "omnigrex", URL: "https://mcp.scenario.test/mcp", Headers: []agent.Header{{Name: "Authorization", Value: "Bearer stub"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	connection, err := connect(context.Background(), agent.SessionIdentity{RuntimeSessionID: "runtime-session"})
	if err != nil {
		t.Fatal(err)
	}
	outcome, promptErr := connection.Prompt(context.Background(), "Do the work.", nil)
	return scripted, outcome, promptErr
}

var stops = map[string]func(*scriptedagent.Runtime, context.Context, execution.Key) error{
	"EnsureKeyStopped": (*scriptedagent.Runtime).EnsureKeyStopped,
	"EnsureKeyAbsent":  (*scriptedagent.Runtime).EnsureKeyAbsent,
}

func TestStoppingALiveTurnEndsItsPrompt(t *testing.T) {
	for name, stop := range stops {
		t.Run(name, func(t *testing.T) {
			scripted, outcome, err := promptStoppedBy(t, liveKey, stop)
			if !errors.Is(err, scriptedagent.ErrStopped) || !errors.Is(err, agent.ErrTransport) {
				t.Fatalf("Prompt() error = %v, want ErrStopped wrapping agent.ErrTransport", err)
			}
			if outcome.Status == agent.Completed {
				t.Fatalf("Prompt() outcome = %+v, want no completed prompt", outcome)
			}
			want := []scriptedagent.Call{{Profile: "developer", Tool: "comment_tool", Status: scriptedagent.Succeeded}}
			if got := scripted.Calls(); !slices.Equal(got, want) {
				t.Fatalf("calls = %+v, want only the comment before the stop %+v", got, want)
			}
			if err := scripted.Err(); err != nil {
				t.Fatalf("Err() = %v, want a stopped prompt to be no script failure", err)
			}
			if !scriptedagent.OnlyScriptedEnding(err) {
				t.Fatalf("OnlyScriptedEnding(%v) = false, want a stop to be a scripted ending", err)
			}
		})
	}
}

func TestStoppingAnotherKeyLeavesTheLiveTurnRunning(t *testing.T) {
	other := liveKey
	other.AgentTurnID = "another-turn"
	for name, stop := range stops {
		t.Run(name, func(t *testing.T) {
			scripted, outcome, err := promptStoppedBy(t, other, stop)
			if err != nil || outcome.Status != agent.Completed {
				t.Fatalf("Prompt() = %+v, %v, want a completed prompt", outcome, err)
			}
			if got := scripted.Calls(); len(got) != 2 {
				t.Fatalf("calls = %+v, want both comments", got)
			}
		})
	}
}
