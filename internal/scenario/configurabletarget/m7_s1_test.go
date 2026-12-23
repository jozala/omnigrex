package configurabletarget_test

// M7 slice S1 "Dispatcher starts a Work Item" (M7 plan section 2: M7-Q2,
// Q4, Q6, Q7, Q11 to Q15, Q18, Q19, Q21 to Q23, Q41, Q49, Q71, Q77; design
// sections 3.1 to 3.3). The scenarios run on every target (memory, and
// postgres in the integration tier, where the link lives in PostgreSQL).
// They are written from the plan before the implementation.
//
// Expected behaviour of the targets:
//
//   - DISPATCHER is a Role of the built-in catalog. A Dispatcher Profile
//     allows no edit or write; its Role Policy holds create_work_item, the
//     Issue read tools, post_message, the clarification tools, and
//     complete_stage, and no repository write (M7-Q18, Q19). It may declare
//     done, needs_human_input, and blocked, never plan_published (M7-Q21).
//     Only the Dispatcher holds create_work_item (M7-Q11).
//   - create_work_item(key, workflow, title, body, labels?) creates an Issue
//     in the Source Work Item's repository through the Developer App and
//     binds it to the named Workflow in one call, starting its first
//     Attempt at the Stage of workflow.started (M7-Q12, Q13, Q22). The new
//     Issue carries a "Started from #N" line, the body rendered like a Stage
//     output, a hidden Omnigrex marker, the given labels, and the
//     Workflow's binding label; the Source Issue gets a comment that links
//     it (M7-Q22, Q71). The label event that Omnigrex causes binds nothing
//     (M7-Q41).
//   - The same key with the same content returns the existing Started Work
//     Item, also after a lost response; with different content it is
//     refused (M7-Q6, Q22). A label Omnigrex owns, an indicator, a body too
//     large to publish, a missing Workflow, a started_by that does not admit
//     the caller's Workflow, and a reached max_per_source are each refused
//     with the reason before anything is created (M7-Q22, Q23, Q49).
//   - started_by lists github_label and workflow entries with a required
//     max_per_source; without github_label a human binding label is
//     rejected with the reason; a workflow entry naming a Workflow absent
//     from the default branch fails validation (M7-Q23, Q49).
//   - Re-adding the binding label to a dormant Started Work Item restarts it
//     with its link, without a started_by check (M7-Q71); a human rebinding
//     to another Workflow keeps the link and is admitted like any human
//     binding (M7-Q77). The link of S1 is observable through create_work_item
//     itself: the same key still returns the same Started Work Item.
//
// The tool's name and arguments are the plan's; the scenarios call it by
// name through the generic tool-call path (scriptedagent.Invoke), so the
// package compiles before the tool exists.

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

const (
	// toolCreateWorkItem is the Dispatcher's tool that creates and binds a
	// Started Work Item (M7-Q22).
	toolCreateWorkItem = "create_work_item"

	// dispatcher is the scenario's Dispatcher Agent Profile (M7-Q18).
	dispatcher        = "dispatcher"
	dispatcherProfile = "---\nname: dispatcher\nrole: DISPATCHER\nruntime: pi-rpc/v2\nmodel: scripted/agent\npermissions:\n  read: allow\n---\nAct as the Dispatcher of the scenario repository.\n"

	// The Workflows of the scenarios and their binding labels.
	milestoneLabel = "omnigrex:workflow:milestone"
	sliceLabel     = "omnigrex:workflow:slice"
	featureLabel   = "omnigrex:workflow:feature"
	runLabel       = "omnigrex:run"

	// sliceIndicator is the idle indicator of the slice Definition.
	sliceIndicator = "slice:idle"
	// sliceWorkLabel is a repository label of the Started Work Items.
	sliceWorkLabel = "slice-work"

	sliceTitle = "S1: Add the greeting file"
	// sliceBody is the body the Dispatcher writes: Markdown with a command
	// line and mentions, of the Source Issue's author alice and of a
	// stranger.
	sliceBody     = "## Slice one\n\nAdd the greeting file.\n\n/omnigrex run\n\nThanks @alice; not @octocat."
	dispatchedSum = "Started the slices that can start now."
	finishedSum   = "Every slice is started."
)

// milestoneDefinition is one Dispatcher Stage that workflow.started and the
// /omnigrex dispatch command activate. Its dispatched outcome leaves the
// Attempt idle, so a later command wakes the Dispatcher again; its
// finished outcome ends the Attempt.
const milestoneDefinition = `version: 1
stages:
  dispatch:
    profile: dispatcher
    instructions: Start the Work Items of the plan that can start now.
    inputs: [work_item]
    max_activations_per_attempt: 5
    triggers:
      - omnigrex_event: workflow.started
      - omnigrex_action: dispatch
        description: Runs dispatch.
    outcomes:
      dispatched:
        kind: done
        description: Declare when you started every Work Item that can start now.
      finished:
        kind: done
        ends_attempt: true
      needs_input:
        kind: needs_human_input
      blocked:
        kind: blocked
`

