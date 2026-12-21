package configurabletarget_test

// M7 slice S5 (M7-Q25, Q26; design section 3.7): a merge that GitHub
// refuses for now, or for a reason that the next read of the Change
// Proposal explains, polls again instead of handing off, and a head behind
// its base is decided from the comparison of the two, whatever GitHub's
// mergeable_state says.

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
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
// the Developer App's bypass makes unneeded, is also unmet; the merge
// Stage's comparison of the base with the approved head finds it behind and
// decides conflicted without trying the merge, instead of waiting for a
// behind that never reads.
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

// conflictEndingMergeWorkflow is mergeWorkflow whose conflicted outcome
// completes the Attempt instead of starting resolve_conflict, so a
// scenario ends at the decision: an ending outcome starts no Stage of its
// Work Item (M7-Q38).
// Without the event, resolve_conflict and the review trigger of its
// fix.published go too.
var conflictEndingMergeWorkflow = strings.NewReplacer(
	"      conflicted:\n        actions:\n          - omnigrex_event: merge.conflicted\n", "      conflicted:\n        ends_attempt: true\n",
	"      - omnigrex_event: fix.published\n", "",
	mergeWorkflow[strings.Index(mergeWorkflow, "  resolve_conflict:\n"):], "",
).Replace(mergeWorkflow)

// moveDefaultBranch is a hook that commits to the default branch, so the
// Change Proposal's head falls behind it.
func moveDefaultBranch(run *scenario.Run, maintainer fakegithub.User) scriptedagent.Intent {
	return scriptedagent.Hook(func(context.Context) error {
		_, err := run.GitHub().CommitDefaultBranch(maintainer, map[string]string{"NEWS.md": "Widgets are coming.\n"})
		return err
	})
}

// wantConflictedWithoutMerge checks that the one merge activation decided
// conflicted with a summary that contains summary, and that nothing merged.
func wantConflictedWithoutMerge(t *testing.T, run *scenario.Run, read workItemReader, summary string) {
	t.Helper()
	wantNotMerged(t, run)
	attempt := wantCompleted(t, run, read)
	merge := activationsOf(attempt, "merge")
	if len(merge) != 1 || merge[0].Outcome != "conflicted" || !strings.Contains(merge[0].OutcomeSummary, summary) {
		t.Errorf("merge activations = %+v, want one conflicted whose summary contains %q", merge, summary)
	}
}

// A head behind a base whose ruleset requires up-to-date branches reads as
// blocked when the Developer App's bypass covers that whole ruleset in mode
// always, and GitHub would merge it, which the fake models by merging a
// blocked head; the merge Stage compares the base with the approved head
// itself and decides conflicted without merging.
func TestMergeStageDecidesConflictedForABlockedHeadBehindAStrictBase(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(conflictEndingMergeWorkflow))
		rule := fakegithub.RulesetRule{Type: "required_status_checks", RulesetID: 41, Required: []fakegithub.RequiredCheck{{Context: baseline.CheckName}}}
		if err := run.GitHub().SetBranchRules("main", rule); err != nil {
			t.Fatal(err)
		}
		if err := run.GitHub().RequireUpToDateBranches("main"); err != nil {
			t.Fatal(err)
		}
		scriptProposal(run)
		approveWith(run, moveDefaultBranch(run, maintainer), setMergeability(run, "blocked"))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		wantConflictedWithoutMerge(t, run, read, "which requires branches to be up to date")
	})
}

// A behind head whose base's branch policy GitHub refuses to read, such as
// for a denied permission, merges nothing and hands off with MERGE_REFUSED
// naming the unreadable policy, since whether the base requires up-to-date
// branches is unknown (M7-Q25).
func TestMergeStageHandsOffABehindHeadWhenThePolicyIsUnreadable(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := mergeRun(t, target)
		unreadable := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/branches/main", Status: http.StatusForbidden, Message: "Resource not accessible by integration", Times: -1})
		scriptProposal(run)
		approveWith(run, moveDefaultBranch(run, maintainer))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		if unreadable() == 0 {
			t.Error("the branch policy was never read, want its read to fail")
		}
		wantNotMerged(t, run)
		handoff := wantMergeHandoff(t, run, read, repository.HandoffMergeRefused, "whose branch policy can never be read")
		if !strings.Contains(handoff.Detail, "Resource not accessible by integration") {
			t.Errorf("Handoff detail = %q, want GitHub's refusal", handoff.Detail)
		}
	})
}

