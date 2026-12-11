package definition_test

// The V7 tests of v7_test.go that read the new Definition API: Action's
// IgnoreFailure and Definition.OnCancel. They are apart so that the other
// V7 tests compile and fail for their own reasons before the API exists.

import (
	"bytes"
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
)

func TestParseReadsTheV7Constructs(t *testing.T) {
	parsed := mustParse(t, definitionX, lifecycle)
	development, review := v7Stage(t, lifecycle, "development"), v7Stage(t, lifecycle, "review")
	wantOutcomes := []definition.Outcome{
		{Name: "blocked", Kind: "blocked"},
		{Name: "nothing_to_change", Kind: "done", EndsAttempt: true},
		{Name: "published", Kind: "change_proposal_published"},
	}
	if got := development.Outcomes(); !slices.Equal(got, wantOutcomes) {
		t.Errorf("development outcomes = %+v, want %+v", got, wantOutcomes)
	}
	wantReview := []definition.Outcome{
		{Name: "approved", Kind: "review_approved", EndsAttempt: true},
		{Name: "blocked", Kind: "blocked"},
		{Name: "reviewed", Kind: "done"},
	}
	if got := review.Outcomes(); !slices.Equal(got, wantReview) {
		t.Errorf("review outcomes = %+v, want %+v", got, wantReview)
	}
	wantPublished := []definition.Action{
		{Kind: githubprovider.ActionLabelAdd, Value: "work:published", IgnoreFailure: true},
		{Kind: definition.ActionEvent, Value: "proposal.published"},
	}
	if got := development.OutcomeActions("published"); !slices.Equal(got, wantPublished) {
		t.Errorf("published actions = %+v, want %+v", got, wantPublished)
	}
	if got := development.OnStart(); !slices.Equal(got, []definition.Action{{Kind: githubprovider.ActionLabelAdd, Value: "work:started"}}) {
		t.Errorf("on_start = %+v, want work:started with ignore_failure: false read as not ignored", got)
	}
	if got := development.OutcomeActions("blocked"); !slices.Equal(got, []definition.Action{{Kind: githubprovider.ActionLabelAdd, Value: "work:blocked"}}) {
		t.Errorf("blocked actions = %+v, want the work:blocked label", got)
	}
	if got := review.OutcomeActions("reviewed"); !slices.Equal(got, []definition.Action{{Kind: githubprovider.ActionComment, Value: "The review is done."}}) {
		t.Errorf("reviewed actions = %+v, want the comment", got)
	}
	wantCancel := []definition.Action{
		{Kind: githubprovider.ActionLabelAdd, Value: "work:cancelled"},
		{Kind: githubprovider.ActionComment, Value: "The Issue was closed; Omnigrex stopped its work.", IgnoreFailure: true},
	}
	if got := parsed.OnCancel(); !slices.Equal(got, wantCancel) {
		t.Errorf("on_cancel = %+v, want %+v", got, wantCancel)
	}
	if got := parsed.OnHandoff(); !slices.Equal(got, []definition.Action{{Kind: githubprovider.ActionComment, Value: "A human needs to take over.", IgnoreFailure: true}}) {
		t.Errorf("on_handoff = %+v, want its comment with ignore_failure", got)
	}
	if got := mustParse(t, definitionX, walkingSkeleton).OnCancel(); got != nil {
		t.Errorf("the walking skeleton's on_cancel = %+v, want none", got)
	}
	labels := githubprovider.Labels(parsed)
	for _, label := range []string{"work:cancelled", "work:blocked", "work:published", "work:started"} {
		if !slices.Contains(labels, label) {
			t.Errorf("Labels() = %q, want the action label %s", labels, label)
		}
	}
}

// The snapshot pins every V7 construct (Q8): ignore_failure, on_cancel, and
// the outcome kinds change the snapshot, ignore_failure: false does not, and
// Restore returns them unchanged.
func TestSnapshotPinsTheV7Constructs(t *testing.T) {
	base := snapshotOf(t, lifecycle, commitA)
	for name, content := range map[string]string{
		"without an ignore_failure": v7Replace(t, lifecycle, "            ignore_failure: true\n", ""),
		"without on_cancel": v7Replace(t, lifecycle,
			"on_cancel:\n  - github_label_add: work:cancelled\n  - { github_comment: The Issue was closed; Omnigrex stopped its work., ignore_failure: true }\n", ""),
		"done instead of blocked": v7Replace(t, lifecycle, "      blocked:\n        kind: blocked\n        actions:", "      blocked:\n        kind: done\n        actions:"),
	} {
		if other := snapshotOf(t, content, commitA); other.Hash == base.Hash {
			t.Errorf("%s: the snapshot is unchanged, want it to pin the construct", name)
		}
	}
	if same := snapshotOf(t, v7Replace(t, lifecycle, "{ github_label_add: work:started, ignore_failure: false }", "{ github_label_add: work:started }"), commitA); same.Hash != base.Hash {
		t.Error("ignore_failure: false changes the snapshot, want it canonical as the action without the member")
	}
	restored, err := definition.Restore(base.Hash, bytes.Clone(base.Canonical))
	if err != nil {
		t.Fatalf("Restore() error = %v", err)
	}
	parsed := mustParse(t, definitionX, lifecycle)
	if !slices.Equal(restored.OnCancel(), parsed.OnCancel()) || !slices.Equal(restored.OnHandoff(), parsed.OnHandoff()) {
		t.Errorf("restored hooks on_cancel %+v, on_handoff %+v, want %+v and %+v", restored.OnCancel(), restored.OnHandoff(), parsed.OnCancel(), parsed.OnHandoff())
	}
	for _, name := range []string{"development", "review"} {
		got, _ := restored.Stage(name)
		want, _ := parsed.Stage(name)
		if !slices.Equal(got.Outcomes(), want.Outcomes()) {
			t.Errorf("restored %s outcomes = %+v, want %+v", name, got.Outcomes(), want.Outcomes())
		}
		for _, outcome := range want.Outcomes() {
			if !slices.Equal(got.OutcomeActions(outcome.Name), want.OutcomeActions(outcome.Name)) {
				t.Errorf("restored %s %s actions = %+v, want %+v", name, outcome.Name, got.OutcomeActions(outcome.Name), want.OutcomeActions(outcome.Name))
			}
		}
	}
}
