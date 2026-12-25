package configurabletarget_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// What a person can still start on merged work whose Attempt is active, since the
// Workflow has close_on_merge: false (M9 slice U8).

// mergedWorkflow stays open after its merge. A person starts each of its Stages: agents,
// the checks of the Change Proposal, a merge, and the publication of its plan, which an
// approving Review starts, too. The Stage once has one run, after which publish starts in
// its place, one time.
const mergedWorkflow = `version: 1
close_on_merge: false
` + startedByHuman + `stages:
  develop:
    profile: developer
    instructions: Implement the Work Item in one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
  check:
    profile: reviewer
    instructions: Review the Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_action: check
        description: Reviews the Change Proposal.
      - review: changes_requested
    outcomes:
      approved:
        kind: review_approved
      needs_input:
        kind: needs_human_input
  plan:
    profile: planner
    instructions: Write the plan.
    inputs: [work_item]
    triggers:
      - omnigrex_action: plan
        description: Writes the plan.
    outcomes:
      planned:
        kind: plan_published
  ci:
    kind: github_checks
    checks: [{name: ci}]
    deadline: 60m
    triggers:
      - omnigrex_action: ci
        description: Checks the Change Proposal.
      - github_push: change_proposal
    outcomes:
      passed: {}
      failed: {}
  merge:
    kind: github_merge
    method: squash
    deadline: 2h
    triggers:
      - omnigrex_action: merge
        description: Merges the Change Proposal.
    outcomes:
      merged:
        actions:
          - github_comment: The greeting is on the default branch.
      conflicted: {}
  publish:
    kind: repository_publish
    document: plan
    path: docs/plans/{work_item}.md
    message: "Publish the plan of {work_item}"
    triggers:
      - omnigrex_action: publish
        description: Publishes the plan.
      - review: approved
      - omnigrex_event: agent.exhausted
    outcomes:
      published: {}
  once:
    profile: planner
    instructions: Look at it once.
    inputs: [work_item]
    max_activations_per_attempt: 1
    on_limit_exhausted: [{omnigrex_event: agent.exhausted}]
    triggers:
      - omnigrex_action: look
        description: Looks at it once.
    outcomes:
      looked:
        kind: plan_published
`

// noAgent is why nothing that needs an agent starts after the merge.
const noAgent = "the Change Proposal of the Work Item was merged, so no agent works on it again. Further work needs a new Work Item."

// mergedScenario runs play on W-1 with an approved Change Proposal, a plan, and an idle
// Attempt, once bob merged the Change Proposal.
func mergedScenario(t *testing.T, name string, play func(t *testing.T, run *movingRun, pull int)) {
	t.Helper()
	movingScenario(t, name, movingFiles(mergedWorkflow), func(t *testing.T, run *movingRun) {
		pull := run.proposes().Number
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "It greets."))
		run.acts(configurabletarget.ActionDeclared, "check", "")
		run.Script(planner, scriptedagent.FinishWithOutput("planned", "Planned.", "# Plan\n\nGreet."))
		run.acts(configurabletarget.ActionDeclared, "plan", "")
		run.Script(planner, scriptedagent.FinishWithOutput("looked", "Looked.", "# Plan\n\nGreet."))
		run.acts(configurabletarget.ActionDeclared, "look", "")
		run.must(run.GitHub().MergePullRequest(run.bob, pull))
		run.Step()
		run.inState("idle")
		play(t, run, pull)
	})
}

// ran is the outcome of each run of stage, "" while it runs.
func (run *movingRun) ran(stage string) []string {
	run.t.Helper()
	var outcomes []string
	for _, activation := range run.item(1).Attempts[0].Activations {
		if activation.Stage == stage {
			outcomes = append(outcomes, activation.Outcome)
		}
	}
	return outcomes
}

// wantRan runs what stage waits for and checks the outcomes of its runs.
func (run *movingRun) wantRan(stage string, want ...string) {
	run.t.Helper()
	for range 3 {
		run.AdvanceClock(mergePollInterval)
		run.Step()
	}
	if ran := run.ran(stage); !slices.Equal(ran, want) {
		run.t.Errorf("the Stage %s ran with the outcomes %q, want %q", stage, ran, want)
	}
	if state := run.item(1).Attempts[0].State; state != repository.AttemptActive {
		run.t.Errorf("the Attempt is %s, want it active", state)
	}
}

