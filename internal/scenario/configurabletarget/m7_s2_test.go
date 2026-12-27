package configurabletarget_test

// M7 slice S2 "Read and relate Started Work Items" (M7 plan section 2:
// M7-Q17, Q28, Q40, Q64, Q72; design sections 3.2 and 3.4). The scenarios
// run on every target (memory, and postgres in the integration tier, where
// the links and their depends_on live in PostgreSQL). They are written from
// the plan before the implementation.
//
// Expected behaviour of the targets:
//
//   - list_work_items, in the Dispatcher's Role Policy, returns, newest
//     first, each Work Item the calling Work Item created: key, Issue
//     number, title, Workflow, depends_on, whether the Issue is open, the
//     latest Attempt's state (active, idle, waiting for input, Human Handoff
//     with its cause, completed, or cancelled) with the active Stage, and
//     the Change Proposal's number, head, and state (open, merged, or
//     closed), if any; no comments, bodies, or agent outputs (M7-Q28, Q40).
//   - create_work_item takes depends_on, the keys of Work Items the same
//     source already created; an unknown key is refused with the reason
//     before anything is created; depends_on is stored with the link, shown
//     as "Depends on #N" lines in the new Issue's body, and counts as
//     content for idempotency; it is not mirrored on GitHub (M7-Q40, Q64).
//   - create_work_item adds the new Issue as a GitHub sub-issue of the
//     Source Issue, as presentation only: a failure is logged and never
//     hands off (M7-Q64).
//   - Closing a Source Work Item's Issue cancels only its own Attempt; its
//     Started Work Items continue, and when any is open Omnigrex comments on
//     the Source Issue with the open ones and says they stay open, whatever
//     the Attempt's state and the Definition (M7-Q17, Q72).
//
// The result of list_work_items is JSON, as every MCP tool result of the
// gateway, but its member names are the implementation's: the scenarios
// find each listed Work Item as the JSON object that holds its key, and
// match its facts by value. The tools are called by name through the
// generic tool-call path, so the package compiles before they exist.

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// toolListWorkItems is the Dispatcher's tool that reads its Started Work
// Items (M7-Q28).
const toolListWorkItems = "list_work_items"

// s2Milestone is the milestone Workflow of S1's scenarios with a budget for
// a Dispatcher woken once per slice.
var s2Milestone = strings.Replace(milestoneDefinition, "max_activations_per_attempt: 5", "max_activations_per_attempt: 10", 1)

// s2Slice is the slice Workflow that milestone starts, at most ten per
// Source Work Item: one Developer Stage whose outcomes leave the Attempt
// completed (implemented, proposed), idle with an open Change Proposal
// (proposed_waiting), waiting for input (needs_input), or in Human Handoff
// (blocked).
var s2Slice = "version: 1\n" + startedBy("workflow: milestone\n    max_per_source: 10") + `states:
  idle: {github_label: ` + sliceIndicator + `}
stages:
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
      proposed:
        kind: change_proposal_published
        ends_attempt: true
      proposed_waiting:
        kind: change_proposal_published
      needs_input:
        kind: needs_human_input
      blocked:
        kind: blocked
`

// s2Files are the Dispatcher Profile and the milestone and slice Workflows.
func s2Files() map[string]string {
	files := m7Files("", nil)
	files[".omnigrex/workflows/milestone.yaml"] = s2Milestone
	files[".omnigrex/workflows/slice.yaml"] = s2Slice
	return files
}

// createDependent is the Dispatcher's create_work_item call of a slice with
// depends_on.
func createDependent(key, title, body string, dependsOn ...string) scriptedagent.Intent {
	arguments := createArguments(key, "slice", title, body)
	keys := make([]any, 0, len(dependsOn))
	for _, dependency := range dependsOn {
		keys = append(keys, dependency)
	}
	arguments["depends_on"] = keys
	return scriptedagent.Invoke(toolCreateWorkItem, arguments)
}

// listWorkItems is the Dispatcher's list_work_items call.
func listWorkItems() scriptedagent.Intent {
	return scriptedagent.Read(toolListWorkItems, map[string]any{})
}

// dispatchAgain wakes the idle Dispatcher with /omnigrex dispatch for a
// Turn of intents, and runs to quiescence.
func dispatchAgain(run *scenario.Run, maintainer fakegithub.User, source int, intents ...scriptedagent.Intent) {
	run.Script(dispatcher, intents...)
	run.Comment(maintainer, source, "/omnigrex dispatch")
	run.Step()
	settle(run)
}

// createdNumber is the number of the one Issue the Developer App created
// with title.
func createdNumber(t *testing.T, run *scenario.Run, title string) int {
	t.Helper()
	created, _ := createdIssues(t, run)
	number := 0
	for _, issue := range created {
		if issue.Title == title {
			if number != 0 {
				t.Fatalf("the Developer App created Issues #%d and #%d titled %q, want one", number, issue.Number, title)
			}
			number = issue.Number
		}
	}
	if number == 0 {
		t.Fatalf("the Developer App created no Issue titled %q; created %s", title, describedIssues(created))
	}
	return number
}

