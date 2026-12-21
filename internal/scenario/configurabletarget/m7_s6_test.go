package configurabletarget_test

// M7 slice S6 "Pinned plans" (M7 plan section 2: M7-Q29, Q34, Q35, Q42,
// Q65, with Q14 for nesting; design section 3.8; decision 0100). The
// scenarios run on every target (memory, and postgres in the integration
// tier, where the pins live in PostgreSQL). They are written from the plan
// before the implementation.
//
// Expected behaviour of the targets:
//
//   - When create_work_item creates a Work Item, the coordinator pins, by
//     reference, the Source Work Item's latest own plan revision, if any,
//     and every pin the source holds, to the root, at the revisions the
//     source pinned; a source without its own plan passes its chain on
//     unchanged (M7-Q34, Q42). A later revision of a source never changes
//     an existing pin; Work Items started after it pin the newer revision
//     (M7-Q34).
//   - get_plan, in every Role's policy, returns without arguments an index
//     of the Work Item's own revisions and its pinned chain, nearest first,
//     each with its Issue, revision, and commit, plus the text of the Work
//     Item's own latest plan; with a level or a revision it returns that
//     plan's text, one plan per call (M7-Q34, Q42).
//   - Nesting is allowed and governed only by started_by and its caps; a
//     Work Item has at most one source (M7-Q14).
//
// The scenarios name a plan revision as the coordinator numbers it, P1,
// P2, ... (M6-Q6), and its commit as the default-branch commit its Planner
// Turn investigated, the Turn's checkout. A call with a level counts the
// pinned chain of the index from its nearest entry, level 1; the
// scenarios use levels only where the nearest entry is the direct source,
// so counting plans or counting sources gives the same plan. A call with a
// revision names one of the Work Item's own revisions as the index does,
// "P1".
//
// The tool's name is the plan's; the scenarios call it by name through the
// generic read path (scriptedagent.Read), so the package compiles before
// the tool exists.

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

const (
	// toolGetPlan is the tool, in every Role's policy, that reads the Work
	// Item's own plans and its pinned chain (M7-Q34, Q42).
	toolGetPlan = "get_plan"

	// The Agent Profiles of the Started Work Items' Stages, one per
	// Workflow and Role, so each tool call names the Work Item it reads
	// from.
	slicePlanner    = "slice-planner"
	sliceDispatcher = "slice-dispatcher"
	taskDispatcher  = "task-dispatcher"

	taskLabel = "omnigrex:workflow:task"

	// The plans. Each holds one phrase that names it, of plain words, so
	// it reads the same in any rendering of a tool result.
	rootPlanOne  = "## Milestone\n\nMilestone plan one: deliver the greeting in two slices.\n"
	rootPlanTwo  = "## Milestone\n\nMilestone plan two: deliver the greeting in three slices.\n"
	slicePlanOne = "## Slice\n\nSlice plan one: write the greeting file.\n"
	slicePlanTwo = "## Slice\n\nSlice plan two: write and link the greeting file.\n"
)

// planPhrase is the phrase that names plan.
func planPhrase(plan string) string {
	lines := strings.Split(strings.TrimSpace(plan), "\n")
	return lines[len(lines)-1]
}

// s6Milestone plans the milestone on workflow.started and again on
// /omnigrex replan, and dispatches on /omnigrex dispatch. Neither outcome
// ends the Attempt, so each command wakes its Stage again.
const s6Milestone = `version: 1
stages:
  planning:
    profile: planner
    instructions: Investigate the milestone and write its plan.
    inputs: [issue]
    max_activations_per_attempt: 5
    triggers:
      - omnigrex_event: workflow.started
      - github_command: replan
    outcomes:
      planned:
        kind: plan_published
  dispatch:
    profile: dispatcher
    instructions: Start the Work Items of the plan that can start now.
    inputs: [issue]
    max_activations_per_attempt: 5
    triggers:
      - github_command: dispatch
    outcomes:
      dispatched:
        kind: done
`

