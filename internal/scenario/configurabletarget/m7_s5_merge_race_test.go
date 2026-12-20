package configurabletarget_test

// M7 slice S5 (M7-Q25, Q26; design section 3.7): a merge that GitHub
// refuses for now, or for a reason that the next read of the Change
// Proposal explains, polls again instead of handing off.

import (
	"net/http"
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// A Change Proposal that becomes unmergeable, or falls behind a base that
// requires up-to-date branches, between the read that found it mergeable
// and the merge is refused with 405; the merge Stage polls again, and the
// next read decides conflicted, whose resolution then merges.
func TestMergeStageRePollsAMergeRefusedAfterTheRead(t *testing.T) {
	t.Parallel()
	for name, race := range map[string]func(run *scenario.Run) error{
		"conflict": func(run *scenario.Run) error { return run.GitHub().SetMergeability(pullRequest, "dirty") },
		"behind": func(run *scenario.Run) error {
			if err := run.GitHub().ProtectBranch("main", fakegithub.RequiredCheck{Context: baseline.CheckName}); err != nil {
				return err
			}
			if err := run.GitHub().RequireUpToDateBranches("main"); err != nil {
				return err
			}
			return run.GitHub().SetMergeability(pullRequest, "behind")
		},
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := mergeRun(t, target)
				var raceErr error
				run.GitHub().BeforeCall(http.MethodPut, mergePath, func() { raceErr = race(run) })
				scriptProposal(run)
				approveWith(run)
				scriptResolution(run)
				resolved := approveWith(run)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				if raceErr != nil {
					t.Fatal(raceErr)
				}
				run.AdvanceClock(mergePollInterval)
				run.Step()
				settle(run)

				if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review", "resolve_conflict", "review"}) {
					t.Errorf("admitted Stages = %q, want the refused merge to start resolve_conflict; Omnigrex reported %q", stages, omnigrexCommentBodies(t, run))
				}
				wantMergedAt(t, run, *resolved)
				attempt := wantCompleted(t, run, read)
				if outcomes := outcomesOf(attempt, "merge"); !slices.Equal(outcomes, []string{"conflicted", "merged"}) {
					t.Errorf("merge outcomes = %q, want conflicted, then merged", outcomes)
				}
			})
		})
	}
}

// A merge that GitHub answers with 408 Request Timeout failed for now: the
// merge Stage polls again and merges.
func TestMergeStageRetriesAMergeThatTimedOut(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := mergeRun(t, target)
		hits := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPut, Path: mergePath, Status: http.StatusRequestTimeout, Times: 1})
		scriptProposal(run)
		approved := approveWith(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		run.AdvanceClock(mergePollInterval)
		run.Step()

		if hits() != 1 {
			t.Errorf("timed-out merge tries = %d, want one", hits())
		}
		wantMergedAt(t, run, *approved)
		if outcomes := outcomesOf(wantCompleted(t, run, read), "merge"); !slices.Equal(outcomes, []string{"merged"}) {
			t.Errorf("merge outcomes = %q, want one merged", outcomes)
		}
	})
}
