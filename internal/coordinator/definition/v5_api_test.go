package definition_test

// Phase-two slice V5: the parsed human triggers, with the vocabulary and the
// expected API documented in v5_test.go. This file names the new API
// (definition.Trigger and Stage.Triggers), so it fails to compile until V5
// adds it.

import (
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
)

func triggersOf(t *testing.T, parsed definition.Definition, stage string) []definition.Trigger {
	t.Helper()
	found, ok := parsed.Stage(stage)
	if !ok {
		t.Fatalf("Stage(%s) not found", stage)
	}
	return found.Triggers()
}

// bothStates is the Reactivation of reactivates: true: both finished
// Attempt states (decision E4 of F2a).
var bothStates = definition.Reactivation{Completed: true, HumanHandoff: true}

func TestParseReadsHumanTriggers(t *testing.T) {
	parsed := mustParse(t, definitionX, humanTriggers)
	for stage, want := range map[string][]definition.Trigger{
		"development": {
			{Kind: "omnigrex_event", Value: "workflow.started"},
			{Kind: "github_label", Value: "work:redo", Actor: "write"},
		},
		"review": {
			{Kind: "omnigrex_event", Value: "proposal.published"},
			{Kind: "github_push", Value: "change_proposal", Actor: "write", Reactivates: bothStates},
		},
		"review_fix": {{Kind: "github_pull_request_review", Value: "changes_requested", Actor: "maintain"}},
		"notes":      {{Kind: "omnigrex_action", Value: "release-notes", Description: "Write the release notes.", Input: "optional", Reactivates: bothStates}},
	} {
		if got := triggersOf(t, parsed, stage); !slices.Equal(got, want) {
			t.Errorf("Stage %s Triggers() = %+v, want %+v", stage, got, want)
		}
	}
}

// The push trigger of review_fix is its only trigger, with the default policy.
func TestAPushTriggerIsTheStagesTrigger(t *testing.T) {
	content := strings.Replace(humanTriggers, "      - github_push: change_proposal\n        reactivates: true\n", "", 1)
	content = strings.Replace(content, "      - github_pull_request_review: changes_requested\n        actor: maintain\n", "      - github_push: change_proposal\n", 1)
	if got := triggersOf(t, mustParse(t, definitionX, content), "review_fix"); !slices.Equal(got, []definition.Trigger{{Kind: "github_push", Value: "change_proposal", Actor: "write"}}) {
		t.Errorf("review_fix Triggers() = %+v, want the push trigger", got)
	}
}

// Restore returns the snapshotted triggers with their explicit defaults.
func TestRestoreReturnsTheTriggers(t *testing.T) {
	parsed := mustParse(t, definitionX, humanTriggers)
	base, err := parsed.Snapshot("0123456789abcdef0123456789abcdef01234567")
	if err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}
	restored, err := definition.Restore(base.Hash, base.Canonical)
	if err != nil {
		t.Fatalf("Restore() error = %v", err)
	}
	for _, stage := range []string{"development", "review", "review_fix", "notes"} {
		if got, want := triggersOf(t, restored, stage), triggersOf(t, parsed, stage); !slices.Equal(got, want) {
			t.Errorf("restored Stage %s Triggers() = %+v, want %+v", stage, got, want)
		}
	}
}