// A comparison of the base with the approved head that GitHub refuses for
// good merges nothing and hands off with MERGE_REFUSED (M7-Q25).
func TestMergeStageHandsOffWhenGitHubRefusesTheComparison(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := mergeRun(t, target)
		scriptProposal(run)
		approveWith(run, scriptedagent.Hook(func(context.Context) error {
			sha, _ := run.GitHub().Branch(branch)
			run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/compare/main..." + sha, Status: http.StatusNotFound, Message: "Not Found", Times: -1})
			return nil
		}))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		wantNotMerged(t, run)
		wantMergeHandoff(t, run, read, repository.HandoffMergeRefused, "The comparison of Pull Request #2")
	})
}

// A ruleset read that finds the base requires up-to-date branches decides a
// behind head conflicted, although the read of the classic protection
// failed for now: a successful strict read is definitive.
func TestMergeStageDecidesConflictedOnAStrictRulesetWhenTheClassicReadFails(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(conflictEndingMergeWorkflow))
		rule := fakegithub.RulesetRule{Type: "required_status_checks", RulesetID: 41, Required: []fakegithub.RequiredCheck{{Context: baseline.CheckName}}}
		if err := run.GitHub().SetBranchRules("main", rule); err != nil {
			t.Fatal(err)
		}
		if err := run.GitHub().RequireUpToDateBranches("main"); err != nil {
			t.Fatal(err)
		}
		classic := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/branches/main", Status: http.StatusBadGateway, Times: -1})
		scriptProposal(run)
		approveWith(run, moveDefaultBranch(run, maintainer))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		if classic() == 0 {
			t.Error("the classic protection was never read, want its read to fail")
		}
		wantConflictedWithoutMerge(t, run, read, "which requires branches to be up to date")
	})
}

// A classic protection read that GitHub refuses for good, while the ruleset
// read failed for now, waits instead of handing off: the next poll reads
// the ruleset, which requires up-to-date branches, and decides conflicted.
func TestMergeStageWaitsOnARefusedClassicReadWhileTheRulesetReadFailsForNow(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(conflictEndingMergeWorkflow))
		rule := fakegithub.RulesetRule{Type: "required_status_checks", RulesetID: 41, Required: []fakegithub.RequiredCheck{{Context: baseline.CheckName}}}
		if err := run.GitHub().SetBranchRules("main", rule); err != nil {
			t.Fatal(err)
		}
		if err := run.GitHub().RequireUpToDateBranches("main"); err != nil {
			t.Fatal(err)
		}
		run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/branches/main", Status: http.StatusForbidden, Message: "Resource not accessible by integration", Times: -1})
		rulesets := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/rules/branches/main", Status: http.StatusBadGateway, Times: 1})
		scriptProposal(run)
		approveWith(run, moveDefaultBranch(run, maintainer))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		if rulesets() != 1 {
			t.Fatalf("failed ruleset reads = %d, want one", rulesets())
		}
		if attempts := mustRead(t, read).Attempts; len(attempts) != 1 || attempts[0].State != repository.AttemptActive {
			t.Fatalf("Attempts = %s after the failed ruleset read, want the Attempt ACTIVE until the next poll", described(attempts))
		}
		run.AdvanceClock(mergePollInterval)
		run.Step()

		wantConflictedWithoutMerge(t, run, read, "which requires branches to be up to date")
	})
}

// A classic protection read that GitHub refuses for good, beside a ruleset
// read that keeps failing for now, keeps the Stage waiting until the
// deadline, whose MERGE_TIMED_OUT detail names the refusal too.
func TestMergeStageNamesARefusedPolicyReadInATimeout(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := mergeRun(t, target)
		run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/branches/main", Status: http.StatusForbidden, Message: "Resource not accessible by integration", Times: -1})
		run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/rules/branches/main", Status: http.StatusBadGateway, Times: -1})
		scriptProposal(run)
		approveWith(run, moveDefaultBranch(run, maintainer))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		for range 3 {
			run.AdvanceClock(mergeDeadline / 2)
			run.Step()
		}

		wantNotMerged(t, run)
		wantMergeHandoff(t, run, read, repository.HandoffMergeTimedOut,
			"the read of the branch policy of main was unavailable; GitHub answered HTTP 403 Resource not accessible by integration to the read of its classic protection.")
	})
}

// A ruleset read that GitHub refuses for good, beside a classic protection
// read that keeps failing for now, names the refused read of its rulesets
// in the deadline's MERGE_TIMED_OUT detail.
func TestMergeStageNamesARefusedRulesetReadInATimeout(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := mergeRun(t, target)
		run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/branches/main", Status: http.StatusBadGateway, Times: -1})
		run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/rules/branches/main", Status: http.StatusForbidden, Message: "Resource not accessible by integration", Times: -1})
		scriptProposal(run)
		approveWith(run, moveDefaultBranch(run, maintainer))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		for range 3 {
			run.AdvanceClock(mergeDeadline / 2)
			run.Step()
		}

		wantNotMerged(t, run)
		wantMergeHandoff(t, run, read, repository.HandoffMergeTimedOut,
			"the read of the branch policy of main was unavailable; GitHub answered HTTP 403 Resource not accessible by integration to the read of its rulesets.")
	})
}

