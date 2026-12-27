package configurabletarget_test

// Phase-two slice F2e-3a (approved F2e-3 split, decision 5, and the
// orchestrator's confirmation of decision 3): the provider renders the
// refusals that name the Change Proposal and the stopped Turn, and what it
// publishes stays byte-identical. Each refusal below, its Omnigrex marker
// and operation key included, is the comment the coordinator published at
// b06c474, measured there with the same scenario and recorded here; the
// coordinator harness pins the binding and closed-Issue refusals
// (TestTheRefusalTextsAreTodays).

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// refusal is a refusal of a new Attempt of Workflow x on Issue 1 of the Work
// Item workItem as b06c474 published it: the reason, then its Omnigrex
// marker under operation.
func refusal(workItem, reason, operation string) string {
	return "Omnigrex did not start a new Attempt of Workflow `x`: " + reason +
		"\n\n<!-- omnigrex:v1 workflow=" + workItem + " operation=" + operation + " -->"
}

// deliveredID matches the ID of a scenario's delivery, which is the same in
// every run, and anyID every UUID.
var (
	deliveredID = regexp.MustCompile(`^d0000000-`)
	anyID       = regexp.MustCompile(`[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}`)
)

// stableIDs is text with each UUID but a delivery's replaced by the order of
// its first appearance. A Work Item's ID is random (M8 slice S1), and so are
// the IDs derived from it, but the places of one ID in a text stay equal.
func stableIDs(text string) string {
	named := map[string]string{}
	return anyID.ReplaceAllStringFunc(text, func(id string) string {
		if deliveredID.MatchString(id) {
			return id
		}
		if named[id] == "" {
			named[id] = fmt.Sprintf("<id %d>", len(named)+1)
		}
		return named[id]
	})
}

// wantRefusals requires that the Developer App's refusals are exactly want.
func wantRefusals(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s: Developer App refusals:\n  %s\nwant exactly b06c474's:\n  %s", what, strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func TestTheChangeProposalAndFinishingRefusalTextsAreTodays(t *testing.T) {
	t.Parallel()
	t.Run("a resume of a merged Change Proposal", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := v5Run(t, target, keptOpen(v5Fixing))
			scriptProposal(run)
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			settle(run)
			run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "The maintainer asked for two languages."))
			run.SubmitReview(maintainer, pullRequest, githubapi.ReviewRequestChanges, "Please use English.")
			run.Step()
			settle(run)
			run.MergePullRequest(maintainer, pullRequest)
			run.Step()
			scriptPublication(run, "Addressed the requested changes.")
			run.AddLabel(maintainer, issue, legacyStartLabel)
			run.Step()
			settle(run)
			wantRefusals(t, "resume", developerComments(t, run, refusedAttempt), []string{refusal(mustRead(t, read).ID,
				"its Change Proposal, Pull Request #2, was merged, so no Stage works on it again. Open a new Issue for further work.",
				"attempt-refused-d0000000-0000-4000-8000-000000000010")})
		})
	})
	t.Run("a push on a merged association", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := v5Run(t, target, keptOpen(v5Workflow))
			scriptProposal(run)
			scriptApproval(run)
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			settle(run)
			run.MergePullRequest(maintainer, pullRequest)
			run.RenameBranch(maintainer, changeProposalBranch, "greeting-merged")
			run.Step()
			scriptApproval(run)
			humanPush(run, maintainer, "human.txt")
			run.Step()
			settle(run)
			wantRefusals(t, "push", developerComments(t, run, refusedAttempt), []string{refusal(mustRead(t, read).ID,
				"its Change Proposal, Pull Request #2, was merged, so no Stage works on it again. Open a new Issue for further work.",
				"attempt-refused-d0000000-0000-4000-8000-000000000013")})
		})
	})
	t.Run("a reactivating review of a Change Proposal closed without being merged", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := v5Run(t, target, v5Reactivating)
			scriptProposal(run)
			scriptApproval(run)
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			settle(run)
			scriptPublication(run, "Addressed the requested changes.")
			run.SubmitReview(maintainer, pullRequest, githubapi.ReviewRequestChanges, "Please use English.")
			run.ClosePullRequest(maintainer, pullRequest)
			run.Step()
			settle(run)
			wantRefusals(t, "review", developerComments(t, run, refusedAttempt), []string{refusal(mustRead(t, read).ID,
				"its Change Proposal, Pull Request #2, was closed without being merged, so the review starts no Stage on it. Reopen the Pull Request to work on it again.",
				"attempt-refused-closed-1-2-review")})
		})
	})
	for name, tc := range map[string]struct{ label, again string }{
		"a reactivation while the stopped Turn is still finishing": {redoLabel, "Trigger it again once it has finished."},
		"a resume while the stopped Turn is still finishing":       {legacyStartLabel, "Add `omnigrex:run` again once it has finished."},
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := v5Run(t, target, v5Triggers)
				var receipts []string
				scriptProposal(run, meanwhile(run, func() { run.Comment(maintainer, issue, "/omnigrex notes") }))
				run.Script(baseline.Developer,
					scriptedagent.OutlastStop(),
					meanwhile(run, func() { run.Comment(maintainer, issue, "/omnigrex notes") }),
					meanwhile(run, func() { run.AddLabel(maintainer, issue, tc.label) }),
					scriptedagent.Hook(func(context.Context) error {
						receipts = developerComments(t, run, refusedAttempt)
						return nil
					}),
					scriptedagent.Finish(baseline.OutcomePublished, "Added the release notes."))
				scriptPublication(run, "Redid the greeting.")
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				settle(run)
				wantRefusals(t, tc.label, receipts, []string{refusal(mustRead(t, read).ID,
					"the Turn that the Human Handoff of Attempt 1 stopped is still finishing. "+tc.again,
					"attempt-refused-d0000000-0000-4000-8000-000000000012")})
			})
		})
	}
}

