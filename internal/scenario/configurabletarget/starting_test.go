package configurabletarget_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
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
		run.wantRefusal("the start while GitHub is down", first.Start, "the Code Host cannot be reached now, so this did not happen. Try again later.")
		run.wantAccepted("asking for the Issue while GitHub is down", first.Mirror, byAnn)

		run.develops()
		for range 2 {
			// The contract has repeated, and only the first answer lacks it.
			var repeated struct {
				creation
				Repeated string `json:"repeated"`
			}
			run.submits(workItemsPath, key, annSigned, both, &repeated)
			run.wantAccepted("the repeated creation", &repeated.startDecision, byAnn)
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

// The key of a creation repeats only the same creation (UI-Q12): with other options
// it creates another Work Item, and does nothing to the first one in its creator's
// name.
func TestAKeyWithAnotherCreationIsAnotherOne(t *testing.T) {
	t.Parallel()
	startScenario(t, "work-item-created-not-started/another creation under its key", lifecycleFiles(t, mergedActions), "", func(t *testing.T, run *startRun) {
		run.Step()
		key, more := uuid.NewString(), greeting
		more.Workflow, more.Mirror = developmentFlow, true
		run.develops()
		for index, item := range []newWorkItem{greeting, more} {
			var result repeatable
			created := struct {
				*repeatable
				Reference string `json:"reference"`
			}{repeatable: &result}
			run.submits(workItemsPath, key, []map[string]string{annSigned, carlSigned}[index], item, &created)
			if want := fmt.Sprintf("W-%d", index+1); !result.Accepted || result.Repeated != "" || created.Reference != want {
				t.Errorf("the creation of %+v = %s, want a new Work Item %s", item, asJSON(created), want)
			}
			run.Step()
			settle(run.Run)
		}
		if waiting := slices.Sorted(maps.Keys(run.listed("?state=not_started"))); !slices.Equal(waiting, []string{"W-1"}) {
			t.Errorf("not started are %q, want W-1 as Ann left it", waiting)
		}
		run.wantMirror("W-1", 0)
	})
}

// Texts that no Work Item can have create none, and the reason tells which text it
// is and what it can be (UI-Q12).
func TestACreationWithBadTextsIsRefused(t *testing.T) {
	t.Parallel()
	startScenario(t, "work-item-created-not-started/bad texts", conversationFiles(), "", func(t *testing.T, run *startRun) {
		run.Step()
		for name, bad := range map[string]struct{ title, description, reason string }{
			"no title":                       {" ", "", "a title has 1 to 256 characters on one line."},
			"a title of 257 characters":      {strings.Repeat("ż", 257), "", "a title has 1 to 256 characters on one line."},
			"a title of two lines":           {"Two\nlines", "", "a title has 1 to 256 characters on one line."},
			"a title with a NUL":             {"Say\x00hello", "", "a title has 1 to 256 characters on one line."},
			"a description of 70000 bytes":   {"Say hello", strings.Repeat("a", 70000), "a description has at most 60000 bytes"},
			"a description with a NUL":       {"Say hello", "Say\x00it", "without NUL characters"},
			"a title and description so bad": {"", "\x00", "a title has"},
		} {
			var refused creation
			run.submits(workItemsPath, uuid.NewString(), annSigned, newWorkItem{Repository: widgetsName, Title: bad.title, Description: bad.description}, &refused)
			if run.wantRefusal(name, &refused.startDecision, bad.reason); refused.Reference != "" {
				t.Errorf("%s created %s", name, refused.Reference)
			}
		}
		if items := run.storedWorkItems(); len(items) != 0 {
			t.Errorf("there are %d Work Items, want none", len(items))
		}
	})
}

// Equal creations at the same time create one Work Item, and each gets the answer
// (UI-Q12).
func TestEqualCreationsAtTheSameTimeCreateOne(t *testing.T) {
	t.Parallel()
	startScenario(t, "work-item-started-without-issue/at the same time", lifecycleFiles(t, mergedActions), "", func(t *testing.T, run *startRun) {
		run.Step()
		run.develops()
		both, key := greeting, uuid.NewString()
		both.Workflow, both.Mirror = developmentFlow, true
		responses := make([]*httptest.ResponseRecorder, 8)
		var group sync.WaitGroup
		for index := range responses {
			group.Go(func() { responses[index] = run.post(workItemsPath, key, annSigned, both) })
		}
		group.Wait()
		for _, response := range responses {
			run.wantStatus("an equal creation", http.MethodPost, workItemsPath, response, http.StatusOK)
			var result creation
			run.must(json.Unmarshal(response.Body.Bytes(), &result))
			run.wantAccepted("the creation", &result.startDecision, byAnn)
			run.wantAccepted("its start", result.Start, byAnn)
			run.wantAccepted("its Issue", result.Mirror, byAnn)
			if result.Reference != "W-1" {
				t.Errorf("the creation is %s, want W-1", asJSON(result))
			}
		}
		run.Step()
		settle(run.Run)
		if items, issues, stages := run.storedWorkItems(), run.GitHub().Projection().Issues, admittedStages(run.Run); len(items) != 1 || len(issues) != 1 || !slices.Equal(stages, []string{"develop"}) {
			t.Errorf("there are %d Work Items and %d Issues, and the Stages %q ran, want one of each", len(items), len(issues), stages)
		}
	})
}

// A creation whose start failed is repeated after somebody started the Work Item on
// its page (UI-Q12): the same Workflow does not start again, and another one that is
// active refuses it.
func TestACreationIsRepeatedAfterAStartOnThePage(t *testing.T) {
	t.Parallel()
	startScenario(t, "work-item-created-not-started/started before the creation is repeated", lifecycleFiles(t, mergedActions), "", func(t *testing.T, run *startRun) {
		run.Step()
		run.startable(run.creates(greeting, "W-1").Reference)
		for index, workflow := range []string{developmentFlow, planningFlow} {
			reference, item, key := fmt.Sprintf("W-%d", index+2), greeting, uuid.NewString()
			item.Workflow = developmentFlow
			end := run.codeHostDown()
			var created creation
			run.submits(workItemsPath, key, annSigned, item, &created)
			end()
			run.wantRefusal("the start while GitHub is down", created.Start)

			if workflow == developmentFlow {
				run.develops()
			} else {
				run.Script(planner, scriptedagent.FinishWithOutput("drafted", "Drafted the plan.", "Write greeting.txt."))
			}
			var started startDecision
			run.submits(workItemsPath+"/"+reference+"/start", run.startable(reference)[workflow].Key, carlSigned, map[string]string{"workflow": workflow}, &started)
			byCarl := &timelineAuthor{Kind: "user", Name: carl.Name}
			run.wantAccepted("the start of "+workflow, &started, byCarl)
			run.Step()

			var repeated creation
			run.submits(workItemsPath, key, annSigned, item, &repeated)
			run.Step()
			if run.wantAccepted("the repeated creation", &repeated.startDecision, byAnn); repeated.Reference != reference {
				t.Errorf("the repeated creation is %s, want %s", asJSON(repeated), reference)
			}
			if workflow == developmentFlow {
				run.wantAccepted("its start", repeated.Start, byCarl)
			} else {
				run.wantRefusal("its start", repeated.Start, planningFlow)
			}
			if attempts := run.item(int64(index + 2)).Attempts; len(attempts) != 1 {
				t.Errorf("%s has %d Attempts, want one", reference, len(attempts))
			}
		}
	})
}

// A failure to create the Issue, and one to write to the linked one, tell what to do
// on the page that shows them (UI-Q41): the first is tried again there under a new
// key, after which its page tells that the Issue is being created and no more of the
// failure.
func TestAnIssueThatFailedIsAskedForAgain(t *testing.T) {
	t.Parallel()
	startScenario(t, "mirror-failure-tells-what-to-do/an Issue", conversationFiles(), "", func(t *testing.T, run *startRun) {
		existing := run.OpenIssue(run.bob, "Greeting?", "We never greet anyone.")
		run.creates(greeting, "W-1")
		run.creates(greeting, "W-2")
		end := run.GitHub().InjectOutage(
			fakegithub.Fault{Method: http.MethodPost, Path: issuesPath, Status: http.StatusForbidden},
			fakegithub.Fault{Method: http.MethodPatch, Path: issuePathOf(existing), Status: http.StatusForbidden})
		asked := run.mirrorOffer("W-1").Key
		var created startDecision
		run.submits(workItemsPath+"/W-1/mirror", asked, annSigned, nil, &created)
		run.wantAccepted("asking for an Issue", &created, byAnn)
		linked := run.acted("W-2", "/mirror/link", map[string]int{"number": existing})
		run.wantAccepted("linking", &linked, byAnn)
		for range 72 {
			run.AdvanceClock(time.Hour)
			run.Step()
		}
		for reference, advice := range map[string]string{"W-1": "Then create the Issue again here.", "W-2": "Then change the title or the description here"} {
			if failures := run.shows(reference).MirrorFailures; len(failures) != 1 || failures[0].Part != "work_item" || !strings.Contains(failures[0].Advice, advice) {
				t.Errorf("the page of %s tells of the failures %s, want the advice %q", reference, asJSON(failures), advice)
			}
		}
		end()

		again := run.mirrorOffer("W-1")
		if again.Key == asked || again.Key == "" {
			t.Fatalf("W-1 offers an Issue as %+v after the failure, want another key than %q", again, asked)
		}
		run.submits(workItemsPath+"/W-1/mirror", again.Key, annSigned, nil, &created)
		run.wantAccepted("asking again", &created, byAnn)
		if page := run.shows("W-1"); len(page.MirrorFailures) != 0 || page.Mirror == nil || !page.Mirror.Pending {
			t.Errorf("the page tells of the mirror %s and the failures %s, want it pending alone", asJSON(page.Mirror), asJSON(page.MirrorFailures))
		}
		run.Step()
		settle(run.Run)
		if mirror := run.shows("W-1").Mirror; mirror == nil || mirror.URL == "" {
			t.Errorf("the page tells of the mirror %s, want the new Issue", asJSON(mirror))
		}
	})
}

// A default branch whose Workflows cannot run offers none, and tells why
// without any credential (UI-Q38), for a new Work Item and for one that there is. A
// refused start hides a credential in its reason, too.
func TestWorkflowsThatCannotRunAreNotOffered(t *testing.T) {
	t.Parallel()
	files := maps.Clone(conversationFiles())
	broken := ""
	for path := range files {
		if strings.HasPrefix(path, ".omnigrex/workflows/") {
			broken, files[path] = path, "version: 1\n"+scenario.ProviderAPIKey+": 1\n"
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
			if strings.Contains(list.Unreadable, scenario.ProviderAPIKey) || !strings.Contains(list.Unreadable, "[REDACTED]") {
				t.Errorf("%s tells %q, want it without the credential", path, list.Unreadable)
			}
		}
		refused := run.acted("W-1", "/start", map[string]string{"workflow": scenario.ProviderAPIKey})
		if run.wantRefusal("starting a credential", &refused, "[REDACTED]"); strings.Contains(refused.Reason, scenario.ProviderAPIKey) {
			t.Errorf("the start is refused because %q, want it without the credential", refused.Reason)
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
		var result startDecision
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
	startDecision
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
				run.wantAccepted(wish.path+" by "+person.headers["Remote-Name"], &result.startDecision, byAnn)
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

// A refused link changes nothing, so the page keeps its key, and another Issue is
// linked with that same key: only what was accepted is remembered (UI-Q12).
func TestAnotherIssueIsLinkedAfterARefusedOne(t *testing.T) {
	t.Parallel()
	startScenario(t, "ui-born-work-item-gets-issue/an existing one after a refused one", conversationFiles(), "", func(t *testing.T, run *startRun) {
		const link = "/mirror/link"
		taken := run.OpenIssue(run.bob, "Greeting?", "We never greet anyone.")
		free := run.OpenIssue(run.bob, "Say hello", "Say it to everyone.")
		run.Step()
		run.creates(greeting, "W-1")
		linked := run.acted("W-1", link, map[string]int{"number": taken})
		run.wantAccepted("linking W-1", &linked, byAnn)
		run.creates(greeting, "W-2")

		seen := run.mirrorOffer("W-2")
		if seen.Key == "" {
			t.Fatalf("W-2 offers an Issue as %+v, want a key", seen)
		}
		var refused, accepted repeatable
		run.submits(workItemsPath+"/W-2"+link, seen.Key, annSigned, map[string]int{"number": taken}, &refused)
		run.wantRefusal("linking the Issue of W-1", &refused.startDecision, fmt.Sprintf("#%d", taken), "another Work Item")
		if after := run.mirrorOffer("W-2"); after.Key != seen.Key {
			t.Errorf("W-2 offers an Issue as %+v after the refusal, want still the key %q", after, seen.Key)
		}
		run.submits(workItemsPath+"/W-2"+link, seen.Key, annSigned, map[string]int{"number": free}, &accepted)
		run.wantAccepted("linking another Issue with the same key", &accepted.startDecision, byAnn)
		if accepted.Repeated != "" {
			t.Errorf("linking another Issue is repeated %q, want it done now", accepted.Repeated)
		}
		run.Step()
		settle(run.Run)
		run.wantMirror("W-1", taken)
		run.wantMirror("W-2", free)
	})
}

// Turning GitHub collaboration off gives up an Issue that still waits to be created,
// without a failure (UI-Q42). On again, the Issue can be asked for anew, by the same
// person and by another one, and also after an earlier failure (UI-Q12).
func TestAnIssueCanBeAskedForAfterTheIntegrationWasOff(t *testing.T) {
	t.Parallel()
	startScenario(t, "ui-born-work-item-gets-issue/asked for before the integration was off", conversationFiles(), "", func(t *testing.T, run *startRun) {
		again := map[string]map[string]string{"W-1": annSigned, "W-2": carlSigned}
		used := map[string][]string{}
		asks := func(when, reference string, person map[string]string) {
			t.Helper()
			offer := run.mirrorOffer(reference)
			if offer.Key == "" || slices.Contains(used[reference], offer.Key) {
				t.Errorf("%s %s offers an Issue as %+v, want another key than %q", when, reference, offer, used[reference])
			}
			used[reference] = append(used[reference], offer.Key)
			var result repeatable
			run.submits(workItemsPath+"/"+reference+"/mirror", offer.Key, person, nil, &result)
			if !result.Accepted || result.Repeated != "" {
				t.Errorf("%s asking for the Issue of %s is %s, want it accepted as a new request", when, reference, asJSON(result))
			}
		}
		offAndOn := func() {
			t.Helper()
			for _, off := range []bool{true, false} {
				run.must(run.observed.Restart(func(deployment *scenario.Deployment) { deployment.GitHubCollaborationOff = off }))
				run.Step()
			}
		}
		run.creates(greeting, "W-1")
		run.creates(greeting, "W-2")

		end := run.GitHub().InjectOutage(fakegithub.Fault{Method: http.MethodPost, Path: issuesPath, Status: http.StatusForbidden})
		for reference := range again {
			asks("at first", reference, annSigned)
		}
		offAndOn()
		for reference, person := range again {
			asks("after it was off", reference, person)
		}
		for range 72 {
			run.AdvanceClock(time.Hour)
			run.Step()
		}
		for reference, person := range again {
			asks("after a failure", reference, person)
		}
		offAndOn()
		end()
		for reference, person := range again {
			asks("after a failure and being off", reference, person)
		}
		run.Step()
		settle(run.Run)
		for reference := range again {
			if mirror := run.shows(reference).Mirror; mirror == nil || mirror.URL == "" {
				t.Errorf("the page of %s tells of the mirror %s, want its Issue", reference, asJSON(mirror))
			}
		}
		if issues := run.GitHub().Projection().Issues; len(issues) != 2 {
			t.Errorf("Issues = %+v, want one for each Work Item", issues)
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

// The core tells the same of the starts in its list of all actions as in that of the
// starts alone, which the page shows: the same Workflows, with the same keys and
// reasons, and why there are none. The API has them in one of its lists only.
func TestEveryListTellsTheSameOfTheStarts(t *testing.T) {
	t.Parallel()
	files := lifecycleFiles(t, mergedActions)
	startScenario(t, "work-item-created-not-started/one source of the starts", files, "", func(t *testing.T, run *startRun) {
		wantSame := func(when string, unreadable bool) {
			t.Helper()
			var list struct {
				Workflows  []workflowStart `json:"workflows"`
				Unreadable string          `json:"unreadable"`
			}
			run.read(proxied, workItemsPath+"/W-1/workflows", annSigned, &list)
			want := list.Workflows
			if unreadable {
				want = append(want, workflowStart{Reason: list.Unreadable})
			}
			available, err := run.core.Available(t.Context(), "W-1")
			run.must(err)
			var got []workflowStart
			for _, action := range available {
				if action.Kind == configurabletarget.ActionStart {
					got = append(got, workflowStart{Name: action.Name, Admissible: action.Admissible, Reason: action.Reason, Key: action.Key})
				}
			}
			if len(got) == 0 || !slices.Equal(got, want) || (list.Unreadable != "") != unreadable {
				t.Errorf("%s the actions have the starts\n%+v\nand the page has\n%+v, unreadable because %q", when, got, list.Workflows, list.Unreadable)
			}
			if slices.ContainsFunc(got, func(start workflowStart) bool { return start.Name == releaseFlow }) {
				t.Errorf("%s the Workflow %s is offered, which only another one starts", when, releaseFlow)
			}
			for _, action := range (&movingRun{run.pageRun}).offered().Actions {
				if action.Kind == string(configurabletarget.ActionStart) {
					t.Errorf("%s the API offers %+v among the actions, too", when, action)
				}
			}
		}
		run.creates(greeting, "W-1")
		wantSame("before the first start", false)
		run.develops()
		start := run.acted("W-1", "/start", map[string]string{"workflow": developmentFlow})
		run.wantAccepted("the start", &start, byAnn)
		wantSame("while an Attempt is active", false)
		run.Step()
		wantSame("after the Attempt", false)
		run.CommitDefaultBranch(run.bob, map[string]string{".omnigrex/workflows/broken.yaml": "version: 7\n"})
		wantSame("with an invalid Definition", true)
	})
}

// While GitHub cannot be read, a Work Item is created and its Issue asked for all the
// same, and only its Workflow does not start (UI-Q41; decision 0110). The person learns
// whether trying again helps or somebody has to act.
func TestACreationTellsWhetherTryingAgainHelps(t *testing.T) {
	t.Parallel()
	startScenario(t, "work-item-started-without-issue/when GitHub cannot be read", lifecycleFiles(t, mergedActions), "", func(t *testing.T, run *startRun) {
		run.Step()
		both, of := greeting, workItemsPath+"/W-"
		both.Workflow, both.Mirror = developmentFlow, true
		number := 0
		for how, failure := range codeHostFailures {
			number++
			reference := fmt.Sprintf("W-%d", number)
			end := run.GitHub().InjectOutage(failure.fault)
			created := run.creates(both, reference)
			run.wantAccepted("asking for the Issue", created.Mirror, byAnn)
			if created.Start == nil || created.Start.Accepted || !failure.says(created.Start.Reason) {
				t.Errorf("while the Code Host %s the start is %s, want why it did not happen, and to try again only if that may help", how, asJSON(created.Start))
			}
			status := http.StatusServiceUnavailable
			if failure.lasts {
				status = http.StatusInternalServerError
			}
			path := fmt.Sprint(of, number, "/workflows")
			listed := run.request(proxied, nil, http.MethodGet, path, annSigned)
			run.wantStatus("while the Code Host "+how, http.MethodGet, path, listed, status)
			path = fmt.Sprint(of, number, "/start")
			started := run.post(path, "key-1", annSigned, map[string]string{"workflow": developmentFlow})
			run.wantStatus("while the Code Host "+how, http.MethodPost, path, started, status)
			for _, response := range []*httptest.ResponseRecorder{listed, started} {
				if !failure.says(response.Body.String()) {
					t.Errorf("while the Code Host %s the API says %s, want to try again only if that may help", how, response.Body)
				}
			}
			end()
		}
	})
}

// The page of a Work Item reads each thing on GitHub once for each of its lists,
// however many actions and Workflows it offers, before there is a Change Proposal and
// with one. What a commit holds is read once for all lists, pages, and openings
// (M9 slice U6), and what can change each time.
func TestThePageReadsEachThingOnGitHubOnce(t *testing.T) {
	t.Parallel()
	startScenario(t, "work-item-created-not-started/reads", lifecycleFiles(t, mergedActions), "", func(t *testing.T, run *startRun) {
		run.creates(greeting, "W-1")
		run.develops()
		developed := greeting
		developed.Workflow = developmentFlow
		run.creates(developed, "W-2")
		run.Step()
		// Of a new commit: the repository, its default branch, two directories with 8
		// Definitions and 3 Agent Profiles, and what belongs to the branch of the Work
		// Item. Of the same commit: all but the directories and what they hold.
		const all, changing = 16, 3
		first := all
		run.CommitDefaultBranch(run.bob, map[string]string{"README.md": "Another commit."})
		for _, page := range []string{workItemsPath + "/W-1", workItemsPath + "/W-2", workItemsPath + "/W-1"} {
			for _, path := range []string{page, page + "/workflows", page + "/actions"} {
				want := changing
				if path == page {
					want = 0
				} else {
					want, first = first, changing
				}
				before := len(run.GitHub().Requests())
				var answered any
				run.read(proxied, path, annSigned, &answered)
				read := map[string]int{}
				for _, request := range run.GitHub().Requests()[before:] {
					read[request.Path]++
				}
				for thing, times := range read {
					if times != 1 {
						t.Errorf("%s reads %s %d times, want once", path, thing, times)
					}
				}
				if len(read) != want {
					t.Errorf("%s reads %d things, want %d: %q", path, len(read), want, slices.Sorted(maps.Keys(read)))
				}
			}
		}
	})
}