// After bob merged the Change Proposal, Ann still publishes the plan and takes the merge
// in, by a button, a Review, or a command on GitHub, and the actions of the outcomes run.
// An agent and the checks of the Change Proposal do not start, with the merge as the
// reason, and an instruction on GitHub is refused with it, too.
func TestAPersonStillPublishesAndMergesAfterTheMerge(t *testing.T) {
	t.Parallel()
	mergedScenario(t, "still-publishes-and-merges in Omnigrex", func(t *testing.T, run *movingRun, _ int) {
		listed := run.reads()
		for _, action := range listed.Actions {
			if action.Kind != "declared" {
				continue
			}
			works := slices.Contains([]string{"merge", "publish", "look"}, action.Name)
			if action.Admissible != works || action.Merged == works || strings.HasSuffix(action.Reason, " works on it again. Further work needs a new Work Item.") == works {
				t.Errorf("the action %+v, want it possible: %t, or else refused with the merge as the reason", action, works)
			}
		}
		run.wantReviewStarts("after the merge", reviewStart{Stage: "publish"}, reviewStart{Reason: noAgent}, reviewStart{Reason: "no Stage of the Workflow"})
		if !strings.Contains(listed.ReviewUnread, "so no agent would read this") {
			t.Errorf("a Review is read by nobody because %q, want the merge", listed.ReviewUnread)
		}

		run.wantAccepted("merge", run.clicks(actingAnn, run.sees("merge"), ""), actingAnn)
		run.wantRan("merge", "merged")
		run.wantAccepted("publish", run.clicks(actingAnn, run.sees("publish"), ""), actingAnn)
		run.wantRan("publish", "published")
		run.submits("approved")
		run.wantRan("publish", "published", "published")
		run.submits("changes_requested")
		run.wantRan("check", baseline.OutcomeApproved)
	})
	mergedScenario(t, "still-publishes-and-merges on GitHub", func(t *testing.T, run *movingRun, pull int) {
		issue := run.OpenIssue(run.bob, "Add a greeting", "On GitHub, too.")
		run.must(run.core.LinkIssue(t.Context(), ann, "W-1", issue))
		run.Step()
		told := func(text string) int {
			count := 0
			for _, comment := range run.commentsOn(issue) {
				if strings.Contains(comment.Body, text) {
					count++
				}
			}
			return count
		}
		run.Comment(run.bob, pull, "/omnigrex merge")
		run.Step()
		run.wantRan("merge", "merged")
		if told("The greeting is on the default branch.") != 1 {
			t.Error("the action of the outcome merged did not run")
		}
		run.Comment(run.bob, issue, "/omnigrex publish")
		run.Step()
		run.wantRan("publish", "published")
		run.Comment(run.bob, issue, "/omnigrex check")
		run.Comment(run.bob, issue, "/omnigrex ci")
		run.Comment(run.bob, issue, "/omnigrex steer\nKeep it short.")
		run.Step()
		run.wantRan("check", baseline.OutcomeApproved)
		run.wantRan("ci")
		if reasons := told("was merged, so no Stage works on it again"); reasons != 2 {
			t.Errorf("%d comments on the Issue give the merge as the reason, want one each for check and ci, and none for merge and publish", reasons)
		}
		if told("Not queued: the Change Proposal of the Work Item was merged, so no agent would read this.") != 1 {
			t.Error("the instruction is not refused with the merge as the reason")
		}
		for _, file := range []string{"one.md", "two.md"} {
			run.PushBranch(run.bob, changeProposalBranch, map[string]string{file: "Greetings from bob.\n"})
			run.Step()
		}
		run.wantRan("ci")
		if reasons := told("was merged, so no Stage works on it again"); reasons != 3 {
			t.Errorf("%d comments on the Issue give the merge as the reason after two pushes, want one more", reasons)
		}
	})
}

// A Stage that asked a question never ends after the merge, so the page does not promise
// that what waits for it starts.
func TestNothingStartsBehindAQuestionAfterTheMerge(t *testing.T) {
	t.Parallel()
	movingScenario(t, "nothing-starts-behind-a-question", movingFiles(mergedWorkflow), func(t *testing.T, run *movingRun) {
		pull := run.proposes().Number
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeNeedsInput, "Which language?"))
		run.acts(configurabletarget.ActionDeclared, "check", "")
		run.must(run.GitHub().MergePullRequest(run.bob, pull))
		run.Step()
		run.inState("waiting_for_input")
		const behind = "the Stage `publish` would wait for the Stage `check`, which waits for an answer, and after the merge no answer continues it."
		listed := run.reads()
		if index := slices.IndexFunc(listed.Actions, func(action listedAction) bool { return action.Name == "publish" }); listed.Actions[index].Note != behind {
			t.Errorf("the note of publish = %q, want %q", listed.Actions[index].Note, behind)
		}
		run.wantReviewStarts("behind a question", reviewStart{Stage: "publish", Note: behind}, reviewStart{Reason: noAgent}, reviewStart{Reason: "no Stage of the Workflow"})
	})
}

// When a Stage used up its runs, the one that starts in its place decides whether a person
// can still start it after the merge.
func TestTheStageThatWouldStartDecidesAfterTheMerge(t *testing.T) {
	t.Parallel()
	mergedScenario(t, "the-stage-that-would-start-decides", func(t *testing.T, run *movingRun, _ int) {
		run.wantAccepted("look", run.clicks(actingAnn, run.sees("look"), ""), actingAnn)
		run.wantRan("publish", "published")
		run.wantRan("once", "looked")
		if look := run.reads().Actions; !slices.ContainsFunc(look, func(action listedAction) bool { return action.Name == "look" && !action.Admissible && action.Merged }) {
			t.Errorf("the API lists %+v, want look refused with the merge as the reason, since nothing starts in its place a second time", look)
		}
	})
}
