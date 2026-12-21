package configurabletarget_test

// M7 slice S7, fix round 1: a repository_publish Stage builds on, waits
// for, and merges only what its own activations pushed (M7-Q54); it waits
// while GitHub has not yet reported the head it pushed; an out-of-date
// Side Pull Request recovers through a new one; it publishes the nearest
// Pinned plan with {source_issue} (M7-Q43); it refuses a Pull Request it
// did not open on its branch and a retargeted Side Pull Request. An
// evaluated Stage that a command without a revision starts on the Change
// Proposal evaluates the live head, and a github_merge Stage that an Issue
// command starts merges the approved head (M7-Q25).

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// recoveryAdvice is what a handoff of a Side Pull Request the Stage cannot
// build on or merge tells the human to do.
const recoveryAdvice = "Close the Side Pull Request and resume"

// s7ResumableMilestone is the milestone Workflow whose /omnigrex replan
// also starts a new Attempt from Human Handoff.
func s7ResumableMilestone(merge string) string {
	planning := strings.Replace(s7Planning, "      - github_command: replan\n", "      - github_command: replan\n        reactivates: [human_handoff]\n", 1)
	return planning + publishDefinition("plan", merge) + s7Dispatch
}

// latestHandoff checks that the Work Item's latest Attempt, its attempts-th,
// handed off with cause on a publish activation, with a detail that
// contains detail, and returns it.
func latestHandoff(t *testing.T, run *scenario.Run, read workItemReader, attempts int, cause repository.HandoffCause, detail string) repository.Attempt {
	t.Helper()
	item := mustRead(t, read)
	if len(item.Attempts) != attempts {
		t.Fatalf("Attempts = %s, want %d; Omnigrex reported %q", described(item.Attempts), attempts, omnigrexCommentBodies(t, run))
	}
	attempt := item.Attempts[attempts-1]
	if attempt.State != repository.AttemptHumanHandoff || attempt.Handoff == nil || attempt.Handoff.Cause != cause {
		t.Fatalf("Attempt %d = %s, Handoff %+v, want a Human Handoff with cause %s; Omnigrex reported %q",
			attempts, described(item.Attempts), attempt.Handoff, cause, omnigrexCommentBodies(t, run))
	}
	publish := activationsOf(attempt, publishStage)
	if len(publish) == 0 || attempt.Handoff.Activation != publish[len(publish)-1].ID {
		t.Errorf("Handoff %+v, %s activations %+v: want the publish activation handed off", attempt.Handoff, publishStage, publish)
	}
	if !strings.Contains(attempt.Handoff.Detail, detail) {
		t.Errorf("Handoff detail %q, want it to contain %q", attempt.Handoff.Detail, detail)
	}
	return attempt
}

// resume adds omnigrex:run to the Issue #1, removing it first when it is
// still there, and runs to quiescence.
func resume(run *scenario.Run, maintainer fakegithub.User) {
	if slices.Contains(issueLabelsOf(run), legacyStartLabel) {
		run.RemoveLabel(maintainer, workItem, legacyStartLabel)
		run.Step()
	}
	run.AddLabel(maintainer, workItem, legacyStartLabel)
	run.Step()
	settle(run)
}

// passChecks reports the required check ci passed on head and polls.
func passChecks(run *scenario.Run, head string) {
	run.SetCheckRun(head, baseline.CheckName, "completed", "success")
	run.AdvanceClock(publishWait)
	run.Step()
	settle(run)
}

// wantMainLacks checks that the default branch holds no file at path.
func wantMainLacks(t *testing.T, run *scenario.Run, path string) {
	t.Helper()
	client, token := developerClient(t, run)
	if content, err := client.FetchRepositoryFile(t.Context(), token, scenario.Owner, scenario.Repository, path, run.GitHub().DefaultBranchHead()); err == nil {
		t.Errorf("main holds %s = %q, which Omnigrex never pushed: want no merge of a foreign commit", path, content)
	}
}

// sidePushes are the Developer App's pushes onto sideBranch, in order.
func sidePushes(run *scenario.Run) []string {
	var heads []string
	for _, push := range pushesOf(run, sideBranch) {
		if push.Actor == developerBot {
			heads = append(heads, push.Details["after"])
		}
	}
	return heads
}