// createdBody is the published body of the Issue number that the Developer
// App created.
func createdBody(t *testing.T, run *scenario.Run, number int) string {
	t.Helper()
	created, _ := createdIssues(t, run)
	for _, issue := range created {
		if issue.Number == number {
			return published(issue.Body)
		}
	}
	t.Fatalf("the Developer App created no Issue #%d", number)
	return ""
}

// pullRequests are the Pull Requests of the Run.
func pullRequests(run *scenario.Run) []fakegithub.ProjectedPullRequest {
	return run.GitHub().Projection().PullRequests
}

// onlyNewPullRequest is the one Pull Request opened after the first before.
func onlyNewPullRequest(t *testing.T, run *scenario.Run, before int) fakegithub.ProjectedPullRequest {
	t.Helper()
	pulls := pullRequests(run)
	if len(pulls) != before+1 {
		t.Fatalf("Pull Requests = %+v, want one opened after the first %d", pulls, before)
	}
	return pulls[before]
}

// pullRequestNumbered is the Pull Request number as the Run ends.
func pullRequestNumbered(t *testing.T, run *scenario.Run, number int) fakegithub.ProjectedPullRequest {
	t.Helper()
	for _, pull := range pullRequests(run) {
		if pull.Number == number {
			return pull
		}
	}
	t.Fatalf("no Pull Request #%d", number)
	return fakegithub.ProjectedPullRequest{}
}

// issueStateOf is the state of the Issue number, open or closed.
func issueStateOf(run *scenario.Run, number int) string {
	for _, issue := range run.GitHub().Projection().Issues {
		if issue.Number == number {
			return issue.State
		}
	}
	return ""
}

// listedWorkItem is one Work Item of a list_work_items result: its key, its
// JSON object, and that object split into its Change Proposal members, the
// members whose names say Change Proposal or Pull Request, and the rest.
// Without such members both are the whole object.
type listedWorkItem struct {
	Key            string
	Object         string
	Proposal, Rest string
}

// proposalMember matches the name of a member that holds a Change
// Proposal's facts.
var proposalMember = regexp.MustCompile(`(?i)proposal|pull|^pr$|^pr_`)

// listedWorkItems parses a list_work_items result and returns, in the
// result's order, each JSON object that holds one of keys as a string
// member: the listed Work Items. It does not look inside a listed Work
// Item, so a depends_on that names keys is no Work Item of its own.
func listedWorkItems(t *testing.T, text string, keys []string) []listedWorkItem {
	t.Helper()
	var decoded any
	if err := json.Unmarshal([]byte(text), &decoded); err != nil {
		t.Fatalf("list_work_items answered %q, want JSON: %v", text, err)
	}
	var found []listedWorkItem
	var walk func(value any)
	walk = func(value any) {
		switch typed := value.(type) {
		case []any:
			for _, element := range typed {
				walk(element)
			}
		case map[string]any:
			for _, member := range typed {
				if key, isString := member.(string); isString && slices.Contains(keys, key) {
					found = append(found, describeListed(t, key, typed))
					return
				}
			}
			for _, name := range slices.Sorted(maps.Keys(typed)) {
				walk(typed[name])
			}
		}
	}
	walk(decoded)
	return found
}

func describeListed(t *testing.T, key string, object map[string]any) listedWorkItem {
	t.Helper()
	encode := func(value any) string {
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return string(encoded)
	}
	proposal, rest := map[string]any{}, map[string]any{}
	for name, member := range object {
		if proposalMember.MatchString(name) {
			proposal[name] = member
		} else {
			rest[name] = member
		}
	}
	whole := encode(object)
	listed := listedWorkItem{Key: key, Object: whole, Proposal: whole, Rest: whole}
	if len(proposal) != 0 {
		listed.Proposal, listed.Rest = encode(proposal), encode(rest)
	}
	return listed
}

// Values of a listed Work Item's facts, matched in its JSON.
var (
	openValue   = regexp.MustCompile(`(?i):\s*"open"|"[a-z_]*open"\s*:\s*true`)
	closedValue = regexp.MustCompile(`(?i):\s*"closed"|"[a-z_]*open"\s*:\s*false|"[a-z_]*closed"\s*:\s*true`)
	mergedValue = regexp.MustCompile(`(?i):\s*"merged"|"[a-z_]*merged"\s*:\s*true`)
)

// attemptStates match the latest Attempt's states of M7-Q28 as values of a
// listed Work Item.
var attemptStates = map[string]*regexp.Regexp{
	"active":            regexp.MustCompile(`(?i):\s*"active"`),
	"idle":              regexp.MustCompile(`(?i):\s*"[^"]*\bidle\b`),
	"waiting for input": regexp.MustCompile(`(?i):\s*"[^"]*(waiting[\s_-]+for|awaiting)[\s_-]+(human[\s_-]+)?input`),
	"Human Handoff":     regexp.MustCompile(`(?i):\s*"[^"]*human[\s_-]*hand[\s_-]*off`),
	"completed":         regexp.MustCompile(`(?i):\s*"[^"]*\bcompleted\b`),
	"cancelled":         regexp.MustCompile(`(?i):\s*"[^"]*\bcancell?ed\b`),
}

