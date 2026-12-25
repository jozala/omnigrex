package configurabletarget_test

// M9 slice U3 "Inbox and answering" (M9 plan sections 2.1, 2.2, 2.4, and 4.1;
// design record UI-Q6, Q7, Q9, Q10, Q12, Q17, Q18, Q22, Q29, Q33, Q39, Q41, Q42,
// and Q43; decision 0111). The scenarios run on every target (memory, and postgres in
// the integration tier) and act and read through the API alone, as those of U1
// and U2 do. They are written from the plan and the record before the
// implementation. ui/browser/inbox.spec.ts and ui/browser/answering.spec.ts cover
// what only the page does, unanswered-questions-ask-first among it.
//
// The reading of the record that they take:
//
//   - The state of a Work Item is its reason to be in the inbox. What is needed
//     are the entries of its timeline that tell it: the open question rounds, the
//     Human Handoff with its cause and the agent's summary, or the last outcome of
//     an Attempt that is idle or completed.
//   - A Change Proposal is open until somebody merges or closes it on the Code
//     Host, also when its Workflow keeps the Work Item open after the merge.
//   - "Involving me" is what the person of the request did in Omnigrex: creating
//     the Work Item, editing its texts, or anything that is an entry of theirs.
//     Somebody of the same name on the Code Host is another person.
//   - A question round is open while the Work Item waits for its answer.
//   - A refusal is read in Omnigrex, so it names no command of the Code Host.

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/google/uuid"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/ui"
)

const inboxPath = "/api/inbox"

// The writes of the API on a Work Item.
const (
	toComment = "comments"
	toAnswer  = "answers"
	toAmend   = "amendments"
	toSteer   = "steering"
)

// signedIn are the headers that the proxy sets for person. The email address must
// reach neither the Code Host nor a log.
func signedIn(person configurabletarget.Person) map[string]string {
	return map[string]string{"Remote-User": person.ExternalID, "Remote-Name": person.Name, "Remote-Email": emailOf(person)}
}

func emailOf(person configurabletarget.Person) string {
	return strings.ToLower(strings.Fields(person.Name)[0]) + "@private.example"
}

// inboxItem is an entry of the inbox as the API returns it.
type inboxItem struct {
	WorkItem overviewRow  `json:"work_item"`
	Needed   []askedEntry `json:"needed"`
}

// askedEntry is a timelineEntry with whether it is an open question round.
type askedEntry struct {
	timelineEntry
	Open bool `json:"open"`
}

// inboxOf are the entries of person's inbox for query, by their references. It
// stops the test unless the API serves them.
func (run *uiRun) inboxOf(person configurabletarget.Person, query string) map[string]inboxItem {
	run.t.Helper()
	var inbox struct {
		Entries []inboxItem `json:"entries"`
	}
	if !run.read(proxied, inboxPath+query, signedIn(person), &inbox) {
		run.t.FailNow()
	}
	items := map[string]inboxItem{}
	for _, item := range inbox.Entries {
		if _, twice := items[item.WorkItem.Reference]; twice {
			run.t.Errorf("the inbox lists %s twice", item.WorkItem.Reference)
		}
		items[item.WorkItem.Reference] = item
	}
	return items
}

// asked are the question rounds of the timeline of the Work Item reference, each
// with whether it is open.
func (run *uiRun) asked(reference string) map[string]bool {
	run.t.Helper()
	var page struct {
		Timeline []askedEntry `json:"timeline"`
	}
	run.read(proxied, workItemsPath+"/"+reference, signedIn(ann), &page)
	rounds := map[string]bool{}
	for _, entry := range page.Timeline {
		if entry.Kind == "question_round" {
			rounds[entry.Reference] = entry.Open
		} else if entry.Open {
			run.t.Errorf("the %s of the timeline is open, want only question rounds to be", entry.Kind)
		}
	}
	return rounds
}

// writing is a write to the API.
type writing struct {
	identity ui.Identity
	// origin is that of the page which writes, and of Omnigrex.
	origin  string
	headers map[string]string
	// to is the path under /api/work-items/.
	to   string
	body string
}

