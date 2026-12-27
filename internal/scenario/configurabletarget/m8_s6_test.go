package configurabletarget_test

// M8 slice S6 "Lifecycle" (M8 plan section 2.6; design record UI-Q28, Q29,
// Q30, Q38, Q50, Q55; decision 0110). The scenarios run on every target
// (memory, and postgres in the integration tier, through the targets of the
// M8 S2 scenarios). They are written from the plan and the record before the
// implementation.
//
// Expected behaviour of the targets:
//
//   - A Work Item may exist without a Workflow: it is "not started", runs
//     nothing, and waits for a person (UI-Q29).
//   - A person starts a Workflow through the core or, on GitHub, with its
//     binding label, whenever no Attempt is active: before the first one, after
//     COMPLETED, in Human Handoff, and on a dormant Work Item (UI-Q28). An Idle
//     Attempt is active. The conversation, the plans, and an open Change
//     Proposal carry over, and each Workflow has its own Participants (decision
//     0082). Omnigrex removes the binding label of the earlier Workflow.
//   - started_by: human replaces github_label there, without an alias, and
//     admits both ways (UI-Q38).
//   - Omnigrex closes the Work Item when its Change Proposal is merged, by a
//     merge Stage or by a person, after the merge outcome was recorded and its
//     actions ran. An Attempt that is still active is cancelled. The top-level
//     member close_on_merge: false turns that off (UI-Q30).
//   - A Pull Request says Closes #N only when the Work Item has a Linked Issue
//     and its Workflow closes after a merge (UI-Q50).
//   - A Work Item whose Change Proposal was merged starts no further Workflow,
//     whether it was closed or not (UI-Q55).
//
// People act in Omnigrex through configurabletarget.Operations.

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// The Workflows of the scenarios' repository.
const (
	planningFlow    = "planning"
	developmentFlow = "development"
	reworkFlow      = "rework"
	releaseFlow     = "release"
	deliveryFlow    = "delivery"
	lingeringFlow   = "lingering"
	keptFlow        = "kept"
	handmergedFlow  = "handmerged"
)

// bindingLabelOf is the label that binds an Issue to workflow.
func bindingLabelOf(workflow string) string { return "omnigrex:workflow:" + workflow }

// startedByHuman is the started_by member that admits a person (UI-Q38).
const startedByHuman = "started_by:\n  - human\n"

// planningDefinition plans the Work Item. Its Attempt ends with the plan, is
// idle after a draft, or stops in Human Handoff.
const planningDefinition = `version: 1
` + startedByHuman + `stages:
  plan:
    profile: planner
    instructions: Write the plan.
    inputs: [work_item]
    max_activations_per_attempt: 5
    triggers:
      - omnigrex_event: workflow.started
      - omnigrex_action: replan
        description: Write the plan once more.
    outcomes:
      planned:
        kind: plan_published
        ends_attempt: true
      drafted:
        kind: plan_published
      blocked:
        kind: blocked
`

// developmentDefinition is one Developer Stage named stage, whose Change
// Proposal ends the Attempt, or leaves it idle with the outcome opened.
func developmentDefinition(members, stage string) string {
	return "version: 1\n" + startedByHuman + members + `stages:
  ` + stage + `:
    profile: developer
    instructions: Implement the Work Item in one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
      opened:
        kind: change_proposal_published
`
}

// mergedEvent is the event that a merged outcome emits, which starts nothing.
const mergedEvent = "greeting.merged"

// mergingDefinition publishes a Change Proposal, whose approval by the Reviewer
// starts a github_merge Stage. Its merged outcome has merged as its members.
func mergingDefinition(members, merged string) string {
	return "version: 1\n" + startedByHuman + members + `stages:
  develop:
    profile: developer
    instructions: Implement the Work Item in one Change Proposal.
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
    instructions: Review the Change Proposal.
    inputs: [work_item, change_proposal]
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      approved:
        kind: review_approved
        actions:
          - omnigrex_event: review.approved
  merge:
    kind: github_merge
    method: squash
    deadline: 2h
    triggers:
      - omnigrex_event: review.approved
    outcomes:
      conflicted:
        ends_attempt: true
      merged:
` + merged
}

// The members of a merged outcome: its actions, and that it ends the Attempt.
const (
	mergedActions = "        actions:\n          - github_comment: " + mergedComment + "\n          - omnigrex_event: " + mergedEvent + "\n"
	mergedEnds    = "        ends_attempt: true\n"
	// staysOpen turns off closing after a merge (UI-Q30).
	staysOpen = "close_on_merge: false\n"
)

// loadable is workflow as the Definition language reads it today. While it does
// not know close_on_merge or started_by: human, the member is left out, or is
// the former github_label, so that a scenario fails for its own behaviour
// instead of a Workflow that never starts. TestHumanReplacesGithubLabel alone
// requires the new started_by.
func loadable(t *testing.T, workflow string) string {
	t.Helper()
	for _, former := range [][2]string{{"", ""}, {staysOpen, ""}, {"  - human\n", "  - github_label\n"}} {
		if former[0] != "" {
			workflow = strings.Replace(workflow, former[0], former[1], 1)
		}
		if _, err := definition.Parse(".omnigrex/workflows/x.yaml", []byte(workflow)); err == nil {
			return workflow
		}
	}
	_, err := definition.Parse(".omnigrex/workflows/x.yaml", []byte(workflow))
	t.Fatalf("the Workflow Definition does not load: %v\n%s", err, workflow)
	return ""
}

