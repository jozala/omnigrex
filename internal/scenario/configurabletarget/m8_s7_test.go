package configurabletarget_test

// M8 slice S7 "Work Items that Workflows create" (M8 plan sections 2.3, 2.7,
// and 2.8; design record UI-Q29, Q31, Q37, Q51; decisions 0093, 0097, 0100,
// 0106, 0110). The scenarios run on every target (memory, and postgres in the
// integration tier, through the targets of the M8 S2 scenarios), except where
// one says why not. They are written from the plan and the record before the
// implementation.
//
// Expected behaviour of the targets:
//
//   - The core actions work_item_create and work_item_description_update
//     replace github_issue_create and github_issue_description_update, without
//     an alias and with their members (UI-Q37).
//   - work_item_create creates a Work Item in the same repository, on which no
//     Workflow was started: nothing runs on it until a person starts one
//     (UI-Q29). work_item_description_update writes a revision of the
//     description, which a Linked Issue follows through mirroring.
//   - create_work_item creates and starts a Work Item without calling GitHub
//     for it (UI-Q31). Its answer, list_work_items with its depends_on,
//     get_plan, and the events to the source name Work Items by W-<n>.
//   - Only when the source has a Linked Issue does the created Work Item, of
//     either way, get an Issue (UI-Q31, Q51): mirroring creates it after the
//     Work Item, links it, nests it as a sub-issue of the source's, and gives
//     it the labels that were named. Without one the labels do nothing. While
//     GitHub fails, neither the created Work Item nor its source waits.
//   - Whatever is lost or repeated, one Work Item and one Issue are created,
//     and that Issue makes no second Work Item.
//
// People act in Omnigrex through configurabletarget.Operations.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// The core actions of UI-Q37, and the former name of each.
const (
	workItemCreate            = "work_item_create"
	workItemDescriptionUpdate = "work_item_description_update"
)

var formerActions = map[string]string{
	workItemCreate:            "github_issue_create",
	workItemDescriptionUpdate: "github_issue_description_update",
}

// The Workflows of the scenarios' repository besides those of S6.
const (
	// describingFlow publishes its plan as the description of its own Work Item.
	describingFlow = "describing"
	// milestoneFlow starts slices at once, and programFlow plans first.
	milestoneFlow = "milestone"
	programFlow   = "program"
	sliceFlow     = "slice"
)

// createdPrefix is the title_prefix of creatingDefinition.
const createdPrefix = "Implement: "

// creatingDefinition plans the Work Item and creates another one of the plan,
// which ends the Attempt.
const creatingDefinition = `version: 1
stages:
  plan:
    profile: planner
    instructions: Write the plan.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      planned:
        kind: plan_published
        ends_attempt: true
        actions:
          - ` + workItemCreate + `:
              include_agent_output: true
              title_prefix: "` + createdPrefix + `"
              labels: [planned, needs-implementation]
`

// describingDefinition plans the Work Item, and again for replan, and makes the
// plan its description.
const describingDefinition = `version: 1
stages:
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
        actions:
          - ` + workItemDescriptionUpdate + `: {include_agent_output: true}
`

// programDefinition plans, dispatches when a person says so, and dispatches
// again for the events of the Work Items that it started.
var programDefinition = `version: 1
stages:
  planning:
    profile: planner
    instructions: Write the plan.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      planned:
        kind: plan_published
  dispatch:
    profile: dispatcher
    instructions: Start the Work Items of the plan that can start now.
    inputs: [work_item, {event: {optional: true}}]
    max_activations_per_attempt: 5
    triggers:
      - omnigrex_action: dispatch
        description: Start the slices of the plan.
` + fromStarted(sliceFinished, workItemClosed) + `    outcomes:
      dispatched:
        kind: done
`

// startedSliceDefinition is the Workflow that milestone and program start.
var startedSliceDefinition = "version: 1\n" + startedBy("workflow: milestone\n    max_per_source: 5", "workflow: program\n    max_per_source: 5") + `stages:
  implement:
    profile: developer
    instructions: Implement the Work Item.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      implemented:
        kind: done
        ends_attempt: true
        actions:
          - omnigrex_event: ` + sliceFinished + `
            to: source
      blocked:
        kind: blocked
`

// withKnownActions is workflow as the Definition language reads it today. While
// it does not know the actions of UI-Q37, their former names stand for them, so
// that a scenario fails for its own behaviour instead of a Workflow that never
// starts. TestCoreActionsReplaceTheIssueActions alone requires the names.
func withKnownActions(t *testing.T, workflow string) string {
	t.Helper()
	if _, err := definition.Parse(".omnigrex/workflows/x.yaml", []byte(workflow)); err == nil {
		return workflow
	}
	for name, former := range formerActions {
		workflow = strings.ReplaceAll(workflow, name, former)
	}
	if _, err := definition.Parse(".omnigrex/workflows/x.yaml", []byte(workflow)); err != nil {
		t.Fatalf("the Workflow Definition does not load: %v\n%s", err, workflow)
	}
	return workflow
}

// creatingFiles are the Workflows of the scenarios and the Dispatcher Profile.
func creatingFiles(t *testing.T) map[string]string {
	t.Helper()
	files := map[string]string{".omnigrex/team/dispatcher.md": dispatcherProfile}
	for name, content := range map[string]string{
		planningFlow:    creatingDefinition,
		describingFlow:  describingDefinition,
		developmentFlow: developmentDefinition("", "develop"),
		deliveryFlow:    mergingDefinition("", mergedEnds),
		milestoneFlow:   milestoneDefinition,
		programFlow:     programDefinition,
		sliceFlow:       startedSliceDefinition,
	} {
		files[".omnigrex/workflows/"+name+".yaml"] = withKnownActions(t, content)
	}
	return files
}

// creatingRun is a lifecycleRun whose Workflows create Work Items.
type creatingRun struct{ *lifecycleRun }

// creatingScenario runs play as the scenario name on every target.
func creatingScenario(t *testing.T, name string, play func(t *testing.T, run *creatingRun)) {
	t.Helper()
	mirrorScenario(t, name, creatingFiles(t), "", func(t *testing.T, run *mirrorRun) { play(t, &creatingRun{&lifecycleRun{run}}) })
}

