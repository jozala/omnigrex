package configurabletarget_test

import (
	"fmt"
	"maps"
	"net/http"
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

// mirrorOffer is what the page of a Work Item without a Linked Issue tells of
// getting one.
type mirrorOffer struct {
	Reason string `json:"reason"`
	Key    string `json:"key"`
}

func (run *startRun) mirrorOffer(reference string) mirrorOffer {
	run.t.Helper()
	var page struct {
		Mirror mirrorOffer `json:"mirror"`
	}
	if !run.read(proxied, workItemsPath+"/"+reference, annSigned, &page) {
		run.t.FailNow()
	}
	return page.Mirror
}

// repeatable is a decision with what the contract says of a repeated one.
type repeatable struct {
	decided
	Repeated string `json:"repeated"`
}

// Two people who see the same Work Item create or link its Issue once, and the
// second one learns who did (UI-Q12). The page of a closed Work Item offers neither
// and tells the reason for which Omnigrex refuses both.
func TestTwoPeopleWhoWantAnIssueGetOne(t *testing.T) {
	t.Parallel()
	startScenario(t, "ui-born-work-item-gets-issue/asked for by two people", conversationFiles(), "", func(t *testing.T, run *startRun) {
		existing := run.OpenIssue(run.bob, "Greeting?", "We never greet anyone.")
		run.Step()
		for index, wish := range []struct {
			path string
			body any
		}{{"/mirror", nil}, {"/mirror/link", map[string]int{"number": existing}}} {
			reference := fmt.Sprintf("W-%d", index+1)
			run.creates(greeting, reference)
			seen := run.mirrorOffer(reference)
			if seen.Reason != "" || seen.Key == "" {
				t.Errorf("%s offers an Issue as %+v, want a key and nothing against it", reference, seen)
			}
			for _, person := range []struct {
				headers  map[string]string
				repeated string
			}{{annSigned, ""}, {carlSigned, "by_somebody_else"}, {annSigned, "by_you"}} {
				var result repeatable
				run.submits(workItemsPath+"/"+reference+wish.path, seen.Key, person.headers, wish.body, &result)
				run.wantAccepted(wish.path+" by "+person.headers["Remote-Name"], &result.decided, byAnn)
				if result.Repeated != person.repeated {
					t.Errorf("%s by %s is repeated %q, want %q", wish.path, person.headers["Remote-Name"], result.Repeated, person.repeated)
				}
			}
			run.Step()
			settle(run.Run)
		}
		if issues := run.GitHub().Projection().Issues; len(issues) != 2 {
			t.Errorf("Issues = %+v, want the linked one and a new one", issues)
		}

		run.creates(greeting, "W-3")
		run.must(run.core.Close(t.Context(), ann, "W-3"))
		closed := run.mirrorOffer("W-3")
		if !strings.Contains(closed.Reason, "W-3 is closed") || closed.Key != "" {
			t.Errorf("the closed W-3 offers an Issue as %+v, want why it can get none", closed)
		}
		for path, body := range map[string]any{"/mirror": nil, "/mirror/link": map[string]int{"number": existing}} {
			refused := run.acted("W-3", path, body)
			run.wantRefusal(path+" of a closed Work Item", &refused, closed.Reason)
		}
	})
}

// An edit through the API changes only what the request names, and needs something
// to change (UI-Q5).
func TestAnEditClearsNothingThatItLeavesOut(t *testing.T) {
	t.Parallel()
	startScenario(t, "title-and-description-edited/one of them", conversationFiles(), "", func(t *testing.T, run *startRun) {
		run.creates(greeting, "W-1")
		title := run.acted("W-1", "/texts", map[string]string{"title": "Say hello"})
		run.wantAccepted("the edit of the title", &title, byAnn)
		if page := run.shows("W-1"); page.WorkItem.Title != "Say hello" || page.Description != unlinkedDescription {
			t.Errorf("the page has the title %q and the description %q, want the new title alone", page.WorkItem.Title, page.Description)
		}
		description := run.acted("W-1", "/texts", map[string]string{"description": "Say it."})
		run.wantAccepted("the edit of the description", &description, byAnn)
		if page := run.shows("W-1"); page.WorkItem.Title != "Say hello" || page.Description != "Say it." {
			t.Errorf("the page has the title %q and the description %q, want both edits", page.WorkItem.Title, page.Description)
		}
		texts := workItemsPath + "/W-1/texts"
		run.wantStatus("an edit of nothing", http.MethodPost, texts, run.post(texts, "a", annSigned, map[string]string{}), http.StatusBadRequest)
	})
}

// The page of a Work Item reads each thing on GitHub once, however many Workflows
// it offers, before there is a Change Proposal and with one.
func TestThePageReadsEachThingOnGitHubOnce(t *testing.T) {
	t.Parallel()
	startScenario(t, "work-item-created-not-started/reads", lifecycleFiles(t, mergedActions), "", func(t *testing.T, run *startRun) {
		run.creates(greeting, "W-1")
		run.develops()
		developed := greeting
		developed.Workflow = developmentFlow
		run.creates(developed, "W-2")
		run.Step()
		for _, reference := range []string{"W-1", "W-2"} {
			before := len(run.GitHub().Requests())
			run.startable(reference)
			run.shows(reference)
			read := map[string]int{}
			for _, request := range run.GitHub().Requests()[before:] {
				read[request.Path]++
			}
			for path, times := range read {
				if times != 1 {
					t.Errorf("the page of %s reads %s %d times, want once", reference, path, times)
				}
			}
			// The repository, its default branch, two directories with 8 Definitions
			// and 3 Agent Profiles, and what belongs to the branch of the Work Item.
			if len(read) != 16 {
				t.Errorf("the page of %s reads %d things, want 16: %q", reference, len(read), slices.Sorted(maps.Keys(read)))
			}
		}
	})
}