// writes sends one write to a new handler of the UI's listener.
func (run *uiRun) writes(write writing) *httptest.ResponseRecorder {
	run.t.Helper()
	request := httptest.NewRequestWithContext(run.t.Context(), http.MethodPost, write.origin+workItemsPath+"/"+write.to, strings.NewReader(write.body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", write.origin)
	request.Header.Set("Sec-Fetch-Site", "same-origin")
	for name, value := range write.headers {
		request.Header.Set(name, value)
	}
	response := httptest.NewRecorder()
	run.core.UI(write.identity, nil).ServeHTTP(response, request)
	return response
}

// written is the write of body by person, with key, to the path to of the Work
// Item W-1.
func written(person configurabletarget.Person, to, key string, body any) writing {
	content, err := json.Marshal(body)
	if err != nil {
		panic(err)
	}
	headers := signedIn(person)
	headers["Idempotency-Key"] = key
	return writing{identity: proxied, origin: "https://omnigrex.example", headers: headers, to: "W-1/" + to, body: string(content)}
}

// wantStatus checks that response to write has status and is what the contract
// says of it.
func (run *uiRun) wantStatus(what string, write writing, response *httptest.ResponseRecorder, status int) bool {
	run.t.Helper()
	if response.Code != status {
		run.t.Errorf("%s: POST %s = %d %q, want %d", what, write.to, response.Code, response.Body, status)
		return false
	}
	contract := apiContract(run.t)
	path := contractPath(contract, workItemsPath+"/"+write.to)
	schema := contractObject(contract, "paths", path, "post", "responses", fmt.Sprint(status), "content", "application/json", "schema")
	if schema == nil {
		run.t.Errorf("the contract has no JSON response %d of POST %s", status, path)
		return false
	}
	var value any
	if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil {
		run.t.Errorf("POST %s returned %q, want JSON: %v", write.to, response.Body, err)
		return false
	}
	for _, problem := range violations(contract, schema, value, "the response") {
		run.t.Errorf("POST %s breaks the contract: %s", write.to, problem)
	}
	return true
}

// decided is what Omnigrex decided about an action.
type decided struct {
	Accepted bool            `json:"accepted"`
	Reason   string          `json:"reason"`
	By       *timelineAuthor `json:"by"`
}

// decides sends write and returns what Omnigrex decided. It stops the test unless
// it decided.
func (run *uiRun) decides(write writing) decided {
	run.t.Helper()
	response := run.writes(write)
	if !run.wantStatus("an action", write, response, http.StatusOK) {
		run.t.FailNow()
	}
	var result decided
	run.must(json.Unmarshal(response.Body.Bytes(), &result))
	return result
}

// accepts checks that Omnigrex accepts write as an action of person's.
func (run *uiRun) accepts(write writing, person configurabletarget.Person) {
	run.t.Helper()
	if got := run.decides(write); !got.Accepted || got.Reason != "" || got.By == nil || *got.By != (timelineAuthor{Kind: "user", Name: person.Name}) {
		by, _ := json.Marshal(got.By)
		run.t.Errorf("POST %s %s = accepted: %t, %q, by %s, want it accepted as an action of %s (UI-Q12)", write.to, write.body, got.Accepted, got.Reason, by, person.Name)
	}
}

// codeHostWords are those of a reason that only somebody on GitHub understands.
var codeHostWords = regexp.MustCompile(`(?i)/omnigrex|github|\bissue`)

// refuses checks that Omnigrex refuses write with a reason that a person
// understands who reads it in Omnigrex.
func (run *uiRun) refuses(write writing) {
	run.t.Helper()
	got := run.decides(write)
	if got.Accepted || got.Reason == "" || got.By != nil {
		run.t.Errorf("POST %s %s = %+v, want it refused with a reason (UI-Q10, Q12)", write.to, write.body, got)
	}
	if words := codeHostWords.FindAllString(got.Reason, -1); len(words) != 0 {
		run.t.Errorf("POST %s %s is refused with %q, want no %q in it, since the person reads it in Omnigrex", write.to, write.body, got.Reason, words)
	}
}

// ofPeople are the entries of the timeline of W-1 that people in Omnigrex wrote,
// without their actions that start and end work.
func (run *uiRun) ofPeople() []timelineEntry {
	run.t.Helper()
	var page workItemPage
	run.read(proxied, workItemsPath+"/W-1", signedIn(ann), &page)
	return slices.DeleteFunc(page.Timeline, func(entry timelineEntry) bool {
		return entry.Author == nil || entry.Author.Kind != "user" || entry.Kind == "human_action"
	})
}

// wantOfPeople checks that people in Omnigrex wrote exactly want on W-1.
func (run *uiRun) wantOfPeople(want ...timelineEntry) {
	run.t.Helper()
	if got := run.ofPeople(); !slices.EqualFunc(want, got, timelineEntry.matches) {
		run.t.Errorf("people wrote\n%s\nwant\n%s", describedTimeline(got), describedTimeline(want))
	}
}

// creates creates a Work Item title of person's, which nobody started, and
// returns its reference.
func (run *uiRun) creates(person configurabletarget.Person, title string) string {
	run.t.Helper()
	code := repository.CodeRepository{ID: 9123, Owner: scenario.Owner, Name: scenario.Repository}
	reference, err := run.core.CreateWorkItem(run.t.Context(), person, code, title, "Please.", run.clock())
	run.must(err)
	return reference
}

// starts starts workflow on the Work Item reference as person, and plays intents
// as the Developer's Turn.
func (run *uiRun) starts(person configurabletarget.Person, reference, workflow string, intents ...scriptedagent.Intent) {
	run.t.Helper()
	run.Script(baseline.Developer, intents...)
	turns := len(run.AgentTurns())
	result, err := run.core.Act(run.t.Context(), reference, configurabletarget.HumanAction{Kind: configurabletarget.ActionStart, Name: workflow, By: person, Key: uuid.NewString()})
	if run.must(err); !result.Accepted {
		run.t.Fatalf("starting %s on %s = %+v, want it accepted", workflow, reference, result)
	}
	run.Step()
	if started := len(run.AgentTurns()) - turns; started != 1 {
		run.t.Fatalf("starting %s on %s ran %d Turns, want one", workflow, reference, started)
	}
}

// wantTurns stops the test unless count Turns ran, and returns the prompt of the
// last one.
func (run *uiRun) wantTurns(count int) string {
	run.t.Helper()
	turns := run.AgentTurns()
	if len(turns) != count {
		run.t.Fatalf("%d Turns ran, want %d", len(turns), count)
	}
	return turns[count-1].Prompt
}

// The Workflows of the slice: survey is one Stage that ends as its Turn says,
// proposal ends with a Change Proposal and keeps the Work Item open after the
// merge, and checked waits for the CI of its Change Proposal.
const surveyWorkflow = `version: 1
` + startedByHuman + `stages:
  look:
    profile: developer
    instructions: Look at the Work Item.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      waiting:
        kind: needs_human_input
      noted:
        kind: done
      finished:
        kind: done
        ends_attempt: true
      blocked:
        kind: blocked
`

func inboxFiles() map[string]string {
	return map[string]string{
		".omnigrex/workflows/survey.yaml":   surveyWorkflow,
		".omnigrex/workflows/proposal.yaml": developmentDefinition(staysOpen, "develop"),
		".omnigrex/workflows/checked.yaml":  strings.Replace(overviewDelivery, "version: 1\n", "version: 1\n"+startedByHuman, 1),
	}
}

// roundOf is the entry of the question round reference with questions.
func roundOf(reference string, questions []askedQuestion) timelineEntry {
	round := timelineEntry{Kind: "question_round", Author: byDeveloper, Reference: reference}
	for _, question := range questions {
		round.Questions = append(round.Questions, shownQuestion{ID: question.ID, Text: question.Body, Options: question.Options, Recommended: question.Recommended})
	}
	return round
}

// inbox-shows-each-reason (UI-Q22, Q29; M9 plan section 2.4): twelve Work Items of
// two repositories are in as many situations. The inbox lists the two that wait
// for input, one of each repository, the one in Human Handoff, the idle one, and
// the completed one whose Change Proposal is open, each as the overview shows it,
// with what a person needs to know to go on. The others are not
// in it: a running one, completed ones whose Change Proposal was merged or closed
// or that have none, a closed one, a reopened one, and one that nobody started.
// Nothing of it asks the Code Host, so a person also finds what waits for them
// while that is away.
func TestInboxShowsEachReason(t *testing.T) {
	t.Parallel()
	const licence = "The licence needs a decision."
	uiScenario(t, "inbox-shows-each-reason", inboxFiles(), func(t *testing.T, run *uiRun) {
		second := run.AddRepository(gadgets, run.files)
		look := func(title string, intents ...scriptedagent.Intent) string {
			t.Helper()
			reference := run.creates(ann, title)
			run.starts(ann, reference, "survey", intents...)
			return reference
		}
		propose := func(title, workflow string) int {
			t.Helper()
			run.starts(ann, run.creates(ann, title), workflow, scriptedagent.OpenChangeProposal(title, "Implements it."), scriptedagent.Finish("published", "Added "+title+"."))
			pulls := run.pullRequestsOf(run.GitHub(), scenario.Repository)
			if len(pulls) == 0 {
				t.Fatalf("the Developer published no Change Proposal for %q", title)
			}
			return pulls[len(pulls)-1].Number
		}

		look("a greeting", askRound(t, greetingRound), scriptedagent.Finish("waiting", "Asked about the greeting."))
		run.Script(baseline.Developer, askRound(t, greetingRound[2:3]), scriptedagent.Finish("waiting", "Asked about the gadget."))
		run.bind(second, run.openIssueAfter(second, 0, "a gadget", "Please."), bindingLabelOf("survey"))
		look("a licence", scriptedagent.Finish("blocked", licence+" The key is "+scenario.ProviderAPIKey+"."))
		look("the names", scriptedagent.Finish("noted", "The names are fine."))
		open := propose("a farewell", "proposal")
		merged := propose("a banner", "proposal")
		run.MergePullRequest(run.bob, merged)
		run.Step()
		dropped := propose("a logo", "proposal")
		run.ClosePullRequest(run.bob, dropped)
		run.Step()
		look("the docs", scriptedagent.Finish("finished", "The docs are fine."))
		propose("a map", "checked")
		for _, title := range []string{"a poem", "a song"} {
			ended := look(title, askRound(t, greetingRound), scriptedagent.Finish("waiting", "Asked about it."))
			run.must(run.core.Close(t.Context(), ann, ended))
			run.Step()
			if title == "a song" {
				run.must(run.core.Reopen(t.Context(), ann, ended))
				run.Step()
			}
		}
		run.creates(ann, "an idea")

		// So no failure of the inbox is one of the scenario itself.
		rows := map[string]overviewRow{}
		for state, references := range map[string][]string{
			"waiting_for_input": {"W-1", "W-2"}, "human_handoff": {"W-3"}, "idle": {"W-4"}, "completed": {"W-5", "W-6", "W-7", "W-8"},
			"running": {"W-9"}, "closed": {"W-10"}, "dormant": {"W-11"}, "not_started": {"W-12"},
		} {
			listed := run.listed("?state=" + state)
			if got := slices.Sorted(maps.Keys(listed)); !slices.Equal(got, references) {
				t.Fatalf("the Work Items %q are %s, want %q", got, state, references)
			}
			maps.Copy(rows, listed)
		}
		if url := rows["W-5"].ChangeProposal.URL; !strings.HasSuffix(url, fmt.Sprintf("/%d", open)) {
			t.Fatalf("the Change Proposal of W-5 is %s, want #%d", url, open)
		}

		outcome := func(stage, name, summary string) timelineEntry {
			return timelineEntry{Kind: "outcome", Author: byDeveloper, Stage: stage, Outcome: name, Text: summary}
		}
		requests := len(run.GitHub().Requests())
		inbox := run.inboxOf(carl, "")
		if asked := run.GitHub().Requests()[requests:]; len(asked) != 0 {
			t.Errorf("the inbox asked GitHub %+v, want it to need nothing but what Omnigrex recorded, as the overview does (UI-Q41)", asked)
		}
		want := map[string]timelineEntry{
			"W-1": roundOf("R1", greetingRound),
			"W-2": roundOf("R1", greetingRound[2:3]),
			"W-3": {Kind: "human_handoff", Author: byOmnigrex, Attempt: 1, Cause: "blocked", Text: licence},
			"W-4": outcome("look", "noted", "The names are fine."),
			"W-5": outcome("develop", "published", "Added a farewell."),
		}
		if got, wanted := slices.Sorted(maps.Keys(inbox)), slices.Sorted(maps.Keys(want)); !slices.Equal(got, wanted) {
			t.Errorf("the inbox lists %q, want %q (UI-Q22)", got, wanted)
		}
		for reference, needed := range want {
			got, found := inbox[reference]
			if !found {
				continue
			}
			if got.WorkItem != rows[reference] {
				t.Errorf("the inbox shows %+v, want what the overview shows: %+v", got.WorkItem, rows[reference])
			}
			if len(got.Needed) != 1 || !needed.matches(got.Needed[0].timelineEntry) || got.Needed[0].Open != (needed.Kind == "question_round") {
				shown, _ := json.Marshal(got.Needed)
				t.Errorf("the inbox says that %s needs\n  %s\nwant (UI-Q22)\n%s", reference, shown, describedTimeline([]timelineEntry{needed}))
			}
		}
		(&pageRun{uiRun: run}).wantNoSecret(inboxPath)
		for reference, open := range map[string]bool{"W-1": true, "W-10": false, "W-11": false} {
			if rounds := run.asked(reference); len(rounds) != 1 || rounds["R1"] != open {
				t.Errorf("the page of %s has the question rounds %v, want R1 open: %t", reference, rounds, open)
			}
		}
	})
}

// inbox-shows-each-reason, for the filter "involving me" (UI-Q18, Q22): Ann
// created one Work Item, wrote a comment on another, and edited the texts of a
// third, all in Omnigrex, and Carl did the rest. The filter shows each of them
// what they did. A person in Omnigrex whom the proxy calls bob gets none, although
// bob on GitHub wrote on one of them.
func TestInboxInvolvingMe(t *testing.T) {
	t.Parallel()
	uiScenario(t, "inbox-shows-each-reason involving me", inboxFiles(), func(t *testing.T, run *uiRun) {
		for number, by := range []configurabletarget.Person{ann, carl, carl, carl, ann} {
			reference := run.creates(by, fmt.Sprintf("Idea %d", number+1))
			ending := "noted"
			if number == 4 {
				ending = "finished"
			}
			run.starts(carl, reference, "survey", scriptedagent.Finish(ending, "Looked at it."))
		}
		run.must(run.core.PostMessage(t.Context(), ann, "W-2", "Look at the names, too."))
		run.must(run.core.EditTexts(t.Context(), ann, "W-3", "Idea 3", "All of it."))
		number := run.openIssueAfter(run.GitHub(), 0, "Idea 4", "Please.")
		run.must(run.core.LinkIssue(t.Context(), carl, "W-4", number))
		run.Step()
		run.commented(run.bob, number, "I would like this, too.")
		run.Step()
		if idle := slices.Sorted(maps.Keys(run.listed("?state=idle"))); !slices.Equal(idle, []string{"W-1", "W-2", "W-3", "W-4"}) {
			t.Fatalf("the Work Items %q are idle, want W-1 to W-4", idle)
		}

		bob := configurabletarget.Person{Kind: configurabletarget.PersonOmnigrexUser, Name: "bob", ExternalID: run.bob.Login}
		for _, tc := range []struct {
			person configurabletarget.Person
			query  string
			want   []string
		}{
			{ann, "?involving_me=true", []string{"W-1", "W-2", "W-3"}},
			{carl, "?involving_me=true", []string{"W-1", "W-2", "W-3", "W-4"}},
			{bob, "?involving_me=true", nil},
			{bob, "", []string{"W-1", "W-2", "W-3", "W-4"}},
			{ann, "?involving_me=false", []string{"W-1", "W-2", "W-3", "W-4"}},
		} {
			if got := slices.Sorted(maps.Keys(run.inboxOf(tc.person, tc.query))); !slices.Equal(got, tc.want) {
				t.Errorf("the inbox %q of %s lists %q, want %q (UI-Q18, Q22)", tc.query, tc.person.Name, got, tc.want)
			}
		}
		response := run.request(proxied, nil, http.MethodGet, inboxPath+"?involving_me=perhaps", signedIn(ann))
		if response.Code != http.StatusBadRequest {
			t.Errorf("GET %s?involving_me=perhaps = %d %q, want 400", inboxPath, response.Code, response.Body)
			return
		}
		run.wantContract(inboxPath, response)
	})
}

// round-answered-with-options (UI-Q7, Q9, Q22, Q39; M9 plan sections 2.2 and
// 2.4): the Developer asks five questions. Ann answers the round with one
// submission: an option, an option with a text, a text where there are no options,
// and a text in place of the options; one question she leaves open. The next Turn
// gets each answer at its question and that the last one is open, and asks again.
// Then the new round alone is open, on the page and in the inbox, and the timeline
// has Ann's answer. An answer that does not fit the round, or to the round that
// was replaced, is refused with a reason and changes nothing. Carl answers the new
// round, and the Work Item leaves the state in which it waits.
func TestRoundAnsweredWithOptions(t *testing.T) {
	t.Parallel()
	const note, file, place = "Keep one exclamation mark.", "Call it welcome.txt.", "Neither, link it from the website."
	answers := []questionAnswer{
		{Question: "q-language", Option: "pl"}, {Question: "q-tone", Option: "warm", Text: note}, {Question: "q-file", Text: file}, {Question: "q-place", Text: place},
	}
	uiScenario(t, "round-answered-with-options", inboxFiles(), func(t *testing.T, run *uiRun) {
		answer := func(person configurabletarget.Person, key, round string, answers ...questionAnswer) writing {
			return written(person, toAnswer, key, map[string]any{"target": round, "answers": answers})
		}
		wantOpen := func(round string, questions []askedQuestion) {
			t.Helper()
			rounds := run.asked("W-1")
			for reference, open := range rounds {
				if open != (reference == round) {
					t.Errorf("the page says that the question round %s is open: %t, want %s alone to be", reference, open, round)
				}
			}
			if _, asked := rounds[round]; !asked {
				t.Errorf("the page has the question rounds %v, want %s", rounds, round)
			}
			needed := run.inboxOf(ann, "")["W-1"].Needed
			if len(needed) != 1 || !roundOf(round, questions).matches(needed[0].timelineEntry) || !needed[0].Open {
				shown, _ := json.Marshal(needed)
				t.Errorf("the inbox says that W-1 needs\n  %s\nwant the open question round %s alone (UI-Q22)", shown, round)
			}
		}
		run.starts(ann, run.creates(ann, unlinkedTitle), "survey", askRound(t, greetingRound), scriptedagent.Finish("waiting", "Asked about the greeting."))

		run.refuses(answer(ann, "wrong-1", "R1", questionAnswer{Question: "q-language", Option: "dry"}))
		run.refuses(answer(ann, "wrong-2", "R1", questionAnswer{Question: "q-colour", Text: "Blue."}))
		run.refuses(answer(ann, "wrong-3", "R7", answers...))
		run.Step()
		run.wantTurns(1)
		run.wantOfPeople()
		wantOpen("R1", greetingRound)

		left := greetingRound[4:]
		run.Script(baseline.Developer, scriptedagent.Read(listConversation, nil), scriptedagent.AssessInput("Ann answered."), askRound(t, left), scriptedagent.Finish("waiting", "Asked about the licence."))
		run.accepts(answer(ann, "answer-1", "R1", answers...), ann)
		run.Step()
		run.wantTurns(2)
		given := entriesOf(t, run.succeeded(baseline.Developer, listConversation, 0), repository.EntryAnswer)
		if len(given) != 1 {
			t.Fatalf("the agent sees the answers %+v, want Ann's", given)
		}
		wantInOrder(t, "the answer as the agent gets it", given[0].Text, "q-language", "Polish with diacritics", "q-tone", "Warm and personal", note, "q-file", file, "q-place", place, "q-licence")
		if !openNotice.MatchString(given[0].Text) {
			t.Errorf("the agent is not told that q-licence was left open (UI-Q39):\n%s", given[0].Text)
		}

		first := timelineEntry{Kind: "answer", Author: byAnn, Reference: "A1", Target: "R1", Answers: answers}
		wantOpen("R2", left)
		run.refuses(answer(carl, "late", "R1", answers...))
		run.wantOfPeople(first)

		run.Script(baseline.Developer, scriptedagent.AssessInput("Carl chose the licence."), scriptedagent.Finish("noted", "Noted the answers."))
		licence := questionAnswer{Question: "q-licence", Option: "cc0"}
		run.accepts(answer(carl, "answer-2", "R2", licence), carl)
		run.Step()
		run.wantTurns(3)
		run.wantOfPeople(first, timelineEntry{Kind: "answer", Author: &timelineAuthor{Kind: "user", Name: carl.Name}, Reference: "A2", Target: "R2", Answers: []questionAnswer{licence}})
		if rounds := run.asked("W-1"); rounds["R1"] || rounds["R2"] {
			t.Errorf("the page has the question rounds %v, want none open after both were answered", rounds)
		}
		if got := run.inboxOf(ann, "")["W-1"]; got.WorkItem.State != "idle" {
			t.Errorf("the inbox has W-1 as %q, want it idle", got.WorkItem.State)
		}
	})
}

// answer-appears-on-linked-issue (UI-Q17, Q33, Q42, Q43; M9 plan section 4.1): Ann
// answers in Omnigrex, and the Linked Issue shows her answer once, under her
// display name and with a link to the Work Item, and nothing else of who she is.
// Without a Linked Issue the answer does the same in Omnigrex: the agent gets it
// and the timeline has it.
func TestAnswerAppearsOnLinkedIssue(t *testing.T) {
	t.Parallel()
	for name, linked := range map[string]bool{"with a Linked Issue": true, "without a Linked Issue": false} {
		mirrorScenario(t, "answer-appears-on-linked-issue "+name, inboxFiles(), uiAddress, func(t *testing.T, mirror *mirrorRun) {
			run := &uiRun{mirror}
			run.creates(ann, unlinkedTitle)
			number := 0
			if linked {
				number = run.openIssueAfter(run.GitHub(), 1, unlinkedTitle, "Please.")
				run.must(run.core.LinkIssue(t.Context(), ann, "W-1", number))
				run.Step()
			}
			run.starts(ann, "W-1", "survey", askRound(t, greetingRound), scriptedagent.Finish("waiting", "Asked about the greeting."))
			before := 0
			if linked {
				before = len(run.mirrored(number))
			}

			run.Script(baseline.Developer, scriptedagent.AssessInputUnresolved("Read the answer."), scriptedagent.Finish("finished", "Noted the answer."))
			answers := []questionAnswer{{Question: "q-language", Option: "pl"}, {Question: "q-file", Text: "Call it welcome.txt."}}
			run.accepts(written(ann, toAnswer, "answer-1", map[string]any{"target": "R1", "answers": answers}), ann)
			run.Step()
			settle(run.Run)

			prompt := run.wantTurns(2)
			for _, given := range []string{"Polish with diacritics", "Call it welcome.txt."} {
				if !strings.Contains(prompt, given) {
					t.Errorf("the agent does not get %q of the answer:\n%s", given, prompt)
				}
			}
			run.wantOfPeople(timelineEntry{Kind: "answer", Author: byAnn, Reference: "A1", Target: "R1", Answers: answers})
			if !linked {
				if issues := run.GitHub().Projection().Issues; len(issues) != 0 {
					t.Errorf("GitHub has the Issues %+v, want none for a Work Item without one", issues)
				}
				return
			}
			var shown []string
			for _, comment := range run.mirrored(number)[before:] {
				if strings.Contains(comment, "welcome.txt") {
					shown = append(shown, comment)
				}
			}
			wantComments(t, shown, func(comment string) string {
				if !strings.HasPrefix(comment, "**"+ann.Name+"** in Omnigrex:") {
					return "is not under Ann's name (UI-Q17)"
				}
				if !linksToWorkItem(comment, "W-1") {
					return "does not link to W-1 (UI-Q17)"
				}
				return holds("Polish with diacritics", "Call it welcome.txt.")(comment)
			})
			for _, comment := range run.commentsOn(number) {
				if strings.Contains(comment.Body, emailOf(ann)) {
					t.Errorf("the Issue shows the email address of Ann (UI-Q43): %s", comment.Body)
				}
			}
		})
	}
}

// Comment, amend, and steer (UI-Q6, Q7, Q10, Q12; M9 plan section 2.2): a comment
// is accepted whatever the state is, and it continues nothing. An instruction and
// an amendment reach the agent that waits, and while no agent would read them they are refused with a reason, as is one
// whose target does not exist. A refused one changes nothing. The timeline has
// each accepted one with its author, and the log of the deployment has nothing of
// who wrote or of what they wrote.
func TestCommentAmendAndSteer(t *testing.T) {
	t.Parallel()
	const before, meanwhile, after = "I would like it short.", "Let me think about it.", "Thank you."
	const instruction, amended = "Write it in Polish.", "Write it in Polish and in English."
	uiScenario(t, "comment-amend-and-steer", inboxFiles(), func(t *testing.T, run *uiRun) {
		said := func(to, text string) writing {
			return written(ann, to, uuid.NewString(), map[string]string{"text": text})
		}
		amends := func(target, text string) writing {
			return written(ann, toAmend, uuid.NewString(), map[string]string{"target": target, "text": text})
		}
		message := func(text string) timelineEntry { return timelineEntry{Kind: "message", Author: byAnn, Text: text} }
		refusesInputs := func() {
			t.Helper()
			run.refuses(said(toSteer, instruction))
			run.refuses(amends("A1", amended))
			run.refuses(written(ann, toAnswer, uuid.NewString(), map[string]any{"target": "R1", "answers": []questionAnswer{{Question: "q-file", Text: "a.txt"}}}))
		}

		run.creates(ann, unlinkedTitle)
		run.accepts(said(toComment, before), ann)
		refusesInputs()
		run.wantOfPeople(message(before))

		asks := []scriptedagent.Intent{askRound(t, greetingRound[:1]), scriptedagent.Finish("waiting", "Asked for the language.")}
		run.starts(ann, "W-1", "survey", asks...)
		run.accepts(said(toComment, meanwhile), ann)
		run.refuses(amends("A9", amended))
		run.Step()
		run.wantTurns(1)

		reads := scriptedagent.AssessInputUnresolved("Read it.")
		run.Script(baseline.Developer, append([]scriptedagent.Intent{reads}, asks...)...)
		run.accepts(said(toSteer, instruction), ann)
		run.Step()
		if prompt := run.wantTurns(2); !strings.Contains(prompt, instruction) {
			t.Errorf("the agent does not get the instruction %q:\n%s", instruction, prompt)
		}
		run.Script(baseline.Developer, reads, scriptedagent.Finish("finished", "Noted the languages."))
		run.accepts(amends("A1", amended), ann)
		run.Step()
		if prompt := run.wantTurns(3); !strings.Contains(prompt, amended) {
			t.Errorf("the agent does not get the amendment %q:\n%s", amended, prompt)
		}

		refusesInputs()
		run.accepts(said(toComment, after), ann)
		run.wantOfPeople(message(before), message(meanwhile), timelineEntry{Kind: "steering", Author: byAnn, Reference: "A1", Text: instruction},
			timelineEntry{Kind: "amendment", Author: byAnn, Reference: "A2", Target: "A1", Text: amended}, message(after))

		for _, record := range run.observed.CoordinatorLogs() {
			line := fmt.Sprint(record)
			for _, private := range []string{ann.Name, ann.ExternalID, emailOf(ann), before, meanwhile, after, instruction, amended} {
				if strings.Contains(line, private) {
					t.Errorf("the log says %q of a write: %s", private, line)
				}
			}
		}
	})
}

// A repeated key acts once and tells who acted first (UI-Q12): Ann comments,
// answers, amends her answer, and gives an instruction. Carl repeats each key with
// another text, at once and after the agent went on. Each time he learns that it
// was Ann's, and nothing changes.
func TestARepeatedKeyOfAWriteTellsWhoActedFirst(t *testing.T) {
	t.Parallel()
	uiScenario(t, "repeated-key-tells-who-acted-first", inboxFiles(), func(t *testing.T, run *uiRun) {
		run.starts(ann, run.creates(ann, unlinkedTitle), "survey", askRound(t, greetingRound), scriptedagent.Finish("waiting", "Asked about the greeting."))
		bodies := func(text string) map[string]any {
			return map[string]any{
				toComment: map[string]string{"text": text}, toSteer: map[string]string{"text": text}, toAmend: map[string]string{"target": "A1", "text": text},
				toAnswer: map[string]any{"target": "R1", "answers": []questionAnswer{{Question: "q-file", Text: text}}},
			}
		}
		operations := []string{toComment, toAnswer, toAmend, toSteer}
		repeats := func() {
			t.Helper()
			for _, to := range operations {
				run.accepts(written(carl, to, "key-of-"+to, bodies("Never mind.")[to]), ann)
			}
		}
		const text = "Call it welcome.txt."
		for _, to := range operations {
			run.accepts(written(ann, to, "key-of-"+to, bodies(text)[to]), ann)
		}
		repeats()
		run.Script(baseline.Developer, scriptedagent.AssessInputUnresolved("Read it."), scriptedagent.Finish("finished", "Noted it."))
		run.Step()
		repeats()
		run.wantOfPeople(
			timelineEntry{Kind: "message", Author: byAnn, Text: text},
			timelineEntry{Kind: "answer", Author: byAnn, Reference: "A1", Target: "R1", Answers: []questionAnswer{{Question: "q-file", Text: text}}},
			timelineEntry{Kind: "amendment", Author: byAnn, Reference: "A2", Target: "A1", Text: text},
			timelineEntry{Kind: "steering", Author: byAnn, Reference: "A3", Text: text},
		)
	})
}

// A write that is no valid request changes nothing (M9 plan sections 2.1 and 2.2;
// UI-Q19): it needs a key that can be used, JSON of the contract's schema and of a
// bounded size, a person, its own origin, and a Work Item that exists.
func TestAnInvalidWriteChangesNothing(t *testing.T) {
	t.Parallel()
	const text = "Not to be written."
	valid := map[string]string{
		toComment: `{"text": "` + text + `"}`, toSteer: `{"text": "` + text + `"}`, toAmend: `{"target": "A1", "text": "` + text + `"}`,
		toAnswer: `{"target": "R1", "answers": [{"question": "q-file", "text": "` + text + `"}]}`,
	}
	uiScenario(t, "an-invalid-write-changes-nothing", inboxFiles(), func(t *testing.T, run *uiRun) {
		run.starts(ann, run.creates(ann, unlinkedTitle), "survey", askRound(t, greetingRound), scriptedagent.Finish("waiting", "Asked about the greeting."))
		for to, body := range valid {
			with := func(change func(write *writing)) writing {
				write := written(ann, to, "key-1", nil)
				write.body = body
				change(&write)
				return write
			}
			for what, tc := range map[string]struct {
				write  writing
				status int
			}{
				"no key":           {with(func(write *writing) { delete(write.headers, "Idempotency-Key") }), http.StatusBadRequest},
				"a blank key":      {with(func(write *writing) { write.headers["Idempotency-Key"] = " " }), http.StatusBadRequest},
				"a key too long":   {with(func(write *writing) { write.headers["Idempotency-Key"] = strings.Repeat("k", 201) }), http.StatusBadRequest},
				"no body":          {with(func(write *writing) { write.body = "" }), http.StatusBadRequest},
				"no JSON":          {with(func(write *writing) { write.body = "text=" + text }), http.StatusBadRequest},
				"an unknown field": {with(func(write *writing) { write.body = `{"by": "carl", ` + body[1:] }), http.StatusBadRequest},
				"a wrong type":     {with(func(write *writing) { write.body = strings.Replace(body, `"`+text+`"`, "17", 1) }), http.StatusBadRequest},
				"a body too large": {with(func(write *writing) { write.body = strings.Replace(body, text, strings.Repeat("a", 256<<10), 1) }), http.StatusBadRequest},
				"no person":        {with(func(write *writing) { delete(write.headers, "Remote-User") }), http.StatusUnauthorized},
				"another origin": {with(func(write *writing) {
					write.headers["Origin"], write.headers["Sec-Fetch-Site"] = "https://evil.example", "cross-site"
				}), http.StatusForbidden},
				"an unknown Work Item": {with(func(write *writing) { write.to = "W-99/" + to }), http.StatusNotFound},
				"no reference":         {with(func(write *writing) { write.to = "W-one/" + to }), http.StatusNotFound},
			} {
				run.wantStatus(what, tc.write, run.writes(tc.write), tc.status)
			}
		}
		run.Step()
		run.wantTurns(1)
		run.wantOfPeople()

		run.accepts(written(ann, toComment, strings.Repeat("k", 200), map[string]string{"text": "The longest key."}), ann)
	})
}

// The single-user mode has no proxy that signs people in, so a site whose name
// comes to resolve to Omnigrex could write in the person's name, from its own
// origin (M9 plan section 2.1; decision 0111). The listener serves only a request
// whose Host is localhost, an IP address, or the host of the address of the UI, and
// refuses every other one with 403, whatever it asks for. Behind a proxy the Host
// is the proxy's matter.
func TestSingleUserModeAcceptsOnlyItsOwnHosts(t *testing.T) {
	t.Parallel()
	single := proxied
	single.SingleUser = "sam"
	own := []string{"localhost", "localhost:8082", "LOCALHOST:8082", "127.0.0.1:8082", "[::1]:8082", "192.0.2.7", "192.0.2.7:8082", "omnigrex.internal.test", "omnigrex.internal.test:8443"}
	foreign := []string{"evil.example", "evil.example:8082", "localhost.evil.example", "127.0.0.1.evil.example:8082", "omnigrex.internal.test.evil.example", "internal.test", "omnigrex.example"}
	built := fstest.MapFS{"index.html": {Data: []byte("<!doctype html>")}}
	for name, address := range map[string]string{"with the address of the UI": uiAddress, "without an address": ""} {
		mirrorScenario(t, "single-user-mode-accepts-only-its-own-hosts "+name, inboxFiles(), address, func(t *testing.T, mirror *mirrorRun) {
			run := &uiRun{mirror}
			run.creates(ann, unlinkedTitle)
			own, foreign := slices.Clone(own), slices.Clone(foreign)
			if address == "" {
				own, foreign = own[:7], append(foreign, own[7:]...)
			}
			reads := func(host, path string) *httptest.ResponseRecorder {
				request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+host+path, nil)
				response := httptest.NewRecorder()
				run.core.UI(single, built).ServeHTTP(response, request)
				return response
			}
			comments := func(host string) writing {
				return writing{identity: single, origin: "http://" + host, headers: map[string]string{"Idempotency-Key": uuid.NewString()}, to: "W-1/" + toComment, body: `{"text": "From ` + host + `"}`}
			}
			for _, host := range foreign {
				for _, path := range []string{"/", personPath, inboxPath} {
					response := reads(host, path)
					if response.Code != http.StatusForbidden {
						t.Errorf("GET %s at the host %s = %d, want 403", path, host, response.Code)
					} else if path != "/" {
						run.wantContract(path, response)
					}
				}
				write := comments(host)
				run.wantStatus("at the host "+host, write, run.writes(write), http.StatusForbidden)
			}
			for _, host := range own {
				for _, path := range []string{"/", personPath} {
					if response := reads(host, path); response.Code != http.StatusOK {
						t.Errorf("GET %s at the host %s = %d %q, want 200", path, host, response.Code, response.Body)
					}
				}
			}
			var want []timelineEntry
			sam := &timelineAuthor{Kind: "user", Name: "sam"}
			for _, host := range own {
				run.accepts(comments(host), configurabletarget.Person{Name: sam.Name})
				want = append(want, timelineEntry{Kind: "message", Author: sam, Text: "From " + host})
			}
			run.wantOfPeople(want...)
		})
	}
}

// The inbox has an address of its own, at which the listener serves the
// application (UI-Q22).
func TestTheInboxHasAnAddress(t *testing.T) {
	t.Parallel()
	uiScenario(t, "the-inbox-has-an-address", workflowFile(nativeWorkflow), func(t *testing.T, run *uiRun) {
		const index = "<!doctype html><title>The built application</title>"
		response := run.request(proxied, fstest.MapFS{"index.html": {Data: []byte(index)}}, http.MethodGet, "/inbox", signedIn(ann))
		if body, _ := io.ReadAll(response.Body); response.Code != http.StatusOK || string(body) != index {
			t.Errorf("GET /inbox = %d %q, want 200 with the application", response.Code, body)
		}
	})
}