// The texts of the Work Item that create_work_item creates in the scenarios.
const (
	nativeTitle = "S1: Add the greeting file"
	nativeBody  = "## Slice one\n\nAdd the greeting file.\n\n- [ ] in Polish"
)

// createNative is the Dispatcher's call that starts the slice S1.
func createNative() scriptedagent.Intent {
	return createWorkItem("S1", sliceFlow, nativeTitle, nativeBody, sliceWorkLabel)
}

// creationWay is one of the two ways in which a Workflow creates a Work Item,
// which share one implementation of the Issue (UI-Q51).
type creationWay struct {
	name, workflow     string
	title, description string
	labels             []string
	// script scripts the Turn on W-1 that creates the Work Item, and the Turn
	// that then runs on that one by itself, if any.
	script func(run *scenario.Run)
	// source is the state of the Attempt of W-1 after that, and stages are the
	// Stages that ran by then.
	source repository.AttemptState
	stages []string
}

var creationWays = []creationWay{
	{
		name: "work_item_create", workflow: planningFlow, title: createdPrefix + unlinkedTitle, description: plan, labels: []string{"planned", "needs-implementation"},
		script: func(run *scenario.Run) {
			run.Script(planner, scriptedagent.FinishWithOutput("planned", planSummary, plan))
		},
		source: repository.AttemptCompleted, stages: []string{"plan"},
	},
	{
		name: "create_work_item", workflow: milestoneFlow, title: nativeTitle, description: nativeBody, labels: []string{sliceWorkLabel},
		script: func(run *scenario.Run) {
			run.Script(dispatcher, createNative(), scriptedagent.Finish("dispatched", dispatchedSum))
			run.Script(baseline.Developer, scriptedagent.Finish("implemented", implementedSum))
		},
		source: repository.AttemptActive, stages: []string{"dispatch", "implement"},
	},
}

// itemOf is the Work Item reference of Omnigrex's, as it is stored.
func (run *creatingRun) itemOf(reference string) repository.WorkItem {
	run.t.Helper()
	var number int64
	if _, err := fmt.Sscanf(reference, "W-%d", &number); err != nil {
		run.t.Fatalf("the reference %q: %v", reference, err)
	}
	return run.item(number)
}

// describedItems names items with their Issues.
func describedItems(items []configurabletarget.NativeWorkItem) []string {
	names := make([]string, 0, len(items))
	for _, item := range items {
		names = append(names, fmt.Sprintf("%s %q with the Issue #%d", item.Reference, item.Titles[len(item.Titles)-1].Text, item.LinkedIssue))
	}
	return names
}

// created are the count Work Items that were created from W-1, in their order.
// It stops the test unless they and W-1 are all that Omnigrex has.
func (run *creatingRun) created(count int) []configurabletarget.NativeWorkItem {
	run.t.Helper()
	items := run.storedWorkItems()
	if len(items) != count+1 || items[0].Reference != "W-1" {
		run.t.Fatalf("Work Items = %q, want W-1 and %d created from it (UI-Q31, Q37)", describedItems(items), count)
	}
	return items[1:]
}

// wantWritten checks that created has the texts title and description, each as
// its one revision, by the agent or Omnigrex and not by a person, and that it
// belongs to the repository of W-1.
func (run *creatingRun) wantWritten(created configurabletarget.NativeWorkItem, title, description string) {
	run.t.Helper()
	if want := scenario.Owner + "/" + scenario.Repository; created.Repository != want {
		run.t.Errorf("%s belongs to %s, want %s", created.Reference, created.Repository, want)
	}
	for what, text := range map[string]struct {
		revisions []configurabletarget.Revision
		want      string
	}{"title": {created.Titles, title}, "description": {created.Descriptions, description}} {
		if len(text.revisions) != 1 || text.revisions[0].Text != text.want {
			run.t.Errorf("the %s of %s = %+v, want one revision:\n%s", what, created.Reference, text.revisions, text.want)
			continue
		}
		wantWrittenByOmnigrex(run.t, what, text.revisions[0])
	}
}

// wantWrittenByOmnigrex checks that revision is of the agent or of Omnigrex: the
// record does not say which of the two an action writes for.
func wantWrittenByOmnigrex(t *testing.T, what string, revision configurabletarget.Revision) {
	t.Helper()
	if kind := revision.Author.Kind; kind != configurabletarget.PersonAgent && kind != configurabletarget.PersonOmnigrex || revision.At.IsZero() {
		t.Errorf("the %s is written by %+v at %s, want the agent or Omnigrex, and when", what, revision.Author, revision.At)
	}
}

// wantNotStarted checks that nobody started a Workflow on the Work Item
// reference, and that it is open (UI-Q29).
func (run *creatingRun) wantNotStarted(reference string) {
	run.t.Helper()
	if item := run.itemOf(reference); item.Workflow != "" || len(item.Attempts) != 0 || item.Closed {
		run.t.Errorf("%s has the Workflow %q, the Attempts %q, and is closed: %t, want an open one without a Workflow (UI-Q29)", reference, item.Workflow, described(item.Attempts), item.Closed)
	}
}

// ran stops the test unless the Work Item reference runs workflow and has one
// Attempt, in state.
func (run *creatingRun) ran(reference, workflow string, state repository.AttemptState) {
	run.t.Helper()
	item := run.itemOf(reference)
	if item.Workflow != workflow || len(item.Attempts) != 1 || item.Attempts[0].State != state {
		run.t.Fatalf("%s has the Workflow %q and the Attempts %q, want %s and one that is %s", reference, item.Workflow, described(item.Attempts), workflow, state)
	}
}

// wantStages checks the Stages that ran on all Work Items, in any order.
func (run *creatingRun) wantStages(want ...string) {
	run.t.Helper()
	if stages := admittedStages(run.Run); !slices.Equal(slices.Sorted(slices.Values(stages)), slices.Sorted(slices.Values(want))) {
		run.t.Errorf("admitted Stages = %q, want %q", stages, want)
	}
}