// startedBy is a started_by member with entries, each a YAML list item.
func startedBy(entries ...string) string {
	member := "started_by:\n"
	for _, entry := range entries {
		member += "  - " + entry + "\n"
	}
	return member
}

const (
	// byLabel admits a human binding label.
	byLabel = "github_label"
	// byMilestone admits Work Items that the milestone Workflow starts, at
	// most five per Source Work Item.
	byMilestone = "workflow: milestone\n    max_per_source: 5"
)

// startedDefinition is a Workflow of one Developer Stage named stage, which
// workflow.started activates, with the members before its states and
// stages, such as started_by. Its implemented outcome ends the Attempt.
func startedDefinition(stage, members string) string {
	return "version: 1\n" + members + `states:
  idle: {github_label: ` + sliceIndicator + `}
stages:
  ` + stage + `:
    profile: developer
    instructions: Implement the Issue.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      implemented:
        kind: done
        ends_attempt: true
      blocked:
        kind: blocked
`
}

// sliceDefinition is the slice Workflow, whose first Stage is implement.
func sliceDefinition(members string) string { return startedDefinition("implement", members) }

// featureDefinition is the feature Workflow, whose first Stage is build.
func featureDefinition(members string) string {
	return strings.Replace(startedDefinition("build", members), sliceIndicator, "feature:idle", 1)
}

// m7Files are the Dispatcher Profile, the milestone Workflow, and the
// slice Workflow with sliceMembers, with the other Definitions by
// Workflow name.
func m7Files(sliceMembers string, others map[string]string) map[string]string {
	files := map[string]string{
		".omnigrex/team/dispatcher.md":       dispatcherProfile,
		".omnigrex/workflows/milestone.yaml": milestoneDefinition,
		".omnigrex/workflows/slice.yaml":     sliceDefinition(sliceMembers),
	}
	for name, content := range others {
		files[".omnigrex/workflows/"+name+".yaml"] = content
	}
	return files
}

// m7Run starts a Run of files on target with the default Profiles, and the
// Issue #1, opened by the maintainer alice.
func m7Run(t *testing.T, target newTarget, files map[string]string) (*scenario.Run, fakegithub.User, int) {
	t.Helper()
	return v2Run(t, target, files)
}

// startMilestone binds the Source Issue to the milestone Workflow and runs
// to quiescence.
func startMilestone(t *testing.T, run *scenario.Run, maintainer fakegithub.User, source int) {
	t.Helper()
	run.AddLabel(maintainer, source, milestoneLabel)
	run.Step()
	wantBound(t, run)
	settle(run)
}

// createWorkItem is the Dispatcher's create_work_item call, under a fresh
// operation, with labels when any are given.
func createWorkItem(key, workflow, title, body string, labels ...string) scriptedagent.Intent {
	return scriptedagent.Invoke(toolCreateWorkItem, createArguments(key, workflow, title, body, labels...))
}

func createArguments(key, workflow, title, body string, labels ...string) map[string]any {
	arguments := map[string]any{"key": key, "workflow": workflow, "title": title, "body": body}
	if len(labels) != 0 {
		list := make([]any, 0, len(labels))
		for _, label := range labels {
			list = append(list, label)
		}
		arguments["labels"] = list
	}
	return arguments
}

// createSlice is the Dispatcher's call that starts the slice S1.
func createSlice() scriptedagent.Intent {
	return createWorkItem("S1", "slice", sliceTitle, sliceBody, sliceWorkLabel)
}

// issueAdmissions describes the admitted Turns as "<Stage> <Role>" with
// the Issue numbers of their issue inputs, such as "implement DEVELOPER #2".
func issueAdmissions(run *scenario.Run) []string {
	var described []string
	for _, admission := range run.Effects().Admissions {
		line := admission.Stage + " " + admission.Role
		for _, input := range admission.Inputs {
			if input.Kind == scenario.InputIssue {
				line += fmt.Sprintf(" #%d", input.Number)
			}
		}
		described = append(described, line)
	}
	return described
}