// lifecycleFiles are the Workflows of the scenarios' repository. A person
// starts every one of them but release, which only planning starts.
func lifecycleFiles(t *testing.T, mergedOutcome string) map[string]string {
	t.Helper()
	files := map[string]string{}
	for name, content := range map[string]string{
		planningFlow:    planningDefinition,
		developmentFlow: developmentDefinition("", "develop"),
		reworkFlow:      developmentDefinition("", "rework"),
		releaseFlow:     strings.Replace(developmentDefinition("", "release"), "  - human\n", "  - workflow: planning\n    max_per_source: 5\n", 1),
		deliveryFlow:    mergingDefinition("", mergedEnds+mergedOutcome),
		lingeringFlow:   mergingDefinition("", mergedOutcome),
		keptFlow:        mergingDefinition(staysOpen, mergedEnds+mergedOutcome),
		handmergedFlow:  developmentDefinition(staysOpen, "develop"),
	} {
		files[".omnigrex/workflows/"+name+".yaml"] = loadable(t, content)
	}
	return files
}

// lifecycleRun is a mirrorRun whose people start Workflows.
type lifecycleRun struct{ *mirrorRun }

// lifecycleScenario runs play as the scenario name on every target. The merged
// outcomes comment on the Linked Issue, when linked says that there is one, and
// emit mergedEvent.
func lifecycleScenario(t *testing.T, name string, linked bool, play func(t *testing.T, run *lifecycleRun)) {
	t.Helper()
	merged := mergedActions
	if !linked {
		merged = strings.Replace(merged, "          - github_comment: "+mergedComment+"\n", "", 1)
	}
	mirrorScenario(t, name, lifecycleFiles(t, merged), "", func(t *testing.T, run *mirrorRun) { play(t, &lifecycleRun{run}) })
}

// create creates W-1 of Ann's, on which nobody started a Workflow, and, when
// linked, links it to an Issue, whose number it returns, or 0.
func (run *lifecycleRun) create(linked bool) int {
	run.t.Helper()
	code := repository.CodeRepository{ID: 9123, Owner: scenario.Owner, Name: scenario.Repository}
	reference, err := run.core.CreateWorkItem(run.t.Context(), ann, code, unlinkedTitle, unlinkedDescription, run.clock())
	if run.must(err); reference != "W-1" {
		run.t.Fatalf("the Work Item is %s, want W-1", reference)
	}
	number := 0
	if linked {
		number = run.openIssueAfter(run.GitHub(), 1, unlinkedTitle, unlinkedDescription)
		run.must(run.core.LinkIssue(run.t.Context(), ann, "W-1", number))
	}
	run.settled()
	if stored := run.item(1); int(stored.Issue.Number) != number {
		run.t.Fatalf("the Linked Issue of W-1 is #%d, want #%d", stored.Issue.Number, number)
	}
	return number
}

// settled runs to quiescence, past every retry.
func (run *lifecycleRun) settled() {
	run.t.Helper()
	run.Step()
	settle(run.Run)
}

// linkedIssue is the number of the Issue that opened opens after another one.
const linkedIssue = 2

// opened opens an Issue, binds it to workflow, and returns its number.
func (run *lifecycleRun) opened(workflow string) int {
	run.t.Helper()
	number := run.openIssueAfter(run.GitHub(), 1, unlinkedTitle, unlinkedDescription)
	if number != linkedIssue {
		run.t.Fatalf("the Issue is #%d, want #%d", number, linkedIssue)
	}
	run.bind(run.GitHub(), number, bindingLabelOf(workflow))
	settle(run.Run)
	return number
}

// offered is the action that starts workflow, as the query of the actions of
// W-1 returns it now, and whether it does.
func (run *lifecycleRun) offered(workflow string) (configurabletarget.AvailableAction, bool) {
	run.t.Helper()
	actions, err := run.core.Available(run.t.Context(), "W-1")
	if err != nil {
		run.t.Errorf("read the actions of W-1: %v", err)
	}
	index := slices.IndexFunc(actions, func(action configurabletarget.AvailableAction) bool {
		return action.Kind == configurabletarget.ActionStart && action.Name == workflow
	})
	if index < 0 {
		return configurabletarget.AvailableAction{}, false
	}
	return actions[index], true
}

// starting is what starts workflow by person, under the key of the query, or
// under one of its own when the query does not return it.
func (run *lifecycleRun) starting(workflow string, by configurabletarget.Person) configurabletarget.HumanAction {
	run.t.Helper()
	offer, _ := run.offered(workflow)
	if offer.Key == "" {
		offer.Key = uuid.NewString()
	}
	return configurabletarget.HumanAction{Kind: configurabletarget.ActionStart, Name: workflow, By: by, Key: offer.Key}
}

// start starts workflow on W-1 through the core as person, which the query
// must offer, and runs to quiescence. It stops the test when that is refused.
func (run *lifecycleRun) start(workflow string, by configurabletarget.Person) configurabletarget.HumanAction {
	run.t.Helper()
	if offer, found := run.offered(workflow); !found || !offer.Admissible || offer.Reason != "" || offer.Key == "" {
		run.t.Errorf("the query of the actions of W-1 returns %+v for starting %s, want it admissible and with a key (UI-Q10, Q28)", offer, workflow)
	}
	action := run.starting(workflow, by)
	result, err := run.core.Act(run.t.Context(), "W-1", action)
	if run.must(err); result != (configurabletarget.ActionResult{Accepted: true, By: by}) {
		run.t.Fatalf("starting %s by %s = %+v, want it accepted (UI-Q28)", workflow, by.Name, result)
	}
	run.settled()
	return action
}

