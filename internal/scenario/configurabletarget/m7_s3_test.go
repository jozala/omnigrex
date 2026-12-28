package configurabletarget_test

// M7 slice S3 "Events to the source" (M7 plan section 2: M7-Q16, Q24, Q36
// to Q39, Q63, Q67, Q78; design section 3.5; decision 0098). The scenarios
// run on every target (memory, and postgres in the integration tier). They
// are written from the plan before the implementation.
//
// Expected behaviour of the targets:
//
//   - An omnigrex_event action may set to: source, the only cross-Work-Item
//     event target (M7-Q16). It may stand in any outcome's actions,
//     including an outcome with ends_attempt and the waiting actions of a
//     needs_human_input outcome, and in on_handoff and on_cancel (M7-Q24,
//     Q37, Q39, Q63).
//   - The event reaches the Source Work Item's latest Attempt. While that
//     Attempt is active (running, idle, or waiting), it queues like any
//     omnigrex_event, with supersession and the Stage's budget; in Human
//     Handoff, completed, or cancelled, or without a source, it is recorded
//     and logged and starts nothing (M7-Q24, Q36). The subscribing Stage is
//     the one of the source's current Definition whose from: started
//     trigger names the event; an unsubscribed event starts nothing and is
//     logged (M7-Q24, Q67).
//   - The receiving Stage's event input carries the sender (Issue number,
//     Workflow, Stage, outcome), the outcome's summary, and its Stage
//     output, redacted as today (M7-Q24).
//   - Omnigrex delivers the built-in work_item.closed to the source whenever
//     a Started Work Item's Issue closes, whatever its Attempt's state
//     (M7-Q78); a from: started subscription to it needs no emitter.
//   - Validation across the Definitions of one commit requires a from:
//     started event to be sent with to: source by a Workflow whose
//     started_by admits the subscribing Workflow, and the subscribing Stage
//     to be of a budgeted kind; a trigger without from: started keeps
//     today's same-Definition rule (M7-Q67). omnigrex_event triggers take
//     no reactivates (M7-Q36). Within a Work Item, on_handoff, on_cancel,
//     a waiting outcome, and an ending outcome start no Stage; the error
//     for an event in an ending outcome says to move ends_attempt to the
//     last Stage (M7-Q37 to Q39).
//
// Readings of the plan these scenarios take:
//
//   - The rendering of the sender in the event input is not settled, so
//     the scenarios look for the sender's Issue number, Workflow, Stage,
//     and outcome anywhere in the rendered event, from the line that names
//     the event to the end of the prompt.
//   - "Logged" is observed as a coordinator log record that names the event
//     in its message or as one of its attributes.
//   - The Stage's budget applies to an event to the source as to any event:
//     when the subscribing Stage used up its budget, the source hands off
//     as for any event the budget refuses (Q11), here without an
//     on_limit_exhausted route.
//   - Validation errors are observed as the rejected binding of the
//     milestone Workflow, whose Definition holds the subscription, reported
//     on its Issue with a reason that names the event; the reason for an
//     unbudgeted subscribing Stage names the budget.

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

const (
	// The events the slice Workflow sends to its source (M7-Q24, Q63), and
	// the built-in event of a Started Work Item's closed Issue (M7-Q78).
	sliceFinished  = "slice.finished"
	sliceAsks      = "slice.asks"
	sliceStopped   = "slice.stopped"
	sliceCancelled = "slice.cancelled"
	workItemClosed = "work_item.closed"

	implementedSum = "Added the greeting file."
	wokenSum       = "Read the state of the Started Work Items."
)

// fromStarted are the triggers of a Stage that subscribe to events from its
// Started Work Items (M7-Q67).
func fromStarted(events ...string) string {
	var triggers string
	for _, event := range events {
		triggers += "      - omnigrex_event: " + event + "\n        from: started\n"
	}
	return triggers
}

// milestoneWith is the milestone Workflow of S3: one Dispatcher Stage,
// dispatch, of budget activations per Attempt, which workflow.started and
// the further triggers activate, and whose event input is optional, so
// that workflow.started activates it too; then the further stages. Its
// dispatched outcome leaves the Attempt idle, finished ends it, needs_input
// waits for an answer, and blocked hands off.
func milestoneWith(budget int, triggers, stages string) string {
	return "version: 1\n" + formerDefaultStates + `stages:
  dispatch:
    profile: dispatcher
    instructions: Start the Work Items of the plan that can start now.
    inputs: [work_item, {event: {optional: true}}]
    max_activations_per_attempt: ` + strconv.Itoa(budget) + `
    triggers:
      - omnigrex_event: workflow.started
` + triggers + `    outcomes:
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
` + stages
}