// A human pushes onto the Side Pull Request while the Stage waits to merge
// it, so the Stage hands off. A resume of the Stage neither builds on nor
// merges that foreign commit: it hands off again and tells the human to
// close the Side Pull Request and resume, which then publishes the plan
// through a new Side Pull Request from the default branch (M7-Q54).
func TestResumedPublishNeverMergesAForeignCommit(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7Milestone(withMerge), milestonePlanOne)
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		side, _ := publishAndWait(t, run, maintainer)
		pushed := sidePushes(run)
		foreign := run.PushBranch(maintainer, sideBranch, map[string]string{"docs/unreviewed.md": "Unreviewed human text.\n"})
		passChecks(run, foreign)
		latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, recoveryAdvice)

		resume(run, maintainer)
		passChecks(run, foreign)
		latestHandoff(t, run, read, 2, repository.HandoffPublishRefused, recoveryAdvice)
		if merges := sideMerges(run, side.Number); len(merges) != 0 {
			t.Errorf("merge calls = %+v, want none of a head that carries a foreign commit", merges)
		}
		wantMainLacks(t, run, "docs/unreviewed.md")
		if pushes := sidePushes(run); !slices.Equal(pushes, pushed) {
			t.Errorf("the Developer App's pushes onto %s = %q, want only its first %q", sideBranch, pushes, pushed)
		}

		run.ClosePullRequest(maintainer, side.Number)
		run.Step()
		settle(run)
		resume(run, maintainer)
		fresh := wantSidePulls(t, run, 2)[1]
		head := pushedHead(t, run)
		if fresh.HeadSHA != head {
			t.Fatalf("new Side Pull Request %+v, want it at the pushed head %s", fresh, head)
		}
		passChecks(run, head)
		if merges := sideMerges(run, fresh.Number); len(merges) != 1 || merges[0].Details["sha"] != head {
			t.Errorf("merge calls of the new Side Pull Request = %+v, want one of %s", merges, head)
		}
		wantPublishedFile(t, run, "main", run.GitHub().DefaultBranchHead(), milestonePlanOne)
		wantMainLacks(t, run, "docs/unreviewed.md")
		item := mustRead(t, read)
		if latest := item.Attempts[len(item.Attempts)-1]; !slices.Contains(outcomesOf(latest, publishStage), "published") {
			t.Errorf("Attempts = %s, want the last to publish", described(item.Attempts))
		}
	})
}

// A later revision is never added on top of a foreign commit on the Side
// Pull Request: the Stage hands off instead of pushing (M7-Q54).
func TestRepublishNeverBuildsOnAForeignCommit(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7ResumableMilestone(withMerge), milestonePlanOne)
		side, _ := publishAndWait(t, run, maintainer)
		pushed := sidePushes(run)
		foreign := run.PushBranch(maintainer, sideBranch, map[string]string{"docs/unreviewed.md": "Unreviewed human text.\n"})
		passChecks(run, foreign)
		latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, recoveryAdvice)

		advanceDefaultBranch(run, maintainer, "redesign-two")
		run.Script(planner, planned(milestonePlanTwo))
		omnigrexCommand(run, maintainer, workItem, "replan")
		publishCommand(run, maintainer)
		passChecks(run, foreign)
		latestHandoff(t, run, read, 2, repository.HandoffPublishRefused, recoveryAdvice)
		if pushes := sidePushes(run); !slices.Equal(pushes, pushed) {
			t.Errorf("the Developer App's pushes onto %s = %q, want only %q: nothing on top of the foreign commit", sideBranch, pushes, pushed)
		}
		if merges := sideMerges(run, side.Number); len(merges) != 0 {
			t.Errorf("merge calls = %+v, want none", merges)
		}
		wantMainLacks(t, run, "docs/unreviewed.md")
	})
}

// A push onto the open Side Pull Request that races the Stage's write
// lands between the creation of P2's commit and the branch update: GitHub
// refuses the update as not a fast forward, and the branch is at a head no
// activation recorded, so the Stage hands off rather than build on it, and
// never forces (M7-Q54).
func TestPublishHandsOffAWriteThatAPushRaced(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7ResumableMilestone(""), milestonePlanOne)
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		publishCommand(run, maintainer)
		side := wantSidePulls(t, run, 1)[0]
		pushed := sidePushes(run)

		advanceDefaultBranch(run, maintainer, "redesign-two")
		run.Script(planner, planned(milestonePlanTwo))
		omnigrexCommand(run, maintainer, workItem, "replan")
		path := "/repos/" + scenario.Owner + "/" + scenario.Repository + "/git/refs/heads/" + sideBranch
		run.GitHub().BeforeCall(http.MethodPatch, path, func() {
			run.PushBranch(maintainer, sideBranch, map[string]string{"docs/unreviewed.md": "Unreviewed human text.\n"})
		})
		publishCommand(run, maintainer)
		run.AdvanceClock(publishWait)
		run.Step()
		settle(run)
		latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, "Someone pushed onto the branch")
		if pushes := sidePushes(run); !slices.Equal(pushes, pushed) {
			t.Errorf("the Developer App's pushes onto %s = %q, want only %q", sideBranch, pushes, pushed)
		}
		if pulls := wantSidePulls(t, run, 1); pulls[0].Number != side.Number {
			t.Errorf("Side Pull Requests = %+v, want only #%d", pulls, side.Number)
		}
		wantNeverForced(t, run)
		wantMainLacks(t, run, "docs/unreviewed.md")
	})
}