// A policy read that fails as a 401, whose credential a later try mints
// again, or with a response that does not decode, as a reset connection
// can leave, waits for the next poll, which merges on a base without the
// up-to-date requirement.
func TestMergeStageWaitsOnAPolicyReadThatMayPass(t *testing.T) {
	t.Parallel()
	for name, fault := range map[string]fakegithub.Fault{
		"401":         {Status: http.StatusUnauthorized, Message: "Bad credentials"},
		"undecodable": {Truncated: true},
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := mergeRun(t, target)
				fault.Method, fault.Path, fault.Times = http.MethodGet, "/repos/acme/widgets/branches/main", 1
				failed := run.GitHub().InjectFault(fault)
				scriptProposal(run)
				approved := approveWith(run, moveDefaultBranch(run, maintainer))
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()

				if failed() != 1 {
					t.Fatalf("failed policy reads = %d, want one", failed())
				}
				if attempts := mustRead(t, read).Attempts; len(attempts) != 1 || attempts[0].State != repository.AttemptActive {
					t.Fatalf("Attempts = %s after the failed policy read, want the Attempt ACTIVE until the next poll", described(attempts))
				}
				run.AdvanceClock(mergePollInterval)
				run.Step()

				wantMergedAt(t, run, *approved)
				wantCompleted(t, run, read)
			})
		})
	}
}

// GitHub's refusal in a MERGE_REFUSED detail is sanitized, so it never
// renders as markup, a mention, a link, or code.
func TestMergeStageSanitizesTheRefusalInAHandoff(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := mergeRun(t, target)
		run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/branches/main", Status: http.StatusForbidden, Message: "Denied `x` @alice <b>[y]</b>", Times: -1})
		scriptProposal(run)
		approveWith(run, moveDefaultBranch(run, maintainer))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		handoff := wantMergeHandoff(t, run, read, repository.HandoffMergeRefused, "GitHub answered HTTP 403 Denied")
		if strings.ContainsAny(handoff.Detail, "`@<>[]") {
			t.Errorf("Handoff detail = %q, want GitHub's message without markup characters", handoff.Detail)
		}
	})
}

// A read of a behind head's branch policy that fails for now, such as for a
// server error, waits for the next poll, which reads a base without the
// up-to-date requirement and merges.
func TestMergeStageWaitsWhenThePolicyReadFailsForNow(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := mergeRun(t, target)
		failed := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/branches/main", Status: http.StatusBadGateway, Times: 1})
		scriptProposal(run)
		approved := approveWith(run, moveDefaultBranch(run, maintainer))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		if failed() != 1 {
			t.Fatalf("failed policy reads = %d, want one", failed())
		}
		wantNotMerged(t, run)
		if attempts := mustRead(t, read).Attempts; len(attempts) != 1 || attempts[0].State != repository.AttemptActive {
			t.Fatalf("Attempts = %s after the failed policy read, want the Attempt ACTIVE until the next poll", described(attempts))
		}
		run.AdvanceClock(mergePollInterval)
		run.Step()

		wantMergedAt(t, run, *approved)
		if outcomes := outcomesOf(wantCompleted(t, run, read), "merge"); !slices.Equal(outcomes, []string{"merged"}) {
			t.Errorf("merge outcomes = %q, want one merged", outcomes)
		}
	})
}

// A head behind a base that does not require up-to-date branches merges,
// although GitHub reports it clean.
func TestMergeStageMergesAHeadBehindABaseWithoutTheRequirement(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := mergeRun(t, target)
		scriptProposal(run)
		approved := approveWith(run, moveDefaultBranch(run, maintainer))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		wantMergedAt(t, run, *approved)
		if outcomes := outcomesOf(wantCompleted(t, run, read), "merge"); !slices.Equal(outcomes, []string{"merged"}) {
			t.Errorf("merge outcomes = %q, want one merged", outcomes)
		}
	})
}

// A comparison of the base with the approved head that fails for now
// merges nothing and waits for the next poll, which merges.
func TestMergeStageWaitsWhenTheComparisonFails(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := mergeRun(t, target)
		var hits func() int
		scriptProposal(run)
		approved := approveWith(run, scriptedagent.Hook(func(context.Context) error {
			sha, _ := run.GitHub().Branch(branch)
			hits = run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/compare/main..." + sha, Status: http.StatusBadGateway, Times: 1})
			return nil
		}))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		if hits == nil || hits() != 1 {
			t.Fatal("the comparison never failed, want one failed comparison")
		}
		wantNotMerged(t, run)
		if attempts := mustRead(t, read).Attempts; len(attempts) != 1 || attempts[0].State != repository.AttemptActive {
			t.Fatalf("Attempts = %s after the failed comparison, want the Attempt ACTIVE until the next poll", described(attempts))
		}
		run.AdvanceClock(mergePollInterval)
		run.Step()

		wantMergedAt(t, run, *approved)
		wantCompleted(t, run, read)
	})
}

