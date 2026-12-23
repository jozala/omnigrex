package configurabletarget_test

// M7 slice S5 (M7 plan section 2: M7-Q5, Q25 to Q27; design section 3.7):
// the github_merge Stage kind, through the scenario driver on every
// readable target (memory, and postgres in the integration tier). The
// scenarios are written from the plan before the implementation.
//
// The behavior they specify:
//
//   - Merging is a github_merge Stage whose outcome the coordinator decides,
//     merged or conflicted; it runs no agent (M7-Q25).
//   - It merges with the Developer App only the head that the Attempt's
//     latest review_approved declaration verified, passing that SHA to
//     GitHub's merge API as the expected head, with the Stage's required
//     method, and deletes the head branch after the merge (M7-Q26).
//   - It polls the Pull Request every 15 seconds until GitHub has computed
//     mergeable, within its deadline (M7-Q26).
//   - mergeable false, or a mergeable_state of behind on a base branch that
//     requires up-to-date branches, gives conflicted (M7-Q26).
//   - A Change Proposal whose head moved since the approval hands off with
//     the cause, and merges nothing (M7-Q25, section 3.7).
//   - A conflicted outcome's event starts a Developer Stage, whose Profile's
//     Agent Participant continues the implementing Agent Session (decision
//     0082, M7-Q5); it publishes and re-enters at fix.published, so the
//     review runs again before the merge (M7-Q27).
//
// The plan settles no name for the handoff cause of a moved head, so the
// scenario asserts a Human Handoff with a cause, on the merge activation.

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

const (
	// mergeWorkflow is the change loop of plan section 3.12 without its CI
	// gate: development publishes the Change Proposal, review approves it
	// with review_approved, and merge, a github_merge Stage of plan section
	// 3.7, squash-merges it and completes the Attempt. A conflict starts
	// resolve_conflict on the developer Profile, which publishes and
	// re-enters at fix.published, so review and merge run again.
	mergeWorkflow = "version: 1\n" + formerDefaultStates + `on_handoff:
  - github_comment: A human needs to take over.
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
  review:
    profile: reviewer
    instructions: Review the Change Proposal and approve it.
    inputs: [work_item, change_proposal, event]
    max_activations_per_attempt: 3
    triggers:
      - omnigrex_event: proposal.published
      - omnigrex_event: fix.published
    outcomes:
      approved:
        kind: review_approved
        actions:
          - omnigrex_event: review.approved
  merge:
    kind: github_merge
    method: squash
    deadline: 2h
    status: {github_label: omnigrex:merging}
    triggers:
      - omnigrex_event: review.approved
    outcomes:
      merged:
        ends_attempt: true
      conflicted:
        actions:
          - omnigrex_event: merge.conflicted
  resolve_conflict:
    profile: developer
    instructions: Merge the default branch in, resolve the conflicts, and publish.
    inputs: [work_item, event]
    max_activations_per_attempt: 2
    triggers:
      - omnigrex_event: merge.conflicted
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: fix.published
`

	// mergePollInterval is the github_merge Stage's poll of the Pull
	// Request's mergeability (section 3.7).
	mergePollInterval = 15 * time.Second

	mergePath = "/repos/acme/widgets/pulls/2/merge"
)

// mergeRun starts a readable Run of mergeWorkflow.
func mergeRun(t *testing.T, target readableTarget) (*scenario.Run, fakegithub.User, int, workItemReader) {
	t.Helper()
	return readableRun(t, target, workflowFile(mergeWorkflow))
}

