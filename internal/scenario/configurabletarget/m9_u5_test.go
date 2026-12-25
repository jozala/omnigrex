package configurabletarget_test

// M9 slice U5 "Starting work" (M9 plan sections 2.2, 2.4, 2.5, and 4.1; design
// record UI-Q1, Q4, Q5, Q12, Q15, Q16, Q17, Q18, Q27, Q28, Q29, Q38, Q41, Q42,
// Q43). The scenarios run on every target (memory, and postgres in the
// integration tier) and act through the API alone, as a person in the UI does.
// They are written from the plan and the record before the implementation.
// ui/browser/starting.spec.ts covers what only the page does.
//
// The reading of the record that they take:
//
//   - What the core decides is an answer with 200, whether it accepted or not.
//     A Work Item that was created stays when its Workflow could not be started,
//     also because GitHub is down, and the answer tells what did not happen.
//   - The Workflows that only another Workflow starts are not offered at all.
//     One that a person may start, but not now, is told with the reason.
//   - A repository that is not installed any more is refused like any other wish
//     that Omnigrex cannot fulfil, because the person may have seen it offered.
//   - While the GitHub collaboration integration is off, the answers hold nothing
//     about Issues, also for a Work Item that has a Linked Issue.
//   - Comments that an Issue brings when it is linked were not written since a
//     Human Handoff, whenever they were written on GitHub.
//
// That a Work Item that is not started never is in the inbox needs the inbox of
// slice U3, and "involving me" its filter: here the creator is checked as the
// author of the first texts, from which that filter is to be answered.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// The operations of the slice.
const (
	repositoriesPath = "/api/repositories"
	workflowsPath    = "/api/workflows"
)

const (
	widgetsName = scenario.Owner + "/" + scenario.Repository
	gadgetsName = scenario.Owner + "/" + gadgets
)

// carlSigned are the headers that the proxy sets for Carl.
var carlSigned = map[string]string{"Remote-User": "cberg77", "Remote-Name": carl.Name, "Remote-Email": "carl@corp.example"}