func wantIssueAdmissions(t *testing.T, run *scenario.Run, want ...string) {
	t.Helper()
	if got := issueAdmissions(run); !slices.Equal(got, want) {
		t.Errorf("admissions:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// mentionsIssue matches a reference to Issue number in a tool result: #N,
// its URL, or a JSON number member.
func mentionsIssue(number int) *regexp.Regexp {
	return regexp.MustCompile(fmt.Sprintf(`#%d\b|/issues/%d\b|"[a-z_]*number"\s*:\s*%d\b`, number, number, number))
}

// wantToolAnswers checks the calls of tool by profile against want, in
// order: nil wants the call to succeed, and a pattern wants it refused
// with a text matching it.
func wantToolAnswers(t *testing.T, run *scenario.Run, profile, tool string, want ...*regexp.Regexp) []toolResult {
	t.Helper()
	calls := toolResults(run, profile, tool)
	if len(calls) != len(want) {
		t.Fatalf("%s calls of %s = %+v, want %d", tool, profile, calls, len(want))
	}
	for index, reason := range want {
		call := calls[index]
		switch {
		case reason == nil && call.Status != scriptedagent.Succeeded:
			t.Errorf("%s call %d of %s = %s %q, want it to succeed", tool, index, profile, call.Status, call.Text)
		case reason != nil && call.Status == scriptedagent.Succeeded:
			t.Errorf("%s call %d of %s succeeded with %q, want it refused with a reason matching %s", tool, index, profile, call.Text, reason)
		case reason != nil && !reason.MatchString(call.Text):
			t.Errorf("%s call %d of %s was refused with %q, want a reason matching %s", tool, index, profile, call.Text, reason)
		}
	}
	return calls
}

// wantRefusedOnly checks that every call of tool by profile was refused.
func wantRefusedOnly(t *testing.T, run *scenario.Run, profile, tool string) {
	t.Helper()
	calls := toolResults(run, profile, tool)
	if len(calls) == 0 {
		t.Errorf("%s never called %s, want a refused call", profile, tool)
	}
	for index, call := range calls {
		if call.Status == scriptedagent.Succeeded {
			t.Errorf("%s call %d of %s succeeded with %q, want it refused", tool, index, profile, call.Text)
		}
	}
}

// admitsNoHuman matches the reason of a rejected human binding label: the
// Workflow's started_by has no github_label, so it admits no human binding.
var admitsNoHuman = regexp.MustCompile(`(?i)github_label|human`)

// startedFrom matches the "Started from #1" line of a Started Work Item's
// Issue body.
var startedFrom = regexp.MustCompile(`(?m)^\W*Started from #1\b`)

// omnigrexCommentsOn are the bodies of the Omnigrex Apps' comments on the
// Issue number.
func omnigrexCommentsOn(t *testing.T, run *scenario.Run, number int) []string {
	t.Helper()
	client, token := developerClient(t, run)
	comments, err := client.ListIssueComments(t.Context(), token, scenario.Owner, scenario.Repository, number)
	if err != nil {
		t.Fatal(err)
	}
	var bodies []string
	for _, comment := range comments {
		if omnigrexApp.MatchString(comment.User.Login) {
			bodies = append(bodies, comment.Body)
		}
	}
	return bodies
}

// labelsOn are the labels of the Issue number.
func labelsOn(run *scenario.Run, number int) []string {
	for _, issue := range run.GitHub().Projection().Issues {
		if issue.Number == number {
			return slices.Clone(issue.Labels)
		}
	}
	return nil
}

// containsFold reports whether labels holds label in any case.
func containsFold(labels []string, label string) bool {
	return slices.ContainsFunc(labels, func(candidate string) bool { return strings.EqualFold(candidate, label) })
}

// wantRejectedBinding checks that the binding label on the Issue number
// started nothing, was removed by Omnigrex, and was reported on the Issue
// with a reason matching every pattern (M7-Q23: as other binding
// rejections are).
func wantRejectedBinding(t *testing.T, run *scenario.Run, number int, label string, admissionsBefore int, patterns ...*regexp.Regexp) {
	t.Helper()
	if admissions := issueAdmissions(run); len(admissions) != admissionsBefore {
		t.Errorf("admissions = %q, want the %d before the rejected binding and none for it", admissions, admissionsBefore)
	}
	if removals := removalsFrom(run, number, label); removals == 0 {
		t.Errorf("Omnigrex did not remove the rejected binding label %s from #%d; labels %q", label, number, labelsOn(run, number))
	}
	reports := omnigrexCommentsOn(t, run, number)
	for _, pattern := range patterns {
		if !slices.ContainsFunc(reports, pattern.MatchString) {
			t.Errorf("Omnigrex comments on #%d = %q, want a report of the rejected binding with a reason matching %s", number, reports, pattern)
		}
	}
}

// dispatcher-starts-admitted-work-item (M7-Q2, Q11 to Q13, Q18, Q19, Q21,
// Q22, Q41, Q71; sections 3.1 and 3.2): a Dispatcher Stage of the
// milestone Workflow calls create_work_item for the slice Workflow, whose
// started_by admits milestone. Calls with a binding label, omnigrex:run, an
// indicator of the slice Definition, or a body too large to publish are
// refused with the reason and create nothing; the Dispatcher's Role Policy
// has no repository write. The valid call creates one Issue through the
// Developer App with the title, a "Started from #1" line, the body
// rendered like a Stage output, a hidden marker, the given label and the
// binding label, links it from the Source Issue, binds it directly, and
// starts the slice's first Stage on it, once: the label event Omnigrex
// caused binds nothing, so it is neither rejected nor removed although
// slice admits no human binding. The Dispatcher's done is accepted. The
// Developer of the Started Work Item cannot call create_work_item.
func TestDispatcherStartsAdmittedWorkItem(t *testing.T) {
	t.Parallel()
	t.Run("the Dispatcher starts a Work Item", func(t *testing.T) {
		onTargets(t, func(t *testing.T, target newTarget) {
			run, maintainer, source := m7Run(t, target, m7Files(startedBy(byMilestone), nil))
			tooLarge := strings.Repeat("Keep the greeting short and friendly.\n", 70_000/38+1)
			run.Script(dispatcher,
				createWorkItem("L1", "slice", sliceTitle, sliceBody, sliceLabel),
				createWorkItem("L2", "slice", sliceTitle, sliceBody, runLabel),
				createWorkItem("L3", "slice", sliceTitle, sliceBody, sliceIndicator),
				createWorkItem("B1", "slice", sliceTitle, tooLarge, sliceWorkLabel),
				scriptedagent.Invoke(mcp.ToolPublishChanges, map[string]any{"message": "A Dispatcher writes no repository content."}),
				createSlice(),
				scriptedagent.Finish("dispatched", dispatchedSum))
			run.Script(baseline.Developer,
				createWorkItem("D1", "slice", "A nested slice", "Started by a Developer."),
				scriptedagent.Finish("implemented", "Implemented the slice."))
			startMilestone(t, run, maintainer, source)

			created := wantOneIssueCreatedAndLinked(t, run)
			calls := wantToolAnswers(t, run, dispatcher, toolCreateWorkItem,
				regexp.MustCompile(`(?i)`+regexp.QuoteMeta(sliceLabel)),
				regexp.MustCompile(`(?i)`+regexp.QuoteMeta(runLabel)),
				regexp.MustCompile(`(?i)`+regexp.QuoteMeta(sliceIndicator)),
				regexp.MustCompile(`(?i)large|limit|bytes`),
				nil)
			if last := calls[len(calls)-1]; last.Status == scriptedagent.Succeeded && !mentionsIssue(created.Number).MatchString(last.Text) {
				t.Errorf("create_work_item answered %q, want it to name the created Issue #%d", last.Text, created.Number)
			}
			wantRefusedOnly(t, run, dispatcher, mcp.ToolPublishChanges)
			wantRefusedOnly(t, run, baseline.Developer, toolCreateWorkItem)
			wantDeclarations(t, run, dispatcher)

			if created.Title != sliceTitle {
				t.Errorf("the Started Work Item's title = %q, want %q", created.Title, sliceTitle)
			}
			if created.State != "open" {
				t.Errorf("the Started Work Item's Issue is %s, want it open", created.State)
			}
			labels := labelNames(created)
			for _, label := range []string{sliceWorkLabel, sliceLabel} {
				if !containsFold(labels, label) {
					t.Errorf("the Started Work Item's labels = %q, want %s among them (M7-Q22, Q71)", labels, label)
				}
			}
			body := published(created.Body)
			if !startedFrom.MatchString(body) {
				t.Errorf("the Started Work Item's body has no line \"Started from #1\":\n%s", body)
			}
			wantMarkdownLines(t, "the Started Work Item's body", body, "## Slice one\n\nAdd the greeting file.")
			if !strings.Contains(created.Body, "<!-- omnigrex") {
				t.Errorf("the Started Work Item's body carries no hidden Omnigrex marker:\n%s", created.Body)
			}
			for _, line := range strings.Split(body, "\n") {
				if strings.HasPrefix(strings.ToLower(strings.TrimSpace(line)), "/omnigrex") {
					t.Errorf("the Started Work Item's body line %q is an /omnigrex command line, want it escaped:\n%s", line, body)
				}
			}
			if !strings.Contains(body, "@alice;") || !strings.Contains(body, "@\u200boctocat.") {
				t.Errorf("the Started Work Item's body = %q, want the Source Issue author's mention live and any other broken", body)
			}

			// Bound directly at creation: the slice's first Stage runs once
			// on the new Issue, and the binding label Omnigrex added stays.
			wantIssueAdmissions(t, run, fmt.Sprintf("dispatch DISPATCHER #%d", source), fmt.Sprintf("implement DEVELOPER #%d", created.Number))
			if removals := removalsFrom(run, created.Number, sliceLabel); removals != 0 {
				t.Errorf("Omnigrex removed the binding label from the Started Work Item %d times, want it kept: its own label event binds nothing (M7-Q41)", removals)
			}
			if !containsFold(labelsOn(run, created.Number), sliceLabel) {
				t.Errorf("the Started Work Item's labels after its Attempt = %q, want the binding label %s kept", labelsOn(run, created.Number), sliceLabel)
			}
		})
	})
	t.Run("plan_published stays Planner-only", func(t *testing.T) {
		onTargets(t, func(t *testing.T, target newTarget) {
			planning := strings.Replace(milestoneDefinition, "      blocked:\n        kind: blocked\n", "      planned:\n        kind: plan_published\n", 1)
			files := m7Files("", nil)
			files[".omnigrex/workflows/milestone.yaml"] = planning
			run, maintainer, source := m7Run(t, target, files)
			run.AddLabel(maintainer, source, milestoneLabel)
			run.Step()
			wantRejectedBinding(t, run, source, milestoneLabel, 0, regexp.MustCompile(`DISPATCHER`), regexp.MustCompile(`plan_published`))
		})
	})
	t.Run("a Dispatcher Profile that allows edits", func(t *testing.T) {
		onTargets(t, func(t *testing.T, target newTarget) {
			files := m7Files("", nil)
			files[".omnigrex/team/dispatcher.md"] = strings.Replace(dispatcherProfile, "  read: allow\n", "  read: allow\n  edit: allow\n", 1)
			run, maintainer, source := m7Run(t, target, files)
			run.AddLabel(maintainer, source, milestoneLabel)
			run.Step()
			wantRejectedBinding(t, run, source, milestoneLabel, 0, regexp.MustCompile(`(?i)\bedit\b`))
		})
	})
}

// dormant closes and reopens the Issue number, which makes its Work Item
// dormant, and removes its binding label label, as a human does before
// adding a binding label again.
func dormant(run *scenario.Run, maintainer fakegithub.User, number int, label string) {
	run.CloseIssue(maintainer, number)
	run.Step()
	run.ReopenIssue(maintainer, number)
	run.Step()
	run.RemoveLabel(maintainer, number, label)
	run.Step()
	settle(run)
}

// redispatch wakes the idle Dispatcher with /omnigrex dispatch, which
// calls create_work_item for S1 again with the same content.
func redispatch(run *scenario.Run, maintainer fakegithub.User, source int) {
	run.Script(dispatcher, createSlice(), scriptedagent.Finish("dispatched", dispatchedSum))
	run.Comment(maintainer, source, "/omnigrex dispatch")
	run.Step()
	settle(run)
}

// wantSameStartedWorkItem checks that the last create_work_item call for
// S1 succeeded with the Started Work Item number and created no Issue: the
// link of S1 to number is unchanged (M7-Q71, Q77).
func wantSameStartedWorkItem(t *testing.T, run *scenario.Run, number int) {
	t.Helper()
	calls := toolResults(run, dispatcher, toolCreateWorkItem)
	if len(calls) == 0 {
		t.Fatal("the Dispatcher made no create_work_item call")
	}
	last := calls[len(calls)-1]
	if last.Status != scriptedagent.Succeeded || !mentionsIssue(number).MatchString(last.Text) {
		t.Errorf("create_work_item for S1 again = %s %q, want the linked Started Work Item #%d", last.Status, last.Text, number)
	}
	if creations := issueCreations(run); len(creations) != 1 {
		t.Errorf("the Developer App's Issue creations = %+v, want only the first", creations)
	}
}

// relabel-restarts-started-item-with-link (M7-Q71, Q23; section 3.3): the
// Started Work Item's Attempt completes, a human closes and reopens its
// Issue, so it is dormant, and adds the slice's binding label again. That
// restarts the slice's first Stage on it without a started_by check, so
// although slice admits no human binding nothing is rejected. Its link is
// kept: the Dispatcher's create_work_item for S1 still returns it, creates
// no Issue, and starts nothing.
func TestRelabelRestartsStartedItemWithLink(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, source := m7Run(t, target, m7Files(startedBy(byMilestone), nil))
		run.Script(dispatcher, createSlice(), scriptedagent.Finish("dispatched", dispatchedSum))
		run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
		startMilestone(t, run, maintainer, source)
		started := wantOneIssueCreatedAndLinked(t, run).Number

		dormant(run, maintainer, started, sliceLabel)
		run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice again."))
		run.AddLabel(maintainer, started, sliceLabel)
		run.Step()
		settle(run)

		dispatch, implement := fmt.Sprintf("dispatch DISPATCHER #%d", source), fmt.Sprintf("implement DEVELOPER #%d", started)
		wantIssueAdmissions(t, run, dispatch, implement, implement)
		if !containsFold(labelsOn(run, started), sliceLabel) {
			t.Errorf("the restarted Work Item's labels = %q, want its binding label %s kept, not rejected", labelsOn(run, started), sliceLabel)
		}

		redispatch(run, maintainer, source)
		wantSameStartedWorkItem(t, run, started)
		wantIssueAdmissions(t, run, dispatch, implement, implement, dispatch)
	})
}

// rebind-to-other-workflow-keeps-link (M7-Q77, Q71; section 3.3): a human
// rebinds the dormant Started Work Item from slice to feature. Without
// started_by, feature admits the human binding and starts its first Stage
// on the Issue, and the link is kept: create_work_item for S1 still
// returns it. With a started_by that has no github_label, the rebinding is
// rejected with the reason.
func TestRebindToOtherWorkflowKeepsLink(t *testing.T) {
	t.Parallel()
	start := func(t *testing.T, target newTarget, featureMembers string) (*scenario.Run, fakegithub.User, int, int) {
		t.Helper()
		run, maintainer, source := m7Run(t, target, m7Files(startedBy(byMilestone), map[string]string{"feature": featureDefinition(featureMembers)}))
		run.Script(dispatcher, createSlice(), scriptedagent.Finish("dispatched", dispatchedSum))
		run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
		startMilestone(t, run, maintainer, source)
		started := wantOneIssueCreatedAndLinked(t, run).Number
		dormant(run, maintainer, started, sliceLabel)
		return run, maintainer, source, started
	}
	t.Run("feature admits a human binding", func(t *testing.T) {
		onTargets(t, func(t *testing.T, target newTarget) {
			run, maintainer, source, started := start(t, target, "")
			run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Built the feature."))
			run.AddLabel(maintainer, started, featureLabel)
			run.Step()
			settle(run)

			dispatch := fmt.Sprintf("dispatch DISPATCHER #%d", source)
			wantIssueAdmissions(t, run, dispatch, fmt.Sprintf("implement DEVELOPER #%d", started), fmt.Sprintf("build DEVELOPER #%d", started))
			labels := labelsOn(run, started)
			if !containsFold(labels, featureLabel) || containsFold(labels, sliceLabel) {
				t.Errorf("the rebound Work Item's labels = %q, want %s and not %s", labels, featureLabel, sliceLabel)
			}

			redispatch(run, maintainer, source)
			wantSameStartedWorkItem(t, run, started)
		})
	})
	t.Run("feature admits no human binding", func(t *testing.T) {
		onTargets(t, func(t *testing.T, target newTarget) {
			run, maintainer, _, started := start(t, target, startedBy(byMilestone))
			run.AddLabel(maintainer, started, featureLabel)
			run.Step()
			settle(run)
			wantRejectedBinding(t, run, started, featureLabel, 2, admitsNoHuman)
		})
	})
}

// create-work-item-retry-returns-same-item (M7-Q6, Q22; section 3.2): the
// same key with the same content returns the existing Started Work Item:
// on a second call, on a retry after GitHub created the Issue but its
// response was lost, and after the Source Issue's linking comment's
// response was lost. Each ends with one Issue, one linking comment, and
// the slice's first Stage started once on it.
func TestCreateWorkItemRetryReturnsSameItem(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		fault *fakegithub.Fault
		calls []scriptedagent.Intent
	}{
		"the same key again": {
			calls: []scriptedagent.Intent{createSlice(), createSlice()},
		},
		"a create whose response is lost": {
			fault: &fakegithub.Fault{Method: http.MethodPost, Path: issuesPath, Status: http.StatusBadGateway, AfterApply: true, Times: 1},
			calls: []scriptedagent.Intent{
				scriptedagent.Invoke(toolCreateWorkItem, withOperation("dispatch-s1", createArguments("S1", "slice", sliceTitle, sliceBody, sliceWorkLabel))),
				scriptedagent.Retry(),
				createSlice(),
			},
		},
		"a linking comment whose response is lost": {
			fault: &fakegithub.Fault{Method: http.MethodPost, Path: fmt.Sprintf("%s/%d/comments", issuesPath, workItem), Actor: developerBot, Status: http.StatusBadGateway, AfterApply: true, Times: 1},
			calls: []scriptedagent.Intent{
				scriptedagent.Invoke(toolCreateWorkItem, withOperation("dispatch-s1", createArguments("S1", "slice", sliceTitle, sliceBody, sliceWorkLabel))),
				scriptedagent.Retry(),
				createSlice(),
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				run, maintainer, source := m7Run(t, target, m7Files(startedBy(byMilestone), nil))
				// The fault is armed in the Dispatcher's Turn, so it hits only
				// what create_work_item does.
				var hits func() int
				arm := scriptedagent.Hook(func(context.Context) error {
					hits = func() int { return 1 }
					if tc.fault != nil {
						hits = run.GitHub().InjectFault(*tc.fault)
					}
					return nil
				})
				script := append([]scriptedagent.Intent{arm}, tc.calls...)
				run.Script(dispatcher, append(script, scriptedagent.Finish("dispatched", dispatchedSum))...)
				run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
				startMilestone(t, run, maintainer, source)
				if hits == nil {
					t.Fatal("the Dispatcher's Turn did not run")
				}
				if hits() != 1 {
					t.Fatalf("the injected fault failed %d calls, want one: the scenario must exercise it", hits())
				}

				created := wantOneIssueCreatedAndLinked(t, run)
				wantSameStartedWorkItem(t, run, created.Number)
				if !startedFrom.MatchString(published(created.Body)) {
					t.Errorf("the Started Work Item's body has no line \"Started from #1\":\n%s", created.Body)
				}
				wantIssueAdmissions(t, run, fmt.Sprintf("dispatch DISPATCHER #%d", source), fmt.Sprintf("implement DEVELOPER #%d", created.Number))
			})
		})
	}
}