// state is what a refused start must leave as it is.
func (run *lifecycleRun) state() string {
	run.t.Helper()
	item := run.item(1)
	return fmt.Sprintf("Workflow %q, closed %t, dormant %t, Attempts %s, human actions %q, admitted Stages %q",
		item.Workflow, item.Closed, item.Dormant, described(item.Attempts), run.actions(), admittedStages(run.Run))
}

// wantRefused checks that starting workflow through the core is refused with
// the query's reason, which matches reason, and changes nothing.
func (run *lifecycleRun) wantRefused(workflow string, reason *regexp.Regexp) {
	run.t.Helper()
	before := run.state()
	offer, found := run.offered(workflow)
	if !found || offer.Admissible || offer.Reason == "" {
		run.t.Errorf("the query of the actions of W-1 returns %+v for starting %s, want it inadmissible with the reason (UI-Q12)", offer, workflow)
	}
	result, err := run.core.Act(run.t.Context(), "W-1", run.starting(workflow, ann))
	if err != nil {
		run.t.Errorf("starting %s failed, want it refused: %v", workflow, err)
	}
	if result.Accepted || result.Reason != offer.Reason || !reason.MatchString(result.Reason) {
		run.t.Errorf("starting %s = %+v, want it refused with the reason of the query, %q, which matches %s", workflow, result, offer.Reason, reason)
	}
	if after := run.state(); after != before {
		run.t.Errorf("the refused start of %s changed W-1:\n%s\nwant:\n%s", workflow, after, before)
	}
}

// wantLabelRefused checks that the binding label of workflow, which bob adds to
// the Issue number, starts nothing, and that Omnigrex says why in one comment,
// which names the Workflow and matches reason. step runs Omnigrex.
func (run *lifecycleRun) wantLabelRefused(number int, workflow string, reason *regexp.Regexp, step func() error) {
	run.t.Helper()
	before, comments := run.state(), len(run.mirrored(number))
	run.AddLabel(run.bob, number, bindingLabelOf(workflow))
	if err := step(); err != nil {
		run.t.Errorf("after the label of %s: %v", workflow, err)
	}
	answers := run.mirrored(number)[comments:]
	if len(answers) != 1 || !strings.Contains(answers[0], workflow) || !reason.MatchString(answers[0]) {
		run.t.Errorf("Omnigrex answered the binding label of %s with %q, want one comment that names the Workflow and matches %s", workflow, answers, reason)
	}
	if after := run.state(); after != before {
		run.t.Errorf("the refused binding label of %s changed W-1:\n%s\nwant:\n%s", workflow, after, before)
	}
}

// inState stops the test unless W-1 runs workflow and has count Attempts, the
// latest in state.
func (run *lifecycleRun) inState(workflow string, count int, state repository.AttemptState) {
	run.t.Helper()
	item := run.item(1)
	if item.Workflow != workflow || len(item.Attempts) != count || item.Attempts[count-1].State != state {
		run.t.Fatalf("W-1 has the Workflow %q and the Attempts %s, want %s and %d, the latest %s", item.Workflow, described(item.Attempts), workflow, count, state)
	}
}