// newWorkItem is what a person fills in to create a Work Item.
type newWorkItem struct {
	Repository  string `json:"repository"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Workflow    string `json:"workflow,omitempty"`
	Mirror      bool   `json:"mirror,omitempty"`
}

// greeting is the Work Item that most scenarios create.
var greeting = newWorkItem{Repository: widgetsName, Title: unlinkedTitle, Description: unlinkedDescription}

// startDecision is what Omnigrex decided about an action.
type startDecision struct {
	Accepted bool            `json:"accepted"`
	Reason   string          `json:"reason"`
	By       *timelineAuthor `json:"by"`
}

// creation is what became of a newWorkItem.
type creation struct {
	startDecision
	Reference string         `json:"reference"`
	Start     *startDecision `json:"start"`
	Mirror    *startDecision `json:"mirror"`
}

// mirroredPage is what the page of a Work Item tells of its mirroring.
type mirroredPage struct {
	workItemPage
	Mirror *struct {
		Kind    string `json:"kind"`
		Name    string `json:"name"`
		URL     string `json:"url"`
		Pending bool   `json:"pending"`
	} `json:"mirror"`
	MirrorFailures []struct {
		Part     string    `json:"part"`
		Reason   string    `json:"reason"`
		Advice   string    `json:"advice"`
		FailedAt time.Time `json:"failed_at"`
	} `json:"mirror_failures"`
}

// workflowStart is a Workflow as the Work Item offers it.
type workflowStart struct {
	Name       string `json:"name"`
	Admissible bool   `json:"admissible"`
	Reason     string `json:"reason"`
	Key        string `json:"key"`
}

// startRun is a pageRun whose people start work.
type startRun struct{ *pageRun }

// startScenario runs play as the scenario name on every target, with the address
// of the UI, "" for none.
func startScenario(t *testing.T, name string, files map[string]string, address string, play func(t *testing.T, run *startRun)) {
	t.Helper()
	mirrorScenario(t, name, files, address, func(t *testing.T, run *mirrorRun) { play(t, &startRun{&pageRun{uiRun: &uiRun{run}}}) })
}

// post sends body, a text as it is and any other value as JSON, to path under
// key, "" for none, with headers.
func (run *startRun) post(path, key string, headers map[string]string, body any) *httptest.ResponseRecorder {
	run.t.Helper()
	content, raw := body.(string)
	if !raw && body != nil {
		encoded, err := json.Marshal(body)
		run.must(err)
		content = string(encoded)
	}
	request := httptest.NewRequestWithContext(run.t.Context(), http.MethodPost, "https://omnigrex.example"+path, bytes.NewBufferString(content))
	request.Header.Set("Content-Type", "application/json")
	if key != "" {
		request.Header.Set("Idempotency-Key", key)
	}
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response := httptest.NewRecorder()
	run.core.UI(proxied, nil).ServeHTTP(response, request)
	return response
}

// wantStatus checks that response to method on path has status, and the schema
// that the contract has for it.
func (run *startRun) wantStatus(what, method, path string, response *httptest.ResponseRecorder, status int) {
	run.t.Helper()
	if response.Code != status {
		run.t.Errorf("%s: %s %s = %d %q, want %d", what, method, path, response.Code, response.Body, status)
		return
	}
	contract := apiContract(run.t)
	requested, _, _ := strings.Cut(path, "?")
	schema := contractObject(contract, "paths", contractPath(contract, requested), strings.ToLower(method), "responses", fmt.Sprint(status), "content", "application/json", "schema")
	if schema == nil {
		run.t.Fatalf("the contract has no JSON response %d of %s %s", status, method, path)
	}
	var value any
	if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil {
		run.t.Errorf("%s %s returned %q, want JSON: %v", method, path, response.Body, err)
		return
	}
	for _, problem := range violations(contract, schema, value, "the response") {
		run.t.Errorf("%s %s breaks the contract: %s", method, path, problem)
	}
}

// submits posts body to path under key as the person of headers, and returns
// what Omnigrex decided into result. It stops the test unless the API answers,
// for nothing after it can happen then.
func (run *startRun) submits(path, key string, headers map[string]string, body, result any) {
	run.t.Helper()
	response := run.post(path, key, headers, body)
	run.wantStatus("a write", http.MethodPost, path, response, http.StatusOK)
	if response.Code != http.StatusOK {
		run.t.FailNow()
	}
	run.must(json.Unmarshal(response.Body.Bytes(), result))
}

// creates creates item as Ann under a key of its own, and stops the test unless
// it is the Work Item reference then.
func (run *startRun) creates(item newWorkItem, reference string) creation {
	run.t.Helper()
	var result creation
	run.submits(workItemsPath, uuid.NewString(), annSigned, item, &result)
	if !result.Accepted || result.Reference != reference {
		run.t.Fatalf("creating %+v = %+v, want it accepted as %s", item, result, reference)
	}
	return result
}

// acted posts body to the path below the Work Item reference as Ann under a key
// of its own, and returns what Omnigrex decided.
func (run *startRun) acted(reference, path string, body any) startDecision {
	run.t.Helper()
	var result startDecision
	run.submits(workItemsPath+"/"+reference+path, uuid.NewString(), annSigned, body, &result)
	return result
}

// wantAccepted stops the test unless got is accepted as done by person.
func (run *startRun) wantAccepted(what string, got *startDecision, person *timelineAuthor) {
	run.t.Helper()
	if got == nil || !got.Accepted || got.Reason != "" || got.By == nil || *got.By != *person {
		run.t.Fatalf("%s = %s, want it accepted as done by %s", what, asJSON(got), person.Name)
	}
}

// wantRefusal checks that got is refused with a reason that names every one of
// words.
func (run *startRun) wantRefusal(what string, got *startDecision, words ...string) {
	run.t.Helper()
	if got == nil || got.Accepted || got.Reason == "" || got.By != nil {
		run.t.Errorf("%s = %s, want it refused with a reason", what, asJSON(got))
		return
	}
	for _, word := range words {
		if !strings.Contains(got.Reason, word) {
			run.t.Errorf("%s is refused because %q, want the reason to name %q", what, got.Reason, word)
		}
	}
}

func asJSON(value any) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

// wantOffered checks in which repositories a person can create a Work Item.
func (run *startRun) wantOffered(when string, names ...string) {
	run.t.Helper()
	var list struct {
		Repositories []struct {
			Name string `json:"name"`
		} `json:"repositories"`
	}
	if !run.read(proxied, repositoriesPath, annSigned, &list) {
		run.t.FailNow()
	}
	offered := []string{}
	for _, repository := range list.Repositories {
		offered = append(offered, repository.Name)
	}
	if !slices.Equal(offered, names) {
		run.t.Errorf("%s the repositories %q are offered, want %q (UI-Q4)", when, offered, names)
	}
}

// startable are the Workflows that the Work Item reference offers, by name.
func (run *startRun) startable(reference string) map[string]workflowStart {
	run.t.Helper()
	var list struct {
		Workflows []workflowStart `json:"workflows"`
	}
	if !run.read(proxied, workItemsPath+"/"+reference+"/workflows", annSigned, &list) {
		run.t.FailNow()
	}
	starts := map[string]workflowStart{}
	for _, start := range list.Workflows {
		starts[start.Name] = start
	}
	return starts
}

// shows reads the page of the Work Item reference, with what it tells of its
// mirroring.
func (run *startRun) shows(reference string) mirroredPage {
	run.t.Helper()
	var page mirroredPage
	if !run.read(proxied, workItemsPath+"/"+reference, annSigned, &page) {
		run.t.FailNow()
	}
	return page
}

// wantMirror checks that the page of the Work Item reference names its Linked
// Issue number and links to it, or that it has none yet when number is 0.
func (run *startRun) wantMirror(reference string, number int) {
	run.t.Helper()
	mirror := run.shows(reference).Mirror
	if mirror == nil || mirror.Kind != "Issue" {
		run.t.Errorf("the page of %s tells of the mirror %s, want one of the kind Issue, the provider's word", reference, asJSON(mirror))
		return
	}
	if number == 0 {
		if mirror.Name != "" || mirror.URL != "" {
			run.t.Errorf("the page of %s has the mirror %s, want none yet", reference, asJSON(mirror))
		}
		return
	}
	if want := run.issue(number).HTMLURL; mirror.URL != want || !strings.Contains(mirror.Name, fmt.Sprintf("#%d", number)) || mirror.Pending {
		run.t.Errorf("the page of %s has the mirror %s, want the link %s and a name with #%d", reference, asJSON(mirror), want, number)
	}
}

// codeHostDown makes every read that the scenario needed so far fail, until end
// is called.
func (run *startRun) codeHostDown() (end func()) {
	var down []fakegithub.Fault
	read := map[string]bool{}
	for _, request := range run.GitHub().Requests() {
		if request.Method == http.MethodGet && !read[request.Path] {
			read[request.Path] = true
			down = append(down, fakegithub.Fault{Method: http.MethodGet, Path: request.Path, Status: http.StatusServiceUnavailable})
		}
	}
	if len(down) == 0 {
		run.t.Fatal("the scenario read nothing from GitHub yet, so nothing can be down")
	}
	return run.GitHub().InjectOutage(down...)
}

// develops has the Developer publish a Change Proposal, which ends the Attempt.
func (run *startRun) develops() {
	run.Script(baseline.Developer, scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."), scriptedagent.Finish("published", "Published it."))
}

// installed-repository-offered (UI-Q4; M9 plan section 2.5): Omnigrex offers the
// repositories in the installations of the Developer App without any
// configuration. It lists them when it starts, also when it missed what happened
// before, and follows the webhooks while it runs, of one repository and of the
// whole installation. A repository that is no longer installed keeps its Work
// Items: they are listed and can be read. It is not offered for new ones, and
// creating one there is refused with a reason.
func TestInstalledRepositoryOffered(t *testing.T) {
	t.Parallel()
	startScenario(t, "installed-repository-offered", lifecycleFiles(t, mergedActions), "", func(t *testing.T, run *startRun) {
		run.Step()
		run.wantOffered("after the start", widgetsName)

		second := run.AddRepository(gadgets, run.files)
		run.restarts()
		run.wantOffered("after a start with another repository", gadgetsName, widgetsName)
		inGadgets := greeting
		inGadgets.Repository = gadgetsName
		run.creates(inGadgets, "W-1")

		second.SetRepositoryInstalled(false)
		run.Step()
		run.wantOffered("after removing "+gadgets, widgetsName)
		if row := run.listed("?state=not_started")["W-1"]; row.Repository != gadgetsName {
			t.Errorf("the overview lists W-1 as %+v, want it kept in %s (UI-Q4)", row, gadgetsName)
		}
		if page := run.shows("W-1"); page.Description != unlinkedDescription {
			t.Errorf("the page of W-1 has the description %q, want %q", page.Description, unlinkedDescription)
		}
		var refused creation
		run.submits(workItemsPath, uuid.NewString(), annSigned, inGadgets, &refused)
		run.wantRefusal("creating a Work Item in a repository that is not installed", &refused.startDecision, gadgetsName)
		if items := run.storedWorkItems(); len(items) != 1 || refused.Reference != "" {
			t.Errorf("the refused creation is %+v with %d Work Items stored, want W-1 alone", refused, len(items))
		}
		ofGadgets := workflowsPath + "?repository=" + gadgetsName
		run.wantStatus("a repository that is not installed", http.MethodGet, ofGadgets, run.request(proxied, nil, http.MethodGet, ofGadgets, annSigned), http.StatusNotFound)

		second.SetRepositoryInstalled(true)
		run.Step()
		run.wantOffered("after adding "+gadgets+" again", gadgetsName, widgetsName)
		run.creates(inGadgets, "W-2")

		for _, change := range []struct {
			change  fakegithub.InstallationChange
			offered []string
		}{
			{fakegithub.InstallationSuspended, nil}, {fakegithub.InstallationUnsuspended, []string{gadgetsName, widgetsName}},
			{fakegithub.InstallationDeleted, nil}, {fakegithub.InstallationCreated, []string{gadgetsName, widgetsName}},
		} {
			run.GitHub().ChangeInstallation(change.change)
			run.Step()
			run.wantOffered("after the installation event "+string(change.change), change.offered...)
		}

		second.SetRepositoryInstalled(false)
		run.GitHub().LoseDeliveries()
		run.restarts()
		run.wantOffered("after a start that follows a missed removal", widgetsName)
	})
}

// restarts restarts Omnigrex with the same settings.
func (run *startRun) restarts() {
	run.t.Helper()
	run.must(run.observed.Restart(func(*scenario.Deployment) {}))
	run.Step()
}

// work-item-started-without-issue (UI-Q1, Q18, Q38, Q43; M9 plan section 2.4):
// Ann sees the Workflows that a person may start, creates a Work Item with a
// title and a description, and starts one of them in the same step. The Developer
// works from these texts, and its Change Proposal names the Work Item and closes
// no Issue. There is no Issue, and Omnigrex asked GitHub for none. Ann is the
// person who created it. When the submission is repeated, also by Carl, nothing
// happens again, and he learns that Ann did it.
func TestWorkItemStartedWithoutIssue(t *testing.T) {
	t.Parallel()
	startScenario(t, "work-item-started-without-issue", lifecycleFiles(t, mergedActions), "", func(t *testing.T, run *startRun) {
		run.Step()
		var offered struct {
			Workflows []struct {
				Name string `json:"name"`
			} `json:"workflows"`
		}
		if !run.read(proxied, workflowsPath+"?repository="+widgetsName, annSigned, &offered) {
			t.FailNow()
		}
		names := []string{}
		for _, workflow := range offered.Workflows {
			names = append(names, workflow.Name)
		}
		if want := []string{deliveryFlow, developmentFlow, handmergedFlow, keptFlow, lingeringFlow, planningFlow, reworkFlow}; !slices.Equal(names, want) {
			t.Errorf("the Workflows %q are offered, want %q, without %s, which only another Workflow starts (UI-Q38)", names, want, releaseFlow)
		}

		run.develops()
		started, key := greeting, uuid.NewString()
		started.Workflow = developmentFlow
		var result creation
		run.submits(workItemsPath, key, annSigned, started, &result)
		if run.wantAccepted("creating the Work Item", &result.startDecision, byAnn); result.Reference != "W-1" || result.Mirror != nil {
			t.Fatalf("the creation is %s, want W-1 and nothing about an Issue that nobody asked for", asJSON(result))
		}
		run.wantAccepted("starting its Workflow", result.Start, byAnn)
		run.Step()

		page, _ := run.page("completed")
		if page.Description != unlinkedDescription || page.WorkItem.Title != unlinkedTitle || page.WorkItem.Repository != widgetsName || page.WorkItem.Workflow != developmentFlow {
			t.Errorf("the page tells of %+v with the description %q, want what Ann wrote", page.WorkItem, page.Description)
		}
		wantReported(t, "the Developer's Turn", onlyPrompt(t, profilePrompts(run.Run, baseline.Developer), 0, "Developer"), unlinkedTitle, unlinkedDescription)
		pulls := run.pullRequestsOf(run.GitHub(), scenario.Repository)
		if len(pulls) != 1 {
			t.Fatalf("Pull Requests = %q, want the Change Proposal", describedPulls(pulls))
		}
		wantNamed(t, pulls[0], "W-1")
		if issues := run.GitHub().Projection().Issues; len(issues) != 0 {
			t.Errorf("Issues = %+v, want none", issues)
		}
		for _, request := range run.GitHub().Requests() {
			if request.Path == issuesPath && request.Method == http.MethodPost {
				t.Error("Omnigrex tried to create an Issue that nobody asked for")
			}
		}
		if creator := run.item(1).Texts[0].Author; creator != (repository.Person{Kind: repository.PersonOmnigrexUser, Name: ann.Name, ExternalID: "ann"}) {
			t.Errorf("W-1 was created by %+v, want Ann, so that it involves her (UI-Q18)", creator)
		}

		var repeated creation
		run.submits(workItemsPath, key, carlSigned, started, &repeated)
		run.Step()
		if run.wantAccepted("the repeated creation", &repeated.startDecision, byAnn); repeated.Reference != "W-1" {
			t.Errorf("the repeated creation is %s, want W-1 again (UI-Q12)", asJSON(repeated))
		}
		if items, stages := run.storedWorkItems(), admittedStages(run.Run); len(items) != 1 || !slices.Equal(stages, []string{"develop"}) {
			t.Errorf("after the repetition there are %d Work Items and the Stages %q ran, want one and develop once (UI-Q12)", len(items), stages)
		}
		run.wantNothingPersonalLogged()
	})
}

// wantNothingPersonalLogged checks that no log record of Omnigrex holds a name,
// an email address, or a text of a person's.
func (run *startRun) wantNothingPersonalLogged() {
	run.t.Helper()
	for _, record := range run.observed.CoordinatorLogs() {
		logged := record.Message + " " + strings.Join(slices.Collect(maps.Values(record.Attrs)), " ")
		for _, personal := range []string{ann.Name, annSigned["Remote-Email"], carl.Name, carlSigned["Remote-Email"], unlinkedTitle, "Greet new contributors."} {
			if strings.Contains(logged, personal) {
				run.t.Errorf("the log holds %q: %s", personal, logged)
			}
		}
	}
}

// A Work Item stays when its Workflow does not start, and the person learns why
// (UI-Q41, Q42): because GitHub is down, because the Workflow is not for people
// (UI-Q38), or because there is no such Workflow. It is not started then, and Ann
// can start one from its page.
func TestAWorkItemStaysWhenItsWorkflowDoesNotStart(t *testing.T) {
	t.Parallel()
	startScenario(t, "work-item-started-without-issue/when the start fails", lifecycleFiles(t, mergedActions), "", func(t *testing.T, run *startRun) {
		run.develops()
		first := greeting
		first.Workflow = developmentFlow
		run.creates(first, "W-1")
		run.Step()

		end := run.codeHostDown()
		result := run.creates(first, "W-2")
		end()
		run.wantRefusal("starting a Workflow while GitHub is down", result.Start)
		for index, workflow := range []string{releaseFlow, "missing"} {
			other, reference := greeting, fmt.Sprintf("W-%d", index+3)
			other.Workflow = workflow
			result := run.creates(other, reference)
			run.wantRefusal("starting "+workflow, result.Start, workflow)
		}
		run.Step()
		if waiting := slices.Sorted(maps.Keys(run.listed("?state=not_started"))); !slices.Equal(waiting, []string{"W-2", "W-3", "W-4"}) {
			t.Errorf("not started are %q, want the three whose Workflow did not start (UI-Q29)", waiting)
		}

		run.develops()
		start := run.acted("W-2", "/start", map[string]string{"workflow": developmentFlow})
		run.wantAccepted("starting it later", &start, byAnn)
		run.Step()
		if row := run.listed("?state=completed")["W-2"]; row.Workflow != developmentFlow {
			t.Errorf("the overview lists W-2 as %+v, want %s completed", row, developmentFlow)
		}
	})
}

// work-item-created-not-started (UI-Q12, Q28, Q29, Q38): Ann creates a Work Item
// without a Workflow. Nothing runs, and only the filter "not started" finds it.
// Its page offers the Workflows that a person may start. Ann starts planning, and
// Carl, who still sees the same page, starts it as well: he learns that Ann did.
// While its Attempt goes on, every start is refused with the reason, which the
// page tells before. When the Attempt has ended, Ann starts development on the
// same Work Item.
func TestWorkItemCreatedNotStarted(t *testing.T) {
	t.Parallel()
	startScenario(t, "work-item-created-not-started", lifecycleFiles(t, mergedActions), "", func(t *testing.T, run *startRun) {
		if result := run.creates(greeting, "W-1"); result.Start != nil || result.Mirror != nil {
			t.Errorf("the creation tells %s, want nothing about a Workflow or an Issue that nobody asked for", asJSON(result))
		}
		run.Step()
		run.page("not_started")
		if active := run.listed(""); len(active) != 0 || len(run.AgentTurns()) != 0 {
			t.Errorf("the overview lists %v by default after %d Turns, want nothing to be active (UI-Q29)", active, len(run.AgentTurns()))
		}

		seen := run.startable("W-1")
		if names := slices.Sorted(maps.Keys(seen)); !slices.Equal(names, []string{deliveryFlow, developmentFlow, handmergedFlow, keptFlow, lingeringFlow, planningFlow, reworkFlow}) {
			t.Errorf("W-1 offers the Workflows %q, want all but %s (UI-Q38)", names, releaseFlow)
		}
		for name, start := range seen {
			if !start.Admissible || start.Reason != "" {
				t.Errorf("%s is offered as %+v, want it admissible", name, start)
			}
		}

		run.Script(planner, scriptedagent.FinishWithOutput("drafted", "Drafted the plan.", "Write greeting.txt."))
		planning := map[string]string{"workflow": planningFlow}
		for _, person := range []map[string]string{annSigned, carlSigned} {
			var result startDecision
			run.submits(workItemsPath+"/W-1/start", seen[planningFlow].Key, person, planning, &result)
			run.wantAccepted("starting planning by "+person["Remote-Name"], &result, byAnn)
			run.Step()
		}
		run.attemptsIn(repository.AttemptActive)
		run.page("idle")

		for name, start := range run.startable("W-1") {
			if start.Admissible || !activeAttempt.MatchString(start.Reason) {
				t.Errorf("%s is offered as %+v while planning is active, want it refused for that (UI-Q28)", name, start)
			}
		}
		refused := run.acted("W-1", "/start", map[string]string{"workflow": developmentFlow})
		if run.wantRefusal("starting development while planning is active", &refused); !activeAttempt.MatchString(refused.Reason) {
			t.Errorf("starting development is refused because %q, want because planning is active (UI-Q28)", refused.Reason)
		}
		run.attemptsIn(repository.AttemptActive)

		run.Script(planner, planned("Write greeting.txt in Polish."))
		run.acts(configurabletarget.ActionDeclared, "replan", "")
		run.attemptsIn(repository.AttemptCompleted)
		again := run.startable("W-1")[developmentFlow]
		if !again.Admissible || again.Key == seen[developmentFlow].Key {
			t.Errorf("after planning, development is offered as %+v, want it admissible under a new key", again)
		}
		run.develops()
		var result startDecision
		run.submits(workItemsPath+"/W-1/start", again.Key, carlSigned, map[string]string{"workflow": developmentFlow}, &result)
		run.wantAccepted("starting development by Carl", &result, &timelineAuthor{Kind: "user", Name: carl.Name})
		run.Step()
		run.attemptsIn(repository.AttemptCompleted, repository.AttemptCompleted)
		if page, _ := run.page("completed"); page.WorkItem.Workflow != developmentFlow || len(page.PlanRevisions) != 2 {
			t.Errorf("the page tells of %+v with %d plan revisions, want development with both plans of planning (UI-Q28)", page.WorkItem, len(page.PlanRevisions))
		}
	})
}

// Starting reads GitHub (UI-Q41 as amended): while it is down, the Workflows of
// the repository and of the Work Item, and a start, are an error of the Code
// Host. Nothing changed, and the same submission is accepted later.
func TestStartingInOmnigrexNeedsTheCodeHost(t *testing.T) {
	t.Parallel()
	startScenario(t, "work-item-created-not-started/while GitHub is down", lifecycleFiles(t, mergedActions), "", func(t *testing.T, run *startRun) {
		run.creates(greeting, "W-1")
		start := run.startable("W-1")[developmentFlow]
		of := workItemsPath + "/W-1"
		end := run.codeHostDown()
		for _, path := range []string{of + "/workflows", workflowsPath + "?repository=" + widgetsName} {
			run.wantStatus("while GitHub is down", http.MethodGet, path, run.request(proxied, nil, http.MethodGet, path, annSigned), http.StatusServiceUnavailable)
		}
		body := map[string]string{"workflow": developmentFlow}
		run.wantStatus("while GitHub is down", http.MethodPost, of+"/start", run.post(of+"/start", start.Key, annSigned, body), http.StatusServiceUnavailable)
		run.Step()
		run.attemptsIn()
		run.shows("W-1")
		end()

		run.develops()
		var result startDecision
		run.submits(of+"/start", start.Key, annSigned, body, &result)
		run.wantAccepted("the repeated start", &result, byAnn)
		run.Step()
		run.attemptsIn(repository.AttemptCompleted)
	})
}

// wantBornIssue checks that the Issue number was created by the Developer App for
// W-1 with title and description, that it links to the Work Item exactly when the
// UI has address, and that nothing of the conversation is on it (UI-Q16, Q43).
func (run *startRun) wantBornIssue(number int, title, description, address string) {
	run.t.Helper()
	issue := run.issue(number)
	rest, found := strings.CutPrefix(visible(issue.Body), description)
	if issue.Title != title || issue.User.Login != developerBot || !found {
		run.t.Errorf("the Issue is %q by %s with the body\n%s\nwant %q by the Developer App with %q (UI-Q16)", issue.Title, issue.User.Login, issue.Body, title, description)
	}
	if rest = strings.TrimSpace(rest); address == "" && rest != "" || address != "" && !linksToWorkItem(rest, "W-1") {
		run.t.Errorf("the body goes on with %q, want a link to W-1 exactly when the UI has an address, %q (UI-Q43)", rest, address)
	}
	wantComments(run.t, run.mirrored(number))
}

// ui-born-work-item-gets-issue (UI-Q15, Q16, Q43; M9 plan section 2.4): Ann has
// an Issue created with the Work Item, or later from its page. Until GitHub has
// it, the page says that it is being created, and then it shows the Issue with
// its name and link. The Issue has the title, the description, and a link to the
// Work Item when the UI has an address. A repeated submission creates no second
// one, and another wish for one is refused.
func TestUIBornWorkItemGetsIssue(t *testing.T) {
	t.Parallel()
	for name, address := range map[string]string{"with the address of the UI": uiAddress, "without an address": ""} {
		startScenario(t, "ui-born-work-item-gets-issue/at creation "+name, conversationFiles(), address, func(t *testing.T, run *startRun) {
			run.Step()
			var context struct {
				MirrorKind string `json:"mirror_kind"`
			}
			if !run.read(proxied, repositoriesPath, annSigned, &context) || context.MirrorKind != "Issue" {
				t.Errorf("the provider calls the mirror %q, want Issue", context.MirrorKind)
			}
			item, key := greeting, uuid.NewString()
			item.Mirror = true
			for range 2 {
				var result creation
				run.submits(workItemsPath, key, annSigned, item, &result)
				if run.wantAccepted("the creation", &result.startDecision, byAnn); result.Reference != "W-1" {
					t.Fatalf("the creation is %s, want W-1", asJSON(result))
				}
				run.wantAccepted("asking for an Issue", result.Mirror, byAnn)
				if mirror := run.shows("W-1").Mirror; len(run.GitHub().Projection().Issues) == 0 && (mirror == nil || !mirror.Pending) {
					t.Errorf("the page tells of the mirror %s, want it to be pending", asJSON(mirror))
				}
				run.Step()
				settle(run.Run)
			}
			if issues := run.GitHub().Projection().Issues; len(issues) != 1 {
				t.Fatalf("Issues = %+v, want one (UI-Q15)", issues)
			}
			run.wantBornIssue(1, unlinkedTitle, unlinkedDescription, address)
			run.wantMirror("W-1", 1)
			if stages := admittedStages(run.Run); len(stages) != 0 {
				t.Errorf("admitted Stages = %q, want none: the Work Item was not started", stages)
			}
		})
	}
	startScenario(t, "ui-born-work-item-gets-issue/later", conversationFiles(), "", func(t *testing.T, run *startRun) {
		run.creates(greeting, "W-1")
		run.wantMirror("W-1", 0)
		run.acts(configurabletarget.ActionComment, "", earlierByAnn)
		created := run.acted("W-1", "/mirror", nil)
		run.wantAccepted("asking for an Issue", &created, byAnn)
		second := run.acted("W-1", "/mirror", nil)
		run.wantRefusal("asking for a second Issue", &second, "W-1")
		run.Step()
		settle(run.Run)

		run.wantBornIssue(1, unlinkedTitle, unlinkedDescription, "")
		run.wantMirror("W-1", 1)
		run.wantNewEntriesBothWays(1, "")
		third := run.acted("W-1", "/mirror", nil)
		run.wantRefusal("asking for another Issue of a linked Work Item", &third, "#1")
		if issues := run.GitHub().Projection().Issues; len(issues) != 1 {
			t.Errorf("Issues = %+v, want one (UI-Q15, Q27)", issues)
		}
	})
}

// ui-born-work-item-gets-issue (UI-Q15, Q16, Q17, Q27): bob wrote an Issue, on
// which alice commented. Ann links her Work Item to it by its number. The comment
// joins the conversation as alice's, with its link. The Issue takes the title and
// the description of the Work Item, and quotes its former body. What cannot be
// linked is refused with the reason, and nothing changes: an Issue of another
// Work Item, one that does not exist, a pull request, and a second Issue. While
// GitHub is down, linking is an error, and the same submission works later.
func TestUIBornWorkItemLinksAnExistingIssue(t *testing.T) {
	t.Parallel()
	const original, comment = "We never greet anyone.", "I would like this too."
	startScenario(t, "ui-born-work-item-gets-issue/an existing one", lifecycleFiles(t, mergedActions), "", func(t *testing.T, run *startRun) {
		link := workItemsPath + "/W-1/mirror/link"
		existing := run.OpenIssue(run.bob, "Greeting?", original)
		run.commented(run.alice, existing, comment)
		run.develops()
		first := greeting
		first.Workflow = developmentFlow
		run.creates(first, "W-1")
		run.Step()
		pull := run.pullRequestsOf(run.GitHub(), scenario.Repository)[0].Number
		run.passes(step)

		for what, number := range map[string]int{"an Issue that does not exist": 99, "a pull request": pull} {
			refused := run.acted("W-1", "/mirror/link", map[string]int{"number": number})
			run.wantRefusal("linking "+what, &refused, fmt.Sprintf("#%d", number))
		}
		run.wantMirror("W-1", 0)

		// The refused links read these paths already, but not the Issue itself.
		end := run.GitHub().InjectOutage(
			fakegithub.Fault{Method: http.MethodGet, Path: issuePathOf(existing), Status: http.StatusServiceUnavailable},
			fakegithub.Fault{Method: http.MethodGet, Path: issuePathOf(existing) + "/comments", Status: http.StatusServiceUnavailable})
		key, body := uuid.NewString(), map[string]int{"number": existing}
		run.wantStatus("while GitHub is down", http.MethodPost, link, run.post(link, key, annSigned, body), http.StatusServiceUnavailable)
		run.wantMirror("W-1", 0)
		end()
		var linked startDecision
		run.submits(link, key, annSigned, body, &linked)
		run.wantAccepted("linking the Issue", &linked, byAnn)
		run.Step()
		settle(run.Run)

		run.wantMirror("W-1", existing)
		issue := run.issue(existing)
		parts := collapsed.FindStringSubmatch(visible(issue.Body))
		if issue.Title != unlinkedTitle || parts == nil || strings.TrimSpace(parts[1]) != unlinkedDescription || !strings.Contains(parts[2], "> "+original) {
			t.Errorf("the Issue is %q with the body\n%s\nwant %q with the description, and the original quoted below (UI-Q16)", issue.Title, issue.Body, unlinkedTitle)
		}
		page := run.shows("W-1")
		if index := slices.IndexFunc(page.Timeline, func(entry timelineEntry) bool { return entry.Text == comment }); index < 0 ||
			*page.Timeline[index].Author != *onTheCodeHost(baseline.Maintainer) || !strings.Contains(page.Timeline[index].URL, fmt.Sprintf("/issues/%d", existing)) {
			t.Errorf("the timeline lacks alice's comment with its link (UI-Q16):\n%s", describedTimeline(page.Timeline))
		}
		if page.Description != unlinkedDescription {
			t.Errorf("the description is %q, want that of the Work Item (UI-Q16)", page.Description)
		}

		run.creates(greeting, "W-2")
		taken := run.acted("W-2", "/mirror/link", body)
		run.wantRefusal("linking the Issue of W-1", &taken, fmt.Sprintf("#%d", existing), "another Work Item")
		free := run.OpenIssue(run.bob, "Say hello", "Say it to everyone.")
		second := run.acted("W-1", "/mirror/link", map[string]int{"number": free})
		run.wantRefusal("linking W-1 to a second Issue", &second, fmt.Sprintf("#%d", existing))
		run.Step()
		settle(run.Run)
		run.wantMirror("W-1", existing)
		run.wantMirror("W-2", 0)
		run.wantTexts(free, "Say hello", "Say it to everyone.")
	})
}

// Nothing about Issues is offered while the integration is off (UI-Q13, Q42): the
// answers name neither the kind of the mirror nor the Linked Issue that the Work
// Item has. A person who still asks for an Issue learns that it is off, and the
// Work Item is created and started all the same. On again, the Linked Issue is
// shown.
func TestNoIssueIsOfferedWithoutTheIntegration(t *testing.T) {
	t.Parallel()
	startScenario(t, "ui-born-work-item-gets-issue/without the integration", lifecycleFiles(t, mergedActions), "", func(t *testing.T, run *startRun) {
		run.Step()
		mirrored := greeting
		mirrored.Mirror = true
		run.creates(mirrored, "W-1")
		run.Step()
		settle(run.Run)
		run.wantMirror("W-1", 1)

		turned := func(on bool) {
			t.Helper()
			run.must(run.observed.Restart(func(deployment *scenario.Deployment) { deployment.GitHubCollaborationOff = !on }))
			run.Step()
		}
		turned(false)
		var context struct {
			MirrorKind string `json:"mirror_kind"`
		}
		if run.read(proxied, repositoriesPath, annSigned, &context); context.MirrorKind != "" {
			t.Errorf("the kind of the mirror is %q while the integration is off, want none", context.MirrorKind)
		}
		if mirror := run.shows("W-1").Mirror; mirror != nil {
			t.Errorf("the page of W-1 tells of the mirror %s while the integration is off, want nothing", asJSON(mirror))
		}
		run.develops()
		mirrored.Workflow = developmentFlow
		result := run.creates(mirrored, "W-2")
		run.wantAccepted("starting its Workflow", result.Start, byAnn)
		run.wantRefusal("an Issue at creation while the integration is off", result.Mirror)
		run.Step()
		created := run.acted("W-2", "/mirror", nil)
		run.wantRefusal("an Issue while the integration is off", &created)
		linked := run.acted("W-2", "/mirror/link", map[string]int{"number": 1})
		run.wantRefusal("linking while the integration is off", &linked)
		if issues := run.GitHub().Projection().Issues; len(issues) != 1 {
			t.Errorf("Issues = %+v, want none but that of W-1", issues)
		}

		turned(true)
		run.wantMirror("W-1", 1)
		run.wantMirror("W-2", 0)
	})
}

// The title and the description are edited on the page (UI-Q5, Q12): each edit is
// a revision by its author, the last write wins, a repeated one changes nothing,
// and the Linked Issue takes the texts. Texts that the core refuses are refused
// with its reason, and the description can become empty.
func TestTitleAndDescriptionEditedOnThePage(t *testing.T) {
	t.Parallel()
	type texts struct {
		Title       string `json:"title"`
		Description string `json:"description"`
	}
	startScenario(t, "title-and-description-edited", conversationFiles(), "", func(t *testing.T, run *startRun) {
		mirrored := greeting
		mirrored.Mirror = true
		run.creates(mirrored, "W-1")
		run.Step()
		settle(run.Run)

		path, key := workItemsPath+"/W-1/texts", uuid.NewString()
		byAnn, byCarl := texts{"Add a Polish greeting", "Greet them in *Polish*."}, texts{"Add a short greeting", ""}
		for _, edit := range []struct {
			key     string
			headers map[string]string
			texts   texts
			by      *timelineAuthor
		}{
			{key, annSigned, byAnn, &timelineAuthor{Kind: "user", Name: ann.Name}},
			{uuid.NewString(), carlSigned, byCarl, &timelineAuthor{Kind: "user", Name: carl.Name}},
			{key, carlSigned, byAnn, &timelineAuthor{Kind: "user", Name: ann.Name}},
		} {
			run.AdvanceClock(time.Minute)
			var result startDecision
			run.submits(path, edit.key, edit.headers, edit.texts, &result)
			run.wantAccepted("the edit "+edit.texts.Title, &result, edit.by)
		}
		for _, title := range []string{" ", strings.Repeat("a", 257), "Two\nlines"} {
			refused := run.acted("W-1", "/texts", texts{title, "Nothing."})
			run.wantRefusal(fmt.Sprintf("the title %.10q", title), &refused, "title")
		}
		run.Step()
		settle(run.Run)

		if page := run.shows("W-1"); page.WorkItem.Title != byCarl.Title || page.Description != "" {
			t.Errorf("the page has the title %q and the description %q, want Carl's texts, the last write (UI-Q5)", page.WorkItem.Title, page.Description)
		}
		run.wantTexts(1, byCarl.Title, "")
		run.wantTextRevisions(0,
			[]string{"Ann Nowak: " + unlinkedTitle, "Ann Nowak: " + byAnn.Title, "Carl Berg: " + byCarl.Title},
			[]string{"Ann Nowak: " + unlinkedDescription, "Ann Nowak: " + byAnn.Description, "Carl Berg: "})
	})
}

// A lasting failure to mirror shows on the page (UI-Q41): which part of the
// integration it concerns, what went wrong, since when, and what to do about it.
// The rest of the Work Item stays as it is, and no answer holds a credential,
// also when GitHub's error repeats one.
func TestAMirrorFailureTellsWhatToDo(t *testing.T) {
	t.Parallel()
	const refusal = "Resource not accessible by integration "
	for part, tc := range map[string]struct {
		fault fakegithub.Fault
		does  func(run *startRun)
	}{
		"conversation": {
			fakegithub.Fault{Method: http.MethodPost, Path: issuePathOf(1) + "/comments"},
			func(run *startRun) { run.acts(configurabletarget.ActionComment, "", "Keep it short.") },
		},
		"work_item": {
			fakegithub.Fault{Method: http.MethodPatch, Path: issuePathOf(1)},
			func(run *startRun) {
				edited := run.acted("W-1", "/texts", map[string]string{"title": "Say hello", "description": ""})
				run.wantAccepted("the edit", &edited, byAnn)
			},
		},
	} {
		startScenario(t, "mirror-failure-tells-what-to-do/"+part, conversationFiles(), "", func(t *testing.T, run *startRun) {
			mirrored := greeting
			mirrored.Mirror = true
			run.creates(mirrored, "W-1")
			run.Step()
			settle(run.Run)
			run.wantMirror("W-1", 1)
			if failures := run.shows("W-1").MirrorFailures; len(failures) != 0 {
				t.Errorf("the page tells of the failures %s, want none while the mirroring works", asJSON(failures))
			}

			fault := tc.fault
			fault.Status, fault.Message = http.StatusForbidden, refusal+scenario.ProviderAPIKey
			run.GitHub().InjectOutage(fault)
			tc.does(run)
			for range 72 {
				run.AdvanceClock(time.Hour)
				run.Step()
			}
			failures := run.shows("W-1").MirrorFailures
			if len(failures) != 1 || failures[0].Part != part || failures[0].Reason == "" || failures[0].Advice == "" || failures[0].Reason == failures[0].Advice {
				t.Errorf("the page tells of the failures %s, want one of the part %s with what went wrong and what to do (UI-Q41)", asJSON(failures), part)
			}
			run.wantMirror("W-1", 1)
			run.wantNoSecret(workItemsPath + "/W-1")
		})
	}
}

// Every write is checked before it acts (M9 plan section 2.2; UI-Q12, Q19): it
// needs a usable key, a body as the contract has it, a person, and its own origin,
// and a Work Item that exists. Nothing changes otherwise.
func TestAWriteThatStartsWorkIsChecked(t *testing.T) {
	t.Parallel()
	startScenario(t, "starting-writes-are-checked", lifecycleFiles(t, mergedActions), "", func(t *testing.T, run *startRun) {
		run.creates(greeting, "W-1")
		run.Step()
		bodies := map[string]any{
			workItemsPath:                      greeting,
			workItemsPath + "/W-1/texts":       map[string]string{"title": "Say hello", "description": "Say it."},
			workItemsPath + "/W-1/start":       map[string]string{"workflow": developmentFlow},
			workItemsPath + "/W-1/mirror":      nil,
			workItemsPath + "/W-1/mirror/link": map[string]int{"number": 1},
		}
		for path, body := range bodies {
			refused := func(what string, status int, response *httptest.ResponseRecorder) {
				t.Helper()
				run.wantStatus(what, http.MethodPost, path, response, status)
			}
			refused("without a key", http.StatusBadRequest, run.post(path, "", annSigned, body))
			refused("with a key of 201 bytes", http.StatusBadRequest, run.post(path, strings.Repeat("k", 201), annSigned, body))
			refused("without a person", http.StatusUnauthorized, run.post(path, "a", nil, body))
			foreign := maps.Clone(annSigned)
			foreign["Origin"], foreign["Sec-Fetch-Site"] = "https://evil.example", "cross-site"
			refused("from another origin", http.StatusForbidden, run.post(path, "b", foreign, body))
			if body != nil {
				members := map[string]any{}
				run.must(json.Unmarshal([]byte(asJSON(body)), &members))
				members["surprise"] = true
				refused("with a member that the contract does not name", http.StatusBadRequest, run.post(path, "c", annSigned, members))
				refused("with no JSON", http.StatusBadRequest, run.post(path, "d", annSigned, "{"))
				refused("with a body of 2 MiB", http.StatusBadRequest, run.post(path, "e", annSigned, strings.Replace(asJSON(body), "{", "{"+strings.Repeat(" ", 2<<20), 1)))
			}
			if missing := strings.Replace(path, "W-1", "W-99", 1); missing != path {
				run.wantStatus("of a Work Item that does not exist", http.MethodPost, missing, run.post(missing, "f", annSigned, body), http.StatusNotFound)
			}
		}
		for path, status := range map[string]int{
			workItemsPath + "/W-99/workflows":          http.StatusNotFound,
			workflowsPath:                              http.StatusBadRequest,
			workflowsPath + "?repository=acme/unknown": http.StatusNotFound,
		} {
			run.wantStatus("a read", http.MethodGet, path, run.request(proxied, nil, http.MethodGet, path, annSigned), status)
		}
		run.Step()
		item := run.item(1)
		if items := run.storedWorkItems(); len(items) != 1 || len(item.Texts) != 1 || len(item.Attempts) != 0 || len(run.GitHub().Projection().Issues) != 0 {
			t.Errorf("the refused writes left %d Work Items, and W-1 with %d texts and %d Attempts, want nothing changed", len(items), len(item.Texts), len(item.Attempts))
		}
	})
}

// The page on which a person creates a Work Item has an address of its own, at
// which the application starts, too, such as after a reload.
func TestTheStartPageHasAnAddress(t *testing.T) {
	t.Parallel()
	uiScenario(t, "start-page-has-an-address", workflowFile(nativeWorkflow), func(t *testing.T, run *uiRun) {
		const index = "<!doctype html><title>The built application</title>"
		built := fstest.MapFS{"index.html": {Data: []byte(index)}}
		if response := run.request(proxied, built, http.MethodGet, "/work-items/new", annSigned); response.Code != http.StatusOK || response.Body.String() != index {
			t.Errorf("GET /work-items/new = %d %q, want the application", response.Code, response.Body)
		}
	})
}

// A resumed agent is told what humans wrote since the Human Handoff. Linking an
// existing Issue during it brings comments into the conversation that people
// wrote about something else before (UI-Q16): they are not among these, whether
// they are older than the Human Handoff or not. What Ann wrote is.
func TestAResumedAgentIsNotToldLinkedCommentsAsNew(t *testing.T) {
	t.Parallel()
	const (
		older, newer = "We should greet everyone.", "Nobody answered me here."
		byAnn        = "The licence is CC0."
		since        = "\nSince the Human Handoff, humans wrote in the Work Item's conversation, oldest first:\n"
	)
	files := map[string]string{".omnigrex/workflows/delivery.yaml": actedWorkflow}
	for name, writes := range map[string]bool{"with a comment of Ann's": true, "without one": false} {
		pageScenario(t, "linked-comments-are-not-new "+name, files, func(t *testing.T, run *pageRun) {
			run.create()
			issue := run.OpenIssue(run.bob, "Greeting?", "We never greet anyone.")
			run.commented(run.bob, issue, older)
			run.Script(baseline.Developer, scriptedagent.OpenChangeProposal("Add the greeting", "Adds it."), scriptedagent.Finish("published", "Added."))
			run.acts(configurabletarget.ActionStart, "delivery", "")
			run.passes(step)
			run.Script(planner, scriptedagent.Finish("stuck", "The licence needs a decision."))
			run.acts(configurabletarget.ActionDeclared, "again", "")
			run.attemptsIn(repository.AttemptHumanHandoff)
			run.passes(step)
			run.commented(run.bob, issue, newer)
			run.Step()
			run.must(run.core.LinkIssue(t.Context(), ann, "W-1", issue))
			run.Step()
			if count := countEntries(run.conversation(), older) + countEntries(run.conversation(), newer); count != 2 {
				t.Fatalf("the conversation has %d of the comments of the Issue, want both", count)
			}
			if writes {
				run.acts(configurabletarget.ActionComment, "", byAnn)
			}
			run.Script(planner, planned("The plan."))
			run.acts(configurabletarget.ActionResume, "", "")

			prompts := profilePrompts(run.Run, planner)
			prompt := prompts[len(prompts)-1]
			_, written, told := strings.Cut(prompt, since)
			written, _, _ = strings.Cut(written, "\n\n")
			for _, comment := range []string{older, newer} {
				if strings.Contains(written, comment) {
					t.Errorf("the resumed agent is told that bob wrote %q since the Human Handoff, want only what was written in the Work Item's conversation then:\n%s", comment, written)
				}
			}
			if told != writes || writes && !strings.Contains(written, byAnn) {
				t.Errorf("the resumed agent is told that humans wrote %q, want Ann's comment exactly when she wrote one (%t):\n%s", written, writes, prompt)
			}
		})
	}
}
