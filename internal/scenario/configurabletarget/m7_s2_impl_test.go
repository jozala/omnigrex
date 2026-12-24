package configurabletarget_test

// M7 slice S2 implementation tests: the edge cases and failure paths of
// reading and relating Started Work Items that the acceptance scenarios of
// m7_s2_test.go leave out (M7-Q17, Q28, Q40, Q64, Q72).

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// injecting is an intent that injects fault into the fake GitHub when the
// Dispatcher's Turn reaches it.
func injecting(run *scenario.Run, fault fakegithub.Fault) scriptedagent.Intent {
	return scriptedagent.Hook(func(context.Context) error {
		run.GitHub().InjectFault(fault)
		return nil
	})
}

// listedObject is the JSON object of the listed Work Item key in a
// list_work_items answer.
func listedObject(t *testing.T, text, key string) string {
	t.Helper()
	listed := listedWorkItems(t, text, []string{key})
	if len(listed) != 1 {
		t.Fatalf("list_work_items answered %s, want %s listed once", text, key)
	}
	return listed[0].Object
}

// A create_work_item call again with the same depends_on returns the same Work
// Item, and with another depends_on it is refused as changed content (M7-Q6,
// Q40).
func TestCreateWorkItemAgainKeepsItsDependsOn(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, source := m7Run(t, target, s2Files())
		const s2Title = "S2: Link the greeting"
		run.Script(dispatcher,
			createWorkItem("S1", "slice", "S1: Add the greeting file", "Write the greeting file."),
			createDependent("S2", s2Title, "Link the greeting.", "S1"),
			createDependent("S2", s2Title, "Link the greeting.", "S1"),
			createDependent("S2", s2Title, "Link the greeting."),
			scriptedagent.Finish("dispatched", dispatchedSum))
		run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
		run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
		startMilestone(t, run, maintainer, source)

		changed := regexp.MustCompile("(?s)`S2` already names W-3.*depends_on")
		calls := wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, nil, nil, nil, changed)
		if calls[1].Text != calls[2].Text || !names("W-3").MatchString(calls[2].Text) {
			t.Errorf("S2 answered %q and again %q, want W-3 twice", calls[1].Text, calls[2].Text)
		}
		if creations := issueCreations(run); len(creations) != 2 {
			t.Errorf("the Developer App's Issue creations = %+v, want two", creations)
		}
	})
}

// list_work_items reads the state of each Change Proposal from GitHub: a
// read that fails tells the agent to call again, without the cause, and is
// logged; the call again lists it (M7-Q28).
func TestListWorkItemsAsksAgainWhenAChangeProposalIsUnreadable(t *testing.T) {
	t.Parallel()
	var intake *configurabletarget.Intake
	run, maintainer, source := m7Run(t, capturing(targets["memory"], &intake), s2Files())
	run.Script(dispatcher, createWorkItem("S1", "slice", "S1: Add the greeting file", "Write the greeting file."), scriptedagent.Finish("dispatched", dispatchedSum))
	run.Script(baseline.Developer, scriptedagent.OpenChangeProposal("Add the greeting file", "Adds the greeting file."), scriptedagent.Finish("proposed_waiting", "Proposed the greeting file."))
	startMilestone(t, run, maintainer, source)
	pull := onlyNewPullRequest(t, run, 0)

	dispatchAgain(run, maintainer, source,
		injecting(run, fakegithub.Fault{Method: http.MethodGet, Path: fmt.Sprintf("/repos/acme/widgets/pulls/%d", pull.Number), Status: http.StatusBadGateway, Times: 1}),
		listWorkItems(),
		listWorkItems(),
		scriptedagent.Finish("dispatched", dispatchedSum))

	lists := wantToolAnswers(t, run, dispatcher, toolListWorkItems, regexp.MustCompile(`call list_work_items again`), nil)
	if strings.Contains(lists[0].Text, "502") {
		t.Errorf("the failed list answered %q, want no cause", lists[0].Text)
	}
	object := listedObject(t, lists[1].Text, "S1")
	if !strings.Contains(object, fmt.Sprintf(`"number":%d`, pull.Number)) || !strings.Contains(object, pull.HeadSHA) || !openValue.MatchString(object) {
		t.Errorf("list_work_items's S1 = %s, want its open Change Proposal #%d at %s", object, pull.Number, pull.HeadSHA)
	}
	logged := slices.ContainsFunc(intake.CoordinatorLogs(), func(record configurabletarget.LogRecord) bool {
		return record.Level > 0 && strings.Contains(record.Message, "list_work_items could not read")
	})
	if !logged {
		t.Error("the coordinator logged no warning about the failed list")
	}
}