// s6Slice, which milestone starts, plans its slice on workflow.started and
// again on /omnigrex replan, and dispatches on /omnigrex dispatch.
const s6Slice = `version: 1
started_by:
  - workflow: milestone
    max_per_source: 5
stages:
  planning:
    profile: slice-planner
    instructions: Investigate the slice and write its plan.
    inputs: [issue]
    max_activations_per_attempt: 5
    triggers:
      - omnigrex_event: workflow.started
      - github_command: replan
    outcomes:
      planned:
        kind: plan_published
  dispatch:
    profile: slice-dispatcher
    instructions: Start the tasks of the slice plan.
    inputs: [issue]
    max_activations_per_attempt: 5
    triggers:
      - github_command: dispatch
    outcomes:
      dispatched:
        kind: done
`

// s6Task, which slice starts, has no plan of its own: its one Dispatcher
// Stage starts leaves on workflow.started.
const s6Task = `version: 1
started_by:
  - workflow: slice
    max_per_source: 5
stages:
  dispatch:
    profile: task-dispatcher
    instructions: Start the leaves of the task.
    inputs: [issue]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      dispatched:
        kind: done
        ends_attempt: true
`

// s6Leaf, which task starts at most once per task, implements on
// workflow.started.
const s6Leaf = `version: 1
started_by:
  - workflow: task
    max_per_source: 1
stages:
  implement:
    profile: developer
    instructions: Implement the Issue.
    inputs: [issue]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      implemented:
        kind: done
        ends_attempt: true
`

// s6Files are the Profiles and the four Workflows of the scenarios.
func s6Files() map[string]string {
	// profile is the Profile base, named from, renamed to name.
	profile := func(base, from, name string) string {
		return strings.Replace(base, "name: "+from+"\n", "name: "+name+"\n", 1)
	}
	return map[string]string{
		".omnigrex/team/planner.md":          plannerProfile,
		".omnigrex/team/dispatcher.md":       dispatcherProfile,
		".omnigrex/team/slice-planner.md":    profile(plannerProfile, planner, slicePlanner),
		".omnigrex/team/slice-dispatcher.md": profile(dispatcherProfile, dispatcher, sliceDispatcher),
		".omnigrex/team/task-dispatcher.md":  profile(dispatcherProfile, dispatcher, taskDispatcher),
		".omnigrex/workflows/milestone.yaml": s6Milestone,
		".omnigrex/workflows/slice.yaml":     s6Slice,
		".omnigrex/workflows/task.yaml":      s6Task,
		".omnigrex/workflows/leaf.yaml":      s6Leaf,
	}
}

// getPlan is a get_plan call with arguments, none for the index.
func getPlan(arguments map[string]any) scriptedagent.Intent {
	if arguments == nil {
		arguments = map[string]any{}
	}
	return scriptedagent.Read(toolGetPlan, arguments)
}

// planned is a Planner's plan_published declaration with plan.
func planned(plan string) scriptedagent.Intent {
	return scriptedagent.FinishWithOutput("planned", "Planned the work.", plan)
}

// omnigrexCommand comments the /omnigrex command on the Issue number as the
// maintainer and runs to quiescence.
func omnigrexCommand(run *scenario.Run, maintainer fakegithub.User, number int, line string) {
	run.Comment(maintainer, number, "/omnigrex "+line)
	run.Step()
	settle(run)
}

// advanceDefaultBranch commits a file onto the default branch, so the
// next Planner Turn investigates another commit than the one before.
func advanceDefaultBranch(run *scenario.Run, maintainer fakegithub.User, name string) {
	run.CommitDefaultBranch(maintainer, map[string]string{"docs/" + name + ".md": "Notes for " + name + ".\n"})
}