// proposes scripts one Developer Turn that opens the Change Proposal and
// finishes with outcome.
func (run *lifecycleRun) proposes(outcome string, hooks ...scriptedagent.Intent) {
	run.t.Helper()
	intents := append([]scriptedagent.Intent{scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked.")}, hooks...)
	run.Script(baseline.Developer, append(intents, scriptedagent.Finish(outcome, "Published it."))...)
}

// approves scripts one Reviewer Turn that approves the Change Proposal.
func (run *lifecycleRun) approves(hooks ...scriptedagent.Intent) {
	run.t.Helper()
	run.Script(baseline.Reviewer, append(hooks, scriptedagent.Finish(baseline.OutcomeApproved, "The greeting is right."))...)
}

// proposal is the number of the one Pull Request, or 0 while there is none.
func (run *lifecycleRun) proposal() int {
	run.t.Helper()
	pulls := run.GitHub().Projection().PullRequests
	if len(pulls) == 0 {
		return 0
	}
	if len(pulls) != 1 {
		run.t.Errorf("Pull Requests = %+v, want the one Change Proposal", pulls)
	}
	return pulls[0].Number
}

// wantProposal checks that the one Pull Request names W-1 and closes exactly
// the Issues closes (UI-Q50).
func (run *lifecycleRun) wantProposal(closes ...int) {
	run.t.Helper()
	pulls := run.pullRequestsOf(run.GitHub(), scenario.Repository)
	if len(pulls) != 1 {
		run.t.Fatalf("Pull Requests = %q, want the one Change Proposal", describedPulls(pulls))
	}
	wantNamed(run.t, pulls[0], "W-1", closes...)
}

// not-started-work-item-waits-for-human (UI-Q29, Q38, Q12; M8 plan section
// 2.6): Ann's Work Item has no Workflow. Nothing runs on it, while she comments
// and time passes. The query offers the Workflows that a person may start, and
// not release, whose started_by lists none, so starting that is refused. Ann
// starts planning, which Carl repeats under the same key, and it starts once,
// with what was said before.
func TestNotStartedWorkItemWaitsForHuman(t *testing.T) {
	t.Parallel()
	const note = "Greet them in Polish."
	forPeople := regexp.MustCompile(`(?i)\b(human|person|people)\b`)
	for name, linked := range map[string]bool{"without a Linked Issue": false, "with a Linked Issue": true} {
		waits := func(t *testing.T, run *lifecycleRun) int {
			number := run.create(linked)
			run.must(run.core.PostMessage(t.Context(), ann, "W-1", note))
			run.settled()
			if item := run.item(1); item.Workflow != "" || len(item.Attempts) != 0 || item.Closed || len(admittedStages(run.Run)) != 0 {
				t.Errorf("W-1 has the Workflow %q and is in the state: %s; want no Workflow and nothing started (UI-Q29)", item.Workflow, run.state())
			}
			return number
		}
		starts := func(t *testing.T, run *lifecycleRun) {
			run.inState(planningFlow, 1, repository.AttemptCompleted)
			if stages := admittedStages(run.Run); !slices.Equal(stages, []string{"plan"}) {
				t.Errorf("admitted Stages = %q, want plan once", stages)
			}
			prompt := onlyPrompt(t, profilePrompts(run.Run, planner), 0, "Planner")
			if wrong := holds(unlinkedTitle, "Greet new contributors.", note)(prompt); wrong != "" {
				t.Errorf("the prompt of plan %s:\n%s", wrong, prompt)
			}
			if stored := run.storedWorkItems(); len(stored) != 1 {
				t.Errorf("Work Items = %+v, want W-1 alone", stored)
			}
		}
		planned := scriptedagent.FinishWithOutput("planned", "Planned the greeting.", plan)

		lifecycleScenario(t, "not-started-work-item-waits-for-human/"+name+"/through the core", linked, func(t *testing.T, run *lifecycleRun) {
			number := waits(t, run)

			before := run.state()
			offer, found := run.offered(releaseFlow)
			if found && (offer.Admissible || !forPeople.MatchString(offer.Reason)) {
				t.Errorf("the query returns %+v for release, want it inadmissible, because no person may start it (UI-Q38)", offer)
			}
			refused, err := run.core.Act(t.Context(), "W-1", run.starting(releaseFlow, ann))
			if run.must(err); refused.Accepted || !forPeople.MatchString(refused.Reason) || found && refused.Reason != offer.Reason {
				t.Errorf("starting release = %+v, want it refused, because no person may start it (UI-Q38)", refused)
			}
			if after := run.state(); after != before {
				t.Errorf("the refused start changed W-1:\n%s\nwant:\n%s", after, before)
			}

			run.Script(planner, planned)
			action := run.start(planningFlow, ann)
			action.By = carl
			again, err := run.core.Act(t.Context(), "W-1", action)
			if run.must(err); again != (configurabletarget.ActionResult{Accepted: true, By: ann}) {
				t.Errorf("the repeated start = %+v, want it accepted as an action of Ann's (UI-Q12)", again)
			}
			run.settled()
			starts(t, run)
			if actions := run.actions(); len(actions) == 0 || !strings.HasPrefix(actions[len(actions)-1], ann.Name+": ") || !strings.Contains(actions[len(actions)-1], planningFlow) {
				t.Errorf("human actions = %q, want the last to be Ann's start of planning (UI-Q7)", actions)
			}
			if linked {
				comments := run.mirrored(number)
				if !slices.ContainsFunc(comments, func(comment string) bool { return didBy(ann, planningFlow)(comment) == "" }) {
					t.Errorf("Omnigrex comments = %q, want Ann's start of planning (UI-Q17)", comments)
				}
			}
		})
		if !linked {
			continue
		}
		lifecycleScenario(t, "not-started-work-item-waits-for-human/"+name+"/by label", linked, func(t *testing.T, run *lifecycleRun) {
			number := waits(t, run)
			run.wantLabelRefused(number, releaseFlow, forPeople, func() error { run.settled(); return nil })
			if labels := labelsOn(run.Run, number); slices.Contains(labels, bindingLabelOf(releaseFlow)) {
				t.Errorf("Issue labels = %q, want the refused label removed", labels)
			}

			run.Script(planner, planned)
			run.AddLabel(run.bob, number, bindingLabelOf(planningFlow))
			run.settled()
			starts(t, run)
			if labels := labelsOn(run.Run, number); !slices.Contains(labels, bindingLabelOf(planningFlow)) {
				t.Errorf("Issue labels = %q, want the binding label of planning kept", labels)
			}
		})
	}
}

// human-replaces-github-label (UI-Q38): a started_by that lists human admits
// the binding label of a person, and one that lists github_label is no valid
// Definition any more, so its Workflow starts nothing, and the person learns
// that.
func TestHumanReplacesGithubLabel(t *testing.T) {
	t.Parallel()
	for entry, admitted := range map[string]bool{"human": true, "github_label": false} {
		files := workflowFile(strings.Replace(planningDefinition, "  - human\n", "  - "+entry+"\n", 1))
		mirrorScenario(t, "human-replaces-github-label/"+entry, files, "", func(t *testing.T, run *mirrorRun) {
			number := run.openIssueAfter(run.GitHub(), 1, unlinkedTitle, unlinkedDescription)
			if admitted {
				run.Script(planner, scriptedagent.FinishWithOutput("planned", "Planned the greeting.", plan))
			}
			run.AddLabel(run.bob, number, bindingLabelX)
			if err := run.StepOthers(t.Context()); err != nil {
				t.Errorf("the binding label with started_by: %s: %v", entry, err)
			}
			comments, want := run.mirrored(number), []string{}
			if admitted {
				want = append(want, "plan")
			}
			if stages := admittedStages(run.Run); !slices.Equal(stages, want) && len(stages)+len(want) != 0 {
				t.Errorf("with started_by: %s the binding label started the Stages %q, want %q; Omnigrex said %q", entry, stages, want, comments)
			}
			if !admitted && (len(comments) != 1 || !strings.Contains(comments[0], "github_label")) {
				t.Errorf("Omnigrex comments = %q, want one that says that started_by takes no github_label", comments)
			}
		})
	}
}

// carriedOver is what bob and Ann said before the second Workflow.
const (
	carriedByBob = "Greet them in Polish."
	carriedByAnn = "One line will do."
)

// development-follows-planning-on-one-work-item (UI-Q28; decisions 0110, 0082):
// planning publishes a plan on W-1 and has no active Attempt any more: it
// COMPLETED, it is in Human Handoff, or W-1 is dormant. Then a person starts
// development, in Omnigrex or with its binding label on the Issue. It runs on
// W-1, its Developer reads what was said and the plan, and works in a
// Participant of development's. A label replaces the one of planning.
//
// The moment before the first Attempt is TestNotStartedWorkItemWaitsForHuman.
// A label on a dormant Work Item started another Workflow before S6 too
// (TestRebindAfterReopen).
func TestDevelopmentFollowsPlanningOnOneWorkItem(t *testing.T) {
	t.Parallel()
	drafted := scriptedagent.FinishWithOutput("drafted", "Planned the greeting.", plan)
	replan := func(run *lifecycleRun) {
		run.t.Helper()
		result, err := run.core.Act(run.t.Context(), "W-1", configurabletarget.HumanAction{
			Kind: configurabletarget.ActionDeclared, Name: "replan", By: ann, Key: run.keyOf(configurabletarget.ActionDeclared, "replan"),
		})
		if run.must(err); !result.Accepted {
			run.t.Fatalf("replan = %+v, want it accepted", result)
		}
		run.settled()
	}
	for _, moment := range []struct {
		name    string
		reach   func(run *lifecycleRun) (number int)
		byLabel bool
	}{
		{name: "after COMPLETED", byLabel: true, reach: func(run *lifecycleRun) int {
			run.Script(planner, scriptedagent.FinishWithOutput("planned", "Planned the greeting.", plan))
			number := run.opened(planningFlow)
			run.inState(planningFlow, 1, repository.AttemptCompleted)
			return number
		}},
		{name: "in Human Handoff", byLabel: true, reach: func(run *lifecycleRun) int {
			run.Script(planner, drafted)
			run.Script(planner, scriptedagent.Finish("blocked", "The licence needs a decision."))
			number := run.opened(planningFlow)
			replan(run)
			run.inState(planningFlow, 1, repository.AttemptHumanHandoff)
			return number
		}},
		{name: "on a dormant Work Item", reach: func(run *lifecycleRun) int {
			run.Script(planner, drafted)
			number := run.opened(planningFlow)
			run.must(run.core.Close(run.t.Context(), ann, "W-1"))
			run.settled()
			run.must(run.core.Reopen(run.t.Context(), ann, "W-1"))
			run.settled()
			if run.inState(planningFlow, 1, repository.AttemptCancelled); !run.item(1).Dormant {
				run.t.Fatal("W-1 is not dormant")
			}
			return number
		}},
	} {
		follows := func(t *testing.T, run *lifecycleRun, number int, by string, start func()) {
			run.commented(run.bob, number, carriedByBob)
			run.must(run.core.PostMessage(t.Context(), ann, "W-1", carriedByAnn))
			run.settled()
			run.proposes("published", getPlan(map[string]any{"revision": "P1"}))
			earlier := run.item(1).Attempts[0]
			start()

			run.inState(developmentFlow, 2, repository.AttemptCompleted)
			item := run.item(1)
			if stored := run.storedWorkItems(); len(stored) != 1 {
				t.Errorf("Work Items = %+v, want W-1 alone", stored)
			}
			if item.Attempts[0].State != earlier.State {
				t.Errorf("the Attempt of planning is %s, want it still %s", item.Attempts[0].State, earlier.State)
			}
			prompt := onlyPrompt(t, profilePrompts(run.Run, baseline.Developer), 0, "Developer")
			if wrong := holds(unlinkedTitle, carriedByBob, carriedByAnn, "P1")(prompt); wrong != "" {
				t.Errorf("the prompt of development %s:\n%s", wrong, prompt)
			}
			if read := wantPlanCalls(t, run.Run, baseline.Developer, 1); !strings.Contains(read[0], "Link it from the README.") {
				t.Errorf("get_plan P1 = %q, want the plan of planning", read[0])
			}
			if first, second := earlier.Activations[0].Participant, item.Attempts[1].Activations[0].Participant; first == second || second == "" {
				t.Errorf("development runs the Participant %q and planning %q, want one of development's own", second, first)
			}
			run.wantProposal(number)
			if actions := run.actions(); len(actions) == 0 || !strings.HasPrefix(actions[len(actions)-1], by+": ") || !strings.Contains(actions[len(actions)-1], developmentFlow) {
				t.Errorf("human actions = %q, want the last to be the start of development by %s (UI-Q7)", actions, by)
			}
		}
		lifecycleScenario(t, "development-follows-planning-on-one-work-item/"+moment.name+"/through the core", true, func(t *testing.T, run *lifecycleRun) {
			number := moment.reach(run)
			follows(t, run, number, ann.Name, func() { run.start(developmentFlow, ann) })
		})
		if !moment.byLabel {
			continue
		}
		lifecycleScenario(t, "development-follows-planning-on-one-work-item/"+moment.name+"/by label", true, func(t *testing.T, run *lifecycleRun) {
			number := moment.reach(run)
			follows(t, run, number, run.bob.Login, func() {
				run.AddLabel(run.bob, number, bindingLabelOf(developmentFlow))
				run.settled()
			})
			labels := labelsOn(run.Run, number)
			if removed := removalsFrom(run.Run, number, bindingLabelOf(planningFlow)); removed != 1 || slices.Contains(labels, bindingLabelOf(planningFlow)) || !slices.Contains(labels, bindingLabelOf(developmentFlow)) {
				t.Errorf("Omnigrex removed the label of planning %d times, and the Issue has %q, want that of development alone", removed, labels)
			}
		})
	}
}

// open-change-proposal-is-kept (UI-Q28; decisions 0110, 0082): development
// COMPLETED with an open Change Proposal. Ann starts rework, whose Developer
// publishes to the same Pull Request, in a Participant of rework's although
// both Workflows use one Agent Profile.
func TestNextWorkflowKeepsTheOpenChangeProposal(t *testing.T) {
	t.Parallel()
	lifecycleScenario(t, "development-follows-planning-on-one-work-item/keeps the open Change Proposal", true, func(t *testing.T, run *lifecycleRun) {
		run.proposes("published")
		number := run.opened(developmentFlow)
		run.inState(developmentFlow, 1, repository.AttemptCompleted)
		before := run.GitHub().Projection().PullRequests

		run.Script(baseline.Developer, scriptedagent.PublishChanges("Shortened the greeting."), scriptedagent.Finish("published", "Shortened it."))
		run.start(reworkFlow, ann)
		run.inState(reworkFlow, 2, repository.AttemptCompleted)
		after := run.GitHub().Projection().PullRequests
		if len(before) != 1 || len(after) != 1 || after[0].Number != before[0].Number || after[0].State != "open" || after[0].HeadSHA == before[0].HeadSHA {
			t.Errorf("Pull Requests = %+v, want the open one of development with a new commit: %+v", after, before)
		}
		run.wantProposal(number)
		attempts := run.item(1).Attempts
		if first, second := attempts[0].Activations[0].Participant, attempts[1].Activations[0].Participant; first == second || second == "" {
			t.Errorf("rework runs the Participant %q and development %q, want one of rework's own (decision 0082)", second, first)
		}
	})
}

// start-needs-github (UI-Q41 as amended; decision 0106): while GitHub does not
// answer, starting a Workflow is an error, changes nothing, and can be repeated
// under the same key.
func TestStartingAWorkflowNeedsGitHub(t *testing.T) {
	t.Parallel()
	lifecycleScenario(t, "development-follows-planning-on-one-work-item/while GitHub is down", true, func(t *testing.T, run *lifecycleRun) {
		run.Script(planner, scriptedagent.FinishWithOutput("planned", "Planned the greeting.", plan))
		run.opened(planningFlow)
		run.inState(planningFlow, 1, repository.AttemptCompleted)
		action, before := run.starting(developmentFlow, ann), run.state()

		// Every read that starting planning needed fails.
		var down []fakegithub.Fault
		read := map[string]bool{}
		for _, request := range run.GitHub().Requests() {
			if request.Method == http.MethodGet && !read[request.Path] {
				read[request.Path] = true
				down = append(down, fakegithub.Fault{Method: http.MethodGet, Path: request.Path, Status: http.StatusServiceUnavailable})
			}
		}
		end := run.GitHub().InjectOutage(down...)
		if result, err := run.core.Act(t.Context(), "W-1", action); err == nil {
			t.Errorf("starting development while GitHub is down = %+v, want an error (UI-Q41)", result)
		}
		if after := run.state(); after != before {
			t.Errorf("the failed start changed W-1:\n%s\nwant:\n%s", after, before)
		}
		end()

		run.proposes("published")
		result, err := run.core.Act(t.Context(), "W-1", action)
		if run.must(err); result != (configurabletarget.ActionResult{Accepted: true, By: ann}) {
			t.Fatalf("the repeated start = %+v, want it accepted", result)
		}
		run.settled()
		run.inState(developmentFlow, 2, repository.AttemptCompleted)
	})
}

// activeAttempt matches a reason that names the running Workflow and says that
// its Attempt is active.
var activeAttempt = regexp.MustCompile(`(?is)planning.*\b(active|attempt)\b|\b(active|attempt)\b.*planning`)

// active-attempt-refuses-other-workflow (UI-Q28, Q12; decision 0110): while the
// Attempt of planning runs, or is idle, starting development is refused, in
// Omnigrex and by label. Nothing changes, the person learns why, Omnigrex takes
// the refused label off again as before S6, and the work goes on. Closing and
// reopening the Work Item leaves an Idle Attempt.
func TestActiveAttemptRefusesOtherWorkflow(t *testing.T) {
	t.Parallel()
	refuses := func(run *lifecycleRun, number int, step func() error) {
		run.t.Helper()
		run.wantRefused(developmentFlow, activeAttempt)
		run.wantLabelRefused(number, developmentFlow, activeAttempt, step)
		if labels := labelsOn(run.Run, number); slices.Contains(labels, bindingLabelOf(developmentFlow)) || !slices.Contains(labels, bindingLabelOf(planningFlow)) {
			run.t.Errorf("Issue labels = %q, want the binding label of planning without that of development", labels)
		}
	}
	lifecycleScenario(t, "active-attempt-refuses-other-workflow/an Attempt that runs", true, func(t *testing.T, run *lifecycleRun) {
		number := run.openIssueAfter(run.GitHub(), 1, unlinkedTitle, unlinkedDescription)
		run.Script(planner,
			scriptedagent.Hook(func(ctx context.Context) error {
				if attempts := run.item(1).Attempts; len(attempts) != 1 || attempts[0].State != repository.AttemptActive {
					t.Errorf("Attempts during the Turn = %s, want one ACTIVE", described(attempts))
				}
				refuses(run, number, func() error { return run.StepOthers(ctx) })
				return nil
			}),
			scriptedagent.FinishWithOutput("planned", "Planned the greeting.", plan))
		run.bind(run.GitHub(), number, bindingLabelOf(planningFlow))
		settle(run.Run)

		run.inState(planningFlow, 1, repository.AttemptCompleted)
		if stages := admittedStages(run.Run); !slices.Equal(stages, []string{"plan"}) {
			t.Errorf("admitted Stages = %q, want plan alone", stages)
		}
	})
	lifecycleScenario(t, "active-attempt-refuses-other-workflow/an Idle Attempt", true, func(t *testing.T, run *lifecycleRun) {
		for range 2 {
			run.Script(planner, scriptedagent.FinishWithOutput("drafted", "Planned the greeting.", plan))
		}
		number := run.opened(planningFlow)
		run.inState(planningFlow, 1, repository.AttemptActive)
		refuses(run, number, func() error { run.settled(); return nil })

		replan := configurabletarget.HumanAction{Kind: configurabletarget.ActionDeclared, Name: "replan", By: ann, Key: run.keyOf(configurabletarget.ActionDeclared, "replan")}
		result, err := run.core.Act(t.Context(), "W-1", replan)
		if run.must(err); !result.Accepted {
			t.Fatalf("replan = %+v, want the work to go on", result)
		}
		run.settled()
		run.inState(planningFlow, 1, repository.AttemptActive)
		if stages := admittedStages(run.Run); !slices.Equal(stages, []string{"plan", "plan"}) {
			t.Errorf("admitted Stages = %q, want plan twice", stages)
		}

		run.must(run.core.Close(t.Context(), ann, "W-1"))
		run.settled()
		run.must(run.core.Reopen(t.Context(), ann, "W-1"))
		run.settled()
		run.proposes("published")
		run.start(developmentFlow, ann)
		run.inState(developmentFlow, 2, repository.AttemptCompleted)
	})
}

// wantClosed checks that W-1 is closed with its one Attempt in state, and that
// its Linked Issue number, 0 for none, is closed too.
func (run *lifecycleRun) wantClosed(workflow string, number int, state repository.AttemptState) {
	run.t.Helper()
	if !run.item(1).Closed {
		run.t.Error("W-1 is open after the merge of its Change Proposal, want it closed (UI-Q30)")
	}
	if number != 0 && run.issue(number).State != "closed" {
		run.t.Errorf("the Linked Issue #%d is open after the merge, want it closed with W-1 (UI-Q30)", number)
	}
	run.inState(workflow, 1, state)
}

// wantMergedRecorded checks that the merge Stage recorded merged once and that
// its event was emitted.
func (run *lifecycleRun) wantMergedRecorded() {
	run.t.Helper()
	item := run.item(1)
	if outcomes := outcomesOf(item.Attempts[0], "merge"); !slices.Equal(outcomes, []string{"merged"}) {
		run.t.Errorf("merge outcomes = %q, want one merged", outcomes)
	}
	if !slices.ContainsFunc(item.Events, func(event repository.Event) bool { return event.Name == mergedEvent }) {
		run.t.Errorf("events = %+v, want %s: the actions of merged run before the closing (UI-Q30)", item.Events, mergedEvent)
	}
}

// begin starts workflow on W-1, with a Linked Issue by label, and without one
// through the core. It returns the number of the Issue, or 0.
func (run *lifecycleRun) begin(workflow string, linked bool) int {
	run.t.Helper()
	if linked {
		return run.opened(workflow)
	}
	run.create(false)
	run.start(workflow, ann)
	return 0
}

// closes are the Issues that the Pull Request of a Work Item with the Linked
// Issue number, 0 for none, closes.
func closes(number int) []int {
	if number == 0 {
		return nil
	}
	return []int{number}
}

// merge-closes-work-item, by a github_merge Stage (UI-Q30, Q50; decision 0110):
// the Stage merges the Change Proposal, or finds that bob did. Its merged
// outcome is recorded, its actions run, and then W-1 is closed, and its Linked
// Issue, which GitHub leaves open here, too. An Attempt that merged does not end
// is cancelled.
func TestMergeStageClosesWorkItem(t *testing.T) {
	t.Parallel()
	for _, linked := range []bool{true, false} {
		for _, tc := range []struct {
			name, workflow string
			state          repository.AttemptState
			byPerson       bool
		}{
			{"merged ends the Attempt", deliveryFlow, repository.AttemptCompleted, false},
			{"merged leaves the Attempt active", lingeringFlow, repository.AttemptCancelled, false},
			{"a person merges while the Stage waits", deliveryFlow, repository.AttemptCompleted, true},
		} {
			lifecycleScenario(t, fmt.Sprintf("merge-closes-work-item/linked %t/%s", linked, tc.name), linked, func(t *testing.T, run *lifecycleRun) {
				run.GitHub().KeepReferencedIssuesOpen()
				var saidBefore []string
				run.GitHub().BeforeCall(http.MethodPatch, issuePathOf(linkedIssue), func() { saidBefore = run.mirrored(linkedIssue) })
				run.proposes("published")
				if tc.byPerson {
					run.approves(scriptedagent.Hook(func(context.Context) error {
						return run.GitHub().SetMergeability(run.proposal(), "unknown")
					}))
				} else {
					run.approves()
				}
				number := run.begin(tc.workflow, linked)
				if tc.byPerson {
					run.inState(tc.workflow, 1, repository.AttemptActive)
					run.MergePullRequest(run.bob, run.proposal())
				}
				run.settled()

				run.wantProposal(closes(number)...)
				if pull := run.GitHub().Projection().PullRequests[0]; !pull.Merged {
					t.Fatalf("Pull Request = %+v, want it merged", pull)
				}
				run.wantMergedRecorded()
				run.wantClosed(tc.workflow, number, tc.state)
				if !linked {
					return
				}
				if states := run.setStates(number); !slices.Equal(states, []string{"closed"}) {
					t.Errorf("Omnigrex set the Issue to the states %q, want closed once", states)
				}
				if !slices.ContainsFunc(saidBefore, func(comment string) bool { return strings.Contains(comment, mergedComment) }) {
					t.Errorf("Omnigrex comments before it closed the Issue = %q, want the comment of merged: its actions run before the closing (UI-Q30)", saidBefore)
				}
			})
		}
	}
}

// merge-closes-work-item, by a person (UI-Q30; M8 plan section 2.6): bob closes
// the Change Proposal without merging it, which closes nothing, reopens it, and
// merges it on GitHub. W-1 and its Linked Issue are closed then, and an Attempt
// that is still active is cancelled.
func TestMergeByPersonClosesWorkItem(t *testing.T) {
	t.Parallel()
	for _, linked := range []bool{true, false} {
		for _, tc := range []struct {
			name, outcome string
			before, after repository.AttemptState
		}{
			{"after COMPLETED", "published", repository.AttemptCompleted, repository.AttemptCompleted},
			{"with an Idle Attempt", "opened", repository.AttemptActive, repository.AttemptCancelled},
		} {
			lifecycleScenario(t, fmt.Sprintf("merge-closes-work-item/linked %t/by a person %s", linked, tc.name), linked, func(t *testing.T, run *lifecycleRun) {
				run.proposes(tc.outcome)
				number := run.begin(developmentFlow, linked)
				run.inState(developmentFlow, 1, tc.before)
				run.wantProposal(closes(number)...)

				run.must(run.GitHub().ClosePullRequest(run.bob, run.proposal()))
				run.settled()
				run.inState(developmentFlow, 1, tc.before)
				if run.item(1).Closed || linked && run.issue(number).State != "open" {
					t.Fatal("closing the Pull Request without merging it closed W-1 or its Linked Issue")
				}

				run.must(run.GitHub().ReopenPullRequest(run.bob, run.proposal()))
				run.settled()
				run.MergePullRequest(run.bob, run.proposal())
				run.settled()
				run.wantClosed(developmentFlow, number, tc.after)
			})
		}
	}
}

// close-on-merge-off-keeps-work-item-open (UI-Q30, Q50, Q55; decision 0110):
// the Workflow has close_on_merge: false. Its Pull Request says no Closes #N,
// and after the merge, by its merge Stage or by bob, W-1 and its Linked Issue
// stay open. No further Workflow starts on W-1, in Omnigrex or by label, also
// not after closing and reopening it, and the person learns that the Change
// Proposal was merged.
func TestCloseOnMergeOffKeepsWorkItemOpen(t *testing.T) {
	t.Parallel()
	merged := regexp.MustCompile(`(?i)\bmerged\b`)
	for name, workflow := range map[string]string{"by the merge Stage": keptFlow, "by a person": handmergedFlow} {
		lifecycleScenario(t, "close-on-merge-off-keeps-work-item-open/"+name, true, func(t *testing.T, run *lifecycleRun) {
			run.proposes("published")
			if workflow == keptFlow {
				run.approves()
			}
			number := run.opened(workflow)
			if workflow == handmergedFlow {
				run.MergePullRequest(run.bob, run.proposal())
				run.settled()
			}
			run.wantProposal()
			if pull := run.GitHub().Projection().PullRequests[0]; !pull.Merged {
				t.Fatalf("Pull Request = %+v, want it merged", pull)
			}
			run.inState(workflow, 1, repository.AttemptCompleted)
			if workflow == keptFlow {
				run.wantMergedRecorded()
			}
			if run.item(1).Closed || run.issue(number).State != "open" {
				t.Errorf("W-1 is closed: %t, and its Linked Issue is %s, want both open (UI-Q30)", run.item(1).Closed, run.issue(number).State)
			}

			run.wantRefused(planningFlow, merged)
			run.wantLabelRefused(number, planningFlow, merged, func() error { run.settled(); return nil })

			run.must(run.core.Close(t.Context(), ann, "W-1"))
			run.settled()
			run.must(run.core.Reopen(t.Context(), ann, "W-1"))
			run.settled()
			run.wantRefused(planningFlow, merged)
		})
	}
}
