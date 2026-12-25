package configurabletarget_test

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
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
			var repeated creation
			run.submits(workItemsPath, key, annSigned, both, &repeated)
			run.wantAccepted("the repeated creation", &repeated.decided, byAnn)
			run.wantAccepted("the start of the repeated creation", repeated.Start, byAnn)
			run.wantAccepted("the Issue of the repeated creation", repeated.Mirror, byAnn)
			if repeated.Reference != first.Reference {
				t.Errorf("the repeated creation is %s, want %s again", asJSON(repeated), first.Reference)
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