// s3Milestone is the milestone Workflow whose dispatch Stage, of budget
// activations, also wakes for events from its Started Work Items.
func s3Milestone(budget int, events ...string) string {
	return milestoneWith(budget, fromStarted(events...), "")
}

// s3SliceStages is the slice Workflow's one Developer Stage: implemented
// ends the Attempt and sends slice.finished to the source, asks waits for
// an answer and sends slice.asks to the source, and blocked hands off.
const s3SliceStages = `stages:
  implement:
    profile: developer
    instructions: Implement the Issue.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      implemented:
        kind: done
        ends_attempt: true
        actions:
          - omnigrex_event: slice.finished
            to: source
      asks:
        kind: needs_human_input
        actions:
          - omnigrex_event: slice.asks
            to: source
      blocked:
        kind: blocked
`

// s3Slice is the slice Workflow with members before its states, such as
// started_by: s3SliceStages, whose Human Handoff sends slice.stopped and
// whose cancellation sends slice.cancelled to the source (M7-Q37, Q39,
// Q63).
func s3Slice(members string) string {
	return "version: 1\n" + members + formerDefaultStates + `on_handoff:
  - omnigrex_event: slice.stopped
    to: source
on_cancel:
  - omnigrex_event: slice.cancelled
    to: source
` + s3SliceStages
}

// s3Files are the Dispatcher Profile and the milestone and slice
// Workflows, with the other Definitions by Workflow name.
func s3Files(milestone, slice string, others map[string]string) map[string]string {
	files := map[string]string{
		".omnigrex/team/dispatcher.md":       dispatcherProfile,
		".omnigrex/workflows/milestone.yaml": milestone,
		".omnigrex/workflows/slice.yaml":     slice,
	}
	for name, content := range others {
		files[".omnigrex/workflows/"+name+".yaml"] = content
	}
	return files
}

// eventRun starts a Run of files on target with the default Profiles, and
// the Issue #1, opened by the maintainer alice, as v2Run does, and returns
// the Intake that records the coordinator's log. When the test ends it
// fails for every delivery that failed permanently.
func eventRun(t *testing.T, target newTarget, files map[string]string) (*scenario.Run, fakegithub.User, int, *configurabletarget.Intake) {
	t.Helper()
	intake := &configurabletarget.Intake{}
	t.Cleanup(func() {
		for _, failure := range intake.PermanentFailures() {
			t.Errorf("delivery %s (%s.%s) failed permanently: %s", failure.DeliveryID, failure.Event, failure.Action, failure.Cause)
		}
	})
	all := map[string]string{
		".omnigrex/team/developer.md": developerProfile,
		".omnigrex/team/reviewer.md":  reviewerProfile,
	}
	for path, content := range files {
		all[path] = content
	}
	run := scenario.New(t, scenario.Config{Target: target(t, intake), Files: all})
	maintainer := run.User(baseline.Maintainer, fakegithub.Write)
	return run, maintainer, run.OpenIssue(maintainer, "Add a greeting", "Add a file with a friendly greeting for new contributors."), intake
}

// dispatchOne scripts the Dispatcher's first Turn, which starts S1 and
// declares outcome, and its later Turns, which each declare dispatched.
func dispatchOne(run *scenario.Run, outcome string, later int) {
	run.Script(dispatcher, createSlice(), scriptedagent.Finish(outcome, dispatchedSum))
	for range later {
		run.Script(dispatcher, scriptedagent.Finish("dispatched", wokenSum))
	}
}

// eventSection returns the part of prompt from the line that names event to
// the end, or "" when no line names it: the rendered event input, with its
// sender, summary, and quoted output.
func eventSection(prompt, event string) string {
	index := strings.Index(prompt, event)
	if index < 0 {
		return ""
	}
	return prompt[strings.LastIndex(prompt[:index], "\n")+1:]
}

