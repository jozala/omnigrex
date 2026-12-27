package configurabletarget_test

// M9 slice U4 "Moving work forward" (M9 plan sections 2.2, 2.4, and 4.1; design
// record UI-Q10, Q11, Q12, Q18, Q25, Q26, Q28, Q30, Q33, Q40, Q41, Q42; decisions
// 0108 to 0111). The scenarios run on every target (memory, and postgres in the
// integration tier) and act through the API alone, as those of U1 and U2 read
// it. They are written from the plan and the record before the implementation.
// ui/browser/actions.spec.ts covers what the page shows of it.
//
// The reading of the record that they take:
//
//   - The API lists the declared actions of the Workflow, and resume, close, and
//     reopen, each with its key, and with the reason when it is not admissible
//     now. While the Code Host cannot be read, only what needs it cannot be done
//     (UI-Q41), whether it is away or refuses Omnigrex for good, and the list says so of each action, and what it does not have.
//   - The key of an action belongs to the Work Item as it is seen, also that of
//     close and reopen, so somebody who acts on a page that is out of date
//     changes nothing and learns who acted first. Once the Work Item was
//     reopened, it can be closed again, and so on, whatever happened before.
//   - A refusal is an answer and not a failure of the request, changes nothing,
//     and leaves the key free.
//   - A Review names the commit that the person reviewed. When the Change
//     Proposal is at another one, or the Review names none, it is refused, and
//     nothing of it is recorded. Only a Work Item without a Change Proposal gets
//     a Review without a commit.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// movingRun is a pageRun whose people act through the API on W-1.
type movingRun struct{ *pageRun }

// actor is a person who uses the UI: the headers that the proxy sets for them,
// and how the API names them.
type actor struct {
	signed map[string]string
	author timelineAuthor
}

var (
	actingAnn  = actor{annSigned, *byAnn}
	actingCarl = actor{map[string]string{"Remote-User": "cberg77", "Remote-Name": carl.Name}, timelineAuthor{Kind: "user", Name: carl.Name}}
)

// offeredAction is an action as the API lists it.
type offeredAction struct {
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Input       string `json:"input"`
	Admissible  bool   `json:"admissible"`
	Reason      string `json:"reason"`
	Key         string `json:"key"`
}

// label names the action in the scenarios: by its name, or else by its kind.
func (action offeredAction) label() string {
	if action.Kind == "declared" {
		return action.Name
	}
	return action.Kind
}

// offer is what the API lists for a person who wants to act.
type offer struct {
	Actions      []offeredAction `json:"actions"`
	ReviewCommit string          `json:"review_commit"`
	// Unavailable is why the declared actions are missing, and ReviewUnavailable
	// why the commit that a Review judges is not known.
	Unavailable       string `json:"unavailable"`
	ReviewUnavailable string `json:"review_unavailable"`
}

// decision is what the API answers to a write.
type decision struct {
	Accepted bool            `json:"accepted"`
	Reason   string          `json:"reason"`
	By       *timelineAuthor `json:"by"`
}

// givenReview is a Review as a person submits it.
type givenReview struct {
	Verdict  string               `json:"verdict"`
	Text     string               `json:"text,omitempty"`
	Commit   string               `json:"commit,omitempty"`
	Comments []shownInlineComment `json:"comments,omitempty"`
}

const actionsPath, reviewsPath = workItemsPath + "/W-1/actions", workItemsPath + "/W-1/reviews"

// codeHostWords are the words of the Code Host that no reason uses about a Work
// Item without a Linked Issue, and the commands that a button stands for.
var codeHostWords = regexp.MustCompile(`(?i)github|/omnigrex|omnigrex:run|\blabels?\b|\bissues?\b|pull request`)

// movingFiles are the files of the Workflow document, which a person may start.
func movingFiles(document string) map[string]string {
	return map[string]string{".omnigrex/workflows/delivery.yaml": strings.Replace(document, "version: 1\nstages:", "version: 1\n"+startedByHuman+"stages:", 1)}
}

// movingScenario runs play as the scenario name on every target, where Ann
// created W-1, which has no Linked Issue.
func movingScenario(t *testing.T, name string, files map[string]string, play func(t *testing.T, run *movingRun)) {
	t.Helper()
	pageScenario(t, name, files, func(t *testing.T, run *pageRun) {
		run.GitHub().ReportPatches()
		run.create()
		play(t, &movingRun{run})
	})
}

// begins starts the Workflow, whose first Turn makes the intents.
func (run *movingRun) begins(intents ...scriptedagent.Intent) {
	run.t.Helper()
	run.Script(baseline.Developer, intents...)
	run.acts(configurabletarget.ActionStart, "delivery", "")
}

// looks scripts one Developer Turn that finishes at once.
func (run *movingRun) looks() {
	run.t.Helper()
	run.Script(baseline.Developer, scriptedagent.Finish("looked", "Looked at the greeting."))
}

// proposes starts the Workflow, whose first Turn publishes the Change Proposal,
// and returns its Pull Request.
func (run *movingRun) proposes() githubapi.PullRequest {
	run.t.Helper()
	run.begins(scriptedagent.OpenChangeProposal("Add the greeting", "Adds it."), scriptedagent.Finish("published", "Added."))
	return run.proposal()
}

// proposal is the Pull Request of W-1.
func (run *movingRun) proposal() githubapi.PullRequest {
	run.t.Helper()
	pulls := run.pullRequestsOf(run.GitHub(), scenario.Repository)
	if len(pulls) != 1 {
		run.t.Fatalf("Pull Requests = %+v, want the one Change Proposal", pulls)
	}
	return pulls[0]
}

// inState stops the test unless the overview has W-1 in state, so that no failure
// of an action is one of the scenario itself.
func (run *movingRun) inState(state string) {
	run.t.Helper()
	if _, found := run.listed("?state=" + state)["W-1"]; !found {
		run.t.Fatalf("W-1 is not %s, but has the Attempts %s and is closed: %t", state, described(run.item(1).Attempts), run.item(1).Closed)
	}
}

// offered is what the API lists for W-1 now. It stops the test when it lists
// nothing.
func (run *movingRun) offered() offer {
	run.t.Helper()
	var listed offer
	if !run.read(proxied, actionsPath, annSigned, &listed) {
		run.t.FailNow()
	}
	return listed
}

// sees is the action that the API lists for label now.
func (run *movingRun) sees(label string) offeredAction {
	run.t.Helper()
	listed := run.offered().Actions
	index := slices.IndexFunc(listed, func(action offeredAction) bool { return action.label() == label })
	if index < 0 {
		run.t.Fatalf("the API lists the actions %+v, want %s among them (UI-Q10, Q11)", listed, label)
	}
	return listed[index]
}