// checkoutsOf are the commits the Turns of profile checked out, in order.
func checkoutsOf(run *scenario.Run, profile string) []string {
	checkouts := run.AgentCheckouts()
	var found []string
	for index, turn := range run.AgentTurns() {
		if turn.Profile == profile {
			found = append(found, checkouts[index])
		}
	}
	return found
}

// wantCheckouts returns the commits of the Turns of profile, wanting
// count of them.
func wantCheckouts(t *testing.T, run *scenario.Run, profile string, count int) []string {
	t.Helper()
	checkouts := checkoutsOf(run, profile)
	if len(checkouts) != count {
		t.Fatalf("the Turns of %s checked out %q, want %d Turns", profile, checkouts, count)
	}
	return checkouts
}

// wantDistinctCommits stops the scenario unless commits differ: the index
// checks tell the entries apart by their commits.
func wantDistinctCommits(t *testing.T, commits ...string) {
	t.Helper()
	seen := map[string]bool{}
	for _, commit := range commits {
		if commit == "" || seen[commit] {
			t.Fatalf("plan commits %q, want distinct commits: the scenario advances the default branch between Planner Turns", commits)
		}
		seen[commit] = true
	}
}

// wantPlanCalls returns the get_plan calls of profile, wanting count of
// them, every one answered.
func wantPlanCalls(t *testing.T, run *scenario.Run, profile string, count int) []string {
	t.Helper()
	calls := toolResults(run, profile, toolGetPlan)
	if len(calls) != count {
		t.Fatalf("get_plan calls of %s = %+v, want %d", profile, calls, count)
	}
	texts := make([]string, 0, len(calls))
	failed := false
	for index, call := range calls {
		if call.Status != scriptedagent.Succeeded {
			t.Errorf("get_plan call %d of %s = %s %q, want an answer: get_plan is in every Role's policy (M7-Q34)", index, profile, call.Status, call.Text)
			failed = true
		}
		texts = append(texts, call.Text)
	}
	if failed {
		t.FailNow()
	}
	return texts
}

// planEntry is one plan of a get_plan index: its Issue, its revision
// number, and the commit its Planner Turn investigated.
type planEntry struct {
	issue, revision int
	commit          string
}

// namesIssue matches a reference to Issue number in a tool result: #N,
// its URL, or a JSON member that names an Issue or its number.
func namesIssue(number int) *regexp.Regexp {
	return regexp.MustCompile(fmt.Sprintf(`#%d\b|/issues/%d\b|"[a-z_]*(number|issue)"\s*:\s*%d\b|(?i)issue\W{0,3}%d\b`, number, number, number, number))
}

// wantPlanIndex checks the get_plan index in text: each own revision and
// each pinned plan is listed with its Issue, revision, and commit, the own
// revisions first, and the pinned chain after them, nearest first (M7-Q42).
// The entries are told apart by their commits: an entry's Issue and
// revision are looked for between the commits of the entries around it.
func wantPlanIndex(t *testing.T, label, text string, own, pinned []planEntry) {
	t.Helper()
	type located struct {
		entry planEntry
		at    int
	}
	var all []located
	ownEnd, pinnedAt := -1, -1
	for index, entry := range append(slices.Clone(own), pinned...) {
		at := strings.Index(text, entry.commit)
		if at < 0 {
			t.Errorf("%s: the get_plan index names no commit %s of #%d P%d:\n%s", label, entry.commit, entry.issue, entry.revision, text)
			continue
		}
		all = append(all, located{entry, at})
		if index < len(own) {
			ownEnd = max(ownEnd, at)
			continue
		}
		if at <= pinnedAt {
			t.Errorf("%s: the pinned plan #%d P%d is listed before a nearer one, want the pinned chain nearest first:\n%s", label, entry.issue, entry.revision, text)
		}
		if at < ownEnd {
			t.Errorf("%s: the pinned plan #%d P%d is listed before an own revision, want the own revisions first:\n%s", label, entry.issue, entry.revision, text)
		}
		pinnedAt = at
	}
	slices.SortFunc(all, func(a, b located) int { return a.at - b.at })
	for index, current := range all {
		from, to := 0, len(text)
		if index > 0 {
			from = all[index-1].at + len(all[index-1].entry.commit)
		}
		if index+1 < len(all) {
			to = all[index+1].at
		}
		segment := text[from:to]
		if !namesIssue(current.entry.issue).MatchString(segment) {
			t.Errorf("%s: the get_plan index lists the commit %s without its Issue #%d:\n%s", label, current.entry.commit, current.entry.issue, text)
		}
		if !recordedRevision(current.entry.revision).MatchString(segment) {
			t.Errorf("%s: the get_plan index lists the commit %s of #%d without its revision P%d:\n%s", label, current.entry.commit, current.entry.issue, current.entry.revision, text)
		}
	}
}