// wantSourceWoken checks that the last admitted Turn is the source's
// dispatch Stage, activated by event, and that its prompt renders the
// event with the name of the Work Item of the sender's Issue and each word, such as its
// Workflow, Stage, and outcome (M7-Q24). It returns the rendered event.
func wantSourceWoken(t *testing.T, run *scenario.Run, source int, event string, sender int, words ...string) string {
	t.Helper()
	admissions := run.Effects().Admissions
	if len(admissions) == 0 {
		t.Fatalf("no admission; Omnigrex reported %q", omnigrexCommentBodies(t, run))
	}
	last := admissions[len(admissions)-1]
	activatedBy := slices.ContainsFunc(last.Inputs, func(input scenario.Input) bool {
		return input.Kind == scenario.InputEvent && input.Event == event
	})
	if last.Stage != "dispatch" || last.Role != "DISPATCHER" || !activatedBy {
		t.Fatalf("the last admission = %+v, want the source's dispatch Stage activated by %s; admissions %q", last, event, issueAdmissions(run))
	}
	if !slices.ContainsFunc(last.Inputs, func(input scenario.Input) bool { return input.Kind == scenario.InputIssue && input.Number == source }) {
		t.Errorf("the last admission's inputs = %+v, want the source Issue #%d", last.Inputs, source)
	}
	prompts := profilePrompts(run, dispatcher)
	section := eventSection(prompts[len(prompts)-1], event)
	if section == "" {
		t.Fatalf("the woken Dispatcher's prompt names no event %s:\n%s", event, prompts[len(prompts)-1])
	}
	if !namesWorkItemOf(run, sender).MatchString(section) {
		t.Errorf("the rendered event does not name the Work Item of its sender #%d:\n%s", sender, section)
	}
	rest := strings.ReplaceAll(section, event, "")
	for _, word := range words {
		if !regexp.MustCompile(`\b` + regexp.QuoteMeta(word) + `\b`).MatchString(rest) {
			t.Errorf("the rendered event names no %q of the sender:\n%s", word, section)
		}
	}
	return section
}

// wantEventLogged checks that a coordinator log record names event, in its
// message or as an attribute (M7-Q24: recorded and logged).
func wantEventLogged(t *testing.T, intake *configurabletarget.Intake, event string) {
	t.Helper()
	for _, record := range intake.CoordinatorLogs() {
		if strings.Contains(record.Message, event) || slices.Contains(slices.Collect(maps.Values(record.Attrs)), event) {
			return
		}
	}
	t.Errorf("no coordinator log record names the event %s; want the event that started nothing logged", event)
}