// s2Expected is what list_work_items must say about one Started Work Item.
type s2Expected struct {
	key, title string
	dependsOn  []string
	issueOpen  bool
	// state names an attemptStates entry; cause, when not "", must also
	// be named; activeStage, when not "", is the active Stage.
	state, cause, activeStage string
	// proposal is the Work Item's Change Proposal, if any, with its state
	// open, merged, or closed.
	proposal      *fakegithub.ProjectedPullRequest
	proposalState string
}

// wantListed checks one listed Work Item of run against want; numbers are the
// Issues of every listed key, so the name of a Work Item other than its own and
// its depends_on must not appear in it.
func wantListed(t *testing.T, run *scenario.Run, listed listedWorkItem, want s2Expected, numbers map[string]int) {
	t.Helper()
	quoted := func(text string) string {
		encoded, _ := json.Marshal(text)
		return string(encoded)
	}
	what := fmt.Sprintf("list_work_items's %s %s", want.key, listed.Object)
	if !strings.Contains(listed.Rest, quoted(want.title)) {
		t.Errorf("%s: want its title %q", what, want.title)
	}
	if !strings.Contains(listed.Rest, `"slice"`) {
		t.Errorf("%s: want its Workflow slice", what)
	}
	for other, number := range numbers {
		named := namesWorkItemOf(run, number).MatchString(listed.Rest)
		switch {
		case other == want.key:
			if !named {
				t.Errorf("%s: want the name of its Work Item", what)
			}
		case slices.Contains(want.dependsOn, other) && !named:
			t.Errorf("%s: want its depends_on %q, naming %s", what, want.dependsOn, other)
		case !slices.Contains(want.dependsOn, other) && named:
			t.Errorf("%s: names %s, want only its depends_on %q", what, other, want.dependsOn)
		}
	}
	if open, closed := openValue.MatchString(listed.Rest), closedValue.MatchString(listed.Rest); want.issueOpen != open || want.issueOpen == closed {
		t.Errorf("%s: says open %t and closed %t, want the Issue open %t", what, open, closed, want.issueOpen)
	}
	for name, pattern := range attemptStates {
		if matched := pattern.MatchString(listed.Rest); matched != (name == want.state) {
			t.Errorf("%s: says %q %t, want the latest Attempt %s", what, name, matched, want.state)
		}
	}
	if want.cause != "" && !regexp.MustCompile(`(?i)\b`+want.cause+`\b`).MatchString(listed.Rest) {
		t.Errorf("%s: want the Human Handoff's cause %s", what, want.cause)
	}
	if want.activeStage != "" && !strings.Contains(listed.Rest, quoted(want.activeStage)) {
		t.Errorf("%s: want the active Stage %s", what, want.activeStage)
	}
	if want.proposal == nil {
		return
	}
	number := regexp.MustCompile(fmt.Sprintf(`#%d\b|/pull/%d\b|"[a-z_]*number"\s*:\s*%d\b`, want.proposal.Number, want.proposal.Number, want.proposal.Number))
	if !number.MatchString(listed.Proposal) {
		t.Errorf("%s: want its Change Proposal #%d", what, want.proposal.Number)
	}
	if !strings.Contains(listed.Proposal, quoted(want.proposal.Head)) && !strings.Contains(listed.Proposal, quoted(want.proposal.HeadSHA)) {
		t.Errorf("%s: want its Change Proposal's head %s (%s)", what, want.proposal.Head, want.proposal.HeadSHA)
	}
	states := map[string]bool{"open": openValue.MatchString(listed.Proposal), "merged": mergedValue.MatchString(listed.Proposal), "closed": closedValue.MatchString(listed.Proposal)}
	switch {
	case !states[want.proposalState]:
		t.Errorf("%s: want its Change Proposal %s", what, want.proposalState)
	case want.proposalState == "open" && states["merged"], want.proposalState == "closed" && states["merged"]:
		t.Errorf("%s: says its Change Proposal merged, want it %s", what, want.proposalState)
	}
}

