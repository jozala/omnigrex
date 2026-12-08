package webhook

import "testing"

func TestCollaborationCommandRecognition(t *testing.T) {
	for _, body := range []string{"ordinary", "> /omnigrex answer R1\nQuoted", "```\n/omnigrex steer\n```", "    /omnigrex steer\nCode", "\t/omnigrex steer\nCode", "text\n/omnigrex steer\nLater"} {
		if _, ok := ParseCollaborationCommand("issue_comment", "created", body); ok {
			t.Errorf("executed %q", body)
		}
	}
	for _, action := range []string{"edited", "deleted"} {
		if _, ok := ParseCollaborationCommand("issue_comment", action, "/omnigrex steer\nChanged"); ok {
			t.Fatal(action)
		}
	}
	if _, ok := ParseCollaborationCommand("reaction", "created", "/omnigrex steer\nChanged"); ok {
		t.Fatal("reaction executed")
	}
	command, ok := ParseCollaborationCommand("issue_comment", "created", "\n\n/omnigrex answer R7\n1. Keep it.\n2. Cannot decide.\n/omnigrex steer\nquoted content")
	if !ok || command.Kind != "answer" || command.Target != "R7" || command.Body != "1. Keep it.\n2. Cannot decide.\n/omnigrex steer\nquoted content" {
		t.Fatalf("%+v %t", command, ok)
	}
	command, ok = ParseCollaborationCommand("issue_comment", "created", "/omnigrex answer R7 /omnigrex steer\nTwo commands")
	if !ok || command.Kind != "invalid" {
		t.Fatal("multiple first-line commands admitted")
	}
}

// Phase-two V6, carry-over 1 (Q26): planning is deleted, so the planning
// commands are no longer collaboration commands. A first-line /omnigrex
// confirm-plan, implement, or withdraw-implementation is an invalid command,
// never an answer, a steer, or a consent, while answer, amend, and steer
// keep their meaning.
func TestPlanningCommandsAreNotCollaborationCommands(t *testing.T) {
	for _, body := range []string{"/omnigrex confirm-plan P2", "/omnigrex implement P2", "/omnigrex withdraw-implementation P2", "/omnigrex implement P2 But use PostgreSQL", "\n/omnigrex withdraw-implementation P2\nBecause"} {
		command, ok := ParseCollaborationCommand("issue_comment", "created", body)
		if !ok || command.Kind != "invalid" || command.Target != "" {
			t.Errorf("ParseCollaborationCommand(%q) = %+v, %t, want an invalid command", body, command, ok)
		}
	}
	for kind, body := range map[string]string{"answer": "/omnigrex answer R1\nUse English.", "amend": "/omnigrex amend A1\nUse Polish.", "steer": "/omnigrex steer\nPrefer small commits."} {
		command, ok := ParseCollaborationCommand("issue_comment", "created", body)
		if !ok || command.Kind != kind {
			t.Errorf("ParseCollaborationCommand(%q) = %+v, %t, want a %s command", body, command, ok, kind)
		}
	}
}