// started-item-wakes-source (M7-Q16, Q24, Q67; section 3.5): the milestone's
// Dispatcher starts S1 and goes idle; S1's implemented outcome ends its
// Attempt and sends slice.finished to the source, which wakes the
// Dispatcher's dispatch Stage through its from: started trigger. The event
// input names the sender, #2 in the slice Workflow, Stage implement,
// outcome implemented, with its summary and Stage output, without the
// deployment's credential. While the source waits for an answer, the
// events of two finished slices queue and the newer supersedes the older,
// so the Dispatcher wakes once after the answer. When the dispatch Stage
// used up its budget, the event is refused as any event is and the source
// hands off. An event the source does not subscribe to starts nothing and
// is logged.
func TestStartedItemWakesSource(t *testing.T) {
	t.Parallel()
	t.Run("the event wakes the idle source", func(t *testing.T) {
		onTargets(t, func(t *testing.T, target newTarget) {
			run, maintainer, source, _ := eventRun(t, target, s3Files(s3Milestone(5, sliceFinished), s3Slice(startedBy(byMilestone)), nil))
			dispatchOne(run, "dispatched", 1)
			run.Script(baseline.Developer, scriptedagent.FinishWithOutput("implemented", implementedSum, secretOutput))
			startMilestone(t, run, maintainer, source)

			started := wantOneIssueCreatedAndLinked(t, run).Number
			wantIssueAdmissions(t, run,
				fmt.Sprintf("dispatch DISPATCHER #%d", source),
				fmt.Sprintf("implement DEVELOPER #%d", started),
				fmt.Sprintf("dispatch DISPATCHER #%d", source))
			section := wantSourceWoken(t, run, source, sliceFinished, started, "slice", "implement", "implemented")
			if !strings.Contains(section, implementedSum) {
				t.Errorf("the rendered event lacks the sender's summary %q:\n%s", implementedSum, section)
			}
			if !strings.Contains(section, "Rotate it.") {
				t.Errorf("the rendered event lacks the sender's Stage output:\n%s", section)
			}
			if strings.Contains(section, scenario.ProviderAPIKey) {
				t.Errorf("the rendered event carries the deployment's credential, want it redacted:\n%s", section)
			}
		})
	})
	t.Run("a newer event supersedes the one queued while the source waits", func(t *testing.T) {
		onTargets(t, func(t *testing.T, target newTarget) {
			run, maintainer, source, _ := eventRun(t, target, s3Files(s3Milestone(5, sliceFinished), s3Slice(startedBy(byMilestone)), nil))
			run.Script(dispatcher,
				createSlice(),
				createWorkItem("S2", "slice", "S2: Add the farewell file", "## Slice two\n\nAdd the farewell file."),
				scriptedagent.Finish("needs_input", baseline.Question))
			run.Script(baseline.Developer, scriptedagent.Finish("implemented", implementedSum))
			run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Added the farewell file."))
			startMilestone(t, run, maintainer, source)

			run.Script(dispatcher, scriptedagent.AssessInput("The maintainer chose English."), scriptedagent.Finish("dispatched", dispatchedSum))
			run.Script(dispatcher, scriptedagent.Finish("dispatched", wokenSum))
			run.Comment(maintainer, source, baseline.Answer)
			run.Step()
			settle(run)

			dispatch := fmt.Sprintf("dispatch DISPATCHER #%d", source)
			admissions := issueAdmissions(run)
			if got := countLines(admissions, dispatch); got != 3 {
				t.Errorf("admissions = %q, want dispatch three times: started, answered, and once more for the newer of the two queued events", admissions)
			}
			for _, started := range []int{source + 1, source + 2} {
				if got := countLines(admissions, fmt.Sprintf("implement DEVELOPER #%d", started)); got != 1 {
					t.Errorf("admissions = %q, want implement once on #%d", admissions, started)
				}
			}
			// The Started Work Item whose Turn ran last sent the newer event.
			newer, older := source+1, source+2
			if last := slices.Index(admissions, fmt.Sprintf("implement DEVELOPER #%d", source+2)); last > slices.Index(admissions, fmt.Sprintf("implement DEVELOPER #%d", source+1)) {
				newer, older = source+2, source+1
			}
			section := wantSourceWoken(t, run, source, sliceFinished, newer)
			if namesWorkItemOf(run, older).MatchString(section) {
				t.Errorf("the rendered event names the older sender #%d, want only the newer #%d:\n%s", older, newer, section)
			}
		})
	})
	t.Run("the Stage's budget applies", func(t *testing.T) {
		onTargets(t, func(t *testing.T, target newTarget) {
			run, maintainer, source, _ := eventRun(t, target, s3Files(s3Milestone(1, sliceFinished), s3Slice(startedBy(byMilestone)), nil))
			dispatchOne(run, "dispatched", 1)
			run.Script(baseline.Developer, scriptedagent.Finish("implemented", implementedSum))
			startMilestone(t, run, maintainer, source)

			started := wantOneIssueCreatedAndLinked(t, run).Number
			wantIssueAdmissions(t, run, fmt.Sprintf("dispatch DISPATCHER #%d", source), fmt.Sprintf("implement DEVELOPER #%d", started))
			if got := countLines(omnigrexMutations(run.Effects()), labelAddition(humanHandoffLabel)); got != 1 {
				t.Errorf("Human Handoff label additions on the source = %d, want one: the used-up budget refuses the event as any event", got)
			}
		})
	})
	t.Run("an unsubscribed event starts nothing and is logged", func(t *testing.T) {
		onTargets(t, func(t *testing.T, target newTarget) {
			run, maintainer, source, intake := eventRun(t, target, s3Files(s3Milestone(5), s3Slice(startedBy(byMilestone)), nil))
			dispatchOne(run, "dispatched", 1)
			run.Script(baseline.Developer, scriptedagent.Finish("implemented", implementedSum))
			startMilestone(t, run, maintainer, source)

			started := wantOneIssueCreatedAndLinked(t, run).Number
			wantIssueAdmissions(t, run, fmt.Sprintf("dispatch DISPATCHER #%d", source), fmt.Sprintf("implement DEVELOPER #%d", started))
			wantEventLogged(t, intake, sliceFinished)
			if got := countLines(omnigrexMutations(run.Effects()), labelAddition(humanHandoffLabel)); got != 0 {
				t.Errorf("Human Handoff label additions on the source = %d, want none", got)
			}
		})
	})
}

// validationCase is a set of Definitions whose binding of the milestone
// Workflow is accepted, or rejected with a reason matching every pattern.
type validationCase struct {
	name      string
	milestone string
	slice     string
	others    map[string]string
	rejected  []*regexp.Regexp
}

// eventName matches a reason that names event.
func eventName(event string) *regexp.Regexp { return regexp.MustCompile(regexp.QuoteMeta(event)) }