// startOn starts workflow on the Work Item reference as Ann. It stops the test
// unless the query offers that and the core accepts it.
func (run *creatingRun) startOn(reference, workflow string) {
	run.t.Helper()
	actions, err := run.core.Available(run.t.Context(), reference)
	run.must(err)
	index := slices.IndexFunc(actions, func(action configurabletarget.AvailableAction) bool {
		return action.Kind == configurabletarget.ActionStart && action.Name == workflow
	})
	if index < 0 || !actions[index].Admissible {
		run.t.Fatalf("the actions of %s = %+v, want the start of %s admissible (UI-Q28, Q29)", reference, actions, workflow)
	}
	result, err := run.core.Act(run.t.Context(), reference, configurabletarget.HumanAction{Kind: configurabletarget.ActionStart, Name: workflow, By: ann, Key: actions[index].Key})
	if run.must(err); !result.Accepted {
		run.t.Fatalf("starting %s on %s = %+v, want it accepted", workflow, reference, result)
	}
}

// declared runs the declared action name on W-1 as Ann, and then runs to
// quiescence.
func (run *creatingRun) declared(name string) {
	run.t.Helper()
	result, err := run.core.Act(run.t.Context(), "W-1", configurabletarget.HumanAction{
		Kind: configurabletarget.ActionDeclared, Name: name, By: ann, Key: run.keyOf(configurabletarget.ActionDeclared, name),
	})
	if run.must(err); !result.Accepted {
		run.t.Fatalf("%s = %+v, want it accepted", name, result)
	}
	run.settled()
}

// names matches the reference of a Work Item.
func names(reference string) *regexp.Regexp {
	return regexp.MustCompile(`\b` + regexp.QuoteMeta(reference) + `\b`)
}

// anIssue matches the reference of an Issue, such as #2.
var anIssue = regexp.MustCompile(`#\d+`)

// wantNames checks that text, which is what, names reference and no Issue.
func wantNames(t *testing.T, what, text, reference string) {
	t.Helper()
	if !names(reference).MatchString(text) || anIssue.MatchString(text) {
		t.Errorf("%s names no %s, or an Issue (M8 plan section 2.7):\n%s", what, reference, text)
	}
}

// said reports whether an entry of the conversation of W-1 matches every one of
// patterns.
func (run *creatingRun) said(patterns ...*regexp.Regexp) bool {
	run.t.Helper()
	return slices.ContainsFunc(run.conversation(), func(entry configurabletarget.ConversationEntry) bool {
		return !slices.ContainsFunc(patterns, func(pattern *regexp.Regexp) bool { return !pattern.MatchString(entry.Text) })
	})
}

// issueCalls are Omnigrex's calls to GitHub about Issues.
func (run *creatingRun) issueCalls() []string {
	var calls []string
	for _, request := range run.GitHub().Requests() {
		if strings.HasPrefix(request.Path, issuesPath) {
			calls = append(calls, request.Method+" "+request.Path)
		}
	}
	return calls
}

// wantGitHubLeftAlone checks that Omnigrex wrote nothing to GitHub, and asked it
// for nothing about Issues, their labels and comments included.
func (run *creatingRun) wantGitHubLeftAlone() {
	run.t.Helper()
	if calls := run.issueCalls(); len(calls) != 0 {
		run.t.Errorf("Omnigrex called %q, want no call about an Issue, as the source has no Linked Issue (UI-Q31, Q51)", calls)
	}
	if mutations := run.GitHub().Mutations(); len(mutations) != 0 {
		run.t.Errorf("mutations on GitHub = %+v, want none", mutations)
	}
}

// createdOnGitHub are the numbers of the Issues that Omnigrex created.
func createdOnGitHub(t *testing.T, run *scenario.Run) []int {
	t.Helper()
	issues, _ := createdIssues(t, run)
	numbers := make([]int, 0, len(issues))
	for _, issue := range issues {
		numbers = append(numbers, issue.Number)
	}
	return numbers
}

// wantSubIssue checks that the Issue of created, which way created, is the one
// Issue that Omnigrex created, a sub-issue of the Issue source, and open, that
// it says what created says and then names its source, and that it has the
// labels of way, and beside them at most the binding label of the Workflow that
// runs on created: the record leaves open whether it shows that one.
func (run *creatingRun) wantSubIssue(created configurabletarget.NativeWorkItem, source int, way creationWay) {
	run.t.Helper()
	numbers := createdOnGitHub(run.t, run.Run)
	if len(numbers) != 1 || created.LinkedIssue != numbers[0] {
		run.t.Fatalf("Omnigrex created the Issues %v, and %s is linked to #%d, want one Issue, linked to it (UI-Q31, Q51)", numbers, created.Reference, created.LinkedIssue)
	}
	if nested := run.GitHub().SubIssues(source); !slices.Equal(nested, numbers) {
		run.t.Errorf("the sub-issues of #%d = %v, want #%d (UI-Q31)", source, nested, created.LinkedIssue)
	}
	issue := run.issue(created.LinkedIssue)
	rest, found := strings.CutPrefix(visible(issue.Body), way.description)
	if issue.Title != way.title || issue.State != "open" || !found {
		run.t.Errorf("the Issue is %q, %s, with the body\n%s\nwant %q, open, with the description of %s:\n%s", issue.Title, issue.State, issue.Body, way.title, created.Reference, way.description)
	}
	if !regexp.MustCompile(fmt.Sprintf(`#%d\b|\bW-1\b`, source)).MatchString(rest) {
		run.t.Errorf("the body goes on with %q after the description, want it to name its source, #%d or W-1 (M8 plan section 2.3; decision 0093)", rest, source)
	}
	labels := slices.DeleteFunc(labelNames(issue), func(label string) bool {
		return way.workflow == milestoneFlow && label == bindingLabelOf(sliceFlow)
	})
	if want := slices.Sorted(slices.Values(way.labels)); !slices.Equal(labels, want) {
		run.t.Errorf("labels of the Issue = %q, want those that were named, %q (M8 plan section 2.3)", labels, want)
	}
}