// sends sends body, nil for none, a string as it is, and anything else as JSON, as
// a write with headers to path.
func (run *movingRun) sends(path string, headers map[string]string, body any) *httptest.ResponseRecorder {
	run.t.Helper()
	content, literal := body.(string)
	if !literal && body != nil {
		encoded, err := json.Marshal(body)
		run.must(err)
		content = string(encoded)
	}
	request := httptest.NewRequestWithContext(run.t.Context(), http.MethodPost, "https://omnigrex.example"+path, bytes.NewReader([]byte(content)))
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response := httptest.NewRecorder()
	run.core.UI(proxied, nil).ServeHTTP(response, request)
	return response
}

// wantAnswer checks that response, to a request with method for path, has status,
// and the JSON that the contract has for it. It reports whether it has the status.
func (run *movingRun) wantAnswer(method, path string, response *httptest.ResponseRecorder, status int) bool {
	run.t.Helper()
	if response.Code != status {
		run.t.Errorf("%s %s = %d %q, want %d", method, path, response.Code, response.Body, status)
		return false
	}
	contract := apiContract(run.t)
	schema := contractObject(contract, "paths", contractPath(contract, path), strings.ToLower(method), "responses", fmt.Sprint(status), "content", "application/json", "schema")
	if schema == nil {
		run.t.Fatalf("the contract has no JSON response %d of %s %s", status, method, path)
	}
	var value any
	if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil {
		run.t.Errorf("%s %s returned %q, want JSON: %v", method, path, response.Body, err)
		return true
	}
	for _, problem := range violations(contract, schema, value, "the response") {
		run.t.Errorf("%s %s breaks the contract: %s", method, path, problem)
	}
	return true
}

// withKey are the headers of a write of by with key.
func withKey(by actor, key string) map[string]string {
	headers := maps.Clone(by.signed)
	headers["Idempotency-Key"] = key
	return headers
}

// writes sends body to path as by with key, and returns what the core decided. It
// stops the test when the API does not serve the write. The effects of the write
// wait for a Step.
func (run *movingRun) writes(by actor, path, key string, body any) decision {
	run.t.Helper()
	response := run.sends(path, withKey(by, key), body)
	if !run.wantAnswer(http.MethodPost, path, response, http.StatusOK) {
		run.t.FailNow()
	}
	var decided decision
	run.must(json.Unmarshal(response.Body.Bytes(), &decided))
	if decided.Accepted != (decided.Reason == "") {
		run.t.Errorf("POST %s decided %+v, want a reason exactly when it is refused (UI-Q12)", path, decided)
	}
	if codeHostWords.MatchString(decided.Reason) {
		run.t.Errorf("POST %s is refused because %q, want it to speak of the Work Item and to name no command", path, decided.Reason)
	}
	return decided
}

// clicks runs action, as somebody saw it, as by with text, "" for none.
func (run *movingRun) clicks(by actor, action offeredAction, text string) decision {
	run.t.Helper()
	path, body := workItemsPath+"/W-1/"+action.Kind, any(nil)
	switch field := map[string]string{}; action.Kind {
	case "declared":
		path, body = actionsPath+"/"+action.Name, field
		if text != "" {
			field["text"] = text
		}
	case "resume":
		body = field
		if text != "" {
			field["note"] = text
		}
	}
	return run.writes(by, path, action.Key, body)
}

// wantAccepted checks that what was accepted as the action of by, and runs
// Omnigrex to quiescence.
func (run *movingRun) wantAccepted(what string, decided decision, by actor) {
	run.t.Helper()
	if !decided.Accepted || decided.By == nil || *decided.By != by.author {
		run.t.Fatalf("%s = %+v by %+v, want it accepted as the action of %s (UI-Q12)", what, decided, decided.By, by.author.Name)
	}
	run.Step()
}

// wantNothingFrom checks that act changes nothing that a person sees of W-1, on its
// page or on the Code Host.
func (run *movingRun) wantNothingFrom(what string, act func()) {
	run.t.Helper()
	seen := func() (shown workItemPage, writes, turns int) {
		run.read(proxied, workItemsPath+"/W-1", annSigned, &shown)
		return shown, len(run.GitHub().Mutations()), len(run.AgentTurns())
	}
	before, writesBefore, turnsBefore := seen()
	act()
	run.Step()
	after, writesAfter, turnsAfter := seen()
	if !reflect.DeepEqual(before, after) || writesBefore != writesAfter || turnsBefore != turnsAfter {
		run.t.Errorf("%s changed W-1 from %+v to %+v, with %d writes to the Code Host and %d agent Turns, want no change",
			what, before, after, writesAfter-writesBefore, turnsAfter-turnsBefore)
	}
}

// entriesBy are the entries of kind by author on the page of W-1.
func (run *movingRun) entriesBy(kind string, author timelineAuthor) []timelineEntry {
	run.t.Helper()
	var page workItemPage
	if !run.read(proxied, workItemsPath+"/W-1", annSigned, &page) {
		run.t.FailNow()
	}
	return slices.DeleteFunc(page.Timeline, func(entry timelineEntry) bool {
		return entry.Kind != kind || entry.Author == nil || *entry.Author != author
	})
}

// latestPromptOf is the prompt of the latest Turn of profile.
func (run *movingRun) latestPromptOf(profile string) string {
	run.t.Helper()
	prompts := profilePrompts(run.Run, profile)
	return onlyPrompt(run.t, prompts, len(prompts)-1, profile)
}