func TestTheRebindFinishingRefusalTextIsTodays(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(walkingSkeleton))
		live := rebindWhileFinishing(t, run, maintainer, issue, read)
		wantRefusals(t, "rebind", live.finishing, []string{refusal(mustRead(t, read).ID,
			"the Turn that the closure of the Issue stopped in Attempt 1 is still finishing. Remove the label `omnigrex:workflow:x` and add it again once it has finished.",
			"attempt-refused-d0000000-0000-4000-8000-000000000008")})
	})
}

// r1 integrity nit: a refusal of a new Attempt whose reason is longer than
// 2000 runes is cut, never inside a rune, so that with its "..." marker the
// reason is 2000 runes, as at b06c474. The
// reason is a Definition load failure that quotes an Agent Profile name of
// 2500 two-byte runes; the coordinator harness pins the binding's cut
// (TestALongRefusalReasonIsCutAsTodays).
func TestALongReactivationRefusalIsCutAsTodays(t *testing.T) {
	t.Parallel()
	longProfile := strings.Repeat("ż", 2500)
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := v5Run(t, target, v5Redo(true))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		if item := mustRead(t, read); item.Attempts[0].State != repository.AttemptCompleted {
			t.Fatalf("Attempt = %+v, want COMPLETED", item.Attempts[0])
		}
		broken := strings.Replace(v5Redo(true), "    profile: developer\n", "    profile: "+longProfile+"\n", 1)
		run.CommitDefaultBranch(maintainer, map[string]string{".omnigrex/workflows/x.yaml": broken})
		run.Step()
		run.AddLabel(maintainer, issue, redoLabel)
		run.Step()
		settle(run)
		// The reason's 145 runes before the name, and 1852 of its runes:
		// with "..." the reason is 2000 runes.
		want := refusal(mustRead(t, read).ID, "the Workflow Definitions of the default branch do not load: invalid Workflow Definition .omnigrex/workflows/x.yaml: stages.development.profile: \""+
			strings.Repeat("ż", 1852)+"...", "attempt-refused-d0000000-0000-4000-8000-000000000007")
		wantRefusals(t, "reactivation", developerComments(t, run, refusedAttempt), []string{want})
	})
}