// planning-creates-unstarted-work-item (UI-Q29, Q37, Q51; M8 plan section 2.7):
// W-1 has no Linked Issue. Its plan becomes the Work Item W-2, with the title
// after the prefix and the plan as its description. Nothing runs on it, also
// after a comment, and Ann could start a Workflow on it. The conversation of
// W-1 names it, and GitHub hears nothing of it, although labels are named. With
// a Linked Issue: TestLinkedSourceGetsSubIssue.
func TestPlanningCreatesUnstartedWorkItem(t *testing.T) {
	t.Parallel()
	creatingScenario(t, "planning-creates-unstarted-work-item", func(t *testing.T, run *creatingRun) {
		way := creationWays[0]
		way.script(run.Run)
		run.begin(planningFlow, false)

		made := run.created(1)[0]
		run.inState(planningFlow, 1, repository.AttemptCompleted)
		run.wantWritten(made, way.title, plan)
		if made.LinkedIssue != 0 {
			t.Errorf("%s has the Issue #%d, want none, as its source has none (UI-Q51)", made.Reference, made.LinkedIssue)
		}
		run.must(run.core.PostMessage(t.Context(), ann, made.Reference, "One line will do."))
		run.settled()
		run.wantNotStarted(made.Reference)
		run.wantStages("plan")
		if !run.said(names(made.Reference)) {
			t.Errorf("the conversation of W-1 = %+v, want an entry that names %s (decision 0093)", run.conversation(), made.Reference)
		}
		run.wantGitHubLeftAlone()

		run.proposes("published")
		run.startOn(made.Reference, developmentFlow)
		run.settled()
		run.ran(made.Reference, developmentFlow, repository.AttemptCompleted)
	})
}

// work-item-description-update (UI-Q37, Q5): the plan of W-1 becomes its
// description, as a revision after Ann's or alice's, and the next Turn reads it.
// With a Linked Issue that happens although GitHub refuses to change the Issue,
// which then follows. Omnigrex's own write there, whose first response is lost,
// is no revision.
func TestAPlanBecomesTheDescription(t *testing.T) {
	t.Parallel()
	for name, linked := range map[string]bool{"without a Linked Issue": false, "with a Linked Issue": true} {
		creatingScenario(t, "planning-creates-unstarted-work-item/"+workItemDescriptionUpdate+" "+name, func(t *testing.T, run *creatingRun) {
			end := run.GitHub().InjectOutage(fakegithub.Fault{Method: http.MethodPatch, Path: issuePathOf(linkedIssue), Status: http.StatusServiceUnavailable})
			run.Script(planner, scriptedagent.FinishWithOutput("planned", planSummary, plan))
			if linked {
				run.openIssueAfter(run.GitHub(), 1, unlinkedTitle, unlinkedDescription)
				run.bind(run.GitHub(), linkedIssue, bindingLabelOf(describingFlow))
			} else {
				run.begin(describingFlow, false)
			}

			wantRevised := func(plans ...string) {
				t.Helper()
				item := run.storedWorkItems()[0]
				texts := make([]string, 0, len(item.Descriptions))
				for index, revision := range item.Descriptions {
					texts = append(texts, revision.Text)
					if index > 0 {
						wantWrittenByOmnigrex(t, "plan", revision)
					}
				}
				if want := append([]string{unlinkedDescription}, plans...); !slices.Equal(texts, want) {
					t.Fatalf("descriptions of W-1 = %q, want %q (UI-Q37)", texts, want)
				}
				if title := item.Titles[len(item.Titles)-1].Text; title != unlinkedTitle {
					t.Errorf("the title of W-1 = %q, want it unchanged", title)
				}
			}
			wantRevised(plan)
			run.inState(describingFlow, 1, repository.AttemptActive)
			if linked {
				lost := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPatch, Path: issuePathOf(linkedIssue), Status: http.StatusBadGateway, AfterApply: true, Times: 1})
				end()
				run.settled()
				if lost() != 1 {
					t.Errorf("GitHub lost the response to %d changes of the Issue, want one", lost())
				}
				run.wantTexts(linkedIssue, unlinkedTitle, plan)
				wantRevised(plan)
			}

			run.Script(planner, scriptedagent.FinishWithOutput("planned", replanSummary, replannedPlan))
			run.declared("replan")
			prompt := onlyPrompt(t, profilePrompts(run.Run, planner), 1, "second Planner")
			for _, line := range strings.Split(plan, "\n") {
				if !strings.Contains(prompt, line) {
					t.Errorf("the prompt of the second Turn lacks %q of the description:\n%s", line, prompt)
				}
			}
			wantRevised(plan, replannedPlan)
			if linked {
				run.wantTexts(linkedIssue, unlinkedTitle, replannedPlan)
			} else {
				run.wantGitHubLeftAlone()
			}
		})
	}
}

// core-actions-replace-the-issue-actions (UI-Q37): a Definition with a core
// action runs. One with the former name is no valid Definition, so its Workflow
// starts nothing, and the person who bound the Issue learns the name.
func TestCoreActionsReplaceTheIssueActions(t *testing.T) {
	t.Parallel()
	for name, content := range map[string]string{workItemCreate: creatingDefinition, workItemDescriptionUpdate: describingDefinition} {
		for _, used := range []string{name, formerActions[name]} {
			files := workflowFile(strings.Replace(content, name, used, 1))
			mirrorScenario(t, "core-actions-replace-the-issue-actions/"+used, files, "", func(t *testing.T, run *mirrorRun) {
				number, want := run.openIssueAfter(run.GitHub(), 1, unlinkedTitle, unlinkedDescription), 0
				run.Script(planner, scriptedagent.FinishWithOutput("planned", planSummary, plan))
				if used == name {
					want = 1
				}
				run.AddLabel(run.bob, number, bindingLabelX)
				if err := run.StepOthers(t.Context()); err != nil {
					t.Errorf("the binding label of a Workflow with %s: %v", used, err)
				}
				comments := run.mirrored(number)
				if stages := admittedStages(run.Run); len(stages) != want {
					t.Errorf("with %s the binding label started the Stages %q, want %d; Omnigrex said %q", used, stages, want, comments)
				}
				if used != name && (len(comments) != 1 || !strings.Contains(comments[0], used)) {
					t.Errorf("Omnigrex comments = %q, want one that says that %s is no action", comments, used)
				}
			})
		}
	}
}