// inadmissible-action-disabled-with-reason (UI-Q10, Q11, Q12; M9 plan section
// 2.2): in every state that a Work Item can be left in, the API lists the actions
// of the Work Item: those that its Workflow declares, as it declares them, and
// resume, close, and reopen. It says of each whether it is admissible now and, if
// not, why. An action that it calls inadmissible is refused for the same reason and
// changes nothing, and one that it calls admissible works. No reason speaks of an
// Issue, which there is none, or tells a command, and a description comes without a
// credential of the deployment.
func TestInadmissibleActionDisabledWithReason(t *testing.T) {
	t.Parallel()
	const handoff, ended, closed, open = `(?i)human handoff`, `(?i)complet`, `(?i)closed`, `(?i)not closed|open`
	files := movingFiles(strings.Replace(actionsWorkflow, polishDescription, polishDescription+" "+scenario.ProviderAPIKey, 1))
	for _, tc := range []struct {
		name string
		// turn is the first Turn, nil when nobody started the Work Item, and then
		// what happens after it.
		turn  []scriptedagent.Intent
		then  func(run *movingRun)
		state string
		// refused are the inadmissible actions with what their reason says, and
		// admitted the admissible ones, of which the first one leads to the state
		// after. An action in neither is one that the record does not settle.
		refused  map[string]string
		admitted []string
		after    string
	}{
		{
			name: "not started", state: "not_started",
			refused:  map[string]string{"resume": `(?i)start`, "reopen": open},
			admitted: []string{"close"}, after: "closed",
		},
		{
			name: "idle", turn: []scriptedagent.Intent{scriptedagent.Finish("looked", "Looked at the greeting.")}, state: "idle",
			refused:  map[string]string{"resume": `(?i)active`, "reopen": open},
			admitted: []string{"polish", "translate", "revisit", "close"}, after: "idle",
		},
		{
			name: "in Human Handoff", turn: []scriptedagent.Intent{scriptedagent.Finish(baseline.OutcomeBlocked, "The file name needs a decision.")}, state: "human_handoff",
			refused:  map[string]string{"polish": handoff, "translate": handoff, "reopen": open},
			admitted: []string{"revisit", "resume", "close"}, after: "idle",
		},
		{
			name: "completed", turn: []scriptedagent.Intent{scriptedagent.Finish("finished", "Finished the greeting.")}, state: "completed",
			refused:  map[string]string{"polish": ended, "translate": ended, "reopen": open},
			admitted: []string{"revisit", "close"}, after: "idle",
		},
		{
			name: "closed", turn: []scriptedagent.Intent{scriptedagent.Finish("looked", "Looked at the greeting.")}, state: "closed",
			then:     func(run *movingRun) { run.must(run.core.Close(run.t.Context(), ann, "W-1")) },
			refused:  map[string]string{"polish": closed, "translate": closed, "revisit": closed, "resume": closed, "close": closed},
			admitted: []string{"reopen"}, after: "dormant",
		},
		{
			name: "reopened", turn: []scriptedagent.Intent{scriptedagent.Finish("looked", "Looked at the greeting.")}, state: "dormant",
			then: func(run *movingRun) {
				run.must(run.core.Close(run.t.Context(), ann, "W-1"))
				run.must(run.core.Reopen(run.t.Context(), ann, "W-1"))
			},
			refused:  map[string]string{"polish": `(?i)ended`, "translate": `(?i)ended`, "reopen": open},
			admitted: []string{"revisit", "close"}, after: "idle",
		},
	} {
		movingScenario(t, "inadmissible-action-disabled-with-reason "+tc.name, files, func(t *testing.T, run *movingRun) {
			if tc.turn != nil {
				run.begins(tc.turn...)
			}
			if tc.then != nil {
				tc.then(run)
				run.Step()
			}
			run.inState(tc.state)

			listed := run.offered().Actions
			var declared []offeredAction
			seen, keys := map[string]offeredAction{}, map[string]bool{}
			for _, action := range listed {
				if _, twice := seen[action.label()]; twice || keys[action.Key] {
					t.Errorf("the API lists %+v, want each action once, with a key of its own", listed)
				}
				seen[action.label()], keys[action.Key] = action, true
				if action.Admissible != (action.Reason == "") || codeHostWords.MatchString(action.Reason) {
					t.Errorf("the action %s is admissible: %t, with the reason %q, want a reason exactly when it is not, which speaks of the Work Item and names no command (UI-Q12)",
						action.label(), action.Admissible, action.Reason)
				}
				if action.Kind == "declared" {
					declared = append(declared, offeredAction{Kind: action.Kind, Name: action.Name, Description: action.Description, Input: action.Input})
				}
			}
			var want []offeredAction
			if tc.turn != nil {
				want = []offeredAction{
					{Kind: "declared", Name: "polish", Description: polishDescription + " " + redacted, Input: "optional"},
					{Kind: "declared", Name: "revisit", Description: revisitDescription, Input: "none"},
					{Kind: "declared", Name: "translate", Description: translateDescription, Input: "required"},
				}
			}
			if !slices.Equal(declared, want) {
				t.Errorf("the declared actions are %+v, want %+v (UI-Q11)", declared, want)
			}

			for _, label := range slices.Sorted(maps.Keys(tc.refused)) {
				action, found := seen[label]
				if !found || action.Admissible || !regexp.MustCompile(tc.refused[label]).MatchString(action.Reason) {
					t.Errorf("the API lists %s as %+v, want it inadmissible with a reason that matches %s (UI-Q12)", label, action, tc.refused[label])
					continue
				}
				run.wantNothingFrom("the inadmissible action "+label, func() {
					// Only the action that requires a text gets one, so that the state
					// alone refuses every action.
					text := ""
					if label == "translate" {
						text = "Into Polish."
					}
					if decided := run.clicks(actingAnn, action, text); decided.Accepted || decided.Reason != action.Reason {
						t.Errorf("the action %s = %+v, want it refused for the reason that the list gives, %q (UI-Q12)", label, decided, action.Reason)
					}
				})
			}
			for _, label := range tc.admitted {
				if action, found := seen[label]; !found || !action.Admissible {
					t.Errorf("the API lists %s as %+v, want it admissible (UI-Q12)", label, action)
				}
			}
			first := tc.admitted[0]
			if tc.after == "idle" {
				run.looks()
			}
			run.wantAccepted("the admissible action "+first, run.clicks(actingAnn, seen[first], ""), actingAnn)
			run.inState(tc.after)
		})
	}
}