// approveWith scripts a Reviewer Turn that runs hooks and approves the
// Change Proposal, and returns the head it approves, read during the Turn
// just before it declares approved.
func approveWith(run *scenario.Run, hooks ...scriptedagent.Intent) *string {
	approved := new(string)
	head := scriptedagent.Hook(func(context.Context) error {
		for _, pull := range run.GitHub().Projection().PullRequests {
			if pull.Number == pullRequest {
				*approved = pull.HeadSHA
			}
		}
		return nil
	})
	intents := append(slices.Clone(hooks), head, scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
	run.Script(baseline.Reviewer, intents...)
	return approved
}

// setMergeability is a hook that sets the Change Proposal's mergeable_state.
func setMergeability(run *scenario.Run, state string) scriptedagent.Intent {
	return scriptedagent.Hook(func(context.Context) error { return run.GitHub().SetMergeability(pullRequest, state) })
}

// scriptResolution scripts the developer's resolve_conflict Turn, which
// publishes the resolution.
func scriptResolution(run *scenario.Run) {
	run.Script(baseline.Developer,
		scriptedagent.PublishChanges("Merged main in and resolved the conflict."),
		scriptedagent.Finish(baseline.OutcomePublished, "Resolved the conflict with main."))
}

// projectedPull is the Change Proposal on the fake GitHub.
func projectedPull(t *testing.T, run *scenario.Run) fakegithub.ProjectedPullRequest {
	t.Helper()
	for _, pull := range run.GitHub().Projection().PullRequests {
		if pull.Number == pullRequest {
			return pull
		}
	}
	t.Fatalf("no Change Proposal #%d; Omnigrex reported %q", pullRequest, omnigrexCommentBodies(t, run))
	return fakegithub.ProjectedPullRequest{}
}

// merges are the merge calls of the Omnigrex Apps on the Change Proposal.
func merges(run *scenario.Run) []fakegithub.Mutation {
	var got []fakegithub.Mutation
	for _, mutation := range run.GitHub().Mutations() {
		if mutation.Method == "PUT" && mutation.Path == mergePath && (mutation.Actor == developerBot || mutation.Actor == scenario.ReviewerApp+"[bot]") {
			got = append(got, mutation)
		}
	}
	return got
}

// wantMergedAt checks that the Developer App merged the Change Proposal
// once, by squash, passing head to GitHub as the expected head, and that
// its head branch is gone.
func wantMergedAt(t *testing.T, run *scenario.Run, head string) {
	t.Helper()
	pull := projectedPull(t, run)
	got := merges(run)
	if len(got) != 1 || got[0].Actor != developerBot || got[0].Details["sha"] != head || got[0].Details["merge_method"] != "squash" {
		t.Errorf("merge calls = %+v, want one by %s with the expected head sha %s and merge_method squash; Omnigrex reported %q", got, developerBot, head, omnigrexCommentBodies(t, run))
	}
	if !pull.Merged || pull.State != "closed" {
		t.Errorf("Change Proposal = %+v, want it merged", pull)
	}
	if pull.HeadSHA != head {
		t.Errorf("Change Proposal head = %s, want the approved head %s", pull.HeadSHA, head)
	}
	if _, found := run.GitHub().Branch(branch); found {
		t.Errorf("head branch %s still exists after the merge, want it deleted", branch)
	}
}

// wantNotMerged checks that nothing merged the Change Proposal and that its
// head branch remains.
func wantNotMerged(t *testing.T, run *scenario.Run) {
	t.Helper()
	if pull := projectedPull(t, run); pull.Merged || pull.State != "open" {
		t.Errorf("Change Proposal = %+v, want it open and not merged", pull)
	}
	if got := merges(run); len(got) != 0 {
		t.Errorf("merge calls = %+v, want none", got)
	}
	if _, found := run.GitHub().Branch(branch); !found {
		t.Errorf("head branch %s is gone, want it kept", branch)
	}
}

// wantCompleted checks that the Work Item's one Attempt is COMPLETED and
// returns it.
func wantCompleted(t *testing.T, run *scenario.Run, read workItemReader) repository.Attempt {
	t.Helper()
	item := mustRead(t, read)
	if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted {
		t.Errorf("Attempts = %s, want one COMPLETED Attempt; Omnigrex reported %q", described(item.Attempts), omnigrexCommentBodies(t, run))
		if len(item.Attempts) == 0 {
			return repository.Attempt{}
		}
	}
	if labels := issueLabelsOf(run); !slices.Contains(labels, completedLabel) {
		t.Errorf("Issue labels = %q, want %s", labels, completedLabel)
	}
	return item.Attempts[0]
}

// outcomesOf returns the outcomes of the Attempt's activations of stage.
func outcomesOf(attempt repository.Attempt, stage string) []string {
	var outcomes []string
	for _, activation := range activationsOf(attempt, stage) {
		outcomes = append(outcomes, activation.Outcome)
	}
	return outcomes
}

// merge-stage-merges-approved-head: once the Reviewer approves, the merge
// Stage waits while GitHub computes mergeable, polling every 15 seconds;
// then the Developer App squash-merges exactly the approved head, passing
// it as the expected head, deletes the head branch, and the merged outcome
// completes the Attempt. The merge runs no Turn (M7-Q25, Q26).
func TestMergeStageMergesApprovedHead(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := mergeRun(t, target)
		scriptProposal(run)
		approved := approveWith(run, setMergeability(run, "unknown"))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		if got := merges(run); len(got) != 0 {
			t.Errorf("merge calls while GitHub computes mergeable = %+v, want none", got)
		}
		if labels := issueLabelsOf(run); !slices.Contains(labels, "omnigrex:merging") {
			t.Errorf("Issue labels while the merge Stage polls = %q, want its status omnigrex:merging; Omnigrex reported %q", labels, omnigrexCommentBodies(t, run))
		}

		if err := run.GitHub().SetMergeability(pullRequest, "clean"); err != nil {
			t.Fatal(err)
		}
		run.AdvanceClock(mergePollInterval)
		run.Step()

		wantMergedAt(t, run, *approved)
		attempt := wantCompleted(t, run, read)
		if outcomes := outcomesOf(attempt, "merge"); !slices.Equal(outcomes, []string{"merged"}) {
			t.Errorf("merge outcomes = %q, want one merged", outcomes)
		}
		for _, activation := range activationsOf(attempt, "merge") {
			if activation.Participant != "" || activation.TurnRequestID != "" {
				t.Errorf("merge activation = %+v, want no Participant and no Turn", activation)
			}
		}
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
			t.Errorf("admitted Stages = %q, want only development and review: merge runs no Turn", stages)
		}
	})
}