// withOperation returns arguments under the operation id operation.
func withOperation(operation string, arguments map[string]any) map[string]any {
	arguments["operation_id"] = operation
	return arguments
}

// create-work-item-refuses-changed-content (M7-Q6, Q22; section 3.2): once
// S1 exists, the same key with a different title, body, Workflow, or
// labels is refused with a reason that names the key, and creates or binds
// nothing; the same content still returns the Started Work Item.
func TestCreateWorkItemRefusesChangedContent(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, source := m7Run(t, target, m7Files(startedBy(byMilestone), map[string]string{"feature": featureDefinition(startedBy(byMilestone))}))
		run.Script(dispatcher,
			createSlice(),
			createWorkItem("S1", "slice", "S1: Another title", sliceBody, sliceWorkLabel),
			createWorkItem("S1", "slice", sliceTitle, sliceBody+"\n\nAnd a README link.", sliceWorkLabel),
			createWorkItem("S1", "feature", sliceTitle, sliceBody, sliceWorkLabel),
			createWorkItem("S1", "slice", sliceTitle, sliceBody, "another-label"),
			createWorkItem("S1", "slice", sliceTitle, sliceBody),
			createSlice(),
			scriptedagent.Finish("dispatched", dispatchedSum))
		run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
		startMilestone(t, run, maintainer, source)

		created := wantOneIssueCreatedAndLinked(t, run)
		namesKey := regexp.MustCompile(`\bS1\b`)
		calls := wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, nil, namesKey, namesKey, namesKey, namesKey, namesKey, nil)
		for _, index := range []int{0, len(calls) - 1} {
			if calls[index].Status == scriptedagent.Succeeded && !mentionsIssue(created.Number).MatchString(calls[index].Text) {
				t.Errorf("create_work_item call %d answered %q, want the Started Work Item #%d", index, calls[index].Text, created.Number)
			}
		}
		if created.Title != sliceTitle {
			t.Errorf("the Started Work Item's title = %q, want the first call's %q", created.Title, sliceTitle)
		}
		wantIssueAdmissions(t, run, fmt.Sprintf("dispatch DISPATCHER #%d", source), fmt.Sprintf("implement DEVELOPER #%d", created.Number))
	})
}

