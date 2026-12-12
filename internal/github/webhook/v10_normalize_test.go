package webhook_test

// Phase-two slice V10 (plan section 3.5, Q16; decision 0021; orchestrator
// decisions of 2026-12-11 on the V10 brief's open questions 5 and 7): a
// github_label or github_command trigger may fire on the Work Item's Change
// Proposal, so Normalize passes every label added to a Pull Request, as it
// passes every label added to an Issue, and a new comment on a Pull Request
// whose first line is a trigger command. The tests are written from the
// plan before the implementation.
//
// Expected shape of a trigger command on a Pull Request, beside the
// current one: Issue is the comment payload's issue identity, as for a
// command on an Issue; Command is the command as on an Issue; and
// PullRequest is the Pull Request as far as the comment payload names it,
// without a read: its Number, and the Omnigrex marker of its body
// (issue.body), in WorkflowMarkerID and WorkflowMarkerInvalid exactly as
// for a pull_request delivery. A comment on a Pull Request that carries no
// trigger command stays ignored, and so do a clarification command and an
// edited or deleted comment there.
//
// These replace two merged assertions that contradict Q16 ("github_label:
// label added on the Issue or PR"; "github_command: /omnigrex <name> on the
// first line of a new comment on the Issue or PR"): v5_normalize_test.go's
// "command on a Pull Request", which the V10 plan row names, and
// normalize_test.go's ignored pull_request.labeled delivery of the label
// bug, which the orchestrator sanctioned on 2026-12-11.

import (
	"strconv"
	"testing"

	"github.com/jozala/omnigrex/internal/github/webhook"
)

const (
	v10Marker     = "40000000-0000-4000-8000-000000000001"
	v10PullBody   = "Adds the greeting.\n\n<!-- omnigrex:v1 workflow=" + v10Marker + " -->"
	v10Repository = `"repository":{"id":9123,"name":"widgets","owner":{"login":"acme"}}`
)

// pullRequestIssue is the issue of a comment payload on Pull Request 12,
// whose body is body.
func pullRequestIssue(body string) string {
	return `"issue":{"id":456,"number":12,"body":` + strconv.Quote(body) +
		`,"pull_request":{"url":"https://api.github.com/repos/acme/widgets/pulls/12"}}`
}

func pullRequestLabeled(label, body string) webhook.Delivery {
	return webhook.Delivery{
		DeliveryID: validDeliveryID(), EventName: "pull_request", Action: "labeled",
		Payload: []byte(`{"action":"labeled",` + v10Repository + `,"sender":` + alice + `,"label":{"name":` + strconv.Quote(label) + `},` +
			`"pull_request":{"id":654,"number":12,"node_id":"PR_node","body":` + strconv.Quote(body) +
			`,"base":{"ref":"main","sha":"base123"},"head":{"ref":"omnigrex/issue-1","sha":"head456"}}}`),
	}
}

// Every label added to a Pull Request may be a github_label trigger on the
// Change Proposal, which only the Work Item's Definition tells: it is
// normalized with its label, its sender, and the Pull Request with its
// marker, as omnigrex:run is. A binding label, which binds only an Issue
// (Q9) and is never a trigger label, stays ignored on a Pull Request
// (normalize_binding_test.go).
func TestNormalizePassesEveryLabelAddedToAPullRequest(t *testing.T) {
	for _, label := range []string{"work:fix", "bug", "Work:Fix", "omnigrex:run"} {
		event := normalized(t, label, pullRequestLabeled(label, v10PullBody))
		if event.EventName != "pull_request" || event.Action != "labeled" || event.Label != label {
			t.Errorf("%s: event (%s.%s, label %q), want pull_request.labeled with the label", label, event.EventName, event.Action, event.Label)
		}
		if event.Sender == nil || event.Sender.Login != "alice" || event.Sender.Type != "User" {
			t.Errorf("%s: sender = %+v, want alice, a User", label, event.Sender)
		}
		if pull := event.PullRequest; pull == nil || pull.ID != 654 || pull.Number != 12 || pull.WorkflowMarkerID != v10Marker {
			t.Errorf("%s: Pull Request = %+v, want 654/12 with the marker %s", label, pull, v10Marker)
		}
		if event.Issue != nil || event.Command != nil || event.WorkflowBinding != nil {
			t.Errorf("%s: event %+v, want a Pull Request label only", label, event)
		}
	}
	// A label without its identity stays malformed, and a removed label on
	// a Pull Request stays ignored: the Change Proposal carries no
	// indicator to restore (decision 0083).
	if _, err := webhook.Normalize(pullRequestLabeled("", v10PullBody)); err == nil {
		t.Error("Normalize() of a pull_request.labeled without a label name = nil error, want malformed")
	}
	unlabeled := pullRequestLabeled("work:fix", v10PullBody)
	unlabeled.Action = "unlabeled"
	unlabeled.Payload = []byte(`{"action":"unlabeled"` + string(unlabeled.Payload[len(`{"action":"labeled"`):]))
	wantIgnored(t, "a label removed from a Pull Request", unlabeled)
}

