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

// A Change Proposal that becomes unmergeable between the read that found it
// mergeable and the merge is refused with 405 "not mergeable"; the merge
// Stage polls again, and the next read decides conflicted. One that falls
// behind a base that requires up-to-date branches is refused with 405
// "Head branch is out of date", GitHub's own statement, which decides
// conflicted at once. Either resolution then merges.
func TestMergeStageDecidesAMergeRefusedAfterTheRead(t *testing.T) {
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

// A head behind a base that requires up-to-date branches reads as blocked
// when another requirement of the base, such as the approving review that
// the Developer App's bypass makes unneeded, is also unmet; the merge Stage
// merges, GitHub refuses the merge as out of date, and the Stage decides
// conflicted instead of waiting for a behind that never reads.
func TestMergeStageDecidesConflictedForABehindHeadThatReadsAsBlocked(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := mergeRun(t, target)
		if err := run.GitHub().ProtectBranch("main", fakegithub.RequiredCheck{Context: baseline.CheckName}); err != nil {
			t.Fatal(err)
		}
		if err := run.GitHub().RequireUpToDateBranches("main"); err != nil {
			t.Fatal(err)
		}
		run.GitHub().ReportBlockedOverBehind()
		scriptProposal(run)
		approveWith(run, setMergeability(run, "behind"))
		scriptResolution(run)
		resolved := approveWith(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review", "resolve_conflict", "review"}) {
			t.Errorf("admitted Stages = %q, want the out-of-date refusal to start resolve_conflict; Omnigrex reported %q", stages, omnigrexCommentBodies(t, run))
		}
		wantMergedAt(t, run, *resolved)
		attempt := wantCompleted(t, run, read)
		if outcomes := outcomesOf(attempt, "merge"); !slices.Equal(outcomes, []string{"conflicted", "merged"}) {
			t.Errorf("merge outcomes = %q, want conflicted, then merged", outcomes)
		}
	})
}

// A behind head whose base's branch policy cannot be read is no reason to
// wait for the deadline: the merge Stage merges and GitHub decides, merging
// it on a base that does not require up-to-date branches.
func TestMergeStageMergesABehindHeadWhenThePolicyIsUnreadable(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := mergeRun(t, target)
		unreadable := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/branches/main", Status: http.StatusBadGateway, Times: -1})
		scriptProposal(run)
		approved := approveWith(run, setMergeability(run, "behind"))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		if unreadable() == 0 {
			t.Error("the branch policy was never read, want its read to fail")
		}
		wantMergedAt(t, run, *approved)
		if outcomes := outcomesOf(wantCompleted(t, run, read), "merge"); !slices.Equal(outcomes, []string{"merged"}) {
			t.Errorf("merge outcomes = %q, want one merged", outcomes)
		}
	})
}