// wantNotListed checks that the get_plan answer text names none of
// commits: those plans are not pinned.
func wantNotListed(t *testing.T, label, text string, commits ...string) {
	t.Helper()
	for _, commit := range commits {
		if strings.Contains(text, commit) {
			t.Errorf("%s: the get_plan answer names the commit %s of a plan that is not pinned:\n%s", label, commit, text)
		}
	}
}

// wantPlanText checks that the get_plan answer text holds the plan want
// and none of the plans others: one plan per call (section 3.8).
func wantPlanText(t *testing.T, label, text, want string, others ...string) {
	t.Helper()
	if !strings.Contains(text, planPhrase(want)) {
		t.Errorf("%s: the get_plan answer does not hold the plan %q:\n%s", label, planPhrase(want), text)
	}
	for _, other := range others {
		if strings.Contains(text, planPhrase(other)) {
			t.Errorf("%s: the get_plan answer holds the plan %q too, want one plan per call:\n%s", label, planPhrase(other), text)
		}
	}
}

// createdNumber is the number of the Issue the Developer App created with
// title.
func createdNumber(t *testing.T, run *scenario.Run, title string) int {
	t.Helper()
	created, _ := createdIssues(t, run)
	for _, issue := range created {
		if issue.Title == title {
			return issue.Number
		}
	}
	t.Fatalf("Issues the Developer App created = %s, want one titled %q", describedIssues(created), title)
	return 0
}

// wantStartedFrom checks that the Issue number says it was started from
// its one source, the Issue source (M7-Q14).
func wantStartedFrom(t *testing.T, run *scenario.Run, number, source int) {
	t.Helper()
	created, _ := createdIssues(t, run)
	for _, issue := range created {
		if issue.Number != number {
			continue
		}
		body := published(issue.Body)
		if !regexp.MustCompile(fmt.Sprintf(`(?m)^\W*Started from #%d\b`, source)).MatchString(body) {
			t.Errorf("the body of #%d has no line \"Started from #%d\":\n%s", number, source, body)
		}
		for other := 1; other < number; other++ {
			if other != source && regexp.MustCompile(fmt.Sprintf(`(?m)^\W*Started from #%d\b`, other)).MatchString(body) {
				t.Errorf("the body of #%d says it was started from #%d too, want its one source #%d:\n%s", number, other, source, body)
			}
		}
	}
}

// startMilestonePlanned binds the milestone Issue source, whose Planner
// declares rootPlanOne as its P1, and runs to quiescence.
func startMilestonePlanned(t *testing.T, run *scenario.Run, maintainer fakegithub.User, source int) {
	t.Helper()
	run.Script(planner, planned(rootPlanOne))
	run.AddLabel(maintainer, source, milestoneLabel)
	run.Step()
	wantBound(t, run)
	settle(run)
}