// A new comment on a Pull Request whose first line is a trigger command is
// normalized as on an Issue, with the Pull Request's number and the marker
// of its body from the comment payload.
func TestNormalizeATriggerCommandOnAPullRequest(t *testing.T) {
	event := normalized(t, "a command on a Pull Request", commentDelivery("created", pullRequestIssue(v10PullBody), "/omnigrex fix\nUse English.", alice))
	if event.EventName != "issue_comment" || event.Command == nil || event.Command.Name != "fix" || event.Command.Comment != 3301 || event.Command.Text != "Use English." {
		t.Errorf("Command = %+v, want fix of comment 3301 with its text", event.Command)
	}
	if event.Issue == nil || event.Issue.ID != 456 || event.Issue.Number != 12 {
		t.Errorf("Issue = %+v, want the comment payload's issue 456/12", event.Issue)
	}
	if event.Sender == nil || event.Sender.Login != "alice" || event.Sender.Type != "User" {
		t.Errorf("Sender = %+v, want the comment's author alice, a User", event.Sender)
	}
	if pull := event.PullRequest; pull == nil || pull.Number != 12 || pull.WorkflowMarkerID != v10Marker || pull.WorkflowMarkerInvalid {
		t.Errorf("PullRequest = %+v, want Pull Request 12 with the marker %s", pull, v10Marker)
	}

	unmarked := normalized(t, "a command on a Pull Request without a marker", commentDelivery("created", pullRequestIssue("A human's Pull Request."), "/omnigrex fix", alice))
	if pull := unmarked.PullRequest; pull == nil || pull.Number != 12 || pull.WorkflowMarkerID != "" || pull.WorkflowMarkerInvalid {
		t.Errorf("PullRequest = %+v, want Pull Request 12 without a marker", pull)
	}
	conflicting := "<!-- omnigrex:v1 workflow=" + v10Marker + " -->\n<!-- omnigrex:v1 workflow=40000000-0000-4000-8000-000000000002 -->"
	untrusted := normalized(t, "a command on a Pull Request with conflicting markers", commentDelivery("created", pullRequestIssue(conflicting), "/omnigrex fix", alice))
	if pull := untrusted.PullRequest; pull == nil || pull.WorkflowMarkerID != "" || !pull.WorkflowMarkerInvalid {
		t.Errorf("PullRequest = %+v, want the conflicting markers untrusted", pull)
	}

	// A command on an Issue names no Pull Request.
	if onIssue := normalized(t, "a command on an Issue", commentDelivery("created", v5Issue, "/omnigrex fix", alice)); onIssue.PullRequest != nil {
		t.Errorf("PullRequest = %+v, want none for a command on an Issue", onIssue.PullRequest)
	}
}

// What is no trigger command on an Issue is none on a Pull Request either:
// a plain comment, a clarification command, whose channel is the Issue
// (decision 0055), and an edited or deleted command.
func TestNormalizeIgnoresPullRequestCommentsThatAreNoTriggerCommand(t *testing.T) {
	onPull := pullRequestIssue(v10PullBody)
	for name, delivery := range map[string]webhook.Delivery{
		"a plain comment":           commentDelivery("created", onPull, "Looks good to me.", alice),
		"a command on a later line": commentDelivery("created", onPull, "Please run it.\n/omnigrex fix", alice),
		"an answer":                 commentDelivery("created", onPull, "/omnigrex answer R1\n1. Yes.", alice),
		"a steer":                   commentDelivery("created", onPull, "/omnigrex steer\nKeep it small.", alice),
		"an edited command":         commentDelivery("edited", onPull, "/omnigrex fix", alice),
		"a deleted command":         commentDelivery("deleted", onPull, "/omnigrex fix", alice),
	} {
		wantIgnored(t, name, delivery)
	}
}