// wantValidated binds the milestone Workflow of each case on every target
// and checks that its Dispatcher runs, or that the binding is rejected with
// the reason.
func wantValidated(t *testing.T, cases []validationCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				run, maintainer, source, _ := eventRun(t, target, s3Files(tc.milestone, tc.slice, tc.others))
				run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
				run.AddLabel(maintainer, source, milestoneLabel)
				run.Step()
				if len(tc.rejected) == 0 {
					wantBound(t, run)
					wantIssueAdmissions(t, run, fmt.Sprintf("dispatch DISPATCHER #%d", source))
					return
				}
				wantRejectedBinding(t, run, source, milestoneLabel, 0, tc.rejected...)
			})
		})
	}
}

// from-started-subscription-validated (M7-Q67, Q36, Q78; section 3.5):
// validation across the commit's Definitions accepts a from: started
// subscription to an event that a Workflow whose started_by admits the
// milestone sends with to: source, and to the built-in work_item.closed
// without any emitter. It rejects, with a reason that names the event, a
// subscription that no Workflow sends, one that is sent only within its
// Work Item, one that only a Workflow that does not admit the milestone
// sends, one held by two Stages, one whose Stage takes the change_proposal
// input, which no from: started trigger provides, and one with reactivates;
// it rejects a subscribing github_checks Stage on the default branch, an
// unbudgeted kind, with a reason that names the budget; and a trigger
// without from: started keeps today's same-Definition rule.
func TestFromStartedSubscriptionValidated(t *testing.T) {
	t.Parallel()
	admitted := startedBy(byMilestone)
	silentSlice := sliceDefinition(admitted)
	withinSlice := strings.Replace(silentSlice, "      blocked:\n        kind: blocked\n",
		"      blocked:\n        kind: blocked\n      progress:\n        kind: done\n        actions:\n          - omnigrex_event: slice.finished\n", 1)
	const mainChecks = `  main_checks:
    kind: github_checks
    on: default_branch
    checks: all
    deadline: 4h
    triggers:
` + `      - omnigrex_event: slice.finished
        from: started
    outcomes:
      passed:
        ends_attempt: true
      failed:
        ends_attempt: true
`
	const report = `  report:
    profile: dispatcher
    instructions: Report the finished slices.
    inputs: [work_item, event]
    triggers:
      - omnigrex_event: slice.finished
        from: started
    outcomes:
      reported:
        kind: done
`
	wantValidated(t, []validationCase{
		{name: "an event a Started Work Item sends to the source", milestone: s3Milestone(5, sliceFinished), slice: s3Slice(admitted)},
		{name: "the built-in work_item.closed needs no emitter", milestone: s3Milestone(5, workItemClosed), slice: silentSlice},
		{
			name: "no Workflow sends the event", milestone: s3Milestone(5, sliceFinished), slice: silentSlice,
			rejected: []*regexp.Regexp{eventName(sliceFinished)},
		},
		{
			name: "the event stays within its Work Item", milestone: s3Milestone(5, sliceFinished), slice: withinSlice,
			rejected: []*regexp.Regexp{eventName(sliceFinished)},
		},
		{
			name: "only a Workflow that does not admit the milestone sends the event", milestone: s3Milestone(5, sliceFinished), slice: silentSlice,
			others:   map[string]string{"feature": strings.Replace(s3Slice(startedBy(byLabel)), "slice:idle", "feature:idle", 1)},
			rejected: []*regexp.Regexp{eventName(sliceFinished)},
		},
		{
			name: "two Stages subscribe to the event", milestone: milestoneWith(5, fromStarted(sliceFinished), report), slice: s3Slice(admitted),
			rejected: []*regexp.Regexp{eventName(sliceFinished)},
		},
		{
			name:      "the Stage takes the change_proposal input",
			milestone: milestoneWith(5, "", strings.Replace(report, "inputs: [work_item, event]", "inputs: [work_item, change_proposal]", 1)), slice: s3Slice(admitted),
			rejected: []*regexp.Regexp{eventName(sliceFinished), regexp.MustCompile(`change_proposal`)},
		},
		{
			name:      "the trigger sets reactivates",
			milestone: milestoneWith(5, fromStarted(sliceFinished)+"        reactivates: [completed]\n", ""), slice: s3Slice(admitted),
			rejected: []*regexp.Regexp{eventName(sliceFinished), regexp.MustCompile(`reactivates`)},
		},
		{
			name: "a github_checks Stage on the default branch subscribes", milestone: milestoneWith(5, "", mainChecks), slice: s3Slice(admitted),
			rejected: []*regexp.Regexp{regexp.MustCompile(`main_checks`), regexp.MustCompile(`(?i)budget`)},
		},
		{
			name:      "a trigger without from: started",
			milestone: milestoneWith(5, "      - omnigrex_event: slice.finished\n", ""), slice: s3Slice(admitted),
			rejected: []*regexp.Regexp{eventName(sliceFinished)},
		},
	})
}