// planned-development-implements-published-plan (UI-Q29, Q28, Q30, Q50; M8 plan
// section 2.7): W-1 planned W-2. A person starts delivery on W-2, in Omnigrex or
// with its binding label on the Issue of W-2. The Developer reads the plan, and
// the work runs to the merge of its Change Proposal, which names W-2 and closes
// it and its Issue. W-1 and its Issue stay open, and the label on the Issue that
// Omnigrex created made no third Work Item.
func TestPlannedDevelopmentImplementsPublishedPlan(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name            string
		linked, byLabel bool
	}{{name: "without a Linked Issue"}, {name: "with a Linked Issue", linked: true}, {name: "with a Linked Issue, by label", linked: true, byLabel: true}} {
		creatingScenario(t, "planned-development-implements-published-plan/"+tc.name, func(t *testing.T, run *creatingRun) {
			creationWays[0].script(run.Run)
			source := run.begin(planningFlow, tc.linked)
			made := run.created(1)[0]
			run.wantNotStarted(made.Reference)
			if tc.linked != (made.LinkedIssue != 0) {
				t.Fatalf("%s has the Issue #%d, want one exactly when its source has: %t (UI-Q51)", made.Reference, made.LinkedIssue, tc.linked)
			}

			run.proposes("published")
			run.approves()
			if tc.byLabel {
				run.AddLabel(run.bob, made.LinkedIssue, bindingLabelOf(deliveryFlow))
			} else {
				run.startOn(made.Reference, deliveryFlow)
			}
			run.settled()

			run.created(1)
			run.ran(made.Reference, deliveryFlow, repository.AttemptCompleted)
			run.wantStages("plan", "develop", "review")
			prompt := onlyPrompt(t, profilePrompts(run.Run, baseline.Developer), 0, "Developer")
			for _, line := range append(strings.Split(plan, "\n"), createdPrefix+unlinkedTitle) {
				if !strings.Contains(prompt, line) {
					t.Errorf("the prompt of develop lacks %q of the published plan:\n%s", line, prompt)
				}
			}
			pulls := run.pullRequestsOf(run.GitHub(), scenario.Repository)
			if len(pulls) != 1 {
				t.Fatalf("Pull Requests = %q, want the one Change Proposal", describedPulls(pulls))
			}
			wantNamed(t, pulls[0], made.Reference, closes(made.LinkedIssue)...)
			if want := "omnigrex/" + strings.ToLower(made.Reference); pulls[0].Head.Ref != want {
				t.Errorf("the branch = %s, want %s", pulls[0].Head.Ref, want)
			}
			if pull := run.GitHub().Projection().PullRequests[0]; !pull.Merged {
				t.Errorf("Pull Request = %+v, want it merged", pull)
			}
			if !run.itemOf(made.Reference).Closed || run.item(1).Closed {
				t.Errorf("after the merge %s is closed: %t, and W-1: %t, want %s alone closed (UI-Q30)", made.Reference, run.itemOf(made.Reference).Closed, run.item(1).Closed, made.Reference)
			}
			if tc.linked && (run.issue(made.LinkedIssue).State != "closed" || run.issue(source).State != "open") {
				t.Errorf("after the merge the Issue of %s is %s, and that of W-1 %s, want the former alone closed", made.Reference, run.issue(made.LinkedIssue).State, run.issue(source).State)
			}
			run.ran("W-1", planningFlow, repository.AttemptCompleted)
		})
	}
}

// listedItem is what list_work_items says about a Started Work Item, as far as a
// scenario reads it by member.
type listedItem struct {
	Key       string          `json:"key"`
	WorkItem  string          `json:"work_item"`
	DependsOn json.RawMessage `json:"depends_on"`
}