// list-work-items-shows-state (M7-Q28, Q40; section 3.4): the Dispatcher
// starts one slice per Turn: S1 opens a Change Proposal and completes, and
// a maintainer merges it; S2, which depends on S1, opens a Change Proposal
// and stays idle; S3, which depends on S1 and S2, waits for an answer; S4
// hands off as blocked; S5 opens a Change Proposal and stays idle, and a
// maintainer closes its Issue, which cancels it, and its Pull Request; S6
// is started in the Turn that lists, so its Attempt is active at implement.
// list_work_items returns the six newest first, each with its key, Issue
// number, title, Workflow, depends_on, Issue state, latest Attempt state
// with the active Stage or the Human Handoff's cause, and Change Proposal
// with its number, head, and state, and with no comment, body, or agent
// output.
func TestListWorkItemsShowsState(t *testing.T) {
	t.Parallel()
	const (
		question       = "Should the greeting name the contributing guide?"
		blockedSummary = "The greeting's wording needs a maintainer's decision."
	)
	slices6 := []struct{ key, title, body string }{
		{"S1", "S1: Add the greeting file", "Write the greeting file for newcomers."},
		{"S2", "S2: Link the greeting", "Point the README at the greeting file."},
		{"S3", "S3: Translate the greeting", "Offer the greeting in a second language."},
		{"S4", "S4: Announce the greeting", "Announce the greeting on the project page."},
		{"S5", "S5: Style the greeting", "Give the greeting file a consistent style."},
		{"S6", "S6: Test the greeting", "Check the greeting file in CI."},
	}
	summaries := []string{"Proposed the greeting file.", "Proposed the README link.", "Waiting for the wording answer.", "Proposed the greeting style.", "Wrote the greeting test."}
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, source := m7Run(t, target, s2Files())

		// S1: a Change Proposal that a maintainer merges after the
		// Attempt completed.
		run.Script(dispatcher, createWorkItem(slices6[0].key, "slice", slices6[0].title, slices6[0].body), scriptedagent.Finish("dispatched", dispatchedSum))
		run.Script(baseline.Developer, scriptedagent.OpenChangeProposal("Add the greeting file", "Adds the greeting file."), scriptedagent.Finish("proposed", summaries[0]))
		startMilestone(t, run, maintainer, source)
		first := onlyNewPullRequest(t, run, 0)
		run.MergePullRequest(maintainer, first.Number)
		run.Step()
		settle(run)

		// S2: idle with an open Change Proposal.
		run.Script(baseline.Developer, scriptedagent.OpenChangeProposal("Link the greeting", "Links the greeting."), scriptedagent.Finish("proposed_waiting", summaries[1]))
		dispatchAgain(run, maintainer, source, createDependent(slices6[1].key, slices6[1].title, slices6[1].body, "S1"), scriptedagent.Finish("dispatched", dispatchedSum))
		second := onlyNewPullRequest(t, run, 1)

		// S3: waiting for an answer.
		run.Script(baseline.Developer, scriptedagent.Ask("q1", question), scriptedagent.Finish("needs_input", summaries[2]))
		dispatchAgain(run, maintainer, source, createDependent(slices6[2].key, slices6[2].title, slices6[2].body, "S1", "S2"), scriptedagent.Finish("dispatched", dispatchedSum))

		// S4: Human Handoff as blocked.
		run.Script(baseline.Developer, scriptedagent.Finish("blocked", blockedSummary))
		dispatchAgain(run, maintainer, source, createWorkItem(slices6[3].key, "slice", slices6[3].title, slices6[3].body), scriptedagent.Finish("dispatched", dispatchedSum))

		// S5: idle with a Change Proposal, then cancelled by closing its
		// Issue, and its Pull Request closed.
		run.Script(baseline.Developer, scriptedagent.OpenChangeProposal("Style the greeting", "Styles the greeting."), scriptedagent.Finish("proposed_waiting", summaries[3]))
		dispatchAgain(run, maintainer, source, createWorkItem(slices6[4].key, "slice", slices6[4].title, slices6[4].body), scriptedagent.Finish("dispatched", dispatchedSum))
		fifth := onlyNewPullRequest(t, run, 2)
		fifthIssue := createdNumber(t, run, slices6[4].title)
		run.CloseIssue(maintainer, fifthIssue)
		run.Step()
		settle(run)
		run.ClosePullRequest(maintainer, fifth.Number)
		run.Step()
		settle(run)

		// S6: started in the Turn that lists, so its first Stage has not
		// run yet.
		run.Script(baseline.Developer, scriptedagent.Finish("implemented", summaries[4]))
		dispatchAgain(run, maintainer, source,
			createWorkItem(slices6[5].key, "slice", slices6[5].title, slices6[5].body),
			listWorkItems(),
			scriptedagent.Finish("dispatched", dispatchedSum))

		lists := wantToolAnswers(t, run, dispatcher, toolListWorkItems, nil)
		text := lists[0].Text
		keys := []string{"S1", "S2", "S3", "S4", "S5", "S6"}
		listed := listedWorkItems(t, text, keys)
		var order []string
		for _, item := range listed {
			order = append(order, item.Key)
		}
		if want := []string{"S6", "S5", "S4", "S3", "S2", "S1"}; !slices.Equal(order, want) {
			t.Fatalf("list_work_items lists %q, want %q, newest first:\n%s", order, want, text)
		}

		merged, closed := pullRequestNumbered(t, run, first.Number), pullRequestNumbered(t, run, fifth.Number)
		if !merged.Merged || closed.Merged || closed.State != "closed" {
			t.Fatalf("Pull Requests #%d %+v and #%d %+v, want the first merged and the second closed unmerged", merged.Number, merged, closed.Number, closed)
		}
		open := pullRequestNumbered(t, run, second.Number)
		expected := map[string]s2Expected{
			"S1": {state: "completed", proposal: &merged, proposalState: "merged"},
			"S2": {dependsOn: []string{"S1"}, state: "idle", proposal: &open, proposalState: "open"},
			"S3": {dependsOn: []string{"S1", "S2"}, state: "waiting for input"},
			"S4": {state: "Human Handoff", cause: "BLOCKED"},
			"S5": {state: "cancelled", proposal: &closed, proposalState: "closed"},
			"S6": {state: "active", activeStage: "implement"},
		}
		numbers := map[string]int{}
		for _, slice := range slices6 {
			numbers[slice.key] = createdNumber(t, run, slice.title)
		}
		for _, item := range listed {
			want := expected[item.Key]
			slice := slices6[slices.IndexFunc(slices6, func(candidate struct{ key, title, body string }) bool { return candidate.key == item.Key })]
			want.key, want.title = slice.key, slice.title
			want.issueOpen = issueStateOf(run, numbers[item.Key]) == "open"
			wantListed(t, run, item, want, numbers)
		}
		if issueStateOf(run, fifthIssue) != "closed" {
			t.Errorf("the Issue of S5 is %s, want it closed", issueStateOf(run, fifthIssue))
		}

		forbidden := []string{question, blockedSummary, handoffComment}
		forbidden = append(forbidden, summaries...)
		for _, slice := range slices6 {
			forbidden = append(forbidden, slice.body)
		}
		for _, text := range forbidden {
			if strings.Contains(lists[0].Text, text) {
				t.Errorf("list_work_items answered with %q, want no comment, body, or agent output:\n%s", text, lists[0].Text)
			}
		}
	})
}

