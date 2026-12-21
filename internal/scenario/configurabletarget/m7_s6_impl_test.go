package configurabletarget_test

// M7 slice S6 implementation: the edge cases of Pinned plans and get_plan
// that the acceptance scenarios (m7_s6_test.go) leave out (M7-Q34, Q35,
// Q42, decision 0100). A create_work_item call again after a call that
// created no Issue and a replan pins the newer plan; a Work Item that no Dispatcher started reads only its
// own plans, and get_plan names what it holds when a call names no plan;
// a plan reads without the deployment's credentials (LL3); and a Pinned
// plan stays readable after its source's Issue is closed, since plans are
// kept as long as their Work Item's records (M7-Q35).

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// A Started Work Item pins its source's chain as it stands when its Issue
// is created (M7-Q34, Q42): the Dispatcher's first create_work_item fails
// at GitHub after the key was reserved, before the Issue exists, the
// milestone replans P2, and the call again with the same key creates the
// slice, which pins the milestone's P2, not the P1 of the failed call.
func TestCreateWorkItemCalledAgainAfterAReplanPinsTheNewerPlan(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, source := m7Run(t, target, s6Files())
		startMilestonePlanned(t, run, maintainer, source)

		createS1 := createWorkItem("S1", "slice", "S1: The greeting", "Write the greeting file.")
		run.Script(dispatcher,
			scriptedagent.Hook(func(context.Context) error {
				run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPost, Path: issuesPath, Status: http.StatusBadGateway, Times: 1})
				return nil
			}),
			createS1,
			scriptedagent.Finish("dispatched", dispatchedSum))
		omnigrexCommand(run, maintainer, source, "dispatch")
		wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, unavailableCall)
		if created, _ := createdIssues(t, run); len(created) != 0 {
			t.Fatalf("Issues the Developer App created = %s, want none after the failed call", describedIssues(created))
		}

		advanceDefaultBranch(run, maintainer, "replan")
		run.Script(planner, planned(rootPlanTwo))
		omnigrexCommand(run, maintainer, source, "replan")

		run.Script(dispatcher, createS1, scriptedagent.Finish("dispatched", dispatchedSum))
		run.Script(slicePlanner, getPlan(nil), getPlan(map[string]any{"level": 1}), planned(slicePlanOne))
		omnigrexCommand(run, maintainer, source, "dispatch")
		createdNumber(t, run, "S1: The greeting")

		roots := wantCheckouts(t, run, planner, 2)
		wantDistinctCommits(t, roots...)
		calls := wantPlanCalls(t, run, slicePlanner, 2)
		wantPlanIndex(t, "S1's index", calls[0], nil, []planEntry{{source, 2, roots[1]}})
		wantNotListed(t, "S1's index", calls[0], roots[0])
		wantPlanText(t, "S1's level 1", calls[1], rootPlanTwo, rootPlanOne)
	})
}