// started-by-refuses-unadmitted-workflow (M7-Q23, Q49; section 3.2): a
// create_work_item call naming a Workflow without started_by, one whose
// started_by admits another Workflow but not milestone, or one absent from
// the default branch is refused with the reason, naming the Workflow, and
// creates nothing; the call for slice, which admits milestone, starts it.
func TestStartedByRefusesUnadmittedWorkflow(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, source := m7Run(t, target, m7Files(startedBy(byMilestone), map[string]string{
			"feature": featureDefinition(""),
			"triage":  strings.Replace(featureDefinition(startedBy(byLabel, "workflow: feature\n    max_per_source: 3")), "feature:idle", "triage:idle", 1),
		}))
		run.Script(dispatcher,
			createWorkItem("F1", "feature", "F1: A feature", "Build a feature."),
			createWorkItem("T1", "triage", "T1: A triage", "Triage the Issue."),
			createWorkItem("N1", "nosuch", "N1: Nothing", "No such Workflow."),
			createSlice(),
			scriptedagent.Finish("dispatched", dispatchedSum))
		run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
		startMilestone(t, run, maintainer, source)

		wantToolAnswers(t, run, dispatcher, toolCreateWorkItem,
			regexp.MustCompile(`(?is)feature.*(started_by|admit)|(started_by|admit).*feature`),
			regexp.MustCompile(`(?is)triage.*(started_by|admit)|(started_by|admit).*triage`),
			regexp.MustCompile(`nosuch`),
			nil)
		created := wantOneIssueCreatedAndLinked(t, run)
		if created.Title != sliceTitle {
			t.Errorf("the one created Issue is %q, want the slice %q", created.Title, sliceTitle)
		}
		wantIssueAdmissions(t, run, fmt.Sprintf("dispatch DISPATCHER #%d", source), fmt.Sprintf("implement DEVELOPER #%d", created.Number))
	})
}

