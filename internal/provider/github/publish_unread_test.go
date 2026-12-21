package github_test

// M7 slice S7, fix round 3: a repository_publish poll that waits for a read
// the coordinator could not make still records the head its activation
// pushed, so an unread that lasts until the deadline keeps that head among
// the heads the Stage pushed (integration.Publication.Pushed, M7-Q54).
// Fix round 4: also for an unread plan, with a detail that names the read
// once.

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
)

func TestAnUnreadPublishPollKeepsThePushedHead(t *testing.T) {
	provider, err := githubprovider.New(completeConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	stages := checksDefinition(t, publishStageDefinition("    document: plan\n    path: x.md\n    message: m\n    merge: {method: squash, deadline: 1h}\n"))
	started := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	state := json.RawMessage(`{"pull_request":7,"head":"` + unreadHead + `","revision":1,"base":"main","opened":true}`)
	unreadDetails := map[integration.Unread]string{
		integration.UnreadChecks:             "the read of the plan to publish was unavailable",
		integration.UnreadPublication:        "the read of the plan to publish was unavailable",
		integration.UnreadDefinitionSnapshot: "the read of the Definition snapshot of the Attempt was unavailable",
	}
	for unread, detail := range unreadDetails {
		for name, now := range map[string]time.Time{"before the deadline": started.Add(time.Minute), "at the deadline": started.Add(time.Hour)} {
			got := provider.Evaluate(context.Background(), integration.EvaluationRequest{
				WorkItem:   integration.WorkItemReference{ID: "work-item-1", Subject: json.RawMessage(`{"not":"read"}`)},
				Definition: stages, Stage: "publish", Started: started, Deadline: started.Add(time.Hour), State: state,
				Unread: unread, Now: func() time.Time { return now },
			})
			if got.Head != unreadHead {
				t.Errorf("unread %v %s: Evaluate() head = %q, want the pushed head %s kept", unread, name, got.Head, unreadHead)
			}
			var kept githubprovider.PublishState
			if err := json.Unmarshal(got.State, &kept); err != nil || kept.Head != unreadHead || kept.PullRequest != 7 {
				t.Errorf("unread %v %s: Evaluate() state = %s (%v), want the activation's state kept", unread, name, got.State, err)
			}
			if timedOut := got.Handoff != nil && got.Handoff.Cause == repository.HandoffPublishTimedOut; timedOut != !now.Before(started.Add(time.Hour)) {
				t.Errorf("unread %v %s: Evaluate() Handoff = %+v, want PUBLISH_TIMED_OUT only at the deadline", unread, name, got.Handoff)
			}
			if got.Handoff != nil && (!strings.HasSuffix(got.Handoff.Detail, ": "+detail+".") || strings.Contains(got.Handoff.Detail, "read or write of")) {
				t.Errorf("unread %v %s: Evaluate() Handoff detail = %q, want it to end with %q, naming the read once", unread, name, got.Handoff.Detail, detail)
			}
		}
	}
}
