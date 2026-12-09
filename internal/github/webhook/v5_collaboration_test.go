package webhook

import (
	"context"
	"testing"
)

// Phase-two slice V5 (plan section 3.5): a trigger command, "/omnigrex
// <name>" with a lowercase command name other than answer, steer, and amend,
// is no clarification command. The collaboration handler leaves it to
// Normalize and the coordinator, without a receipt or an "invalid command"
// reply, so the Processor routes it past the collaboration handler. Malformed
// clarification commands stay the collaboration handler's.
func TestCollaborationLeavesTriggerCommandsToTheCoordinator(t *testing.T) {
	for _, body := range []string{"/omnigrex release-notes", "/omnigrex n\nWith context.", "\n/omnigrex notes2"} {
		if _, ok := ParseCollaborationCommand("issue_comment", "created", body); ok {
			t.Errorf("ParseCollaborationCommand(%q) recognized a trigger command as a clarification command", body)
		}
		f := &collaborationFixture{authorized: true, active: true}
		adapter := &IssueCollaboration{Store: f, API: f, Credentials: f}
		handled, err := adapter.HandleCollaboration(context.Background(), collaborationClaim("created", body))
		if err != nil || handled {
			t.Errorf("HandleCollaboration(%q) = (%t, %v), want the delivery left unhandled", body, handled, err)
		}
		if f.calls != 0 || len(f.state.Receipts) != 0 || len(f.comments) != 0 {
			t.Errorf("HandleCollaboration(%q) admitted or answered a trigger command", body)
		}
	}
	for _, body := range []string{"/omnigrex steer\nKeep it small.", "/omnigrex answer R1\n1. Yes.", "/omnigrex Notes", "/omnigrex release notes", "/omnigrex answer"} {
		if _, ok := ParseCollaborationCommand("issue_comment", "created", body); !ok {
			t.Errorf("ParseCollaborationCommand(%q) is no longer the collaboration handler's", body)
		}
	}
}