// GitHub reports the head of a Pull Request after a push with a delay. A
// commit the Stage adds to its open Side Pull Request, which GitHub still
// reports at the head before it, is waited for, then merged (M7-Q54).
func TestPublishWaitsForGitHubToReportThePushedHead(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7ResumableMilestone(withMerge), milestonePlanOne)
		side, first := publishAndWait(t, run, maintainer)
		run.SetCheckRun(first, baseline.CheckName, "completed", "failure")
		run.AdvanceClock(publishWait)
		run.Step()
		settle(run)
		latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, "")

		advanceDefaultBranch(run, maintainer, "redesign-two")
		run.Script(planner, planned(milestonePlanTwo))
		omnigrexCommand(run, maintainer, workItem, "replan")
		if err := run.GitHub().LagPullRequestHead(side.Number, 1); err != nil {
			t.Fatal(err)
		}
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		publishCommand(run, maintainer)
		second := pushedHead(t, run)
		if second == first {
			t.Fatalf("pushed head = %s, want a commit with P2 on top of %s", second, first)
		}
		item := mustRead(t, read)
		if latest := item.Attempts[len(item.Attempts)-1]; latest.State != repository.AttemptActive {
			t.Fatalf("Attempts = %s, want the latest waiting to merge; Omnigrex reported %q", described(item.Attempts), omnigrexCommentBodies(t, run))
		}
		passChecks(run, second)
		if merges := sideMerges(run, side.Number); len(merges) != 1 || merges[0].Details["sha"] != second {
			t.Errorf("merge calls = %+v, want one of %s", merges, second)
		}
		wantPublishedFile(t, run, "main", run.GitHub().DefaultBranchHead(), milestonePlanTwo)
	})
}

// A Side Pull Request behind a default branch that requires up-to-date
// branches cannot merge: the Stage hands off and says to close it and
// resume, which publishes the plan through a new Side Pull Request from the
// default branch's head (M7-Q54).
func TestAnOutOfDateSidePullRequestRecoversThroughANewOne(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7Milestone(withMerge), milestonePlanOne)
		run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
		if err := run.GitHub().RequireUpToDateBranches("main"); err != nil {
			t.Fatal(err)
		}
		side, head := publishAndWait(t, run, maintainer)
		advanceDefaultBranch(run, maintainer, "moved-on")
		if err := run.GitHub().SetMergeability(side.Number, "behind"); err != nil {
			t.Fatal(err)
		}
		passChecks(run, head)
		latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, recoveryAdvice)

		run.ClosePullRequest(maintainer, side.Number)
		run.Step()
		settle(run)
		resume(run, maintainer)
		fresh := wantSidePulls(t, run, 2)[1]
		passChecks(run, fresh.HeadSHA)
		if merges := sideMerges(run, fresh.Number); len(merges) != 1 || merges[0].Details["sha"] != fresh.HeadSHA {
			t.Errorf("merge calls of the new Side Pull Request = %+v, want one of %s", merges, fresh.HeadSHA)
		}
		wantPublishedFile(t, run, "main", run.GitHub().DefaultBranchHead(), milestonePlanOne)
	})
}

// A Pull Request that someone else opened from the Stage's branch is not
// its Side Pull Request: the Stage hands off and writes nothing (M7-Q54).
func TestPublishRefusesAPullRequestItDidNotOpenOnItsBranch(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7Milestone(withMerge), milestonePlanOne)
		human := run.PushBranch(maintainer, sideBranch, map[string]string{"docs/unreviewed.md": "Unreviewed human text.\n"})
		number, err := run.GitHub().OpenPullRequest(maintainer, sideBranch, "main", "A human's notes", "Notes.")
		if err != nil {
			t.Fatal(err)
		}
		run.Step()
		settle(run)
		publishCommand(run, maintainer)
		latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, "not its Side Pull Request")
		if pushes := sidePushes(run); len(pushes) != 0 {
			t.Errorf("the Developer App's pushes onto %s = %q, want none", sideBranch, pushes)
		}
		if kept, _ := run.GitHub().Branch(sideBranch); kept != human {
			t.Errorf("branch %s = %s, want the human's %s kept", sideBranch, kept, human)
		}
		if merges := sideMerges(run, number); len(merges) != 0 {
			t.Errorf("merge calls = %+v, want none", merges)
		}
	})
}