// s2Closing is the setup of closing-source-lists-open-started-items: the
// Dispatcher starts S1, S2, and S3, each of which asks a question and waits
// for the answer, and a maintainer closes the Issue of S2. It returns the
// Issue numbers of S1, S2, and S3.
func s2Closing(t *testing.T, run *scenario.Run, maintainer fakegithub.User, source int, keys ...string) []int {
	t.Helper()
	intents := []scriptedagent.Intent{}
	for _, key := range keys {
		intents = append(intents, createWorkItem(key, "slice", key+": A slice", "Implement "+key+"."))
		run.Script(baseline.Developer, scriptedagent.Ask("q1", baseline.Question), scriptedagent.Finish("needs_input", "Waiting for the answer."))
	}
	run.Script(dispatcher, append(intents, scriptedagent.Finish("dispatched", dispatchedSum))...)
	startMilestone(t, run, maintainer, source)
	var numbers []int
	for _, key := range keys {
		numbers = append(numbers, createdNumber(t, run, key+": A slice"))
	}
	return numbers
}

// stayOpen matches a comment's words that the Started Work Items stay open.
var stayOpen = regexp.MustCompile(`(?i)\b(stay|stays|remain|remains)\b[^.\n]*\bopen\b`)

// commentsSince are the Omnigrex comments on the Issue number after the
// first before, published.
func commentsSince(t *testing.T, run *scenario.Run, number, before int) []string {
	t.Helper()
	var bodies []string
	for _, body := range omnigrexCommentsOn(t, run, number)[before:] {
		bodies = append(bodies, published(body))
	}
	return bodies
}

// wantOpenUntouched checks that the Issue number is open and that no
// Omnigrex App changed its state.
func wantOpenUntouched(t *testing.T, run *scenario.Run, number int) {
	t.Helper()
	if state := issueStateOf(run, number); state != "open" {
		t.Errorf("the Started Work Item #%d is %s, want it open: closing the source does not cascade", number, state)
	}
	for _, mutation := range run.GitHub().Mutations() {
		if omnigrexApp.MatchString(mutation.Actor) && mutation.Path == fmt.Sprintf("%s/%d", issuesPath, number) && mutation.Details["state"] != "" {
			t.Errorf("Omnigrex changed the state of the Started Work Item #%d: %+v", number, mutation)
		}
	}
}

// answerRound is the /omnigrex answer command of the question round that
// Omnigrex published on the Issue number.
func answerRound(t *testing.T, run *scenario.Run, number int) string {
	t.Helper()
	round := regexp.MustCompile(`/omnigrex answer (R\d+)`)
	for _, body := range omnigrexCommentsOn(t, run, number) {
		if match := round.FindStringSubmatch(body); match != nil {
			return "/omnigrex answer " + match[1] + "\nUse English."
		}
	}
	t.Fatalf("Omnigrex published no question round on #%d", number)
	return ""
}