// A Work Item that a human bound pins nothing: its index lists its own
// revisions, newest first with the current one marked, and holds the
// current plan's text without the deployment's credentials (LL3). A call
// that names a level it does not pin, a revision it does not hold, a
// badly named revision, or both a level and a revision returns no plan
// and says what to call instead.
func TestGetPlanOfAHumanBoundWorkItemReadsItsOwnPlans(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, source := m7Run(t, target, s6Files())
		startMilestonePlanned(t, run, maintainer, source)

		leaked := rootPlanTwo + "\nThe client reads the key " + scenario.ProviderAPIKey + ".\n"
		advanceDefaultBranch(run, maintainer, "replan")
		run.Script(planner, planned(leaked))
		omnigrexCommand(run, maintainer, source, "replan")

		run.Script(dispatcher,
			getPlan(nil),
			getPlan(map[string]any{"revision": "P1"}),
			getPlan(map[string]any{"level": 1}),
			getPlan(map[string]any{"revision": "P3"}),
			getPlan(map[string]any{"revision": "p1"}),
			getPlan(map[string]any{"level": 1, "revision": "P1"}),
			scriptedagent.Finish("dispatched", dispatchedSum))
		omnigrexCommand(run, maintainer, source, "dispatch")

		roots := wantCheckouts(t, run, planner, 2)
		wantDistinctCommits(t, roots...)
		calls := toolResults(run, dispatcher, toolGetPlan)
		if len(calls) != 6 {
			t.Fatalf("get_plan calls of the Dispatcher = %+v, want 6", calls)
		}
		for index, call := range calls[:2] {
			if call.Status != scriptedagent.Succeeded {
				t.Fatalf("get_plan call %d = %s %q, want an answer", index, call.Status, call.Text)
			}
		}
		index := calls[0].Text
		wantPlanIndex(t, "the milestone's index", index, []planEntry{{source, 2, roots[1]}, {source, 1, roots[0]}}, nil)
		if strings.Index(index, roots[1]) > strings.Index(index, roots[0]) {
			t.Errorf("the milestone's index lists P1 before P2, want its own revisions newest first:\n%s", index)
		}
		if !regexp.MustCompile(`"revision":"P2","commit":"` + roots[1] + `","current":true`).MatchString(index) {
			t.Errorf("the milestone's index does not mark P2 as its current plan:\n%s", index)
		}
		wantPlanText(t, "the milestone's index", index, rootPlanTwo, rootPlanOne)
		if strings.Contains(index, scenario.ProviderAPIKey) || !strings.Contains(index, "The client reads the key") {
			t.Errorf("the milestone's index = %s, want the current plan without the provider credential (LL3)", index)
		}
		wantPlanText(t, "revision P1", calls[1].Text, rootPlanOne, rootPlanTwo)

		for offset, refused := range []struct {
			label string
			want  *regexp.Regexp
		}{
			{"level 1 of a Work Item that pins nothing", regexp.MustCompile(`pins 0 plans, so there is no level 1`)},
			{"an unknown revision", regexp.MustCompile(`has 2 plan revisions of its own, so there is no revision P3`)},
			{"a badly named revision", regexp.MustCompile(`no revision name such as P1`)},
			{"both a level and a revision", regexp.MustCompile(`level or revision, not both`)},
		} {
			call := calls[2+offset]
			if call.Status != scriptedagent.ToolError || !strings.HasPrefix(call.Text, "Omnigrex returned no plan: ") || !refused.want.MatchString(call.Text) {
				t.Errorf("get_plan of %s = %s %q, want a tool error that matches %q", refused.label, call.Status, call.Text, refused.want)
			}
		}
	})
}

// Plans are kept as long as their Work Item's records (M7-Q35): after a
// human closes the milestone's Issue, the slice it started still reads the
// milestone's pinned P1.
func TestPinnedPlanStaysReadableAfterItsSourceIsClosed(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, source := m7Run(t, target, s6Files())
		startMilestonePlanned(t, run, maintainer, source)

		advanceDefaultBranch(run, maintainer, "slice")
		run.Script(dispatcher, createWorkItem("S1", "slice", "S1: The greeting", "Write the greeting file."), scriptedagent.Finish("dispatched", dispatchedSum))
		run.Script(slicePlanner, planned(slicePlanOne))
		omnigrexCommand(run, maintainer, source, "dispatch")
		slice := createdNumber(t, run, "S1: The greeting")

		run.CloseIssue(maintainer, source)
		run.Step()
		settle(run)

		advanceDefaultBranch(run, maintainer, "slice-replan")
		run.Script(slicePlanner, getPlan(nil), getPlan(map[string]any{"level": 1}), planned(slicePlanTwo))
		omnigrexCommand(run, maintainer, slice, "replan")

		rootOne := wantCheckouts(t, run, planner, 1)[0]
		sliceOne := wantCheckouts(t, run, slicePlanner, 2)[0]
		wantDistinctCommits(t, rootOne, sliceOne)
		calls := wantPlanCalls(t, run, slicePlanner, 2)
		wantPlanIndex(t, "the slice's index after the close", calls[0], []planEntry{{slice, 1, sliceOne}}, []planEntry{{source, 1, rootOne}})
		wantPlanText(t, "the slice's level 1 after the close", calls[1], rootPlanOne, slicePlanOne)
	})
}
