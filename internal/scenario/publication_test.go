package scenario_test

// A scripted OpenChangeProposal on the memory target publishes a Change
// Proposal for real: the Developer Role's publish_changes pushes a
// bot-authored branch to the fake and open_pr opens the Pull Request, and
// their webhooks come back through the real Handler as bot-authored events.

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/github/webhook"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

const probeBranch = "omnigrex/issue-1"

type pushPayload struct {
	Ref    string `json:"ref"`
	Before string `json:"before"`
	After  string `json:"after"`
	Sender struct {
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"sender"`
}

// branchPushes returns the push deliveries of branch in order.
func branchPushes(t *testing.T, run *scenario.Run, branch string) []pushPayload {
	t.Helper()
	var pushes []pushPayload
	for _, delivery := range run.GitHub().Deliveries() {
		if delivery.Event != "push" {
			continue
		}
		var payload pushPayload
		if err := json.Unmarshal(delivery.Payload, &payload); err != nil {
			t.Fatalf("decode push payload: %v", err)
		}
		if payload.Ref == "refs/heads/"+branch {
			pushes = append(pushes, payload)
		}
	}
	return pushes
}

func normalizedDelivery(t *testing.T, run *scenario.Run, event, action string) *webhook.NormalizedEvent {
	t.Helper()
	var found []fakegithub.Delivery
	for _, delivery := range run.GitHub().Deliveries() {
		if delivery.Event == event && delivery.Action == action {
			found = append(found, delivery)
		}
	}
	if len(found) != 1 {
		t.Fatalf("found %d %s.%s deliveries, want one", len(found), event, action)
	}
	normalized, err := webhook.Normalize(webhook.Delivery{DeliveryID: found[0].ID, EventName: event, Action: action, Payload: found[0].Payload})
	if err != nil || normalized.Outcome != webhook.NormalizationSupported {
		t.Fatalf("Normalize(%s.%s) = (%+v, %v), want a supported event", event, action, normalized, err)
	}
	return normalized.Event
}

func TestOpenChangeProposalPushesABotBranchAndOpensAPullRequest(t *testing.T) {
	target, received := publishingProbeTarget()
	run := scenario.New(t, scenario.Config{Target: target, Files: map[string]string{"README.md": "probe repository\n"}})
	issue := activate(run, scriptedagent.OpenChangeProposal("Probe change", "Adds the probe change."), scriptedagent.Finish("done", "Published."))

	wantCalls := []scriptedagent.Call{
		{Profile: probeProfile, Tool: mcp.ToolPublishChanges, Status: scriptedagent.Succeeded},
		{Profile: probeProfile, Tool: mcp.ToolOpenPR, Status: scriptedagent.Succeeded},
	}
	if got := run.AgentCalls(); !slices.Equal(got, wantCalls) {
		t.Fatalf("agent calls = %+v, want %+v", got, wantCalls)
	}

	pushes := branchPushes(t, run, probeBranch)
	if len(pushes) != 1 || pushes[0].Sender.Login != developerBot || pushes[0].Sender.Type != "Bot" {
		t.Fatalf("pushes of %s = %+v, want one by %s", probeBranch, pushes, developerBot)
	}
	head := pushes[0].After

	effects := run.Effects()
	if len(effects.GitHub.PullRequests) != 1 {
		t.Fatalf("projected Pull Requests = %+v, want the Change Proposal", effects.GitHub.PullRequests)
	}
	pullRequest := effects.GitHub.PullRequests[0]
	if pullRequest.State != "open" || pullRequest.Author != developerBot || pullRequest.Head != probeBranch || pullRequest.HeadSHA != head || pullRequest.Base != "main" {
		t.Fatalf("projected Pull Request = %+v, want the bot's open PR of %s at %s onto main", pullRequest, probeBranch, head)
	}
	if labels := issueProjection(t, effects, issue).Labels; !slices.Contains(labels, "probe:turn-finished") {
		t.Fatalf("Issue labels = %v, want the finished Turn", labels)
	}
	pushed, opened := false, false
	for _, mutation := range effects.Mutations {
		pushed = pushed || mutation.Actor == developerBot && mutation.Method == "PUSH"
		opened = opened || mutation.Actor == developerBot && mutation.Path == repositoryPath("/pulls") &&
			mutation.Details["head"] == probeBranch && mutation.Details["base"] == "main"
	}
	if !pushed || !opened {
		t.Fatalf("mutation log %+v lacks the bot's push (%t) or Pull Request (%t)", effects.Mutations, pushed, opened)
	}

	event := normalizedDelivery(t, run, "pull_request", "opened")
	if event.Sender == nil || event.Sender.Login != developerBot || event.PullRequest.HeadSHA != head || event.PullRequest.WorkflowMarkerID != probeWorkflowID(int64(issue)) {
		t.Fatalf("normalized pull_request.opened = %+v", event)
	}
	bot := developerBot + "/Bot"
	if got := received(); !inOrder(got, []string{"push. " + bot, "pull_request.opened " + bot}) {
		t.Fatalf("the coordinator received %v, want the bot's push and pull_request.opened through the real Handler", got)
	}
}

func TestSecondPublicationSynchronizesTheChangeProposal(t *testing.T) {
	target, received := publishingProbeTarget()
	run := scenario.New(t, scenario.Config{Target: target, Files: map[string]string{"README.md": "probe repository\n"}})
	activate(run,
		scriptedagent.OpenChangeProposal("Probe change", "Adds the probe change."),
		scriptedagent.PublishChanges("Probe fix"),
		scriptedagent.Finish("done", "Published twice."),
	)

	wantCalls := []scriptedagent.Call{
		{Profile: probeProfile, Tool: mcp.ToolPublishChanges, Status: scriptedagent.Succeeded},
		{Profile: probeProfile, Tool: mcp.ToolOpenPR, Status: scriptedagent.Succeeded},
		{Profile: probeProfile, Tool: mcp.ToolPublishChanges, Status: scriptedagent.Succeeded},
	}
	if got := run.AgentCalls(); !slices.Equal(got, wantCalls) {
		t.Fatalf("agent calls = %+v, want %+v", got, wantCalls)
	}
	pushes := branchPushes(t, run, probeBranch)
	if len(pushes) != 2 || pushes[1].Before != pushes[0].After || pushes[1].After == pushes[0].After || pushes[1].Sender.Login != developerBot {
		t.Fatalf("pushes of %s = %+v, want two consecutive bot pushes", probeBranch, pushes)
	}
	first, second := pushes[0].After, pushes[1].After

	event := normalizedDelivery(t, run, "pull_request", "synchronize")
	if event.PullRequest.BeforeSHA != first || event.PullRequest.HeadSHA != second || event.Sender == nil || event.Sender.Login != developerBot {
		t.Fatalf("normalized pull_request.synchronize = %+v, want the bot moving the head from %s to %s", event, first, second)
	}
	if pullRequests := run.Effects().GitHub.PullRequests; len(pullRequests) != 1 || pullRequests[0].HeadSHA != second {
		t.Fatalf("projected Pull Requests = %+v, want one at %s", pullRequests, second)
	}
	if got := received(); !slices.Contains(got, "pull_request.synchronize "+developerBot+"/Bot") {
		t.Fatalf("the coordinator received %v, want the bot's pull_request.synchronize", got)
	}
}
