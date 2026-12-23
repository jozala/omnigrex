package fakegithub_test

// M6 P4 (M6 plan section 3.4): the github_issue_description_update action
// replaces an Issue's body through PATCH /repos/{owner}/{repo}/issues/{number}
// with a "body" field, and a human may edit the description meanwhile. The
// fake records either change with Details "class", the marker class of the
// new body and never its text, reports the new body, and emits issues.edited
// with the former body, as GitHub does, which the real Handler accepts.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/jozala/omnigrex/internal/github/webhook"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// patchIssue sends fields as the Developer App's update of the Issue number
// and returns the response status.
func (fixture *fixture) patchIssue(number int, fields map[string]string) int {
	fixture.t.Helper()
	body, err := json.Marshal(fields)
	fixture.must(err)
	request, err := http.NewRequestWithContext(context.Background(), http.MethodPatch, fixture.fake.URL()+path(fmt.Sprintf("/issues/%d", number)), bytes.NewReader(body))
	fixture.must(err)
	request.Header.Set("Authorization", "Bearer "+fixture.token)
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	fixture.must(err)
	defer response.Body.Close()
	return response.StatusCode
}

func (fixture *fixture) issueBody(number int) string {
	fixture.t.Helper()
	read, err := fixture.client.GetIssue(context.Background(), fixture.token, owner, repository, number)
	fixture.must(err)
	return read.Body
}

func TestIssueBodyEditsByAnAppAndAHuman(t *testing.T) {
	fixture := newFixture(t)
	alice := fixture.fake.AddUser("alice", fakegithub.Write)
	issue, err := fixture.fake.CreateIssue(alice, "Plan me", "The original request.")
	fixture.must(err)

	const plan = "## Plan\n\nWrite the greeting."
	if status := fixture.patchIssue(issue, map[string]string{"body": plan}); status != http.StatusOK {
		t.Fatalf("PATCH Issue body = %d, want 200", status)
	}
	if body := fixture.issueBody(issue); body != plan {
		t.Errorf("Issue body = %q after the App's update, want %q", body, plan)
	}
	fixture.must(fixture.fake.EditIssueBody(alice, issue, "A human edit."))
	if body := fixture.issueBody(issue); body != "A human edit." {
		t.Errorf("Issue body = %q after the human edit, want it", body)
	}
	// The same body again changes nothing and emits no webhook.
	if status := fixture.patchIssue(issue, map[string]string{"body": "A human edit."}); status != http.StatusOK {
		t.Fatalf("PATCH of the same Issue body = %d, want 200", status)
	}
	if status := fixture.patchIssue(issue, map[string]string{"milestone": "1"}); status != http.StatusUnprocessableEntity {
		t.Errorf("PATCH Issue milestone = %d, want 422: the fake models only the state, the title, and the body", status)
	}
	fixture.deliver()

	requireMutations(t, fixture.fake.Mutations(), []semanticMutation{
		{actorRequest{"alice", http.MethodPost, path("/issues")}, nil},
		{actorRequest{developerBot, http.MethodPatch, path("/issues/1")}, map[string]string{"class": string(fakegithub.CommentUnmarked)}},
		{actorRequest{"alice", http.MethodPatch, path("/issues/1")}, map[string]string{"class": string(fakegithub.CommentUnmarked)}},
		{actorRequest{developerBot, http.MethodPatch, path("/issues/1")}, map[string]string{"class": string(fakegithub.CommentUnmarked)}},
	})
	var edits []webhook.Delivery
	for _, delivery := range fixture.inbox.deliveries {
		if delivery.EventName == "issues" && delivery.Action == "edited" {
			edits = append(edits, delivery)
		}
	}
	if len(edits) != 2 {
		t.Fatalf("issues.edited deliveries = %d, want one per change of the body", len(edits))
	}
	var payload struct {
		Changes struct {
			Body struct {
				From string `json:"from"`
			} `json:"body"`
		} `json:"changes"`
		Issue struct {
			Body string `json:"body"`
		} `json:"issue"`
		Sender struct {
			Login string `json:"login"`
		} `json:"sender"`
	}
	fixture.must(json.Unmarshal(edits[1].Payload, &payload))
	if payload.Changes.Body.From != plan || payload.Issue.Body != "A human edit." || payload.Sender.Login != "alice" {
		t.Errorf("the human edit's delivery = %+v, want alice changing the plan to the edit", payload)
	}
	for _, delivery := range edits {
		if _, err := webhook.Normalize(webhook.Delivery{DeliveryID: delivery.DeliveryID, EventName: delivery.EventName, Action: delivery.Action, Payload: delivery.Payload}); err != nil {
			t.Errorf("Normalize(issues.edited) error = %v", err)
		}
	}
}
