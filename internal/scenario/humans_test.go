package scenario_test

// Driver capabilities the F0b baseline scenarios need beyond F0a:
//
//   - Run.RemoveLabel(user, number, label) removes a label as a human, as
//     GitHub's DELETE /repos/{owner}/{repo}/issues/{number}/labels/{name}
//     does: it emits issues.unlabeled (pull_request.unlabeled for a Pull
//     Request) with the human as sender, records the mutation DELETE of that
//     path with Details "labels", and shows in the projection. The fake's
//     RemoveLabel returns an error and changes nothing when the label is
//     absent.
//   - scriptedagent.Hook runs a scenario action while a Turn is live (see
//     scriptedagent/intents_test.go). On a target, the action's GitHub
//     mutations land between the Turn's own tool calls and the target's
//     handling of the Turn result, and their webhooks reach the target after
//     the prompt ends, as GitHub's would.

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

func TestHumanRemovesALabel(t *testing.T) {
	var stub *stubTarget
	run := scenario.New(t, scenario.Config{Target: recordingStub(&stub)})
	alice := run.User("alice", fakegithub.Write)
	issue := run.OpenIssue(alice, "Triage", "Please triage.")
	run.AddLabel(alice, issue, "triage")
	run.AddLabel(alice, issue, "bug")
	run.RemoveLabel(alice, issue, "triage")
	run.Step()

	effects := run.Effects()
	if got := issueProjection(t, effects, issue).Labels; !slices.Equal(got, []string{"bug"}) {
		t.Fatalf("Issue labels = %v, want [bug] after removing triage", got)
	}
	last := effects.Mutations[len(effects.Mutations)-1]
	want := fakegithub.Mutation{
		Actor: "alice", Method: "DELETE", Path: repositoryPath(fmt.Sprintf("/issues/%d/labels/triage", issue)),
		Details: map[string]string{"labels": "triage"},
	}
	if last.Actor != want.Actor || last.Method != want.Method || last.Path != want.Path || fmt.Sprint(last.Details) != fmt.Sprint(want.Details) {
		t.Fatalf("last mutation = %+v, want %+v", last, want)
	}
	if got := stub.received[len(stub.received)-1]; got != "issues.unlabeled" {
		t.Fatalf("target webhooks = %v, want issues.unlabeled last", stub.received)
	}
	deliveries := run.GitHub().Deliveries()
	var payload struct {
		Label struct {
			Name string `json:"name"`
		} `json:"label"`
		Sender struct {
			Login string `json:"login"`
			Type  string `json:"type"`
		} `json:"sender"`
	}
	if err := json.Unmarshal(deliveries[len(deliveries)-1].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Label.Name != "triage" || payload.Sender.Login != "alice" || payload.Sender.Type != "User" {
		t.Fatalf("issues.unlabeled payload label %q sender %s/%s, want triage by alice/User", payload.Label.Name, payload.Sender.Login, payload.Sender.Type)
	}

	before := run.Transcript()
	if err := run.GitHub().RemoveLabel(alice, issue, "triage"); err == nil {
		t.Fatal("RemoveLabel() of an absent label succeeded, want an error")
	}
	run.Step()
	if after := run.Transcript(); string(after) != string(before) {
		t.Fatalf("a failed removal changed the transcript\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

func TestHookActsWhileTheTurnIsLive(t *testing.T) {
	run := scenario.New(t, scenario.Config{Target: probeTarget()})
	alice := run.User("alice", fakegithub.Write)
	issue := run.OpenIssue(alice, "Probe the driver", "Please act on this Issue.")
	run.Script(probeProfile,
		scriptedagent.Comment("Probe agent reporting."),
		scriptedagent.Hook(func(context.Context) error { return run.GitHub().CloseIssue(alice, issue) }),
		scriptedagent.Finish("done", "Probe finished."),
	)
	run.AddLabel(alice, issue, probeTriggerLabel)
	run.Step()

	effects := run.Effects()
	if got := issueProjection(t, effects, issue).State; got != "closed" {
		t.Fatalf("Issue state = %q, want closed by the hook", got)
	}
	var order []string
	for _, mutation := range effects.Mutations {
		switch {
		case mutation.Actor == developerBot && mutation.Path == repositoryPath(fmt.Sprintf("/issues/%d/comments", issue)):
			order = append(order, "agent comment")
		case mutation.Actor == "alice" && mutation.Method == "PATCH" && mutation.Details["state"] == "closed":
			order = append(order, "human closes")
		case mutation.Actor == developerBot && mutation.Details["labels"] == "probe:turn-finished":
			order = append(order, "Turn result")
		}
	}
	want := []string{"agent comment", "human closes", "Turn result"}
	if !slices.Equal(order, want) {
		t.Fatalf("mutation order = %v, want the closure inside the Turn %v", order, want)
	}
	wantCalls := []scriptedagent.Call{{Profile: probeProfile, Tool: mcp.ToolCommentOnIssue, Status: scriptedagent.Succeeded}}
	if got := run.AgentCalls(); !slices.Equal(got, wantCalls) {
		t.Fatalf("agent calls = %+v, want only the comment %+v", got, wantCalls)
	}
}