// closed-started-item-wakes-source (M7-Q78; section 3.5): a human closes
// the Started Work Item's Issue, whatever its Attempt's state: completed,
// waiting for an answer, in Human Handoff, or running a Turn. Omnigrex
// delivers the built-in work_item.closed to the source, whose dispatch
// Stage subscribes to it with from: started and wakes with the event
// naming the sender. The slice's own events to the source are not
// subscribed here, so only work_item.closed wakes the Dispatcher.
func TestClosedStartedItemWakesSource(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// developer is the Developer's Turn on the Started Work Item.
		developer scriptedagent.Intent
		// during closes the Issue while the Turn runs, instead of after it.
		during bool
	}{
		{name: "after its Attempt completed", developer: scriptedagent.Finish("implemented", implementedSum)},
		{name: "while it waits for an answer", developer: scriptedagent.Finish("asks", baseline.Question)},
		{name: "in Human Handoff", developer: scriptedagent.Finish("blocked", "The greeting file is locked.")},
		{name: "while its Turn runs", developer: scriptedagent.Finish("implemented", implementedSum), during: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				run, maintainer, source, _ := eventRun(t, target, s3Files(s3Milestone(5, workItemClosed), s3Slice(startedBy(byMilestone)), nil))
				started := source + 1
				dispatchOne(run, "dispatched", 1)
				if tc.during {
					run.Script(baseline.Developer, meanwhile(run, func() { run.CloseIssue(maintainer, started) }), tc.developer)
				} else {
					run.Script(baseline.Developer, tc.developer)
				}
				startMilestone(t, run, maintainer, source)
				if !tc.during {
					run.CloseIssue(maintainer, started)
					run.Step()
					settle(run)
				}

				wantOneIssueCreatedAndLinked(t, run)
				wantIssueAdmissions(t, run,
					fmt.Sprintf("dispatch DISPATCHER #%d", source),
					fmt.Sprintf("implement DEVELOPER #%d", started),
					fmt.Sprintf("dispatch DISPATCHER #%d", source))
				wantSourceWoken(t, run, source, workItemClosed, started, "slice")
			})
		})
	}
}

// event-to-handed-off-source-starts-nothing (M7-Q24, Q36; section 3.5): the
// Dispatcher starts S1 and its Attempt moves to Human Handoff (blocked),
// completes (finished), or is cancelled (a human closes the source Issue
// while S1 runs). S1's slice.finished to the source is recorded and logged
// and starts nothing: the source's dispatch Stage, although it subscribes
// to the event, never runs again, and no event reactivates the Attempt.
func TestEventToHandedOffSourceStartsNothing(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, outcome string
		cancels       bool
	}{
		{name: "in Human Handoff", outcome: "blocked"},
		{name: "completed", outcome: "finished"},
		{name: "cancelled", outcome: "dispatched", cancels: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				run, maintainer, source, intake := eventRun(t, target, s3Files(s3Milestone(5, sliceFinished), s3Slice(startedBy(byMilestone)), nil))
				dispatchOne(run, tc.outcome, 1)
				var developer []scriptedagent.Intent
				if tc.cancels {
					developer = append(developer, meanwhile(run, func() { run.CloseIssue(maintainer, source) }))
				}
				run.Script(baseline.Developer, append(developer, scriptedagent.Finish("implemented", implementedSum))...)
				startMilestone(t, run, maintainer, source)

				started := wantOneIssueCreatedAndLinked(t, run).Number
				wantIssueAdmissions(t, run, fmt.Sprintf("dispatch DISPATCHER #%d", source), fmt.Sprintf("implement DEVELOPER #%d", started))
				wantEventLogged(t, intake, sliceFinished)
			})
		})
	}
}

