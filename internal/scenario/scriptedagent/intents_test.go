package scriptedagent_test

// Intents added for the F0b legacy baseline (plan section 6.3, slice F0b in
// section 6.4):
//
//   - A Binding receives the Turn it binds for, scriptedagent.Turn with the
//     Turn's Agent Profile and its rendered prompt, besides the intent. A real
//     agent learns the identities it must name, such as the delivered human
//     inputs it assesses, from its prompt; a target's binding does the same.
//   - AssessInput(explanation) is a non-terminal intent: the agent explicitly
//     assesses every human input delivered to the Turn and resolves the
//     clarification questions those inputs answer.
//   - Hook(action) is a non-terminal intent that binds to no tool call: the
//     scripted agent runs action itself while the Turn is live, between the
//     intents around it, so a scenario can act, such as closing the Issue,
//     in the middle of a Turn. A failing action fails the prompt as a script
//     failure that Err reports; the intents after it do not run.

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/runtime/turnlaunch"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// promptWith prompts one scripted Turn of profile with prompt through the
// scripted runtime over the stub gateway and binding.
func promptWith(t *testing.T, binding scriptedagent.Binding, prompt string, intents ...scriptedagent.Intent) (*scriptedagent.Agent, agent.Outcome, error) {
	t.Helper()
	scripted := scriptedagent.New()
	if err := scripted.Queue("developer", intents); err != nil {
		t.Fatal(err)
	}
	runtime, err := scripted.Runtime(scriptedagent.RuntimeConfig{
		Gateway: http.HandlerFunc(stubGateway), Intents: binding,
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
	outcome, promptErr := connection.Prompt(context.Background(), prompt, nil)
	return scripted, outcome, promptErr
}

// commentBinding binds each Comment to one comment_tool call and every other
// intent to no call, and records every Turn and intent kind it bound.
type commentBinding struct {
	turns []scriptedagent.Turn
	kinds []scriptedagent.Kind
}

func (binding *commentBinding) bind(turn scriptedagent.Turn, intent scriptedagent.Intent) ([]scriptedagent.ToolCall, error) {
	binding.turns = append(binding.turns, turn)
	binding.kinds = append(binding.kinds, intent.Kind)
	if intent.Kind == scriptedagent.KindComment {
		return []scriptedagent.ToolCall{{Name: "comment_tool", Arguments: map[string]any{"body": intent.Body}}}, nil
	}
	return nil, nil
}

func TestBindingReceivesTheTurnProfileAndPrompt(t *testing.T) {
	binding := &commentBinding{}
	prompt := `{"human_input":[{"id":"input-1","round_id":"round-1"}]}`
	_, outcome, err := promptWith(t, binding.bind, prompt,
		scriptedagent.AssessInput("The maintainer chose English."), scriptedagent.Comment("Hello."), scriptedagent.Finish("done", "Finished."))
	if err != nil || outcome.Status != agent.Completed {
		t.Fatalf("Prompt() = %+v, %v; want a completed prompt", outcome, err)
	}
	want := scriptedagent.Turn{Profile: "developer", Prompt: prompt}
	if len(binding.turns) == 0 {
		t.Fatal("the binding was never called")
	}
	for _, turn := range binding.turns {
		if turn != want {
			t.Fatalf("binding Turn = %+v, want the Turn's Profile and its exact prompt %+v", turn, want)
		}
	}
	wantKinds := []scriptedagent.Kind{scriptedagent.KindAssessInput, scriptedagent.KindComment, scriptedagent.KindFinish}
	if !slices.Equal(binding.kinds, wantKinds) {
		t.Fatalf("bound intent kinds = %v, want %v", binding.kinds, wantKinds)
	}
}

func TestAssessInputIsANonTerminalIntent(t *testing.T) {
	assess := scriptedagent.AssessInput("The maintainer chose English.")
	if assess.Kind != scriptedagent.KindAssessInput || assess.Body != "The maintainer chose English." {
		t.Fatalf("AssessInput() = %+v", assess)
	}
	finish := scriptedagent.Finish("published", "Done.")
	if err := scriptedagent.New().Queue("developer", []scriptedagent.Intent{assess, finish}); err != nil {
		t.Fatalf("Queue(AssessInput, Finish) error = %v", err)
	}
	if err := scriptedagent.New().Queue("developer", []scriptedagent.Intent{assess}); err == nil {
		t.Fatal("Queue() accepted a script that ends with AssessInput, which is no terminal intent")
	}
}

func TestHookRunsWhileTheTurnIsLiveBetweenItsNeighbours(t *testing.T) {
	binding := &commentBinding{}
	var scripted *scriptedagent.Agent
	var callsAtHook []scriptedagent.Call
	hooked := 0
	hook := scriptedagent.Hook(func(ctx context.Context) error {
		if ctx == nil {
			return errors.New("the hook got no context")
		}
		hooked++
		callsAtHook = scripted.Calls()
		return nil
	})
	if hook.Kind != scriptedagent.KindHook {
		t.Fatalf("Hook() kind = %q, want %q", hook.Kind, scriptedagent.KindHook)
	}

	scripted = scriptedagent.New()
	if err := scripted.Queue("developer", []scriptedagent.Intent{
		scriptedagent.Comment("before"), hook, scriptedagent.Comment("after"), scriptedagent.Finish("done", "Finished."),
	}); err != nil {
		t.Fatal(err)
	}
	runtime, err := scripted.Runtime(scriptedagent.RuntimeConfig{
		Gateway: http.HandlerFunc(stubGateway), Intents: binding.bind,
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
	outcome, err := connection.Prompt(context.Background(), "prompt", nil)
	if err != nil || outcome.Status != agent.Completed {
		t.Fatalf("Prompt() = %+v, %v; want a completed prompt", outcome, err)
	}

	if hooked != 1 {
		t.Fatalf("the hook ran %d times, want once", hooked)
	}
	comment := scriptedagent.Call{Profile: "developer", Tool: "comment_tool", Status: scriptedagent.Succeeded}
	if !slices.Equal(callsAtHook, []scriptedagent.Call{comment}) {
		t.Fatalf("calls when the hook ran = %+v, want exactly the comment before it", callsAtHook)
	}
	if got := scripted.Calls(); !slices.Equal(got, []scriptedagent.Call{comment, comment}) {
		t.Fatalf("calls = %+v, want the two comments and no call for the hook", got)
	}
	if slices.Contains(binding.kinds, scriptedagent.KindHook) {
		t.Fatalf("bound intent kinds = %v; the scripted agent runs a hook itself and never binds it", binding.kinds)
	}
	if err := scripted.Err(); err != nil {
		t.Fatalf("Err() = %v, want none", err)
	}
}

func TestFailingHookFailsThePromptAsAScriptFailure(t *testing.T) {
	binding := &commentBinding{}
	failure := errors.New("the Issue could not be closed")
	scripted, outcome, err := promptWith(t, binding.bind, "prompt",
		scriptedagent.Hook(func(context.Context) error { return failure }),
		scriptedagent.Comment("after"), scriptedagent.Finish("done", "Finished."))
	if err == nil || outcome.Status == agent.Completed {
		t.Fatalf("Prompt() = %+v, %v; want the hook's failure to fail the prompt", outcome, err)
	}
	if reported := scripted.Err(); !errors.Is(reported, failure) {
		t.Fatalf("Err() = %v, want it to report the hook failure %v", reported, failure)
	}
	if got := scripted.Calls(); len(got) != 0 {
		t.Fatalf("calls = %+v; the intents after a failed hook must not run", got)
	}
	if scriptedagent.OnlyScriptedEnding(err) {
		t.Fatalf("OnlyScriptedEnding(%v) = true; a failed hook is no scripted ending", err)
	}
}

func TestQueueAcceptsHooksAsNonTerminalIntentsWithAnAction(t *testing.T) {
	hook := scriptedagent.Hook(func(context.Context) error { return nil })
	finish := scriptedagent.Finish("done", "Finished.")
	for name, tc := range map[string]struct {
		intents []scriptedagent.Intent
		valid   bool
	}{
		"hook then finish":     {[]scriptedagent.Intent{hook, finish}, true},
		"hook between calls":   {[]scriptedagent.Intent{scriptedagent.Comment("a"), hook, scriptedagent.Comment("b"), scriptedagent.Hang()}, true},
		"hook alone":           {[]scriptedagent.Intent{hook}, false},
		"hook without action":  {[]scriptedagent.Intent{scriptedagent.Hook(nil), finish}, false},
		"hook after a finish":  {[]scriptedagent.Intent{finish, hook}, false},
		"assess between hooks": {[]scriptedagent.Intent{hook, scriptedagent.AssessInput("ok"), hook, finish}, true},
	} {
		err := scriptedagent.New().Queue("developer", tc.intents)
		if (err == nil) != tc.valid {
			t.Errorf("%s: Queue() error = %v, want valid %t", name, err, tc.valid)
		}
		if err != nil && !strings.HasPrefix(err.Error(), "scriptedagent:") {
			t.Errorf("%s: Queue() error %q does not name the scripted agent", name, err)
		}
	}
}

// The agent records every prompted Turn, so a scenario can check what a
// Turn was given, such as the failing checks of a CI repair (V4).
func TestAgentRecordsThePromptedTurns(t *testing.T) {
	prompt := "Work on Stage ci_fix.\n- event ci.failed"
	scripted, _, err := promptWith(t, (&commentBinding{}).bind, prompt, scriptedagent.Finish("published", "Fixed."))
	if err != nil {
		t.Fatalf("Prompt() error = %v", err)
	}
	if got := scripted.Turns(); len(got) != 1 || got[0] != (scriptedagent.Turn{Profile: "developer", Prompt: prompt}) {
		t.Errorf("Turns() = %+v, want the one prompted Turn", got)
	}
}