// inadmissible-action-disabled-with-reason, of what an action takes (UI-Q11): the
// agent reads what Ann gave polish, which may have a text, as said by her, and
// revisit, which takes none, works without. translate requires a text and is
// refused without one, also with a blank one, which leaves its key free. An action
// that the Workflow does not declare is refused by its name.
func TestADeclaredActionTakesItsInput(t *testing.T) {
	t.Parallel()
	const wish, language = "Mention the licence too.", "Into Polish."
	movingScenario(t, "a-declared-action-takes-its-input", movingFiles(actionsWorkflow), func(t *testing.T, run *movingRun) {
		run.begins(scriptedagent.Finish("looked", "Looked at the greeting."))
		run.looks()
		run.wantAccepted("polish", run.clicks(actingAnn, run.sees("polish"), wish), actingAnn)
		wantSaid(t, run.latestPromptOf(baseline.Developer), wish, ann.Name)
		run.looks()
		run.wantAccepted("revisit", run.clicks(actingAnn, run.sees("revisit"), ""), actingAnn)

		translate := run.sees("translate")
		for _, blank := range []string{"", " \n"} {
			run.wantNothingFrom("translate without its text", func() {
				if decided := run.clicks(actingAnn, translate, blank); decided.Accepted || !strings.Contains(decided.Reason, "text") {
					t.Errorf("translate with the text %q = %+v, want it refused because it requires a text (UI-Q11)", blank, decided)
				}
			})
		}
		run.looks()
		run.wantAccepted("translate", run.clicks(actingCarl, translate, language), actingCarl)
		wantSaid(t, run.latestPromptOf(baseline.Developer), language, carl.Name)

		run.wantNothingFrom("an action that no Stage declares", func() {
			if decided := run.clicks(actingAnn, offeredAction{Kind: "declared", Name: "dance", Key: "dance"}, ""); decided.Accepted || !strings.Contains(decided.Reason, "dance") {
				t.Errorf("the undeclared action dance = %+v, want it refused by name", decided)
			}
		})
		if stages, want := admittedStages(run.Run), []string{"look", "polish", "revisit", "translate"}; !slices.Equal(stages, want) {
			t.Errorf("admitted Stages = %q, want %q", stages, want)
		}
		if actions := run.entriesBy("human_action", actingCarl.author); len(actions) != 1 || !strings.Contains(actions[0].Text, language) {
			t.Errorf("the timeline tells of Carl's actions\n%s\nwant the one with his text (UI-Q7)", describedTimeline(actions))
		}
	})
}

// handoff-resumed-with-note (UI-Q10, Q40): the agent is blocked, and Ann resumes the
// Human Handoff with a note, which the agent gets in its next Turn as said by her,
// and which the timeline shows as her message. The agent is blocked again, and Carl
// resumes without a note: nothing of Ann's comes again.
func TestHandoffResumedWithNote(t *testing.T) {
	t.Parallel()
	const note = "Call the file *welcome.txt*."
	movingScenario(t, "handoff-resumed-with-note", movingFiles(actionsWorkflow), func(t *testing.T, run *movingRun) {
		run.begins(scriptedagent.Finish(baseline.OutcomeBlocked, "The file name needs a decision."))
		run.inState("human_handoff")

		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "The wording needs a decision."))
		run.wantAccepted("resume with a note", run.clicks(actingAnn, run.sees("resume"), note), actingAnn)
		wantSaid(t, run.latestPromptOf(baseline.Developer), note, ann.Name)
		if messages := run.entriesBy("message", actingAnn.author); len(messages) != 1 || messages[0].Text != note {
			t.Errorf("the timeline has the messages of Ann's\n%s\nwant her note once (UI-Q40)", describedTimeline(messages))
		}
		run.attemptsIn(repository.AttemptHumanHandoff, repository.AttemptHumanHandoff)

		run.looks()
		run.wantAccepted("resume without a note", run.clicks(actingCarl, run.sees("resume"), ""), actingCarl)
		if prompt := run.latestPromptOf(baseline.Developer); !strings.Contains(prompt, "No human wrote in the Work Item's conversation since the Human Handoff") {
			t.Errorf("the agent that was resumed without a note is not told that nobody wrote since the Human Handoff:\n%s", prompt)
		}
		run.inState("idle")
	})
}

// second-click-shows-first-actor (UI-Q12, Q28): Ann and Carl see the same Work Item.
// Ann acts, and Carl does the same on the page that he still sees. That changes
// nothing, his text is nowhere, and he learns that Ann acted. It is so for a
// declared action, a resume, a closing, and a reopening, also of a Work Item that
// nobody started. Whoever sees the Work Item as it is now can act again: it is
// closed and reopened as often as people do that.
func TestSecondClickShowsFirstActor(t *testing.T) {
	t.Parallel()
	const byFirst, bySecond = "Mention the licence too.", "Drop the second line."
	// twice has first and then second run the action label, as both see it now.
	twice := func(run *movingRun, label string, first, second actor, state string) {
		run.t.Helper()
		seen := run.sees(label)
		run.wantAccepted(label+" of "+first.author.Name, run.clicks(first, seen, byFirst), first)
		run.inState(state)
		run.wantNothingFrom("the second click on "+label, func() {
			run.wantAccepted(label+" of "+second.author.Name, run.clicks(second, seen, bySecond), first)
		})
		if response := run.request(proxied, nil, http.MethodGet, workItemsPath+"/W-1", annSigned); strings.Contains(response.Body.String(), bySecond) {
			run.t.Errorf("the page holds what %s wrote with the second click on %s: %s", second.author.Name, label, response.Body)
		}
	}
	// closesAndReopens does both again and again.
	closesAndReopens := func(run *movingRun, reopened string) {
		run.t.Helper()
		for range 3 {
			twice(run, "close", actingAnn, actingCarl, "closed")
			twice(run, "reopen", actingCarl, actingAnn, reopened)
		}
		closings, reopenings := run.entriesBy("human_action", actingAnn.author), run.entriesBy("human_action", actingCarl.author)
		told := func(entries []timelineEntry, word string) int {
			return len(slices.DeleteFunc(slices.Clone(entries), func(entry timelineEntry) bool { return !strings.Contains(entry.Text, word) }))
		}
		if told(closings, "Closed") != 3 || told(reopenings, "Reopened") != 3 {
			run.t.Errorf("the timeline tells of Ann's actions\n%s\nand of Carl's\n%s\nwant three closings of hers and three reopenings of his",
				describedTimeline(closings), describedTimeline(reopenings))
		}
	}
	movingScenario(t, "second-click-shows-first-actor", movingFiles(actionsWorkflow), func(t *testing.T, run *movingRun) {
		run.begins(scriptedagent.Finish("looked", "Looked at the greeting."))
		run.looks()
		twice(run, "polish", actingAnn, actingCarl, "idle")
		run.looks()
		twice(run, "polish", actingCarl, actingAnn, "idle")
		closesAndReopens(run, "dormant")
	})
	movingScenario(t, "second-click-shows-first-actor of a resume", movingFiles(actionsWorkflow), func(t *testing.T, run *movingRun) {
		run.begins(scriptedagent.Finish(baseline.OutcomeBlocked, "The file name needs a decision."))
		run.looks()
		twice(run, "resume", actingAnn, actingCarl, "idle")
		run.attemptsIn(repository.AttemptHumanHandoff, repository.AttemptActive)
	})
	movingScenario(t, "second-click-shows-first-actor of a Work Item that nobody started", movingFiles(actionsWorkflow), func(t *testing.T, run *movingRun) {
		closesAndReopens(run, "not_started")
	})
}