// event-without-source-is-logged (M7-Q24; section 3.5): a human binds an
// Issue to the slice Workflow, whose started_by admits a human's binding
// label, so its Work Item has no source. Its implemented outcome sends
// slice.finished to the source: the event is recorded and logged and
// starts nothing, and the Attempt completes as usual, without a Human
// Handoff.
func TestEventWithoutSourceIsLogged(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue, intake := eventRun(t, target, s3Files(s3Milestone(5, sliceFinished), s3Slice(startedBy(byLabel, byMilestone)), nil))
		run.Script(baseline.Developer, scriptedagent.Finish("implemented", implementedSum))
		run.AddLabel(maintainer, issue, sliceLabel)
		run.Step()
		wantBound(t, run)
		settle(run)

		wantIssueAdmissions(t, run, fmt.Sprintf("implement DEVELOPER #%d", issue))
		wantEventLogged(t, intake, sliceFinished)
		effects := omnigrexMutations(run.Effects())
		if got := countLines(effects, labelAddition(humanHandoffLabel)); got != 0 {
			t.Errorf("Human Handoff label additions = %d, want none: an event without a source fails nothing", got)
		}
		if got := countLines(effects, labelAddition("omnigrex:completed")); got != 1 {
			t.Errorf("completed label additions = %d, want one: the Attempt completes as usual", got)
		}
	})
}

// needs-input-notifies-source (M7-Q63, Q39; section 3.5): S1's Stage starts
// waiting for an answer with its asks outcome of kind needs_human_input,
// whose waiting action sends slice.asks to the source: the Dispatcher wakes
// with the event naming the sender, its Stage, outcome, and summary, while
// S1 keeps waiting. S1's Human Handoff (blocked) runs on_handoff, which
// sends slice.stopped to the source, and wakes the Dispatcher alike.
func TestNeedsInputNotifiesSource(t *testing.T) {
	t.Parallel()
	t.Run("a waiting Stage sends slice.asks", func(t *testing.T) {
		onTargets(t, func(t *testing.T, target newTarget) {
			run, maintainer, source, _ := eventRun(t, target, s3Files(s3Milestone(5, sliceAsks), s3Slice(startedBy(byMilestone)), nil))
			dispatchOne(run, "dispatched", 1)
			run.Script(baseline.Developer, scriptedagent.Finish("asks", baseline.Question))
			startMilestone(t, run, maintainer, source)

			started := wantOneIssueCreatedAndLinked(t, run).Number
			wantIssueAdmissions(t, run,
				fmt.Sprintf("dispatch DISPATCHER #%d", source),
				fmt.Sprintf("implement DEVELOPER #%d", started),
				fmt.Sprintf("dispatch DISPATCHER #%d", source))
			section := wantSourceWoken(t, run, source, sliceAsks, started, "slice", "implement", "asks")
			if !strings.Contains(section, baseline.Question) {
				t.Errorf("the rendered event lacks the sender's summary %q:\n%s", baseline.Question, section)
			}
		})
	})
	t.Run("a Human Handoff sends slice.stopped", func(t *testing.T) {
		onTargets(t, func(t *testing.T, target newTarget) {
			run, maintainer, source, _ := eventRun(t, target, s3Files(s3Milestone(5, sliceStopped), s3Slice(startedBy(byMilestone)), nil))
			dispatchOne(run, "dispatched", 1)
			run.Script(baseline.Developer, scriptedagent.Finish("blocked", "The greeting file is locked."))
			startMilestone(t, run, maintainer, source)

			started := wantOneIssueCreatedAndLinked(t, run).Number
			wantIssueAdmissions(t, run,
				fmt.Sprintf("dispatch DISPATCHER #%d", source),
				fmt.Sprintf("implement DEVELOPER #%d", started),
				fmt.Sprintf("dispatch DISPATCHER #%d", source))
			wantSourceWoken(t, run, source, sliceStopped, started, "slice")
		})
	})
}

// cancelled-started-item-sends-to-source (M7-Q37, Q24; section 3.5): a
// human closes the Issue of S1 while it waits for an answer, which cancels
// its Attempt; its on_cancel sends slice.cancelled to the source, and the
// Dispatcher wakes with the event naming the sender and the Stage of its
// latest activation.
func TestCancelledStartedItemSendsToSource(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, source, _ := eventRun(t, target, s3Files(s3Milestone(5, sliceCancelled), s3Slice(startedBy(byMilestone)), nil))
		dispatchOne(run, "dispatched", 1)
		run.Script(baseline.Developer, scriptedagent.Finish("asks", baseline.Question))
		startMilestone(t, run, maintainer, source)
		started := wantOneIssueCreatedAndLinked(t, run).Number
		run.CloseIssue(maintainer, started)
		run.Step()
		settle(run)

		wantIssueAdmissions(t, run,
			fmt.Sprintf("dispatch DISPATCHER #%d", source),
			fmt.Sprintf("implement DEVELOPER #%d", started),
			fmt.Sprintf("dispatch DISPATCHER #%d", source))
		section := wantSourceWoken(t, run, source, sliceCancelled, started, "slice", "implement")
		if !strings.Contains(section, senderStage) {
			t.Errorf("the rendered event = %q, want it from the sender's Stage: %q", section, senderStage)
		}
	})
}