// merge-stage-refuses-moved-head: the merge Stage merges only the head the
// latest review_approved verified; when the Change Proposal's head moved
// after the approval, it merges nothing, keeps the branch, and hands the
// Work Item off with the cause (M7-Q25, Q26, section 3.7).
func TestMergeStageRefusesMovedHead(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := mergeRun(t, target)
		scriptProposal(run)
		approved := approveWith(run, setMergeability(run, "unknown"))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()

		waiting := mustRead(t, read)
		if len(waiting.Attempts) != 1 || waiting.Attempts[0].State != repository.AttemptActive ||
			!slices.ContainsFunc(activationsOf(waiting.Attempts[0], "merge"), func(activation repository.Activation) bool { return activation.State == repository.ActivationActive }) {
			t.Fatalf("Attempts = %s while GitHub computes mergeable, want the Attempt ACTIVE with its merge activation polling; Omnigrex reported %q", described(waiting.Attempts), omnigrexCommentBodies(t, run))
		}

		moved := run.PushBranch(maintainer, branch, map[string]string{"greeting.txt": "Hello, and an unreviewed welcome!\n"})
		if moved == *approved {
			t.Fatal("the push did not move the head")
		}
		if err := run.GitHub().SetMergeability(pullRequest, "clean"); err != nil {
			t.Fatal(err)
		}
		run.AdvanceClock(mergePollInterval)
		run.Step()
		settle(run)

		wantNotMerged(t, run)
		item := mustRead(t, read)
		if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptHumanHandoff || item.Attempts[0].Handoff == nil || item.Attempts[0].Handoff.Cause == "" {
			t.Fatalf("Attempts = %s, want one in HUMAN_HANDOFF with a cause; Omnigrex reported %q", described(item.Attempts), omnigrexCommentBodies(t, run))
		}
		attempt := item.Attempts[0]
		merge := activationsOf(attempt, "merge")
		if len(merge) != 1 || attempt.Handoff.Activation != merge[0].ID {
			t.Errorf("Handoff %+v, merge activations %+v: want the one merge activation handed off", attempt.Handoff, merge)
		}
	})
}