// ui-review-starts-fix-stage (UI-Q12, Q18, Q25, Q26, Q33): the API tells which
// commit Ann reviews, and her request for changes, with a text and comments on files
// and lines, starts the Stage that waits for one, whose agent reads all of it. It is
// in the timeline with that commit, and on the pull request as one comment under her
// name, and never as a native review. Repeating the submission, Carl gets hers back.
//
// Then bob pushes. Carl's Review of the commit from before is refused, and so is one
// that names no commit, and nothing of them is recorded or posted. Under the same
// key he then reviews the commit that there is. An approval needs no text, and a
// request for changes needs something to say.
func TestUIReviewStartsFixStage(t *testing.T) {
	t.Parallel()
	const text, late = "Please greet them by name.", "Now they are greeted twice."
	// The Stage that waits for changes requested runs for both of the Reviews.
	workflow := strings.Replace(actedWorkflow, "    inputs: [change_proposal, review]\n", "    inputs: [change_proposal, review]\n    max_activations_per_attempt: 2\n", 1)
	movingScenario(t, "ui-review-starts-fix-stage", movingFiles(workflow), func(t *testing.T, run *movingRun) {
		pull := run.proposes()
		posted := func() []githubapi.IssueComment { return run.commentsOn(pull.Number) }
		before := len(posted())
		reacts := func() { run.Script(baseline.Developer, scriptedagent.Finish("responded", "Answered the Review.")) }
		wantStages := func(what string, stages ...string) {
			t.Helper()
			if got := admittedStages(run.Run); !slices.Equal(got, append([]string{"develop"}, stages...)) {
				t.Errorf("admitted Stages after %s = %q, want %q after develop", what, got, stages)
			}
		}

		reviewed := run.offered().ReviewCommit
		if reviewed != pull.Head.SHA {
			t.Fatalf("the API tells that a Review judges the commit %q, want the head of the Change Proposal, %s (UI-Q25)", reviewed, pull.Head.SHA)
		}
		requested := givenReview{Verdict: "changes_requested", Text: text, Commit: reviewed, Comments: []shownInlineComment{
			{Path: "docs/greeting.md", StartLine: 12, Line: 17, Side: "after", Text: "Say this in one sentence."},
			{Path: "docs/former.md", StartLine: 41, Line: 41, Side: "before", Text: "Keep this line."},
		}}
		reacts()
		run.wantAccepted("Ann's Review", run.writes(actingAnn, reviewsPath, "review-1", requested), actingAnn)
		wantStages("Ann's request for changes", "respond")
		wantReviewPrompt(t, run.latestPromptOf(baseline.Developer), ann.Name, text, inlineRecorded)
		run.wantNothingFrom("the repeated submission", func() {
			run.wantAccepted("the repeated submission", run.writes(actingCarl, reviewsPath, "review-1", givenReview{Verdict: "approved", Commit: reviewed}), actingAnn)
		})

		reviews := run.entriesBy("review", actingAnn.author)
		if want := (timelineEntry{Kind: "review", Author: byAnn, Text: text, Review: &shownReview{Verdict: "changes_requested", Commit: reviewed, Comments: requested.Comments}}); len(reviews) != 1 || !want.matches(reviews[0]) {
			t.Errorf("the timeline has the Reviews of Ann's\n%s\nwant\n%s", describedTimeline(reviews), describedTimeline([]timelineEntry{want}))
		}
		if comments := posted()[before:]; len(comments) != 1 {
			t.Errorf("comments on the pull request since the Review = %+v, want one (UI-Q26)", comments)
		} else {
			wantPostedReview(t, comments[0], configurabletarget.Person{Name: ann.Name, ExternalID: "Remote-User"}, regexp.MustCompile(`(?i)requested changes`), text, inlineRecorded)
		}

		run.PushBranch(run.bob, pull.Head.Ref, map[string]string{"greeting.txt": "Hello, Ann! Hello, Ann!\n"})
		run.Step()
		moved := run.proposal().Head.SHA
		if moved == reviewed {
			t.Fatalf("the head is still %s, want bob's push", moved)
		}
		for what, commit := range map[string]string{"of the earlier commit": reviewed, "of no commit": ""} {
			run.wantNothingFrom("a Review "+what, func() {
				if decided := run.writes(actingCarl, reviewsPath, "review-2", givenReview{Verdict: "changes_requested", Text: late, Commit: commit}); decided.Accepted || !regexp.MustCompile(`(?i)commit|change proposal`).MatchString(decided.Reason) {
					t.Errorf("a Review %s = %+v, want it refused because the Change Proposal is at another one", what, decided)
				}
			})
		}
		// Ann's submission stays accepted, whatever happened since.
		run.wantNothingFrom("the repeated submission after the push", func() {
			run.wantAccepted("the repeated submission after the push", run.writes(actingAnn, reviewsPath, "review-1", requested), actingAnn)
		})

		if commit := run.offered().ReviewCommit; commit != moved {
			t.Errorf("after the push the API tells that a Review judges %q, want %s", commit, moved)
		}
		reacts()
		run.wantAccepted("Carl's Review", run.writes(actingCarl, reviewsPath, "review-2", givenReview{Verdict: "changes_requested", Text: late, Commit: moved}), actingCarl)
		wantStages("Carl's request for changes", "respond", "respond")
		run.wantNothingFrom("a request for changes without a word", func() {
			if decided := run.writes(actingCarl, reviewsPath, "review-3", givenReview{Verdict: "changes_requested", Text: " ", Commit: moved}); decided.Accepted {
				t.Errorf("a request for changes that says nothing = %+v, want it refused", decided)
			}
		})
		run.wantAccepted("an approval", run.writes(actingCarl, reviewsPath, "review-3", givenReview{Verdict: "approved", Commit: moved}), actingCarl)
		wantStages("an approval that no Stage waits for", "respond", "respond")

		if comments := posted()[before:]; len(comments) != 3 {
			t.Errorf("comments on the pull request since the Reviews = %+v, want one for each of the three", comments)
		}
		native, err := reviewsOf(t, run.Run, pull.Number)
		if run.must(err); len(native) != 0 {
			t.Errorf("native reviews = %+v, want none: nobody on GitHub gave a verdict (UI-Q26)", native)
		}
	})
}

