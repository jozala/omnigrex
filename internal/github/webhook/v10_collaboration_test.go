package webhook

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
)

// Phase-two slice V10 (plan section 3.5, Q16; orchestrator decision of
// 2026-12-11 on the V10 brief's open question 5): a trigger command on a
// Pull Request is the coordinator's, which fires it when the Work Item's
// current Change Proposal is that Pull Request and a Stage subscribes the
// command on the Change Proposal, and ignores it silently otherwise. The
// collaboration handler leaves it to Normalize, without a lookup, a
// receipt, or a reply. Every other /omnigrex line on a Pull Request stays
// silent: the clarification channel is the Issue (decision 0055).
func TestCollaborationLeavesPullRequestTriggerCommandsToTheCoordinator(t *testing.T) {
	triggers := &subscriptions{}
	for _, body := range []string{"/omnigrex fix", "/omnigrex fix\nUse English.", "/omnigrex unknown-to-the-workflow"} {
		f := &collaborationFixture{authorized: true, active: true}
		adapter := &IssueCollaboration{Store: f, API: f, Credentials: f, Triggers: triggers}
		handled, err := adapter.HandleCollaboration(context.Background(), pullRequestCommentClaim("created", body))
		if err != nil || handled {
			t.Errorf("HandleCollaboration(%q) on a Pull Request = (%t, %v), want the delivery left to Normalize", body, handled, err)
		}
		if f.calls != 0 || len(f.state.Receipts) != 0 || len(f.comments) != 0 || f.posts != 0 {
			t.Errorf("HandleCollaboration(%q) on a Pull Request admitted or answered a trigger command", body)
		}
	}
	if triggers.asked != 0 {
		t.Errorf("the collaboration handler asked %d times whether a Workflow subscribes a Pull Request's command, want never: the coordinator decides it", triggers.asked)
	}
	for _, body := range []string{"/omnigrex answer R1\n1. Yes.", "/omnigrex steer\nKeep it small.", "/omnigrex Fix", "Looks good."} {
		f := &collaborationFixture{authorized: true, active: true}
		adapter := &IssueCollaboration{Store: f, API: f, Credentials: f, Triggers: triggers}
		handled, err := adapter.HandleCollaboration(context.Background(), pullRequestCommentClaim("created", body))
		if err != nil || !handled {
			t.Errorf("HandleCollaboration(%q) on a Pull Request = (%t, %v), want it handled silently", body, handled, err)
		}
		if f.calls != 0 || len(f.state.Receipts) != 0 || len(f.comments) != 0 || f.posts != 0 {
			t.Errorf("HandleCollaboration(%q) on a Pull Request admitted or answered it, want it ignored silently", body)
		}
	}
}

// subscriptions subscribes every command and counts the questions.
type subscriptions struct{ asked int }

func (triggers *subscriptions) SubscribesTriggerCommand(context.Context, string, string) (bool, error) {
	triggers.asked++
	return true, nil
}

func (triggers *subscriptions) WorkflowTriggerCommands(context.Context, string) ([]collaboration.TriggerCommand, error) {
	triggers.asked++
	return nil, nil
}

// pullRequestCommentClaim is collaborationClaim's comment on Pull Request 3.
func pullRequestCommentClaim(action, body string) Claim {
	raw, _ := json.Marshal(map[string]any{
		"action": action, "repository": map[string]any{"id": 1, "name": "repo", "owner": map[string]any{"login": "owner"}},
		"issue":  map[string]any{"id": 2, "number": 3, "body": "A Change Proposal.", "pull_request": map[string]any{"url": "https://api.github.com/repos/owner/repo/pulls/3"}},
		"sender": map[string]any{"id": 42},
		"comment": map[string]any{"id": 7, "body": body, "html_url": "https://github.com/owner/repo/pull/3#issuecomment-7", "created_at": time.Now(),
			"user": map[string]any{"id": 42, "login": "maintainer", "type": "User"}},
	})
	return Claim{Delivery: Delivery{EventName: "issue_comment", Action: action, RepositoryID: 1, RepositoryOwner: "owner", RepositoryName: "repo", IssueID: 2, IssueNumber: 3, Payload: raw}, ReceivedAt: time.Now()}
}