// closing-source-lists-open-started-items (M7-Q17, Q72; section 3.2): a
// maintainer closes the Source Issue while the Dispatcher's Attempt is
// idle, completed, in Human Handoff, or running a Turn. Omnigrex comments
// on the Source Issue with the open Started Work Items, S1 and S3, says
// they stay open, and leaves out S2, whose Issue a maintainer closed. It
// closes neither, and they continue: an answer on S1 resumes its Stage.
// With no open Started Work Item, no such comment is posted. The milestone
// Definition configures no comment at all, so the comment is built in.
func TestClosingSourceListsOpenStartedItems(t *testing.T) {
	t.Parallel()
	for name, closeSource := range map[string]func(run *scenario.Run, maintainer fakegithub.User, source int){
		"an idle Attempt": func(run *scenario.Run, maintainer fakegithub.User, source int) {
			run.CloseIssue(maintainer, source)
		},
		"a completed Attempt": func(run *scenario.Run, maintainer fakegithub.User, source int) {
			dispatchAgain(run, maintainer, source, scriptedagent.Finish("finished", finishedSum))
			run.CloseIssue(maintainer, source)
		},
		"an Attempt in Human Handoff": func(run *scenario.Run, maintainer fakegithub.User, source int) {
			dispatchAgain(run, maintainer, source, scriptedagent.Finish("blocked", "The plan needs the maintainer."))
			run.CloseIssue(maintainer, source)
		},
		"an Attempt running a Turn": func(run *scenario.Run, maintainer fakegithub.User, source int) {
			dispatchAgain(run, maintainer, source,
				meanwhile(run, func() { run.CloseIssue(maintainer, source) }),
				scriptedagent.Finish("dispatched", dispatchedSum))
		},
	} {
		t.Run(name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				run, maintainer, source := m7Run(t, target, s2Files())
				numbers := s2Closing(t, run, maintainer, source, "S1", "S2", "S3")
				run.CloseIssue(maintainer, numbers[1])
				run.Step()
				settle(run)
				before := len(omnigrexCommentsOn(t, run, source))

				closeSource(run, maintainer, source)
				run.Step()
				settle(run)

				if state := issueStateOf(run, source); state != "closed" {
					t.Fatalf("the Source Issue is %s, want it closed", state)
				}
				comments := commentsSince(t, run, source, before)
				found := slices.IndexFunc(comments, func(body string) bool {
					return namesWorkItemOf(run, numbers[0]).MatchString(body) && namesWorkItemOf(run, numbers[2]).MatchString(body) && stayOpen.MatchString(body)
				})
				if found < 0 {
					t.Errorf("Omnigrex comments on the Source Issue since it closed = %q, want one that names the Work Items of #%d and #%d and says they stay open", comments, numbers[0], numbers[2])
				} else if namesWorkItemOf(run, numbers[1]).MatchString(comments[found]) {
					t.Errorf("the comment %q names the Work Item of #%d, which is closed, want only the open Started Work Items", comments[found], numbers[1])
				}
				wantOpenUntouched(t, run, numbers[0])
				wantOpenUntouched(t, run, numbers[2])

				// The Started Work Items continue: an answer on S1 resumes it.
				implement := fmt.Sprintf("implement DEVELOPER #%d", numbers[0])
				resumed := len(slices.DeleteFunc(issueAdmissions(run), func(line string) bool { return line != implement }))
				run.Script(baseline.Developer, scriptedagent.AssessInput("The maintainer chose English."), scriptedagent.Finish("implemented", "Implemented S1 in English."))
				run.Comment(maintainer, numbers[0], answerRound(t, run, numbers[0]))
				run.Step()
				settle(run)
				if after := len(slices.DeleteFunc(issueAdmissions(run), func(line string) bool { return line != implement })); after != resumed+1 {
					t.Errorf("admissions of S1's implement after the answer = %d, want %d: S1 continues after its source closed", after, resumed+1)
				}
			})
		})
	}
	t.Run("no open Started Work Item", func(t *testing.T) {
		onTargets(t, func(t *testing.T, target newTarget) {
			run, maintainer, source := m7Run(t, target, s2Files())
			numbers := s2Closing(t, run, maintainer, source, "S1")
			run.CloseIssue(maintainer, numbers[0])
			run.Step()
			settle(run)
			before := len(omnigrexCommentsOn(t, run, source))
			run.CloseIssue(maintainer, source)
			run.Step()
			settle(run)
			for _, body := range commentsSince(t, run, source, before) {
				if stayOpen.MatchString(body) || namesWorkItemOf(run, numbers[0]).MatchString(body) {
					t.Errorf("Omnigrex commented %q on the closed Source Issue, want no comment about Started Work Items when none is open", body)
				}
			}
		})
	})
}