// A call again with the same key adds no second sub-issue (M7-Q64).
func TestCreateWorkItemAgainAddsNoSecondSubIssue(t *testing.T) {
	t.Parallel()
	run, maintainer, source := m7Run(t, targets["memory"], s2Files())
	run.Script(dispatcher, createSlice(), createSlice(), scriptedagent.Finish("dispatched", dispatchedSum))
	run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
	startMilestone(t, run, maintainer, source)

	wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, nil, nil)
	created := wantOneIssueCreatedAndLinked(t, run)
	if subIssues := run.GitHub().SubIssues(source); !slices.Equal(subIssues, []int{created.Number}) {
		t.Errorf("the sub-issues of the Source Issue = %v, want #%d", subIssues, created.Number)
	}
	additions := 0
	for _, request := range run.GitHub().Requests() {
		if request.Method == http.MethodPost && strings.HasSuffix(request.Path, "/sub_issues") {
			additions++
		}
	}
	if additions != 1 {
		t.Errorf("sub-issue additions = %d, want one", additions)
	}
}

// Each closure of a Source Issue with open Started Work Items posts its own
// report: closed, reopened, and closed again, the Source Issue gets two
// (M7-Q72).
func TestEveryClosureOfTheSourceReportsTheOpenStartedWorkItems(t *testing.T) {
	t.Parallel()
	run, maintainer, source := m7Run(t, targets["memory"], s2Files())
	numbers := s2Closing(t, run, maintainer, source, "S1")
	reports := func() int {
		count := 0
		for _, body := range commentsSince(t, run, source, 0) {
			if namesWorkItemOf(run, numbers[0]).MatchString(body) && stayOpen.MatchString(body) {
				count++
			}
		}
		return count
	}
	run.CloseIssue(maintainer, source)
	run.Step()
	settle(run)
	if got := reports(); got != 1 {
		t.Fatalf("reports after the first closure = %d, want one", got)
	}
	run.ReopenIssue(maintainer, source)
	run.Step()
	settle(run)
	run.CloseIssue(maintainer, source)
	run.Step()
	settle(run)
	if got := reports(); got != 2 {
		t.Errorf("reports after the second closure = %d, want two", got)
	}
}

// The Work Items that one Dispatcher Turn starts are admitted in the order
// it started them (M7-Q20), not in the order of their Work Item IDs: the
// effect worker takes effects due at the same time in the order they were
// recorded. The Issues and so the IDs are fixed, and by ID order #3 comes
// before #2, so admitting by ID would fail here.
func TestWorkItemsStartedInOneTurnAreAdmittedInStartOrder(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, source := m7Run(t, target, s2Files())
		keys := []string{"S1", "S2", "S3", "S4"}
		intents := []scriptedagent.Intent{}
		for _, key := range keys {
			intents = append(intents, createWorkItem(key, "slice", key+": Change the greeting", "Change the greeting."))
			run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented "+key+"."))
		}
		run.Script(dispatcher, append(intents, scriptedagent.Finish("dispatched", dispatchedSum))...)
		startMilestone(t, run, maintainer, source)

		want := []string{fmt.Sprintf("dispatch DISPATCHER #%d", source)}
		for _, key := range keys {
			want = append(want, fmt.Sprintf("implement DEVELOPER #%d", createdNumber(t, run, key+": Change the greeting")))
		}
		wantIssueAdmissions(t, run, want...)
	})
}

// list_work_items shows a Started Work Item's current Workflow and title: after
// a human renames it and rebinds it from slice to feature, it lists feature,
// while its link keeps the Workflow it was started into (M7-Q28, Q77).
func TestListWorkItemsShowsTheWorkflowOfARebinding(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, source := m7Run(t, target, m7Files(startedBy(byMilestone), map[string]string{"feature": featureDefinition("")}))
		run.Script(dispatcher, createSlice(), scriptedagent.Finish("dispatched", dispatchedSum))
		run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
		startMilestone(t, run, maintainer, source)
		started := wantOneIssueCreatedAndLinked(t, run).Number
		dormant(run, maintainer, started)
		if err := run.GitHub().EditIssueTitle(maintainer, started, "S1: Renamed"); err != nil {
			t.Fatal(err)
		}
		run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Built the feature."))
		run.AddLabel(maintainer, started, featureLabel)
		run.Step()
		settle(run)

		run.Script(dispatcher, listWorkItems(), scriptedagent.Finish("dispatched", dispatchedSum))
		run.Comment(maintainer, source, "/omnigrex dispatch")
		run.Step()
		settle(run)
		lists := wantToolAnswers(t, run, dispatcher, toolListWorkItems, nil)
		if object := listedObject(t, lists[0].Text, "S1"); !strings.Contains(object, `"workflow":"feature"`) || !strings.Contains(object, `"title":"S1: Renamed"`) {
			t.Errorf("list_work_items's S1 after the rebinding = %s, want the Workflow feature and the new title", object)
		}
	})
}