// dispatcher-starts-work-item-without-issue (UI-Q31; M8 plan section 2.7;
// decisions 0097, 0100): W-1 has no Linked Issue and a plan. Its Dispatcher
// starts S1, and S2, which depends on S1. They are W-2 and W-3, whose Workflow
// runs, and GitHub hears nothing of them, although a label is named. The answers
// of create_work_item, list_work_items with its depends_on, get_plan, the events
// to the source, its conversation, and the report on what stays open when Ann
// closes it name them, and W-1, by W-<n>. That the creation is one transaction
// is TestAStartThatFailsLeavesNothing, on PostgreSQL.
func TestDispatcherStartsWorkItemWithoutIssue(t *testing.T) {
	t.Parallel()
	const secondTitle, secondBody = "S2: Link the greeting", "Link the greeting from the README."
	creatingScenario(t, "dispatcher-starts-work-item-without-issue", func(t *testing.T, run *creatingRun) {
		run.Script(planner, planned(rootPlanOne))
		run.begin(programFlow, false)
		run.Script(dispatcher, createNative(), createDependent("S2", secondTitle, secondBody, "S1"), listWorkItems(), scriptedagent.Finish("dispatched", dispatchedSum))
		run.Script(baseline.Developer, getPlan(nil), getPlan(map[string]any{"level": 1}), scriptedagent.Finish("implemented", implementedSum))
		run.Script(baseline.Developer, scriptedagent.Finish("blocked", "The licence needs a decision."))
		run.Script(dispatcher, scriptedagent.Finish("dispatched", wokenSum))
		run.declared("dispatch")

		made := run.created(2)
		run.wantWritten(made[0], nativeTitle, nativeBody)
		run.wantWritten(made[1], secondTitle, secondBody)
		first, second := made[0].Reference, made[1].Reference
		run.ran(first, sliceFlow, repository.AttemptCompleted)
		run.ran(second, sliceFlow, repository.AttemptHumanHandoff)
		if made[0].LinkedIssue != 0 || made[1].LinkedIssue != 0 {
			t.Errorf("Work Items = %q, want none with an Issue (UI-Q31)", describedItems(made))
		}
		if prompt := onlyPrompt(t, profilePrompts(run.Run, baseline.Developer), 0, "Developer"); holds(nativeTitle, "Add the greeting file.", "- [ ] in Polish")(prompt) != "" {
			t.Errorf("the prompt of implement lacks the texts of %s:\n%s", first, prompt)
		}
		run.wantGitHubLeftAlone()

		answers := wantToolAnswers(t, run.Run, dispatcher, toolCreateWorkItem, nil, nil)
		wantNames(t, "create_work_item of S1", answers[0].Text, first)
		wantNames(t, "create_work_item of S2", answers[1].Text, second)
		for _, reference := range []string{first, second} {
			if !run.said(names(reference)) {
				t.Errorf("the conversation of W-1 = %+v, want an entry that names %s (decision 0097)", run.conversation(), reference)
			}
		}

		var list struct {
			WorkItems []listedItem `json:"work_items"`
		}
		text := wantToolAnswers(t, run.Run, dispatcher, toolListWorkItems, nil)[0].Text
		if err := json.Unmarshal([]byte(text), &list); err != nil || len(list.WorkItems) != 2 || list.WorkItems[0].Key != "S2" || list.WorkItems[1].Key != "S1" {
			t.Fatalf("list_work_items = %s (%v), want S2 and S1", text, err)
		}
		wantNames(t, "list_work_items of S2", list.WorkItems[0].WorkItem, second)
		wantNames(t, "list_work_items of S1", list.WorkItems[1].WorkItem, first)
		wantNames(t, "the depends_on of S2 in list_work_items", string(list.WorkItems[0].DependsOn), first)
		if names(second).MatchString(string(list.WorkItems[1].DependsOn)) {
			t.Errorf("the depends_on of S1 in list_work_items = %s, want nothing", list.WorkItems[1].DependsOn)
		}

		plans := wantPlanCalls(t, run.Run, baseline.Developer, 2)
		commit := wantCheckouts(t, run.Run, planner, 1)[0]
		wantNames(t, "the index of get_plan", plans[0], "W-1")
		if holds("P1", commit)(plans[0]) != "" {
			t.Errorf("the index of get_plan = %s, want P1 of W-1 at %s", plans[0], commit)
		}
		wantNames(t, "the pinned plan", plans[1], "W-1")
		wantPlanText(t, "the pinned plan", plans[1], rootPlanOne)

		wantEvent := func(event string, at int) {
			t.Helper()
			section := eventSection(onlyPrompt(t, profilePrompts(run.Run, dispatcher), at, "Dispatcher"), event)
			wantNames(t, "the event "+event, section, first)
		}
		wantEvent(sliceFinished, 1)
		run.Script(dispatcher, scriptedagent.Finish("dispatched", wokenSum))
		run.must(run.core.Close(t.Context(), ann, first))
		run.settled()
		wantEvent(workItemClosed, 2)

		run.must(run.core.Close(t.Context(), ann, "W-1"))
		run.settled()
		if !run.said(names(second), stayOpen) || run.said(names(first), stayOpen) {
			t.Errorf("the conversation of W-1 = %+v, want an entry that says that %s alone stays open (decision 0097)", run.conversation(), second)
		}
		if run.itemOf(second).Closed {
			t.Errorf("closing W-1 closed %s, want it open", second)
		}
		run.wantGitHubLeftAlone()
	})
}

// linked-source-gets-sub-issue (UI-Q31, Q51; M8 plan sections 2.3 and 2.7), for
// both ways: W-1 has a Linked Issue. The created Work Item exists before GitHub
// is asked for its Issue, which is then linked, nested, and labelled. A tool's
// answer still names the Work Item. What Ann says on it goes on that Issue, and
// nothing comes back from it as another Work Item.
func TestLinkedSourceGetsSubIssue(t *testing.T) {
	t.Parallel()
	for _, way := range creationWays {
		creatingScenario(t, "linked-source-gets-sub-issue/"+way.name, func(t *testing.T, run *creatingRun) {
			var before []configurabletarget.NativeWorkItem
			var failed error
			run.GitHub().BeforeCall(http.MethodPost, issuesPath, func() { before, failed = run.stored(t.Context()) })
			way.script(run.Run)
			source := run.opened(way.workflow)
			run.must(failed)

			made := run.created(1)[0]
			if len(before) != 2 || before[1].Reference != made.Reference || before[1].LinkedIssue != 0 {
				t.Errorf("Work Items when GitHub was asked for the Issue = %q, want %s already there, without an Issue (UI-Q31)", describedItems(before), made.Reference)
			}
			run.wantWritten(made, way.title, way.description)
			run.wantSubIssue(made, source, way)
			run.ran("W-1", way.workflow, way.source)
			run.wantStages(way.stages...)
			if way.workflow == planningFlow {
				run.wantNotStarted(made.Reference)
			} else {
				run.ran(made.Reference, sliceFlow, repository.AttemptCompleted)
				wantNames(t, "create_work_item", wantToolAnswers(t, run.Run, dispatcher, toolCreateWorkItem, nil)[0].Text, made.Reference)
			}

			const byAnn = "One line will do."
			run.must(run.core.PostMessage(t.Context(), ann, made.Reference, byAnn))
			run.settled()
			if comments := run.mirrored(made.LinkedIssue); !slices.ContainsFunc(comments, func(comment string) bool { return saidBy(ann, byAnn, "")(comment) == "" }) {
				t.Errorf("Omnigrex comments on #%d = %q, want what Ann said on %s", made.LinkedIssue, comments, made.Reference)
			}
			run.created(1)
		})
	}
}

// creationRequests counts how often Omnigrex asked GitHub to create an Issue.
func creationRequests(run *scenario.Run) int {
	count := 0
	for _, request := range run.GitHub().Requests() {
		if request.Method == http.MethodPost && request.Path == issuesPath {
			count++
		}
	}
	return count
}

