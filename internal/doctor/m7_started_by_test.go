package doctor

// M7 slice S1, started-by-unknown-workflow-fails-validation (M7-Q49, Q23,
// M7 plan section 3.3): a started_by workflow entry that names a Workflow
// absent from the default branch fails validation, so doctor fails with
// the loader's error, which names the Workflow; so does a workflow entry
// without max_per_source. The same started_by naming a Workflow that the
// default branch holds passes. The binding part is the scenario of the same
// name (internal/scenario/configurabletarget/m7_s1_test.go).

import (
	"context"
	"strings"
	"testing"
)

// startedByFiles is severalReviewerFiles with a second Workflow, milestone,
// and the delivery Workflow's started_by entries.
func startedByFiles(entries string) map[string]string {
	files := severalReviewerFiles()
	files[".omnigrex/workflows/milestone.yaml"] = twoReviewerDefinition
	files[preflightWorkflow] = strings.Replace(twoReviewerDefinition, "version: 1\n", "version: 1\nstarted_by:\n"+entries, 1)
	return files
}

func TestPreflightStartedByUnknownWorkflowFailsValidation(t *testing.T) {
	t.Run("a Workflow on the default branch", func(t *testing.T) {
		state, _, _ := repositoryPreflight(t, startedByFiles("  - github_label\n  - workflow: milestone\n    max_per_source: 5\n"))
		if err := state.checkAgentProfiles(context.Background()); err != nil {
			t.Fatalf("agent-profiles check of a started_by naming milestone: error = %v, want nil", err)
		}
	})
	for name, tc := range map[string]struct{ entries, reason string }{
		"a Workflow absent from the default branch": {"  - github_label\n  - workflow: drafted\n    max_per_source: 5\n", "drafted"},
		"a workflow entry without max_per_source":   {"  - github_label\n  - workflow: milestone\n", "max_per_source"},
	} {
		t.Run(name, func(t *testing.T) {
			state, _, _ := repositoryPreflight(t, startedByFiles(tc.entries))
			want := loaderError(t, state)
			if want == nil || !strings.Contains(want.Error(), tc.reason) {
				t.Fatalf("Definition loader error = %v, want a validation error naming %s", want, tc.reason)
			}
			err := state.checkAgentProfiles(context.Background())
			if err == nil || !strings.Contains(err.Error(), want.Error()) {
				t.Fatalf("agent-profiles check: error = %v, want the loader's error %q", err, want)
			}
		})
	}
}