// started-item-pins-source-plan-chain (M7-Q42, Q34, Q14, Q29; section
// 3.8): the milestone #1 plans P1 and starts the slice #2, which plans its
// own P1. The milestone then replans P2. The slice starts the task #3,
// which has no plan of its own, and the task starts the leaf #4: nesting
// is allowed where started_by admits the caller's Workflow and within its
// cap, which counts the task's own Started Work Items, and each Started
// Work Item names its one source. The task pins the slice's P1 and
// inherits the milestone's P1 that the slice pinned, not the milestone's
// newer P2; the leaf inherits the task's chain unchanged. get_plan with
// level 1 reads the slice's plan and with level 2 the milestone's pinned
// P1, one plan per call.
func TestStartedItemPinsSourcePlanChain(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, source := m7Run(t, target, s6Files())
		startMilestonePlanned(t, run, maintainer, source)

		advanceDefaultBranch(run, maintainer, "slice")
		run.Script(dispatcher, createWorkItem("S1", "slice", "S1: The greeting", "Write the greeting file."), scriptedagent.Finish("dispatched", dispatchedSum))
		run.Script(slicePlanner, planned(slicePlanOne))
		omnigrexCommand(run, maintainer, source, "dispatch")
		slice := createdNumber(t, run, "S1: The greeting")

		advanceDefaultBranch(run, maintainer, "replan")
		run.Script(planner, planned(rootPlanTwo))
		omnigrexCommand(run, maintainer, source, "replan")

		run.Script(sliceDispatcher, createWorkItem("T1", "task", "T1: The greeting task", "Split the greeting file."), scriptedagent.Finish("dispatched", dispatchedSum))
		run.Script(taskDispatcher,
			getPlan(nil),
			getPlan(map[string]any{"level": 1}),
			getPlan(map[string]any{"level": 2}),
			createWorkItem("X1", "slice", "X1: Not admitted", "slice admits only milestone."),
			createWorkItem("L1", "leaf", "L1: The greeting leaf", "Write the first line."),
			createWorkItem("L2", "leaf", "L2: Over the cap", "leaf admits one per task."),
			scriptedagent.Finish("dispatched", dispatchedSum))
		run.Script(baseline.Developer, getPlan(nil), scriptedagent.Finish("implemented", "Implemented the leaf."))
		omnigrexCommand(run, maintainer, slice, "dispatch")
		task := createdNumber(t, run, "T1: The greeting task")
		leaf := createdNumber(t, run, "L1: The greeting leaf")

		// Nesting (M7-Q14): each Started Work Item names its one source,
		// and started_by and its cap govern the nested calls.
		wantStartedFrom(t, run, slice, source)
		wantStartedFrom(t, run, task, slice)
		wantStartedFrom(t, run, leaf, task)
		wantToolAnswers(t, run, taskDispatcher, toolCreateWorkItem,
			regexp.MustCompile(`(?is)slice.*(started_by|admit)|(started_by|admit).*slice`),
			nil,
			regexp.MustCompile(`(?i)max_per_source|at most|limit`))
		if created, _ := createdIssues(t, run); len(created) != 3 {
			t.Errorf("Issues the Developer App created = %s, want the slice, the task, and the leaf", describedIssues(created))
		}
		wantIssueAdmissions(t, run,
			fmt.Sprintf("planning PLANNER #%d", source),
			fmt.Sprintf("dispatch DISPATCHER #%d", source),
			fmt.Sprintf("planning PLANNER #%d", slice),
			fmt.Sprintf("planning PLANNER #%d", source),
			fmt.Sprintf("dispatch DISPATCHER #%d", slice),
			fmt.Sprintf("dispatch DISPATCHER #%d", task),
			fmt.Sprintf("implement DEVELOPER #%d", leaf))

		roots := wantCheckouts(t, run, planner, 2)
		rootOne, rootTwo := roots[0], roots[1]
		sliceOne := wantCheckouts(t, run, slicePlanner, 1)[0]
		wantDistinctCommits(t, rootOne, rootTwo, sliceOne)
		chain := []planEntry{{slice, 1, sliceOne}, {source, 1, rootOne}}

		taskCalls := wantPlanCalls(t, run, taskDispatcher, 3)
		wantPlanIndex(t, "the task's index", taskCalls[0], nil, chain)
		wantNotListed(t, "the task's index", taskCalls[0], rootTwo)
		wantPlanText(t, "the task's level 1", taskCalls[1], slicePlanOne, rootPlanOne, rootPlanTwo)
		wantPlanText(t, "the task's level 2", taskCalls[2], rootPlanOne, rootPlanTwo, slicePlanOne)

		leafCalls := wantPlanCalls(t, run, baseline.Developer, 1)
		wantPlanIndex(t, "the leaf's index", leafCalls[0], nil, chain)
		wantNotListed(t, "the leaf's index", leafCalls[0], rootTwo)
	})
}