// merge-conflict-returns-to-implementing-session: mergeable false gives
// conflicted, whose event starts resolve_conflict in the developer Agent
// Participant that implemented the Change Proposal (decision 0082, M7-Q5,
// Q26); it publishes the resolution and re-enters at fix.published, so the
// Reviewer approves the new head and the merge Stage merges it (M7-Q27).
func TestMergeConflictReturnsToImplementingSession(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := mergeRun(t, target)
		scriptProposal(run)
		conflicting := approveWith(run, setMergeability(run, "dirty"))
		scriptResolution(run)
		resolved := approveWith(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)

		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review", "resolve_conflict", "review"}) {
			t.Errorf("admitted Stages = %q, want development, review, resolve_conflict, and review again; Omnigrex reported %q", stages, omnigrexCommentBodies(t, run))
		}
		if *resolved == "" || *resolved == *conflicting {
			t.Errorf("approved heads %q then %q, want the resolution to publish a new head", *conflicting, *resolved)
		}
		wantMergedAt(t, run, *resolved)
		attempt := wantCompleted(t, run, read)
		if outcomes := outcomesOf(attempt, "merge"); !slices.Equal(outcomes, []string{"conflicted", "merged"}) {
			t.Errorf("merge outcomes = %q, want conflicted, then merged", outcomes)
		}
		development, resolution := activationsOf(attempt, "development"), activationsOf(attempt, "resolve_conflict")
		if len(development) != 1 || len(resolution) != 1 {
			t.Fatalf("development activations %+v, resolve_conflict activations %+v, want one each", development, resolution)
		}
		if resolution[0].Trigger != "merge.conflicted" {
			t.Errorf("resolve_conflict trigger = %q, want merge.conflicted", resolution[0].Trigger)
		}
		if resolution[0].Participant == "" || resolution[0].Participant != development[0].Participant {
			t.Errorf("resolve_conflict Participant %q, development Participant %q, want the implementing Participant", resolution[0].Participant, development[0].Participant)
		}
	})
}

// behind-strict-base-is-conflicted: a head behind a base branch that
// requires up-to-date branches gives conflicted, through classic branch
// protection or a ruleset, and the resolution then merges; behind on a base
// without that requirement is mergeable and merges (M7-Q26).
func TestBehindStrictBaseIsConflicted(t *testing.T) {
	t.Parallel()
	for name, require := range map[string]func(run *scenario.Run) error{
		"classic protection": func(run *scenario.Run) error {
			if err := run.GitHub().ProtectBranch("main", fakegithub.RequiredCheck{Context: baseline.CheckName}); err != nil {
				return err
			}
			return run.GitHub().RequireUpToDateBranches("main")
		},
		"ruleset": func(run *scenario.Run) error {
			rule := fakegithub.RulesetRule{Type: "required_status_checks", RulesetID: 41, Required: []fakegithub.RequiredCheck{{Context: baseline.CheckName}}}
			if err := run.GitHub().SetBranchRules("main", rule); err != nil {
				return err
			}
			return run.GitHub().RequireUpToDateBranches("main")
		},
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				run, maintainer, issue, read := mergeRun(t, target)
				if err := require(run); err != nil {
					t.Fatal(err)
				}
				scriptProposal(run)
				behind := approveWith(run, setMergeability(run, "behind"))
				scriptResolution(run)
				resolved := approveWith(run)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				settle(run)

				if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review", "resolve_conflict", "review"}) {
					t.Errorf("admitted Stages = %q, want behind to start resolve_conflict; Omnigrex reported %q", stages, omnigrexCommentBodies(t, run))
				}
				if *resolved == "" || *resolved == *behind {
					t.Errorf("approved heads %q then %q, want the resolution to publish a new head", *behind, *resolved)
				}
				wantMergedAt(t, run, *resolved)
				attempt := wantCompleted(t, run, read)
				if outcomes := outcomesOf(attempt, "merge"); !slices.Equal(outcomes, []string{"conflicted", "merged"}) {
					t.Errorf("merge outcomes = %q, want conflicted, then merged", outcomes)
				}
			})
		})
	}

	t.Run("base without up-to-date branches", func(t *testing.T) {
		onReadableTargets(t, func(t *testing.T, target readableTarget) {
			run, maintainer, issue, read := mergeRun(t, target)
			if err := run.GitHub().ProtectBranch("main", fakegithub.RequiredCheck{Context: baseline.CheckName}); err != nil {
				t.Fatal(err)
			}
			scriptProposal(run)
			approved := approveWith(run, setMergeability(run, "behind"))
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			settle(run)

			wantMergedAt(t, run, *approved)
			attempt := wantCompleted(t, run, read)
			if outcomes := outcomesOf(attempt, "merge"); !slices.Equal(outcomes, []string{"merged"}) {
				t.Errorf("merge outcomes = %q, want merged: behind is no conflict on a base without up-to-date branches", outcomes)
			}
			if stages := admittedStages(run); slices.Contains(stages, "resolve_conflict") {
				t.Errorf("admitted Stages = %q, want no resolve_conflict", stages)
			}
		})
	})
}