// linked-source-gets-sub-issue while GitHub fails (UI-Q41, Q31): GitHub creates
// no Issue for a while. The source's Attempt goes on, and so does the work on
// the created Work Item, up to its Change Proposal where a person starts that.
// Then the Issue can be created, but not nested. In the end everything is there
// once, and no Work Item shows a failure.
func TestGitHubFailingStopsNoCreatedWork(t *testing.T) {
	t.Parallel()
	for _, way := range creationWays {
		creatingScenario(t, "linked-source-gets-sub-issue/while GitHub fails/"+way.name, func(t *testing.T, run *creatingRun) {
			subIssues := issuePathOf(linkedIssue) + "/sub_issues"
			created := run.GitHub().InjectOutage(fakegithub.Fault{Method: http.MethodPost, Path: issuesPath, Status: http.StatusServiceUnavailable})
			nested := run.GitHub().InjectOutage(fakegithub.Fault{Method: http.MethodPost, Path: subIssues, Status: http.StatusServiceUnavailable})
			// The two failures together are shorter than mirroring tries.
			passes := func() {
				run.Step()
				run.AdvanceClock(5 * time.Minute)
				run.Step()
			}
			way.script(run.Run)
			source := run.openIssueAfter(run.GitHub(), 1, unlinkedTitle, unlinkedDescription)
			run.bind(run.GitHub(), source, bindingLabelOf(way.workflow))
			passes()

			made := run.created(1)[0]
			run.ran("W-1", way.workflow, way.source)
			workflow := sliceFlow
			if way.workflow == planningFlow {
				workflow = developmentFlow
				run.proposes("published")
				run.startOn(made.Reference, developmentFlow)
				passes()
			}
			run.ran(made.Reference, workflow, repository.AttemptCompleted)
			if tries := creationRequests(run.Run); tries == 0 || made.LinkedIssue != 0 || len(createdOnGitHub(t, run.Run)) != 0 {
				t.Fatalf("Omnigrex asked for the Issue %d times, and %s has #%d, want it to have tried in vain", tries, made.Reference, made.LinkedIssue)
			}

			created()
			run.AdvanceClock(20 * time.Minute)
			run.Step()
			if issues, sub := createdOnGitHub(t, run.Run), run.GitHub().SubIssues(source); len(issues) != 1 || len(sub) != 0 {
				t.Fatalf("Omnigrex created the Issues %v, nested as %v, want one that is not nested yet", issues, sub)
			}
			nested()
			run.settled()
			settleForADay(run.Run)

			run.wantSubIssue(run.created(1)[0], source, way)
			run.ran("W-1", way.workflow, way.source)
			run.ran(made.Reference, workflow, repository.AttemptCompleted)
			for _, reference := range []string{"W-1", made.Reference} {
				failure, err := run.core.MirroringFailure(t.Context(), reference)
				if run.must(err); failure != "" {
					t.Errorf("%s shows the failure %q, want none after GitHub works again (UI-Q41)", reference, failure)
				}
			}
		})
	}
}

// retry-creates-one-work-item, on GitHub (UI-Q31, Q51; decisions 0093, 0097),
// for both ways: GitHub fails the creation of the Issue or its nesting once, or
// does it and the response is lost. There is one Work Item, whose Workflow ran
// at most once, with one Issue, nested once, and no failure shows.
func TestLostResponsesCreateOneWorkItem(t *testing.T) {
	t.Parallel()
	for _, way := range creationWays {
		for name, fault := range map[string]fakegithub.Fault{
			"the creation fails":                   {Path: issuesPath},
			"the response to the creation is lost": {Path: issuesPath, AfterApply: true},
			"the nesting fails":                    {Path: issuePathOf(linkedIssue) + "/sub_issues"},
			"the response to the nesting is lost":  {Path: issuePathOf(linkedIssue) + "/sub_issues", AfterApply: true},
		} {
			creatingScenario(t, "retry-creates-one-work-item/"+way.name+"/"+name, func(t *testing.T, run *creatingRun) {
				fault.Method, fault.Status, fault.Times = http.MethodPost, http.StatusBadGateway, 1
				hits := run.GitHub().InjectFault(fault)
				way.script(run.Run)
				source := run.opened(way.workflow)
				settleForADay(run.Run)

				made := run.created(1)[0]
				if hits() != 1 {
					t.Fatalf("GitHub failed %d calls, want one", hits())
				}
				if way.workflow == milestoneFlow {
					// The Work Item did not wait for the Issue, so the one call was
					// answered with it.
					wantNames(t, "create_work_item", wantToolAnswers(t, run.Run, dispatcher, toolCreateWorkItem, nil)[0].Text, made.Reference)
				}
				run.wantWritten(made, way.title, way.description)
				run.wantSubIssue(made, source, way)
				run.wantStages(way.stages...)
				run.ran("W-1", way.workflow, way.source)
				if failure, err := run.core.MirroringFailure(t.Context(), made.Reference); err != nil || failure != "" {
					t.Errorf("%s shows the failure %q (%v), want none", made.Reference, failure, err)
				}
			})
		}
	}
}

// retry-creates-one-work-item, a repeated call (UI-Q31; decision 0097): the
// Dispatcher sends its call again as if the response was lost, and calls again
// under the same key, in the same Turn and in a later one. Every answer names the
// one Work Item, which was started once, and which has an Issue exactly when its
// source has.
func TestARepeatedCallCreatesOneWorkItem(t *testing.T) {
	t.Parallel()
	for name, linked := range map[string]bool{"without a Linked Issue": false, "with a Linked Issue": true} {
		creatingScenario(t, "retry-creates-one-work-item/create_work_item/the call is repeated "+name, func(t *testing.T, run *creatingRun) {
			run.Script(dispatcher, createNative(), scriptedagent.Retry(), createNative(), scriptedagent.Finish("dispatched", dispatchedSum))
			run.Script(baseline.Developer, scriptedagent.Finish("implemented", implementedSum))
			source := run.begin(milestoneFlow, linked)
			run.Script(dispatcher, createNative(), listWorkItems(), scriptedagent.Finish("dispatched", wokenSum))
			run.declared("dispatch")

			made := run.created(1)[0]
			for index, call := range wantToolAnswers(t, run.Run, dispatcher, toolCreateWorkItem, nil, nil, nil, nil) {
				wantNames(t, fmt.Sprintf("the answer to call %d", index+1), call.Text, made.Reference)
			}
			if listed := wantToolAnswers(t, run.Run, dispatcher, toolListWorkItems, nil)[0].Text; strings.Count(listed, `"key"`) != 1 {
				t.Errorf("list_work_items = %s, want S1 alone", listed)
			}
			run.wantWritten(made, nativeTitle, nativeBody)
			run.ran(made.Reference, sliceFlow, repository.AttemptCompleted)
			run.wantStages("dispatch", "implement", "dispatch")
			if linked {
				run.wantSubIssue(made, source, creationWays[1])
			} else {
				run.wantGitHubLeftAlone()
			}
		})
	}
}