// replan-keeps-existing-pins (M7-Q34, Q42; section 3.8): the milestone #1
// plans P1 and starts S1, which pins P1. The milestone replans P2 and
// starts S2, which pins P2 and not P1. Afterwards S1 still pins P1: its
// index lists the milestone's P1 with its commit, and level 1 reads P1's
// text, not P2's.
func TestReplanKeepsExistingPins(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, source := m7Run(t, target, s6Files())
		startMilestonePlanned(t, run, maintainer, source)

		advanceDefaultBranch(run, maintainer, "first-slice")
		run.Script(dispatcher, createWorkItem("S1", "slice", "S1: The greeting", "Write the greeting file."), scriptedagent.Finish("dispatched", dispatchedSum))
		run.Script(slicePlanner, getPlan(nil), getPlan(map[string]any{"level": 1}), planned(slicePlanOne))
		omnigrexCommand(run, maintainer, source, "dispatch")
		first := createdNumber(t, run, "S1: The greeting")

		advanceDefaultBranch(run, maintainer, "replan")
		run.Script(planner, planned(rootPlanTwo))
		omnigrexCommand(run, maintainer, source, "replan")

		run.Script(dispatcher, createWorkItem("S2", "slice", "S2: The link", "Link the greeting file."), scriptedagent.Finish("dispatched", dispatchedSum))
		run.Script(slicePlanner, getPlan(nil), getPlan(map[string]any{"level": 1}), planned(slicePlanTwo))
		omnigrexCommand(run, maintainer, source, "dispatch")
		second := createdNumber(t, run, "S2: The link")

		run.Script(sliceDispatcher, getPlan(nil), getPlan(map[string]any{"level": 1}), scriptedagent.Finish("dispatched", dispatchedSum))
		omnigrexCommand(run, maintainer, first, "dispatch")

		wantIssueAdmissions(t, run,
			fmt.Sprintf("planning PLANNER #%d", source),
			fmt.Sprintf("dispatch DISPATCHER #%d", source),
			fmt.Sprintf("planning PLANNER #%d", first),
			fmt.Sprintf("planning PLANNER #%d", source),
			fmt.Sprintf("dispatch DISPATCHER #%d", source),
			fmt.Sprintf("planning PLANNER #%d", second),
			fmt.Sprintf("dispatch DISPATCHER #%d", first))

		roots := wantCheckouts(t, run, planner, 2)
		rootOne, rootTwo := roots[0], roots[1]
		sliceCommits := wantCheckouts(t, run, slicePlanner, 2)
		wantDistinctCommits(t, rootOne, rootTwo, sliceCommits[0])

		calls := wantPlanCalls(t, run, slicePlanner, 4)
		wantPlanIndex(t, "S1's index at its start", calls[0], nil, []planEntry{{source, 1, rootOne}})
		wantNotListed(t, "S1's index at its start", calls[0], rootTwo)
		wantPlanText(t, "S1's level 1 at its start", calls[1], rootPlanOne, rootPlanTwo)

		wantPlanIndex(t, "S2's index", calls[2], nil, []planEntry{{source, 2, rootTwo}})
		wantNotListed(t, "S2's index", calls[2], rootOne)
		wantPlanText(t, "S2's level 1", calls[3], rootPlanTwo, rootPlanOne)

		later := wantPlanCalls(t, run, sliceDispatcher, 2)
		wantPlanIndex(t, "S1's index after the replan", later[0], []planEntry{{first, 1, sliceCommits[0]}}, []planEntry{{source, 1, rootOne}})
		wantNotListed(t, "S1's index after the replan", later[0], rootTwo)
		wantPlanText(t, "S1's level 1 after the replan", later[1], rootPlanOne, rootPlanTwo)
	})
}