// depends-on-unknown-key-refused (M7-Q40; section 3.2): create_work_item
// refuses, with a reason that names the key and before it creates
// anything, a depends_on that names a key the source never used, a key the
// call itself introduces, and a key that another Source Work Item created.
// A depends_on that names a key the same source already created starts the
// Work Item.
func TestDependsOnUnknownKeyRefused(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, source := m7Run(t, target, s2Files())
		run.Script(dispatcher,
			createWorkItem("S1", "slice", "S1: Add the greeting file", "Write the greeting file."),
			createDependent("S2", "S2: Link the greeting", "Link the greeting.", "S9"),
			createDependent("S3", "S3: Translate the greeting", "Translate the greeting.", "S1", "S8"),
			createDependent("S4", "S4: Style the greeting", "Style the greeting.", "S4"),
			createDependent("S5", "S5: Test the greeting", "Test the greeting.", "S1"),
			scriptedagent.Finish("dispatched", dispatchedSum))
		run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented S1."))
		run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented S5."))
		startMilestone(t, run, maintainer, source)

		other := run.OpenIssue(maintainer, "Ship the second milestone", "Deliver the second milestone.")
		run.Script(dispatcher,
			createDependent("T1", "T1: Reuse the greeting", "Reuse the greeting.", "S1"),
			scriptedagent.Finish("dispatched", dispatchedSum))
		run.AddLabel(maintainer, other, milestoneLabel)
		run.Step()
		settle(run)

		names := func(key string) *regexp.Regexp { return regexp.MustCompile(`\b` + key + `\b`) }
		wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, nil, names("S9"), names("S8"), names("S4"), nil, names("S1"))
		created, _ := createdIssues(t, run)
		if len(created) != 2 || created[0].Title != "S1: Add the greeting file" || created[1].Title != "S5: Test the greeting" {
			t.Fatalf("Issues the Developer App created = %s, want S1 and S5 only", describedIssues(created))
		}
		if creations := issueCreations(run); len(creations) != 2 {
			t.Errorf("the Developer App's Issue creations = %+v, want two", creations)
		}
		wantIssueAdmissions(t, run,
			fmt.Sprintf("dispatch DISPATCHER #%d", source),
			fmt.Sprintf("implement DEVELOPER #%d", created[0].Number),
			fmt.Sprintf("implement DEVELOPER #%d", created[1].Number),
			fmt.Sprintf("dispatch DISPATCHER #%d", other))
	})
}

// dependsOnLine matches the "Depends on #N" line of a Started Work Item's
// Issue body.
func dependsOnLine(number int) *regexp.Regexp {
	return regexp.MustCompile(fmt.Sprintf(`(?m)^\W*Depends on #%d\b`, number))
}

// anyDependsOnLine matches any "Depends on" line.
var anyDependsOnLine = regexp.MustCompile(`(?m)^\W*Depends on\b`)

// depends-on-shown-in-issue (M7-Q40, Q64; section 3.2): S2 depends on S1,
// and S3 on S1 and S2. Each new Issue's body carries a "Depends on #N" line
// per dependency, with its "Started from #1" line, and S1's none.
// depends_on counts as content: S2 again with the same depends_on returns
// it, and with another depends_on, or none, is refused with a reason that
// names the key. depends_on is not mirrored on GitHub: no Issue
// dependency is created.
func TestDependsOnShownInIssue(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, source := m7Run(t, target, s2Files())
		const (
			s1Title, s2Title, s3Title = "S1: Add the greeting file", "S2: Link the greeting", "S3: Translate the greeting"
			s2Body                    = "Link the greeting."
		)
		run.Script(dispatcher,
			createWorkItem("S1", "slice", s1Title, "Write the greeting file."),
			createDependent("S2", s2Title, s2Body, "S1"),
			createDependent("S3", s3Title, "Translate the greeting.", "S1", "S2"),
			createDependent("S2", s2Title, s2Body, "S1"),
			createDependent("S2", s2Title, s2Body, "S3"),
			createWorkItem("S2", "slice", s2Title, s2Body),
			scriptedagent.Finish("dispatched", dispatchedSum))
		for range 3 {
			run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
		}
		startMilestone(t, run, maintainer, source)

		namesKey := regexp.MustCompile(`\bS2\b`)
		calls := wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, nil, nil, nil, nil, namesKey, namesKey)
		first, second, third := createdNumber(t, run, s1Title), createdNumber(t, run, s2Title), createdNumber(t, run, s3Title)
		if calls[3].Status == scriptedagent.Succeeded && !namesWorkItemOf(run, second).MatchString(calls[3].Text) {
			t.Errorf("create_work_item for S2 again answered %q, want the Started Work Item of #%d", calls[3].Text, second)
		}
		if creations := issueCreations(run); len(creations) != 3 {
			t.Errorf("the Developer App's Issue creations = %+v, want three", creations)
		}

		if body := createdBody(t, run, first); anyDependsOnLine.MatchString(body) {
			t.Errorf("the body of S1, which depends on nothing, has a \"Depends on\" line:\n%s", body)
		}
		for number, dependencies := range map[int][]int{second: {first}, third: {first, second}} {
			body := createdBody(t, run, number)
			if !startedFrom.MatchString(body) {
				t.Errorf("the body of #%d has no line \"Started from #1\":\n%s", number, body)
			}
			for _, dependency := range dependencies {
				if !dependsOnLine(dependency).MatchString(body) {
					t.Errorf("the body of #%d has no line \"Depends on #%d\":\n%s", number, dependency, body)
				}
			}
			if lines := len(anyDependsOnLine.FindAllString(body, -1)); lines != len(dependencies) {
				t.Errorf("the body of #%d has %d \"Depends on\" lines, want %d:\n%s", number, lines, len(dependencies), body)
			}
		}
		for _, request := range run.GitHub().Requests() {
			if strings.Contains(request.Path, "/dependencies") {
				t.Errorf("Omnigrex called %s %s, want depends_on not mirrored on GitHub (M7-Q64)", request.Method, request.Path)
			}
		}
	})
}