// A Side Pull Request that someone retargets before the merge hands off:
// the Stage merges only into the default branch (M7-Q54).
func TestPublishHandsOffWhenTheSidePullRequestIsRetargeted(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, read := s7Run(t, target, s7Milestone(withMerge), milestonePlanOne)
		side, head := publishAndWait(t, run, maintainer)
		run.PushBranch(maintainer, "release", map[string]string{"RELEASE.md": "Release notes.\n"})
		run.RetargetPullRequest(maintainer, side.Number, "release")
		run.Step()
		passChecks(run, head)
		latestHandoff(t, run, read, 1, repository.HandoffPublishRefused, "retargeted")
		if merges := sideMerges(run, side.Number); len(merges) != 0 {
			t.Errorf("merge calls = %+v, want none into another branch", merges)
		}
	})
}

// s7PinTask is a task Workflow that the slice starts: it plans its own
// plan, then publishes its nearest Pinned plan, the slice's, under the
// slice's Issue number with {source_issue} (M7-Q43).
const s7PinTask = `version: 1
started_by:
  - workflow: slice
    max_per_source: 5
stages:
  planning:
    profile: task-planner
    instructions: Plan the task.
    inputs: [issue]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      planned:
        kind: plan_published
        actions:
          - omnigrex_event: plan.ready
  publish_pin:
    kind: repository_publish
    document: pinned_plan
    path: docs/plans/{source_issue}/task-{issue}.md
    message: "Publish the plan of #{source_issue} for #{issue}"
    triggers:
      - omnigrex_event: plan.ready
    outcomes:
      published:
        ends_attempt: true
`

// A task with a plan of its own that pins the slice's plan and, farther,
// the milestone's publishes its nearest Pinned plan, the slice's, to the
// path its {source_issue} names, the slice's Issue (M7-Q43).
func TestPublishOfThePinnedPlanWritesTheNearestPinUnderTheSourceIssue(t *testing.T) {
	t.Parallel()
	const taskPlanner = "task-planner"
	const taskPlanOne = "## Task\n\nTask plan one: split the greeting file.\n"
	onTargets(t, func(t *testing.T, target newTarget) {
		files := s6Files()
		files[".omnigrex/team/task-planner.md"] = strings.Replace(plannerProfile, "name: "+planner+"\n", "name: "+taskPlanner+"\n", 1)
		files[".omnigrex/workflows/task.yaml"] = s7PinTask
		run, maintainer, source := m7Run(t, target, files)
		startMilestonePlanned(t, run, maintainer, source)

		advanceDefaultBranch(run, maintainer, "slice")
		run.Script(dispatcher, createWorkItem("S1", "slice", "S1: The greeting", "Write the greeting file."), scriptedagent.Finish("dispatched", dispatchedSum))
		run.Script(slicePlanner, planned(slicePlanOne))
		omnigrexCommand(run, maintainer, source, "dispatch")
		slice := createdNumber(t, run, "S1: The greeting")

		run.Script(sliceDispatcher, createWorkItem("T1", "task", "T1: The greeting task", "Split the greeting file."), scriptedagent.Finish("dispatched", dispatchedSum))
		run.Script(taskPlanner, planned(taskPlanOne))
		omnigrexCommand(run, maintainer, slice, "dispatch")
		task := createdNumber(t, run, "T1: The greeting task")

		var pulls []fakegithub.ProjectedPullRequest
		for _, pull := range run.GitHub().Projection().PullRequests {
			if pull.Author == developerBot {
				pulls = append(pulls, pull)
			}
		}
		if len(pulls) != 1 {
			t.Fatalf("Pull Requests of the Developer App = %+v, want the task's one Side Pull Request; Omnigrex reported %q", pulls, omnigrexCommentBodies(t, run))
		}
		path := fmt.Sprintf("docs/plans/%d/task-%d.md", slice, task)
		if got := fileAt(t, run, pulls[0].HeadSHA, path); got != slicePlanOne {
			t.Errorf("%s = %q, want the nearest Pinned plan, the slice's %q", path, got, slicePlanOne)
		}
		wantCommitMessage(t, run, pulls[0].HeadSHA, regexp.MustCompile("^"+regexp.QuoteMeta(fmt.Sprintf("Publish the plan of #%d for #%d", slice, task))+"$"))
	})
}