// get-plan-returns-index-and-own-plan (M7-Q42, Q34; section 3.8): the
// slice #2 started from the milestone #1, whose P1 it pins, plans P1 and,
// on /omnigrex replan, P2. Its Planner, before declaring P2, and its
// Dispatcher afterwards call get_plan without arguments: the index lists
// the own revisions, each with its Issue, revision, and commit, then the
// pinned milestone P1, and holds the text of the slice's own latest plan
// only. With revision P1 it returns the slice's P1 and with level 1 the
// milestone's P1, one plan per call. A Planner, a Dispatcher, and (in
// started-item-pins-source-plan-chain) a Developer may call it; the
// internal/role test of the same name checks every Role's policy.
func TestGetPlanReturnsIndexAndOwnPlan(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, source := m7Run(t, target, s6Files())
		startMilestonePlanned(t, run, maintainer, source)

		advanceDefaultBranch(run, maintainer, "slice")
		run.Script(dispatcher, createWorkItem("S1", "slice", "S1: The greeting", "Write the greeting file."), scriptedagent.Finish("dispatched", dispatchedSum))
		run.Script(slicePlanner, planned(slicePlanOne))
		omnigrexCommand(run, maintainer, source, "dispatch")
		slice := createdNumber(t, run, "S1: The greeting")

		advanceDefaultBranch(run, maintainer, "slice-replan")
		run.Script(slicePlanner, getPlan(nil), planned(slicePlanTwo))
		omnigrexCommand(run, maintainer, slice, "replan")

		run.Script(sliceDispatcher,
			getPlan(nil),
			getPlan(map[string]any{"revision": "P1"}),
			getPlan(map[string]any{"level": 1}),
			scriptedagent.Finish("dispatched", dispatchedSum))
		omnigrexCommand(run, maintainer, slice, "dispatch")

		wantIssueAdmissions(t, run,
			fmt.Sprintf("planning PLANNER #%d", source),
			fmt.Sprintf("dispatch DISPATCHER #%d", source),
			fmt.Sprintf("planning PLANNER #%d", slice),
			fmt.Sprintf("planning PLANNER #%d", slice),
			fmt.Sprintf("dispatch DISPATCHER #%d", slice))

		rootOne := wantCheckouts(t, run, planner, 1)[0]
		own := wantCheckouts(t, run, slicePlanner, 2)
		sliceOne, sliceTwo := own[0], own[1]
		wantDistinctCommits(t, rootOne, sliceOne, sliceTwo)
		pinned := []planEntry{{source, 1, rootOne}}

		before := wantPlanCalls(t, run, slicePlanner, 1)
		wantPlanIndex(t, "the Planner's index", before[0], []planEntry{{slice, 1, sliceOne}}, pinned)
		wantPlanText(t, "the Planner's index", before[0], slicePlanOne, rootPlanOne)

		calls := wantPlanCalls(t, run, sliceDispatcher, 3)
		wantPlanIndex(t, "the Dispatcher's index", calls[0], []planEntry{{slice, 2, sliceTwo}, {slice, 1, sliceOne}}, pinned)
		wantPlanText(t, "the Dispatcher's index", calls[0], slicePlanTwo, slicePlanOne, rootPlanOne)
		wantPlanText(t, "revision P1", calls[1], slicePlanOne, slicePlanTwo, rootPlanOne)
		wantPlanText(t, "level 1", calls[2], rootPlanOne, slicePlanOne, slicePlanTwo)
	})
}
