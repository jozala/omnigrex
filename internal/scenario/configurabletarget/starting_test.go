package configurabletarget_test

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// A creation repeated with its key does what the first one could not (UI-Q12): it
// starts the Workflow, and asks for no second Issue.
func TestARepeatedCreationFinishesWhatTheFirstCouldNot(t *testing.T) {
	t.Parallel()
	startScenario(t, "work-item-started-without-issue/repeated after an outage", lifecycleFiles(t, mergedActions), "", func(t *testing.T, run *startRun) {
		run.Step()
		run.startable(run.creates(greeting, "W-1").Reference)
		both, key := greeting, uuid.NewString()
		both.Workflow, both.Mirror = developmentFlow, true

		end := run.codeHostDown()
		var first creation
		run.submits(workItemsPath, key, annSigned, both, &first)
		end()
		run.wantRefusal("the start while GitHub is down", first.Start)
		run.wantAccepted("asking for the Issue while GitHub is down", first.Mirror, byAnn)

		run.develops()
		for range 2 {
			// The contract has repeated, and only the first answer lacks it.
			var repeated struct {
				creation
				Repeated string `json:"repeated"`
			}
			run.submits(workItemsPath, key, annSigned, both, &repeated)
			run.wantAccepted("the repeated creation", &repeated.decided, byAnn)
			run.wantAccepted("the start of the repeated creation", repeated.Start, byAnn)
			run.wantAccepted("the Issue of the repeated creation", repeated.Mirror, byAnn)
			if repeated.Reference != first.Reference || repeated.Repeated != "by_you" {
				t.Errorf("the repeated creation is %s, want %s again, repeated by the same person", asJSON(repeated), first.Reference)
			}
			run.Step()
		}
		if items, issues, stages := run.storedWorkItems(), run.GitHub().Projection().Issues, admittedStages(run.Run); len(items) != 2 || len(issues) != 1 || !slices.Equal(stages, []string{"develop"}) {
			t.Errorf("there are %d Work Items and %d Issues, and the Stages %q ran, want W-1 and W-2, one Issue, and develop once", len(items), len(issues), stages)
		}
	})
}

// A default branch whose Workflows cannot run offers none, and tells why
// (UI-Q38), for a new Work Item and for one that there is.
func TestWorkflowsThatCannotRunAreNotOffered(t *testing.T) {
	t.Parallel()
	files := maps.Clone(conversationFiles())
	broken := ""
	for path := range files {
		if strings.HasPrefix(path, ".omnigrex/workflows/") {
			broken, files[path] = path, "name: [\n"
		}
	}
	startScenario(t, "work-item-created-not-started/broken Workflows", files, "", func(t *testing.T, run *startRun) {
		run.creates(greeting, "W-1")
		for _, path := range []string{workflowsPath + "?repository=" + widgetsName, workItemsPath + "/W-1/workflows"} {
			var list struct {
				Workflows  []any  `json:"workflows"`
				Unreadable string `json:"unreadable"`
			}
			if !run.read(proxied, path, annSigned, &list) {
				continue
			}
			if len(list.Workflows) != 0 || !strings.Contains(list.Unreadable, broken[strings.LastIndex(broken, "/")+1:]) {
				t.Errorf("%s = %+v, want no Workflow and a reason that names %s", path, list, broken)
			}
		}
	})
}

// A Workflow that is not for people is offered on the Work Item alone that a
// Dispatcher started into it, which a person may start over once it is dormant
// (M7-Q71, UI-Q38).
func TestAStartedWorkItemOffersItsWorkflow(t *testing.T) {
	t.Parallel()
	startScenario(t, "work-item-created-not-started/started by a Dispatcher", m7Files(startedBy(byMilestone), nil), "", func(t *testing.T, run *startRun) {
		run.Script(dispatcher, createSlice(), scriptedagent.Finish("dispatched", dispatchedSum))
		run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
		milestone := greeting
		milestone.Workflow = "milestone"
		run.creates(milestone, "W-1")
		run.Step()
		settle(run.Run)

		if starts := run.startable("W-1"); len(starts) != 1 || starts["milestone"].Name == "" {
			t.Errorf("W-1 offers %+v, want milestone alone", starts)
		}
		run.must(run.core.Close(t.Context(), ann, "W-2"))
		run.must(run.core.Reopen(t.Context(), ann, "W-2"))
		run.Step()
		again := run.startable("W-2")["slice"]
		if !again.Admissible {
			t.Fatalf("W-2 offers slice as %+v, want it admissible", again)
		}
		run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented it again."))
		var result decided
		run.submits(workItemsPath+"/W-2/start", again.Key, annSigned, map[string]string{"workflow": "slice"}, &result)
		run.wantAccepted("starting slice over", &result, byAnn)
		run.Step()
	})
}