// crashes fails one write of the coordinator: the one after as many as after
// says, counted from when counting reports true for the first time.
type crashes struct {
	counting func() bool

	mutex sync.Mutex
	after int
	hit   bool
}

func (crash *crashes) write() error {
	crash.mutex.Lock()
	defer crash.mutex.Unlock()
	if crash.hit || crash.counting == nil || !crash.counting() {
		return nil
	}
	if crash.after > 0 {
		crash.after--
		return nil
	}
	crash.hit = true
	return errStopped
}

func (crash *crashes) happened() bool {
	crash.mutex.Lock()
	defer crash.mutex.Unlock()
	return crash.hit
}

// The repositories whose writes crash.
type (
	crashingItems struct {
		repository.WorkItems
		crash *crashes
	}
	crashingMirroring struct {
		repository.Mirroring
		crash *crashes
	}
	crashingConversation struct {
		repository.Conversation
		crash *crashes
	}
)

func (items crashingItems) Create(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	if err := items.crash.write(); err != nil {
		return repository.WorkItem{}, err
	}
	return items.WorkItems.Create(ctx, item)
}

func (items crashingItems) Save(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	if err := items.crash.write(); err != nil {
		return repository.WorkItem{}, err
	}
	return items.WorkItems.Save(ctx, item)
}

func (items crashingItems) SaveFenced(ctx context.Context, item repository.WorkItem, fence execution.AuthorityFence) (repository.WorkItem, error) {
	if err := items.crash.write(); err != nil {
		return repository.WorkItem{}, err
	}
	return items.WorkItems.SaveFenced(ctx, item, fence)
}

func (mirroring crashingMirroring) Save(ctx context.Context, stored, next repository.MirrorJob) error {
	if err := mirroring.crash.write(); err != nil {
		return err
	}
	return mirroring.Mirroring.Save(ctx, stored, next)
}

func (conversation crashingConversation) Record(ctx context.Context, workItem string, entry repository.Entry) (repository.Entry, error) {
	if err := conversation.crash.write(); err != nil {
		return repository.Entry{}, err
	}
	return conversation.Conversation.Record(ctx, workItem, entry)
}

// retry-creates-one-work-item, a crash between the steps (UI-Q31, Q51; decision
// 0093): Omnigrex stops at each of its writes in turn, from the one after the
// Turn on W-1 that creates the Work Item until nothing is left to do, and starts
// again. There is always one Work Item and one Issue, nested once. Only the
// composed memory target can stop and start again.
func TestACrashCreatesOneWorkItem(t *testing.T) {
	t.Parallel()
	for _, way := range creationWays {
		t.Run("retry-creates-one-work-item/"+way.name+"/a crash", func(t *testing.T) {
			const most = 200
			for after := range most {
				if !crashedAt(t, way, after) {
					if after == 0 {
						t.Fatal("Omnigrex wrote nothing after the Turn on W-1, so it never crashed")
					}
					return
				}
				if t.Failed() {
					t.Fatalf("after a crash at write %d", after+1)
				}
			}
			t.Fatalf("Omnigrex still writes after %d writes", most)
		})
	}
}

// crashedAt plays way, crashes after as many writes as after says, and checks
// what is there in the end. It reports whether there was such a write.
func crashedAt(t *testing.T, way creationWay, after int) bool {
	t.Helper()
	repositories := repositorymemory.New()
	stored := repositories
	crash := &crashes{after: after}
	repositories.WorkItems = crashingItems{repositories.WorkItems, crash}
	repositories.Mirroring = crashingMirroring{repositories.Mirroring, crash}
	repositories.Conversation = crashingConversation{repositories.Conversation, crash}
	composed := &composition{repositories: repositories}
	files := creatingFiles(t)
	files[".omnigrex/team/planner.md"] = plannerProfile
	run, maintainer, source := composedRun(t, composed, files)
	// The writes of a Turn end with it.
	var mutex sync.Mutex
	ended := false
	crash.counting = func() bool {
		mutex.Lock()
		defer mutex.Unlock()
		if ended {
			return true
		}
		id, err := stored.WorkItems.Numbered(context.WithoutCancel(t.Context()), 1)
		if err != nil {
			return false
		}
		item, err := stored.WorkItems.Get(context.WithoutCancel(t.Context()), id)
		ended = err == nil && len(item.Attempts) != 0 && len(item.Attempts[0].Activations) != 0 && item.Attempts[0].Activations[0].Outcome != ""
		return ended
	}
	way.script(run)
	run.AddLabel(maintainer, source, bindingLabelOf(way.workflow))
	for range 3 {
		if err := run.StepOthers(t.Context()); errors.Is(err, errStopped) {
			if err := composed.restart(composed.configure); err != nil {
				t.Fatal(err)
			}
		} else if err != nil {
			t.Fatal(err)
		}
		run.AdvanceClock(5 * time.Minute)
	}
	settleForADay(run)

	items, err := configurabletarget.NativeWorkItems(t.Context(), stored)
	if err != nil {
		t.Fatal(err)
	}
	issues := createdOnGitHub(t, run)
	if way.workflow == milestoneFlow && len(items) > 1 {
		wantNames(t, "create_work_item", wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, nil)[0].Text, items[1].Reference)
	}
	if len(items) != 2 || len(issues) != 1 || items[1].LinkedIssue != issues[0] || !slices.Equal(run.GitHub().SubIssues(source), issues) {
		t.Errorf("Work Items = %q, Issues that Omnigrex created = %v, sub-issues = %v, want one Work Item from W-1 with the one Issue, nested once", describedItems(items), issues, run.GitHub().SubIssues(source))
	}
	if stages := admittedStages(run); !slices.Equal(slices.Sorted(slices.Values(stages)), way.stages) {
		t.Errorf("admitted Stages = %q, want %q", stages, way.stages)
	}
	return crash.happened()
}
