package definition_test

// Phase-two slice V10: the target of the parsed triggers and actions, with
// the vocabulary documented in v10_test.go. This file names the new API, so
// it fails to compile until V10 adds it.
//
// Expected API of this package, beside the current one:
//
//	// The targets of a trigger's or an action's on member.
//	const (
//		TargetIssue          = "issue"
//		TargetChangeProposal = "change_proposal"
//	)
//	type Trigger struct { ...; OnChangeProposal bool }
//	type Action struct { ...; OnChangeProposal bool }

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
)

// The target is read into the triggers and actions: a target on the Change
// Proposal is OnChangeProposal, and on: issue is the default, the Issue,
// as a trigger or an action without a target reads today.
func TestParseReadsTheTargetOfTriggersAndActions(t *testing.T) {
	parsed := mustParse(t, definitionX, v10Targets)
	for stage, want := range map[string][]definition.Trigger{
		"pr_fix": {
			{Kind: "github_label", Value: "work:fix", Actor: "write", OnChangeProposal: true},
			{Kind: "github_command", Value: "fix", Actor: "maintain", Reactivates: bothStates, OnChangeProposal: true},
		},
		"issue_fix": {
			{Kind: "github_label", Value: "work:fix", Actor: "write"},
			{Kind: "github_command", Value: "fix", Actor: "write"},
		},
		"development": {{Kind: "omnigrex_event", Value: "workflow.started"}},
	} {
		if got := triggersOf(t, parsed, stage); !slices.Equal(got, want) {
			t.Errorf("Stage %s Triggers() = %+v, want %+v", stage, got, want)
		}
	}
	development, _ := parsed.Stage("development")
	want := []definition.Action{
		{Kind: "github_label_add", Value: "work:ready", OnChangeProposal: true},
		{Kind: "github_comment", Value: "The Change Proposal is ready.", IncludeAgentOutput: true, OnChangeProposal: true},
		{Kind: "github_label_remove", Value: "work:draft", IgnoreFailure: true, OnChangeProposal: true},
		{Kind: "github_comment", Value: "The work is published."},
		{Kind: "github_label_add", Value: "work:published"},
		{Kind: "omnigrex_event", Value: "proposal.published"},
	}
	if got := development.OutcomeActions("published"); !slices.EqualFunc(got, want, sameAction) {
		t.Errorf("development's published actions = %+v, want %+v", got, want)
	}
	if definition.TargetIssue != "issue" || definition.TargetChangeProposal != "change_proposal" {
		t.Errorf("targets = (%q, %q), want issue and change_proposal", definition.TargetIssue, definition.TargetChangeProposal)
	}
}

// sameAction compares the public members of two actions.
func sameAction(left, right definition.Action) bool {
	return left.Kind == right.Kind && left.Value == right.Value && left.IgnoreFailure == right.IgnoreFailure &&
		left.IncludeAgentOutput == right.IncludeAgentOutput && left.IncludeHandoffCause == right.IncludeHandoffCause &&
		left.Unredacted == right.Unredacted && left.OnChangeProposal == right.OnChangeProposal
}

// A restored snapshot keeps the targets of the actions it was taken with.
func TestARestoredSnapshotKeepsTheActionTargets(t *testing.T) {
	snapshot := snapshotOf(t, v10Targets, v10Commit)
	restored, err := definition.Restore(snapshot.Hash, snapshot.Canonical)
	if err != nil {
		t.Fatalf("Restore() error = %v", err)
	}
	restoredDevelopment, _ := restored.Stage("development")
	parsedDevelopment, _ := mustParse(t, definitionX, v10Targets).Stage("development")
	if got, want := restoredDevelopment.OutcomeActions("published"), parsedDevelopment.OutcomeActions("published"); !slices.EqualFunc(got, want, sameAction) {
		t.Errorf("restored published actions = %+v, want %+v", got, want)
	}
}

// A snapshot stored before V10 holds no target: it restores with every
// trigger and action on the Issue, as it ran (Q8).
func TestASnapshotWithoutTargetsRestoresOnTheIssue(t *testing.T) {
	before := strings.ReplaceAll(strings.ReplaceAll(v10Targets, "            on: change_proposal\n", ""), "        on: change_proposal\n", "")
	before = strings.ReplaceAll(strings.ReplaceAll(before, "            on: issue\n", ""), "        on: issue\n", "")
	before = strings.Replace(before, "      - github_label: work:fix\n      - github_command: fix\n    outcomes:\n      published:\n        kind: change_proposal_published\n        ends_attempt: true\n", "      - github_label: work:redo\n      - github_command: redo\n    outcomes:\n      published:\n        kind: change_proposal_published\n        ends_attempt: true\n", 1)
	snapshot := snapshotOf(t, before, v10Commit)
	stripped := []byte(strings.ReplaceAll(strings.ReplaceAll(string(snapshot.Canonical), `,"on":"issue"`, ""), `"on":"issue",`, ""))
	if strings.Contains(string(stripped), `"on"`) {
		t.Fatalf("the stripped snapshot %s still holds a target", stripped)
	}
	restored, err := definition.Restore(sha256Hex(stripped), stripped)
	if err != nil {
		t.Fatalf("Restore() of a snapshot without targets error = %v", err)
	}
	for _, trigger := range triggersOf(t, restored, "pr_fix") {
		if trigger.OnChangeProposal {
			t.Errorf("restored trigger %+v, want it on the Issue", trigger)
		}
	}
	development, _ := restored.Stage("development")
	for _, action := range development.OutcomeActions("published") {
		if action.OnChangeProposal {
			t.Errorf("restored action %+v, want it on the Issue", action)
		}
	}
}

// sha256Hex is the lowercase hex SHA-256 of content, a snapshot's hash.
func sha256Hex(content []byte) string {
	digest := sha256.Sum256(content)
	return hex.EncodeToString(digest[:])
}