// workflowValidated binds the Workflow x of definition on every target and
// checks that its first Stage runs, or that the binding is rejected with a
// reason matching every pattern.
func workflowValidated(t *testing.T, name, definition string, rejected ...*regexp.Regexp) {
	t.Helper()
	t.Run(name, func(t *testing.T) {
		onTargets(t, func(t *testing.T, target newTarget) {
			run, maintainer, issue := v2Run(t, target, workflowFile(definition))
			run.Script(baseline.Developer, scriptedagent.Finish("built", "Built the greeting file."))
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			if len(rejected) == 0 {
				wantBound(t, run)
				wantIssueAdmissions(t, run, fmt.Sprintf("build DEVELOPER #%d", issue))
				return
			}
			wantRejectedBinding(t, run, issue, bindingLabelX, 0, rejected...)
		})
	})
}

// endingBuild is a Workflow whose build Stage's built outcome ends the
// Attempt with the actions, and then the further stages.
func endingBuild(actions, stages string) string {
	return "version: 1\n" + formerDefaultStates + `stages:
  build:
    profile: developer
    instructions: Build the greeting file.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      built:
        kind: done
        ends_attempt: true
        actions:
` + actions + `      asks:
        kind: needs_human_input
` + stages
}

// checkStage is a Reviewer Stage that build.done activates.
const checkStage = `  check:
    profile: reviewer
    instructions: Check the greeting file.
    inputs: [work_item]
    triggers:
      - omnigrex_event: build.done
    outcomes:
      checked:
        kind: done
        ends_attempt: true
`

// ending-outcome-event-names-ends-attempt (M7-Q38; section 3.5): an outcome
// with ends_attempt whose action emits an event within its Work Item, to a
// Stage that subscribes to it, fails validation, and the reason says to
// move ends_attempt to the last Stage. The same outcome may send the event
// to the source instead.
func TestEndingOutcomeEventNamesEndsAttempt(t *testing.T) {
	t.Parallel()
	workflowValidated(t, "an event within the Work Item",
		endingBuild("          - omnigrex_event: build.done\n", checkStage),
		regexp.MustCompile(`ends_attempt`), regexp.MustCompile(`(?i)last Stage`))
	workflowValidated(t, "an event to the source",
		endingBuild("          - omnigrex_event: build.done\n            to: source\n", ""))
}

// hook-events-go-only-to-source (M7-Q16, Q37, Q39, Q63; section 3.5):
// on_cancel, on_handoff, and the waiting actions of a needs_human_input
// outcome may send an event to the source, which a Workflow without a
// source may declare too, but none of them emits an event within its Work
// Item, as today. to: source is the only target an event may name.
func TestHookEventsGoOnlyToSource(t *testing.T) {
	t.Parallel()
	const comment = "          - github_comment: Built the greeting file.\n"
	hooked := func(hooks string) string {
		return strings.Replace(endingBuild(comment, ""), "version: 1\n", "version: 1\n"+hooks, 1)
	}
	waiting := func(actions string) string {
		return strings.Replace(endingBuild(comment, ""), "      asks:\n        kind: needs_human_input\n",
			"      asks:\n        kind: needs_human_input\n        actions:\n"+actions, 1)
	}
	workflowValidated(t, "on_cancel within the Work Item", hooked("on_cancel:\n  - omnigrex_event: build.cancelled\n"),
		regexp.MustCompile(`on_cancel`))
	workflowValidated(t, "on_cancel to the source", hooked("on_cancel:\n  - omnigrex_event: build.cancelled\n    to: source\n"))
	workflowValidated(t, "on_handoff within the Work Item", hooked("on_handoff:\n  - omnigrex_event: build.stopped\n"),
		regexp.MustCompile(`on_handoff`))
	workflowValidated(t, "on_handoff to the source", hooked("on_handoff:\n  - omnigrex_event: build.stopped\n    to: source\n"))
	workflowValidated(t, "a waiting outcome within the Work Item", waiting("          - omnigrex_event: build.asks\n"),
		regexp.MustCompile(`asks`))
	workflowValidated(t, "a waiting outcome to the source", waiting("          - omnigrex_event: build.asks\n            to: source\n"))
	workflowValidated(t, "an event to the Started Work Items", endingBuild("          - omnigrex_event: build.done\n            to: started\n", ""),
		regexp.MustCompile(`\bto\b`), regexp.MustCompile(`\bsource\b`))
}