// ui-review-starts-fix-stage, without a Change Proposal (UI-Q26, Q33; decision
// 0109): the API tells no commit, and a Review of none stands in the conversation
// alone and starts nothing. One that names a commit is refused.
func TestAReviewWithoutAChangeProposalHasNoCommit(t *testing.T) {
	t.Parallel()
	const text = "Go on like this."
	movingScenario(t, "a-review-without-a-change-proposal", movingFiles(actionsWorkflow), func(t *testing.T, run *movingRun) {
		run.begins(scriptedagent.Finish("looked", "Looked at the greeting."))
		if commit := run.offered().ReviewCommit; commit != "" {
			t.Errorf("without a Change Proposal the API tells that a Review judges %q, want no commit", commit)
		}
		run.wantNothingFrom("a Review of a commit that there is not", func() {
			if decided := run.writes(actingAnn, reviewsPath, "review-1", givenReview{Verdict: "commented", Text: text, Commit: strings.Repeat("ab", 20)}); decided.Accepted {
				t.Errorf("a Review of a commit without a Change Proposal = %+v, want it refused", decided)
			}
		})
		run.wantAccepted("a Review without a commit", run.writes(actingAnn, reviewsPath, "review-1", givenReview{Verdict: "commented", Text: text}), actingAnn)
		want := timelineEntry{Kind: "review", Author: byAnn, Text: text, Review: &shownReview{Verdict: "commented"}}
		if reviews := run.entriesBy("review", actingAnn.author); len(reviews) != 1 || !want.matches(reviews[0]) {
			t.Errorf("the timeline has the Reviews of Ann's\n%s\nwant\n%s", describedTimeline(reviews), describedTimeline([]timelineEntry{want}))
		}
		run.inState("idle")
	})
}

// outageReason is what a person reads of what needs the Code Host while it is away.
var outageReason = regexp.MustCompile(`(?is)code host cannot be reached now.*try again`)

// lastingReason is what a person reads of it while the Code Host answers, but not
// with what Omnigrex needs: nothing says that trying again helps.
var lastingReason = regexp.MustCompile(`(?is)code host cannot be read\b`)

// codeHostFailure is a way in which every read of the Code Host fails.
type codeHostFailure struct {
	fault fakegithub.Fault
	// lasts is whether it lasts until somebody acts, such as after the App lost its
	// installation or a permission, or answers something else than its API does.
	lasts bool
}

// says reports whether reason tells a person of the failure.
func (failure codeHostFailure) says(reason string) bool {
	if failure.lasts {
		return lastingReason.MatchString(reason) && !strings.Contains(strings.ToLower(reason), "try again")
	}
	return outageReason.MatchString(reason)
}

// codeHostFailures are the failures by what the Code Host does.
var codeHostFailures = map[string]codeHostFailure{
	"is away":               {fault: fakegithub.Fault{Status: http.StatusServiceUnavailable}},
	"forbids it":            {fault: fakegithub.Fault{Status: http.StatusForbidden, Message: "Resource not accessible by integration"}, lasts: true},
	"does not find it":      {fault: fakegithub.Fault{Status: http.StatusNotFound, Message: "Not Found"}, lasts: true},
	"answers no valid JSON": {fault: fakegithub.Fault{Truncated: true}, lasts: true},
}