// capturing is target, whose Intake is also stored in into.
func capturing(target newTarget, into **configurabletarget.Intake) newTarget {
	return func(t testing.TB, observed *configurabletarget.Intake) scenario.TargetFactory {
		*into = observed
		return target(t, observed)
	}
}

// subIssueLogged reports whether the coordinator logged a warning or an
// error about a sub-issue.
func subIssueLogged(intake *configurabletarget.Intake) bool {
	mentions := regexp.MustCompile(`(?i)sub[\s_-]?issue`)
	for _, record := range intake.CoordinatorLogs() {
		if record.Level < 0 {
			continue
		}
		text := record.Message
		for _, value := range record.Attrs {
			text += "\n" + value
		}
		if mentions.MatchString(text) {
			return true
		}
	}
	return false
}

// sub-issue-failure-does-not-hand-off (M7-Q64; section 3.2): create_work_item
// adds the new Issue as a sub-issue of the Source Issue. When GitHub fails
// every sub-issue addition, as a transient error or as a refusal, the call
// still succeeds, the Work Item is started and its first Stage runs, the
// Dispatcher's outcome is accepted, and nothing hands off. Mirroring tries the
// addition again until it gives it up, which it logs, and the Issue stays
// linked (UI-Q41).
func TestSubIssueFailureDoesNotHandOff(t *testing.T) {
	t.Parallel()
	t.Run("the Started Work Item is a sub-issue", func(t *testing.T) {
		onTargets(t, func(t *testing.T, target newTarget) {
			run, maintainer, source := m7Run(t, target, s2Files())
			run.Script(dispatcher, createSlice(), scriptedagent.Finish("dispatched", dispatchedSum))
			run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
			startMilestone(t, run, maintainer, source)
			created := wantOneIssueCreatedAndLinked(t, run)
			if subIssues := run.GitHub().SubIssues(source); !slices.Equal(subIssues, []int{created.Number}) {
				t.Errorf("the sub-issues of the Source Issue #%d = %v, want the Started Work Item #%d", source, subIssues, created.Number)
			}
		})
	})
	for name, status := range map[string]int{
		"a transient failure": http.StatusBadGateway,
		"a refusal":           http.StatusForbidden,
	} {
		t.Run(name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				var intake *configurabletarget.Intake
				run, maintainer, source := m7Run(t, capturing(target, &intake), s2Files())
				var hits func() int
				arm := scriptedagent.Hook(func(context.Context) error {
					hits = run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPost, Path: fmt.Sprintf("%s/%d/sub_issues", issuesPath, source), Status: status, Times: -1})
					return nil
				})
				run.Script(dispatcher, arm, createSlice(), scriptedagent.Finish("dispatched", dispatchedSum))
				run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
				startMilestone(t, run, maintainer, source)
				if hits == nil {
					t.Fatal("the Dispatcher's Turn did not run")
				}
				if hits() == 0 {
					t.Errorf("no sub-issue addition reached GitHub, want create_work_item to add the Started Work Item as a sub-issue")
				}

				for range 30 {
					run.AdvanceClock(10 * time.Minute)
					run.Step()
				}

				created := onlyCreatedIssue(t, run)
				calls := wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, nil)
				if calls[0].Status == scriptedagent.Succeeded && !namesWorkItemOf(run, created.Number).MatchString(calls[0].Text) {
					t.Errorf("create_work_item answered %q, want the Started Work Item of #%d", calls[0].Text, created.Number)
				}
				wantDeclarations(t, run, dispatcher)
				wantIssueAdmissions(t, run, fmt.Sprintf("dispatch DISPATCHER #%d", source), fmt.Sprintf("implement DEVELOPER #%d", created.Number))
				for _, number := range []int{source, created.Number} {
					for _, body := range omnigrexCommentsOn(t, run, number) {
						if strings.Contains(body, handoffComment) {
							t.Errorf("Omnigrex commented %q on #%d, want no Human Handoff for a failed sub-issue", body, number)
						}
					}
				}
				if subIssues := run.GitHub().SubIssues(source); len(subIssues) != 0 {
					t.Errorf("the sub-issues of the Source Issue = %v, want none after the failures", subIssues)
				}
				if !subIssueLogged(intake) {
					t.Errorf("the coordinator logged no warning about the failed sub-issue, want the failure logged")
				}
			})
		})
	}
}