// commandStartedChecks is v4Workflow whose CI gate a command on the Change
// Proposal starts, rather than the published Change Proposal.
func commandStartedChecks(t *testing.T) string {
	t.Helper()
	workflow := v4Replace(t, v4Workflow, `        actions:
          - omnigrex_event: proposal.published
`, "")
	return v4Replace(t, workflow, `      - omnigrex_event: proposal.published
      - omnigrex_event: fix.published
`, `      - omnigrex_event: fix.published
      - github_command: checks
        on: change_proposal
`)
}

// A github_checks Stage on the Change Proposal that a command, which
// carries no revision, starts in an active Attempt evaluates the live head
// and still decides when that head moves while it polls (M7-Q25, Q66).
func TestACommandStartedChecksStageDecidesAfterTheHeadMoves(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(commandStartedChecks(t)))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		old := proposalHead(t, run)
		run.Comment(maintainer, pullRequest, "/omnigrex checks")
		run.Step()
		run.SetCheckRun(old, baseline.CheckName, "in_progress", "")
		run.AdvanceClock(baseline.CIPollInterval)
		run.Step()
		moved := run.PushBranch(maintainer, branch, map[string]string{"greeting.txt": "Hello, and welcome!\n"})
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "The greeting matches the Issue."))
		for range 3 {
			run.AdvanceClock(baseline.CIPollInterval)
			run.Step()
		}
		run.SetCheckRun(moved, baseline.CheckName, "completed", "success")
		for range 3 {
			run.AdvanceClock(baseline.CIPollInterval)
			run.Step()
		}
		item := mustRead(t, read)
		last := item.Attempts[len(item.Attempts)-1]
		if outcomes := outcomesOf(last, "ci"); len(outcomes) != 1 || outcomes[0] != "passed" {
			t.Errorf("ci outcomes = %q in %s, want passed on the moved head", outcomes, described(item.Attempts))
		}
	})
}

// A github_merge Stage that an Issue command starts in an active Attempt,
// with no revision, merges the head the Reviewer approved (M7-Q25, Q26).
func TestAnIssueCommandStartsAMergeOfTheApprovedHead(t *testing.T) {
	t.Parallel()
	workflow := strings.Replace(mergeWorkflow, `        kind: review_approved
        actions:
          - omnigrex_event: review.approved
`, `        kind: review_approved
`, 1)
	workflow = strings.Replace(workflow, `    triggers:
      - omnigrex_event: review.approved
`, `    triggers:
      - github_command: merge
`, 1)
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, workflowFile(workflow))
		scriptProposal(run)
		approved := approveWith(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		if merged := merges(run); len(merged) != 0 {
			t.Fatalf("merge calls before the command = %+v, want none", merged)
		}
		omnigrexCommand(run, maintainer, issue, "merge")
		wantMergedAt(t, run, *approved)
		attempt := wantCompleted(t, run, read)
		if outcomes := outcomesOf(attempt, "merge"); !slices.Equal(outcomes, []string{"merged"}) {
			t.Errorf("merge outcomes = %q, want one merged", outcomes)
		}
	})
}

// A command on the Change Proposal that starts its github_checks Stage in
// an active Attempt and is read after the Change Proposal closed hands off
// with CHANGE_PROPOSAL_CHANGED rather than evaluate forever (M7-Q25, Q66).
func TestACommandStartedChecksStageOnAClosedChangeProposalHandsOff(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, read := readableRun(t, target, v3Files(commandStartedChecks(t)))
		scriptProposal(run)
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		settle(run)
		run.Comment(maintainer, pullRequest, "/omnigrex checks")
		run.ClosePullRequest(maintainer, pullRequest)
		run.Step()
		settle(run)
		item := mustRead(t, read)
		last := item.Attempts[len(item.Attempts)-1]
		if last.State != repository.AttemptHumanHandoff || last.Handoff == nil || last.Handoff.Cause != repository.HandoffChangeProposalChanged {
			t.Errorf("Attempts = %s, Handoff %+v, want a Human Handoff with cause CHANGE_PROPOSAL_CHANGED", described(item.Attempts), last.Handoff)
		}
	})
}
