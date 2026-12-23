package doctor

// Phase-two slice V9 (plan section 3.6, Q17; decided 2026-12-10):
// required-input-not-supplied-rejected. A required input that a subscribed
// trigger cannot supply fails Definition validation in the loader that
// binding and doctor share, so repository preflight reports it with the
// loader's error; the same input marked optional validates.

import (
	"context"
	"strings"
	"testing"
)

// notesStage is a Stage of the doctor fixture's Workflow that a label
// activates and that takes the text of a triggering command.
func notesStage(input string) string {
	return `  notes:
    profile: developer
    instructions: Write release notes for the Change Proposal.
    inputs: [work_item, ` + input + `]
    triggers:
      - github_label: work:notes
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
`
}

func TestPreflightReportsARequiredInputThatATriggerCannotSupply(t *testing.T) {
	files := severalReviewerFiles()
	files[preflightWorkflow] = twoReviewerDefinition + notesStage("comment")
	state, _, _ := repositoryPreflight(t, files)
	want := loaderError(t, state)
	if want == nil || !strings.Contains(want.Error(), "comment") || !strings.Contains(want.Error(), "work:notes") {
		t.Fatalf("fixture: Definition loader error = %v, want the comment input that the work:notes label cannot supply", want)
	}
	err := state.checkAgentProfiles(context.Background())
	if err == nil || !strings.Contains(err.Error(), want.Error()) || !strings.Contains(err.Error(), preflightWorkflow) {
		t.Fatalf("agent-profiles check of a Stage whose label cannot supply its comment input: error = %v, want the loader's error %q naming %s", err, want, preflightWorkflow)
	}

	files[preflightWorkflow] = twoReviewerDefinition + notesStage("{comment: {optional: true}}")
	state, _, _ = repositoryPreflight(t, files)
	if err := loaderError(t, state); err != nil {
		t.Fatalf("Definition loader error = %v for an optional comment input, want it valid", err)
	}
	if err := state.checkAgentProfiles(context.Background()); err != nil {
		t.Fatalf("agent-profiles check of an optional comment input: error = %v, want nil", err)
	}
}
