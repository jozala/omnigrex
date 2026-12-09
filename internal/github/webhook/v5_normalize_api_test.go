package webhook_test

// Phase-two slice V5: the normalized events of the human triggers, with the
// expected API documented in v5_normalize_test.go. This file names the new
// API (NormalizedEvent.Command, NormalizedEvent.Push, Push, Actor.Type), so
// it fails to compile until V5 adds it.

import (
	"testing"

	"github.com/jozala/omnigrex/internal/github/webhook"
)

func TestNormalizeIssueCommentTriggerCommands(t *testing.T) {
	for body, name := range map[string]string{
		"/omnigrex release-notes":                        "release-notes",
		"\n\n  /omnigrex release-notes  \nWith context.": "release-notes",
		"/omnigrex n":      "n",
		"/omnigrex notes2": "notes2",
	} {
		event := normalized(t, body, commentDelivery("created", v5Issue, body, alice))
		if event.EventName != "issue_comment" || event.Action != "created" {
			t.Errorf("%q: event = %s.%s, want issue_comment.created", body, event.EventName, event.Action)
		}
		if event.Command == nil || event.Command.Name != name || event.Command.CommentID != 3301 {
			t.Errorf("%q: Command = %#v, want %s from comment 3301", body, event.Command, name)
		}
		if event.Issue == nil || event.Issue.ID != 456 || event.Issue.Number != 12 {
			t.Errorf("%q: Issue = %#v, want the commented Issue", body, event.Issue)
		}
		if event.Sender == nil || event.Sender.ID != 77 || event.Sender.Login != "alice" || event.Sender.Type != "User" {
			t.Errorf("%q: Sender = %#v, want the comment's author with its type", body, event.Sender)
		}
		if event.Repository != (webhook.Repository{ID: 9123, Owner: "acme", Name: "widgets"}) {
			t.Errorf("%q: Repository = %#v", body, event.Repository)
		}
	}
}

// The author's account type travels with the command, so the coordinator
// ignores a command no User wrote; Normalize keeps it, as it keeps a label's
// sender, because the coordinator alone knows Omnigrex's own Apps.
func TestNormalizeKeepsTheCommandAuthorsType(t *testing.T) {
	const bot = `{"id":91,"login":"helper[bot]","type":"Bot"}`
	event := normalized(t, "bot command", commentDelivery("created", v5Issue, "/omnigrex release-notes", bot))
	if event.Sender == nil || event.Sender.Type != "Bot" || event.Command == nil {
		t.Errorf("bot command = %#v, want the command with its Bot author", event)
	}
}

func TestNormalizePushToABranch(t *testing.T) {
	event := normalized(t, "push", pushDelivery(`"ref":"refs/heads/omnigrex/issue-12","before":"`+before+`","after":"`+after+`","pusher":{"name":"alice"},`+v5Sender))
	if event.EventName != "push" || event.Action != "" {
		t.Errorf("event = %s.%s, want push without an action", event.EventName, event.Action)
	}
	if event.Push == nil || *event.Push != (webhook.Push{Branch: "omnigrex/issue-12", Before: before, After: after}) {
		t.Errorf("Push = %#v, want the branch with its heads", event.Push)
	}
	if event.Sender == nil || event.Sender.ID != 77 || event.Sender.Type != "User" {
		t.Errorf("Sender = %#v, want the pushing User", event.Sender)
	}
	if event.Issue != nil || event.PullRequest != nil {
		t.Errorf("push event = %#v, want neither Issue nor Pull Request: the coordinator finds the Change Proposal by its branch", event)
	}
	// A new branch's first push has no previous head.
	created := normalized(t, "new branch", pushDelivery(`"ref":"refs/heads/feature","before":"`+zero+`","after":"`+after+`",`+v5Sender))
	if created.Push == nil || created.Push.Branch != "feature" || created.Push.After != after {
		t.Errorf("new branch Push = %#v", created.Push)
	}
}

// A submitted review keeps its author's type, so the coordinator ignores a
// review that no User submitted.
func TestNormalizeKeepsTheReviewAuthorsType(t *testing.T) {
	event := normalized(t, "review", webhook.Delivery{
		DeliveryID: validDeliveryID(), EventName: "pull_request_review", Action: "submitted",
		Payload: []byte(`{"action":"submitted",` + v5Repository + `,` + v5Sender +
			`,"pull_request":{"id":654,"number":21,"base":{"ref":"main","sha":"base123"},"head":{"ref":"feature","sha":"head456"}}` +
			`,"review":{"id":987,"node_id":"PRR_node","state":"changes_requested","commit_id":"head456","user":{"id":77,"login":"alice","type":"User"}}}`),
	})
	if event.Review == nil || event.Review.User == nil || event.Review.User.Type != "User" {
		t.Errorf("Review = %#v, want its User author with the type", event.Review)
	}
}

// A label's sender keeps its type, so the coordinator ignores a label that no
// User added.
func TestNormalizeKeepsTheLabelSendersType(t *testing.T) {
	for _, label := range []string{"bug", "work:redo", "needs release notes", "Omnigrex:Notes"} {
		event := normalized(t, label, bindingDelivery(bindingRepository+`,`+v5Sender+`,"issue":{"id":456,"number":12},"label":{"name":"`+label+`"}`))
		if event.Sender == nil || event.Sender.Type != "User" {
			t.Errorf("Normalize(%s) Sender = %#v, want the sender with its type", label, event.Sender)
		}
	}
}