// A merge that GitHub refuses because another merge of the Pull Request is
// in progress, which may land, waits for the next poll instead of handing
// off, and that poll merges.
func TestMergeStageWaitsForAMergeAlreadyInProgress(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := mergeRun(t, target)
		hits := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPut, Path: mergePath, Status: http.StatusMethodNotAllowed, Message: "Merge already in progress", Times: 1})
		scriptProposal(run)
		approved := approveWith(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		if hits() != 1 {
			t.Fatalf("refused merge tries = %d, want one", hits())
		}
		if attempts := mustRead(t, read).Attempts; len(attempts) != 1 || attempts[0].State != repository.AttemptActive {
			t.Fatalf("Attempts = %s after the refusal, want the Attempt ACTIVE until the next poll", described(attempts))
		}
		run.AdvanceClock(mergePollInterval)
		run.Step()

		wantMergedAt(t, run, *approved)
		wantCompleted(t, run, read)
	})
}

// A merge that GitHub keeps refusing as not mergeable while it reports the
// Pull Request mergeable polls until the deadline, which hands off with
// MERGE_TIMED_OUT naming the merge and GitHub's refusal.
func TestMergeStageTimesOutAMergeThatStaysNotMergeable(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := mergeRun(t, target)
		hits := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPut, Path: mergePath, Status: http.StatusMethodNotAllowed, Message: "Pull Request is not mergeable", Times: -1})
		scriptProposal(run)
		approveWith(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		for range 3 {
			run.AdvanceClock(mergeDeadline / 2)
			run.Step()
		}

		if hits() < 2 {
			t.Errorf("refused merge tries = %d, want the merge tried again", hits())
		}
		wantNotMerged(t, run)
		wantMergeHandoff(t, run, read, repository.HandoffMergeTimedOut, "GitHub kept refusing the merge of Pull Request #2 (Pull Request is not mergeable)")
	})
}

// A read of a behind head's branch policy that keeps failing for now logs
// the failed read on each poll, the deadline's included, and hands off at
// the deadline with MERGE_TIMED_OUT naming the policy.
func TestMergeStageTimesOutWhenThePolicyReadKeepsFailing(t *testing.T) {
	t.Parallel()
	logged := &recordedLog{}
	composed := &composition{configure: func(config *configurabletarget.Composition) {
		config.Core.Logger = slog.New(slog.NewTextHandler(logged, nil))
	}}
	run, maintainer, issue := composedRun(t, composed, workflowFile(mergeWorkflow))
	failed := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: "/repos/acme/widgets/branches/main", Status: http.StatusBadGateway, Times: -1})
	scriptProposal(run)
	approveWith(run, moveDefaultBranch(run, maintainer))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	for range 3 {
		run.AdvanceClock(mergeDeadline / 2)
		run.Step()
	}

	wantNotMerged(t, run)
	wantMergeHandoff(t, run, composed.items.read, repository.HandoffMergeTimedOut, "the read of the branch policy of main was unavailable")
	logged.mutex.Lock()
	warnings := strings.Count(logged.buffer.String(), "a read of the checks of a Work Item failed")
	logged.mutex.Unlock()
	// Every poll read the policy once, the deadline's poll included, so
	// a warning for each failed read shows that the deadline's handoff
	// carried the failure too.
	if hits := failed(); hits < 2 || warnings != hits {
		t.Errorf("failed-read warnings = %d for %d failed policy reads, want one for each, the deadline's included", warnings, hits)
	}
}

// GitHub's refusal message in a MERGE_TIMED_OUT detail is sanitized, so it
// never renders as markup, a mention, or code.
func TestMergeStageSanitizesTheRefusalInATimeout(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := mergeRun(t, target)
		run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPut, Path: mergePath, Status: http.StatusMethodNotAllowed, Message: "Pull Request is not mergeable: `x` @alice <b>[y]</b>", Times: -1})
		scriptProposal(run)
		approveWith(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		for range 3 {
			run.AdvanceClock(mergeDeadline / 2)
			run.Step()
		}

		handoff := wantMergeHandoff(t, run, read, repository.HandoffMergeTimedOut, "GitHub kept refusing the merge of Pull Request #2 (Pull Request is not mergeable:")
		if strings.ContainsAny(handoff.Detail, "`@<>[]") {
			t.Errorf("Handoff detail = %q, want GitHub's message without markup characters", handoff.Detail)
		}
	})
}