// While the Code Host cannot be read, only what needs it cannot be done (UI-Q41), and
// a repository that is no longer installed keeps its Work Items (M9 plan section 2.5): the page
// is served, and the list has every action. One that Omnigrex judges alone is as
// always, and running it succeeds. One that needs the Code Host, such as a resume, or
// an action whose Stage takes the Change Proposal, is not admissible and says why, and
// so does the commit that a Review judges. Running it fails and changes nothing, so it
// works under its key once the Code Host is back. Without an active Attempt the
// default branch tells which actions the Workflow declares, so the list says that they
// are missing. That holds while the Code Host is away, where a person can try again, and
// for a failure that lasts until somebody acts.
func TestActionsWhileTheCodeHostCannotBeRead(t *testing.T) {
	t.Parallel()
	const wish = "Mention the licence too."
	checked := actedWorkflow + `  check:
    profile: developer
    instructions: Check the Change Proposal.
    inputs: [work_item, change_proposal]
    triggers:
      - omnigrex_action: check
        description: Checks the Change Proposal.
    outcomes:
      responded:
        kind: done
`
	for name, tc := range map[string]struct {
		workflow string
		// begin leaves W-1 in state.
		begin func(run *movingRun)
		state string
		// needs are the listed actions that need the Code Host, and undeclared
		// whether nobody knows the declared ones. All other actions are as before.
		needs      []string
		undeclared bool
		// succeeds are the actions that work meanwhile, with the state after each.
		succeeds map[string]string
		// reviews is whether there is a Change Proposal to review.
		reviews bool
	}{
		"not started": {workflow: actionsWorkflow, begin: func(*movingRun) {}, state: "not_started", succeeds: map[string]string{"close": "closed"}},
		"idle": {
			workflow: actionsWorkflow, state: "idle",
			begin:    func(run *movingRun) { run.begins(scriptedagent.Finish("looked", "Looked at the greeting.")) },
			succeeds: map[string]string{"polish": "idle", "close": "closed"},
		},
		"idle with a Change Proposal": {
			workflow: checked, state: "idle", begin: func(run *movingRun) { run.proposes() },
			needs: []string{"check"}, succeeds: map[string]string{"close": "closed"}, reviews: true,
		},
		"in Human Handoff": {
			workflow: actionsWorkflow, state: "human_handoff",
			begin: func(run *movingRun) {
				run.begins(scriptedagent.Finish(baseline.OutcomeBlocked, "The file name needs a decision."))
			},
			needs: []string{"resume"}, undeclared: true, succeeds: map[string]string{"close": "closed"},
		},
		"closed": {
			workflow: actionsWorkflow, state: "closed",
			begin: func(run *movingRun) {
				run.begins(scriptedagent.Finish("looked", "Looked at the greeting."))
				run.must(run.core.Close(run.t.Context(), ann, "W-1"))
				run.Step()
			},
			undeclared: true, succeeds: map[string]string{"reopen": "dormant"},
		},
	} {
		// fail brings W-1 into the state, and then makes the Code Host fail.
		fail := func(t *testing.T, run *movingRun, failure codeHostFailure) (before offer, back func()) {
			t.Helper()
			tc.begin(run)
			run.inState(tc.state)
			before = run.offered()
			if before.Unavailable != "" || before.ReviewUnavailable != "" || (before.ReviewCommit != "") != tc.reviews {
				t.Errorf("before the outage the API lists %+v, want nothing missing", before)
			}
			return before, run.GitHub().InjectOutage(failure.fault)
		}
		for how, failure := range codeHostFailures {
			movingScenario(t, "actions-while-the-code-host-"+how+" "+name, movingFiles(tc.workflow), func(t *testing.T, run *movingRun) {
				before, back := fail(t, run, failure)
				var want []offeredAction
				for _, action := range before.Actions {
					if tc.undeclared && action.Kind == "declared" {
						continue
					}
					if slices.Contains(tc.needs, action.label()) {
						if !action.Admissible {
							t.Fatalf("before the outage the API lists %+v, want it admissible", action)
						}
						action.Admissible = false
					}
					want = append(want, action)
				}
				run.page(tc.state)
				during := run.offered()
				got := slices.Clone(during.Actions)
				for index, action := range got {
					if slices.Contains(tc.needs, action.label()) {
						if !failure.says(action.Reason) {
							t.Errorf("the API lists %+v, want why the Code Host cannot be read, and to try again only if that may help (UI-Q41)", action)
						}
						got[index].Reason = ""
					}
				}
				if !slices.Equal(got, want) {
					t.Errorf("while the Code Host %s the API lists\n%+v\nwant\n%+v\nwhere only what needs the Code Host is not possible (UI-Q41)", how, got, want)
				}
				if (during.Unavailable != "") != tc.undeclared || tc.undeclared && !failure.says(during.Unavailable) {
					t.Errorf("the API says %q of missing declared actions, want why exactly when they are missing: %t", during.Unavailable, tc.undeclared)
				}
				if during.ReviewCommit != "" || !failure.says(during.ReviewUnavailable) {
					t.Errorf("the API tells that a Review judges %q, and %q, want no commit and why", during.ReviewCommit, during.ReviewUnavailable)
				}

				fails := func(path, key string, body any) {
					t.Helper()
					run.wantNothingFrom("a write that needs the Code Host", func() {
						// Somebody has to act on a lasting failure, so it is no 503.
						status := http.StatusServiceUnavailable
						if failure.lasts {
							status = http.StatusInternalServerError
						}
						run.wantAnswer(http.MethodPost, path, run.sends(path, withKey(actingAnn, key), body), status)
					})
				}
				review := givenReview{Verdict: "commented", Text: wish, Commit: before.ReviewCommit}
				fails(reviewsPath, "review-1", review)
				if tc.state == "human_handoff" {
					fails(actionsPath+"/revisit", "revisit-1", map[string]string{})
				}
				bodies := map[string]map[string]string{"resume": {"note": wish}, "check": {"text": wish}}
				paths := map[string]string{"resume": workItemsPath + "/W-1/resume", "check": actionsPath + "/check"}
				for _, action := range before.Actions {
					if slices.Contains(tc.needs, action.label()) {
						fails(paths[action.label()], action.Key, bodies[action.label()])
					}
				}

				back()
				if after := run.offered(); !reflect.DeepEqual(after, before) {
					t.Errorf("after the outage the API lists\n%+v\nwant what it listed before\n%+v", after, before)
				}
				run.wantAccepted("the Review after the outage", run.writes(actingAnn, reviewsPath, "review-1", review), actingAnn)
				for _, action := range before.Actions {
					if slices.Contains(tc.needs, action.label()) {
						outcome := map[string]string{"resume": "looked", "check": "responded"}[action.label()]
						run.Script(baseline.Developer, scriptedagent.Finish(outcome, "Done."))
						run.wantAccepted(action.label()+" after the outage", run.clicks(actingAnn, action, wish), actingAnn)
						wantSaid(t, run.latestPromptOf(baseline.Developer), wish, ann.Name)
						run.inState("idle")
					}
				}
			})
			for label, after := range tc.succeeds {
				movingScenario(t, label+"-while-the-code-host-"+how+" "+name, movingFiles(tc.workflow), func(t *testing.T, run *movingRun) {
					_, back := fail(t, run, failure)
					// The effects, such as the Turn of the Stage, wait for the Code Host.
					if decided := run.clicks(actingAnn, run.sees(label), wish); !decided.Accepted {
						t.Fatalf("%s while the Code Host %s = %+v, want it accepted (UI-Q41)", label, how, decided)
					}
					back()
					if label == "polish" {
						run.looks()
					}
					settle(run.Run)
					run.inState(after)
					if label == "polish" {
						wantSaid(t, run.latestPromptOf(baseline.Developer), wish, ann.Name)
					}
				})
			}
		}
	}
}

// Every write of the slice follows the conventions of all of them (M9 plan sections
// 2.1 and 2.2): it needs a person, its own origin, a Work Item that there is, a
// usable key, and a body that the contract describes. What lacks one of them changes
// nothing.
func TestAWriteThatIsNoValidInputChangesNothing(t *testing.T) {
	t.Parallel()
	const valid = "key-1"
	movingScenario(t, "a-write-that-is-no-valid-input", movingFiles(actionsWorkflow), func(t *testing.T, run *movingRun) {
		run.begins(scriptedagent.Finish("looked", "Looked at the greeting."))
		approval := givenReview{Verdict: "approved"}
		bodies := map[string]any{"/actions/polish": map[string]string{}, "/resume": map[string]string{}, "/close": nil, "/reopen": nil, "/reviews": approval}
		refuses := func(what, path string, headers map[string]string, body any, status int) {
			t.Helper()
			if !run.wantAnswer(http.MethodPost, path, run.sends(path, headers, body), status) {
				t.Errorf("the request %s", what)
			}
		}
		run.wantNothingFrom("the invalid requests", func() {
			for _, write := range slices.Sorted(maps.Keys(bodies)) {
				path, body := workItemsPath+"/W-1"+write, bodies[write]
				refuses("without a person", path, map[string]string{"Idempotency-Key": valid}, body, http.StatusUnauthorized)
				foreign := withKey(actingAnn, valid)
				foreign["Origin"], foreign["Sec-Fetch-Site"] = "https://evil.example", "cross-site"
				refuses("from another origin", path, foreign, body, http.StatusForbidden)
				refuses("without a key", path, annSigned, body, http.StatusBadRequest)
				refuses("with a key that is too long", path, withKey(actingAnn, strings.Repeat("k", 201)), body, http.StatusBadRequest)
				refuses("for a Work Item that there is not", strings.Replace(path, "W-1", "W-9", 1), withKey(actingAnn, valid), body, http.StatusNotFound)
				if body == nil {
					continue
				}
				refuses("with a field that there is not", path, withKey(actingAnn, valid), `{"verdict": "approved", "remark": "x"}`, http.StatusBadRequest)
				refuses("that is no JSON", path, withKey(actingAnn, valid), "verdict=approved", http.StatusBadRequest)
				field := map[string]string{"/actions/polish": "text", "/resume": "note", "/reviews": "text"}[write]
				refuses("that is too large", path, withKey(actingAnn, valid), map[string]string{field: strings.Repeat("x", 16<<20), "verdict": "approved"}, http.StatusBadRequest)
			}
			for what, body := range map[string]string{
				"without a verdict":                       `{"text": "Fine."}`,
				"with a verdict that there is not":        `{"verdict": "excellent", "text": "Fine."}`,
				"with a comment without a file":           `{"verdict": "commented", "comments": [{"side": "after", "start_line": 1, "line": 1, "text": "Fine."}]}`,
				"with a comment on lines that end early":  `{"verdict": "commented", "comments": [{"path": "a.md", "side": "after", "start_line": 7, "line": 1, "text": "Fine."}]}`,
				"with a comment on a side that is no one": `{"verdict": "commented", "comments": [{"path": "a.md", "side": "RIGHT", "start_line": 1, "line": 1, "text": "Fine."}]}`,
			} {
				refuses("of a Review "+what, reviewsPath, withKey(actingAnn, valid), body, http.StatusBadRequest)
			}
		})
		missing := strings.Replace(actionsPath, "W-1", "W-9", 1)
		run.wantAnswer(http.MethodGet, missing, run.request(proxied, nil, http.MethodGet, missing, annSigned), http.StatusNotFound)
	})
}