// started-by-cap-refuses (M7-Q23; section 3.3): slice admits at most two
// Work Items per Source Work Item, counted across all the source's
// Attempts. The first Attempt starts S1 and ends; omnigrex:run starts the
// next Attempt, which starts S2, and S3 is refused with the reason and
// creates nothing.
func TestStartedByCapRefuses(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, source := m7Run(t, target, m7Files(startedBy("workflow: milestone\n    max_per_source: 2"), nil))
		run.Script(dispatcher, createSlice(), scriptedagent.Finish("finished", finishedSum))
		run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented S1."))
		startMilestone(t, run, maintainer, source)
		first := wantOneIssueCreatedAndLinked(t, run).Number

		run.Script(dispatcher,
			createWorkItem("S2", "slice", "S2: Link the greeting", "Link the greeting from the README."),
			createWorkItem("S3", "slice", "S3: Translate the greeting", "Translate the greeting."),
			scriptedagent.Finish("finished", finishedSum))
		run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented S2."))
		run.AddLabel(maintainer, source, runLabel)
		run.Step()
		settle(run)

		wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, nil, nil, regexp.MustCompile(`(?i)max_per_source|at most|limit`))
		created, _ := createdIssues(t, run)
		if titles := describedIssues(created); len(created) != 2 || created[0].Title != sliceTitle || created[1].Title != "S2: Link the greeting" {
			t.Fatalf("Issues the Developer App created = %s, want S1 and S2 only", titles)
		}
		dispatch := fmt.Sprintf("dispatch DISPATCHER #%d", source)
		wantIssueAdmissions(t, run, dispatch, fmt.Sprintf("implement DEVELOPER #%d", first), dispatch, fmt.Sprintf("implement DEVELOPER #%d", created[1].Number))
	})
}