// The reasons that people read in Omnigrex speak of the Work Item, which has no
// Linked Issue, and name no command of the Code Host, since a button does the same
// (UI-Q9, Q10). That holds for the inputs of the conversation, too, which the core
// decides: here an answer to a round and an amendment of an input that there are not,
// and what the core lists for each while the work is idle and once it is closed.
func TestReasonsNameNoCommandOfTheCodeHost(t *testing.T) {
	t.Parallel()
	movingScenario(t, "reasons-name-no-command", movingFiles(actionsWorkflow), func(t *testing.T, run *movingRun) {
		wantOwnWords := func(what, reason string) {
			t.Helper()
			if codeHostWords.MatchString(reason) {
				t.Errorf("%s is refused because %q, want a reason that names nothing of the Code Host", what, reason)
			}
		}
		lists := func(state string) {
			t.Helper()
			run.inState(state)
			available, err := run.core.Available(t.Context(), "W-1")
			run.must(err)
			for _, action := range available {
				wantOwnWords(fmt.Sprintf("%s %s of a Work Item that is %s", action.Kind, action.Name, state), action.Reason)
			}
		}
		lists("not_started")
		run.begins(scriptedagent.Finish(baseline.OutcomeNeedsInput, "Which language?"))
		lists("waiting_for_input")
		for _, action := range []configurabletarget.HumanAction{
			{Kind: configurabletarget.ActionAnswer, Target: "R9", Text: "In Polish.", By: ann, Key: "answer-1"},
			{Kind: configurabletarget.ActionAmend, Target: "A9", Text: "In Polish.", By: ann, Key: "amend-1"},
			{Kind: configurabletarget.ActionAnswer, Target: "R1", Text: " ", By: ann, Key: "answer-2"},
		} {
			result, err := run.core.Act(t.Context(), "W-1", action)
			if run.must(err); result.Accepted || result.Reason == "" {
				t.Errorf("%s = %+v, want it refused with a reason", describedAction(action), result)
			}
			wantOwnWords(describedAction(action), result.Reason)
		}
		run.must(run.core.Close(t.Context(), ann, "W-1"))
		run.Step()
		lists("closed")
	})
}

// A Review whose Stage used up its budget moves the Work Item to Human Handoff, and
// no agent read it. The resumed agent reads it, with its inline comments, among what
// people wrote since, wherever it was given: bob gives his on the Code Host, and Ann
// hers in Omnigrex (UI-Q25, Q40; decision 0091).
func TestTheResumedAgentReadsTheReviewThatCausedTheHumanHandoff(t *testing.T) {
	t.Parallel()
	const first, before, cause, inline, after = "The first one.", "Before the Human Handoff.", "Greet them by name.", "Say this in one sentence.", "After the Human Handoff."
	workflow := strings.Replace(actedWorkflow, "    inputs: [change_proposal, review]\n", "    inputs: [change_proposal]\n    max_activations_per_attempt: 1\n", 1)
	for name, review := range map[string]func(run *movingRun, pull int, key, text string){
		"on the Code Host": func(run *movingRun, pull int, _, text string) {
			run.SubmitInlineReview(run.bob, pull, githubapi.ReviewRequestChanges, text,
				fakegithub.ReviewComment{Path: "docs/greeting.md", StartLine: 12, Line: 17, Side: "RIGHT", Body: inline})
		},
		"in Omnigrex": func(run *movingRun, _ int, key, text string) {
			_, err := run.observed.SubmitReview(run.t.Context(), "W-1", configurabletarget.ReviewSubmission{
				Person: ann, Key: key, Verdict: configurabletarget.VerdictChangesRequested, Text: text,
				Comments: []configurabletarget.InlineComment{{Path: "docs/greeting.md", StartLine: 12, Line: 17, Side: "RIGHT", Text: inline}},
			})
			run.must(err)
		},
	} {
		movingScenario(t, "the-resumed-agent-reads-the-review "+name, movingFiles(workflow), func(t *testing.T, run *movingRun) {
			pull := run.proposes().Number
			responds := func() { run.Script(baseline.Developer, scriptedagent.Finish("responded", "Shortened.")) }
			responds()
			review(run, pull, "review-1", first)
			run.Step()
			run.acts(configurabletarget.ActionComment, "", before)
			review(run, pull, "review-2", cause)
			run.Step()
			run.attemptsIn(repository.AttemptHumanHandoff)
			run.acts(configurabletarget.ActionComment, "", after)
			responds()
			run.acts(configurabletarget.ActionResume, "", "")

			prompt := run.latestPromptOf(baseline.Developer)
			_, written, _ := strings.Cut(prompt, "\nSince the Human Handoff, humans wrote in the Work Item's conversation, oldest first:\n")
			written, _, _ = strings.Cut(written, "\n\n")
			if strings.Contains(written, first) || strings.Contains(written, before) || strings.Count(written, "  - ") != 2 {
				t.Errorf("the resumed agent reads that humans wrote %q, want the Review that caused the Human Handoff and the comment after it:\n%s", written, prompt)
			}
			wantInOrder(t, "what humans wrote", written, cause, inline, after)
		})
	}
}