// human-label-rejected-without-github-label (M7-Q23; section 3.3): a
// human's binding label for a Workflow whose started_by has no
// github_label starts nothing, is removed, and is reported with the
// reason. With github_label, or without started_by, the same human
// binding starts the Workflow.
func TestHumanLabelRejectedWithoutGithubLabel(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		members  string
		admitted bool
	}{
		"started_by without github_label": {members: startedBy(byMilestone)},
		"started_by with github_label":    {members: startedBy(byLabel, byMilestone), admitted: true},
		"no started_by":                   {members: "", admitted: true},
	} {
		t.Run(name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				run, maintainer, issue := m7Run(t, target, m7Files(tc.members, nil))
				if tc.admitted {
					run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the Issue."))
				}
				run.AddLabel(maintainer, issue, sliceLabel)
				run.Step()
				settle(run)
				if !tc.admitted {
					wantRejectedBinding(t, run, issue, sliceLabel, 0, admitsNoHuman)
					return
				}
				wantIssueAdmissions(t, run, fmt.Sprintf("implement DEVELOPER #%d", issue))
			})
		})
	}
}

// started-by-unknown-workflow-fails-validation (M7-Q49, Q23; section 3.3):
// a started_by workflow entry naming a Workflow absent from the default
// branch, even one that another branch holds, fails validation, so a human
// binding is rejected and reported with the Workflow's name, as for any
// invalid Definition; so does a workflow entry without max_per_source. The
// same started_by naming milestone, on the default branch, loads. The
// doctor part is internal/doctor's test of the same name.
func TestStartedByUnknownWorkflowFailsValidation(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		members string
		reason  *regexp.Regexp
	}{
		"a Workflow absent from the default branch": {
			members: startedBy(byLabel, "workflow: drafted\n    max_per_source: 5"),
			reason:  regexp.MustCompile(`drafted`),
		},
		"a workflow entry without max_per_source": {
			members: startedBy(byLabel, "workflow: milestone"),
			reason:  regexp.MustCompile(`max_per_source`),
		},
		"a Workflow on the default branch": {
			members: startedBy(byLabel, byMilestone),
		},
	} {
		t.Run(name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				run, maintainer, issue := m7Run(t, target, m7Files(tc.members, nil))
				run.PushBranch(maintainer, "drafts", map[string]string{".omnigrex/workflows/drafted.yaml": featureDefinition("")})
				if tc.reason == nil {
					run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the Issue."))
				}
				run.AddLabel(maintainer, issue, sliceLabel)
				run.Step()
				settle(run)
				if tc.reason != nil {
					wantRejectedBinding(t, run, issue, sliceLabel, 0, tc.reason)
					return
				}
				wantIssueAdmissions(t, run, fmt.Sprintf("implement DEVELOPER #%d", issue))
			})
		})
	}
}
