package configurabletarget_test

// M8 slice S10 "Templates, guides, and qualification" (M8 plan sections 2.4 to
// 2.9 and 4.1; design record UI-Q24, Q47 as amended by Q49, and what the shipped
// Workflows rely on: UI-Q9 to Q11, Q14, Q25, Q28 to Q33, Q37, Q38, Q50 to Q52;
// decisions 0106 to 0110). The scenarios run every Workflow and Agent Profile of
// this repository as it is shipped, read from .omnigrex and never from a copy,
// on every target (memory, and postgres in the integration tier). They are
// written from the plan and the record.
//
// The core was built by S1 to S9, so what the scenarios assert of its behaviour
// is a guard of the qualification of M8, and was green when they were written.
// What was red is what the agents are told: the shipped instructions, outcome
// descriptions, and Profiles speak of the Issue and of a native review, which a
// Work Item need not have. Each scenario says which of its assertions is which.
//
// The reading of the record that they take:
//
//   - What an agent is told names the Work Item, its description, and its
//     conversation, and is right with and without a Linked Issue.
//   - The label indicators and the github_comment actions of the shipped files
//     stay, and are skipped without a Linked Issue (UI-Q14). So whatever an agent
//     or a person needs to go on stands elsewhere too: in the texts of the Work
//     Item, in its conversation, or in the actions that Omnigrex offers.
//
// internal/coordinator/definition/m8_s10_texts_test.go reads the same texts in
// the files, also those of Stages that no scenario reaches.

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// plannedFlow is the shipped Workflow that plans and implements on one Work
// Item. The other shipped Workflows are milestoneFlow, sliceFlow, planningFlow,
// and developmentFlow.
const plannedFlow = "planned-development"

// shippedFiles are all Workflows and Agent Profiles of this repository.
func shippedFiles(t *testing.T) map[string]string {
	t.Helper()
	root, files := filepath.Join("..", "..", ".."), map[string]string{}
	for _, pattern := range []string{".omnigrex/workflows/*.yaml", ".omnigrex/team/*.md"} {
		paths, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(pattern)))
		if err != nil || len(paths) == 0 {
			t.Fatalf("the files %s of this repository = %q (%v), want some", pattern, paths, err)
		}
		for _, path := range paths {
			name, err := filepath.Rel(root, path)
			if err != nil {
				t.Fatal(err)
			}
			files[filepath.ToSlash(name)] = readTemplate(t, filepath.ToSlash(name))
		}
	}
	return files
}

// shippedRun is a Run of the shipped files. Its milestone side is the helpers of
// the M7 scenarios that need no Issue.
type shippedRun struct {
	*settingRun
	milestone *s9Run
}

// shippedScenario runs play as the scenario name on every target.
func shippedScenario(t *testing.T, name string, play func(t *testing.T, run *shippedRun)) {
	t.Helper()
	files := shippedFiles(t)
	settingScenario(t, name, files, func(t *testing.T, run *settingRun) {
		milestone := &s9Run{Run: run.Run, t: t}
		for path, parsed := range map[string]*definition.Definition{milestoneTemplate: &milestone.milestoneDefinition, sliceTemplate: &milestone.sliceDefinition} {
			var err error
			if *parsed, err = definition.Parse(path, []byte(files[path])); err != nil {
				t.Fatal(err)
			}
		}
		play(t, &shippedRun{settingRun: run, milestone: milestone})
	})
}

// requested is one Turn as its agent was asked for it.
type requested struct {
	scriptedagent.Turn
	// stage, workflow, and workItem are what the prompt says the Turn is for.
	stage, workflow, workItem string
}

var requestedFor = regexp.MustCompile(`^Work on Stage (\S+) of Workflow (\S+) for Work Item (W-\d+) `)

// requests are the Turns on the Work Item reference, in their order.
func (run *shippedRun) requests(reference string) []requested {
	run.t.Helper()
	var turns []requested
	for _, turn := range run.AgentTurns() {
		match := requestedFor.FindStringSubmatch(turn.Prompt)
		if match == nil {
			run.t.Fatalf("a prompt of %s does not say its Stage, Workflow, and Work Item:\n%s", turn.Profile, turn.Prompt)
		}
		if match[3] == reference {
			turns = append(turns, requested{Turn: turn, stage: match[1], workflow: match[2], workItem: match[3]})
		}
	}
	return turns
}

// wantRequests stops the test unless the Turns on the Work Item reference were
// of workflow and in order those of want, each as "<Stage> <Profile>", and
// returns them.
func (run *shippedRun) wantRequests(reference, workflow string, want ...string) []requested {
	run.t.Helper()
	turns := run.requests(reference)
	var got []string
	for _, turn := range turns {
		if turn.workflow != workflow {
			run.t.Errorf("the Turn %s on %s is of the Workflow %s, want %s", turn.stage, reference, turn.workflow, workflow)
		}
		got = append(got, turn.stage+" "+turn.Profile)
	}
	if !slices.Equal(got, want) {
		run.t.Fatalf("Turns on %s:\n  %s\nwant:\n  %s", reference, strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	return turns
}

// aboutIssues matches what is wrong to tell an agent whose Work Item may have no
// Linked Issue.
var aboutIssues = regexp.MustCompile(`(?i:\bsub-issues?\b|\bnative reviews?\b)|\bIssues?\b`)

// wantNeutral checks what every agent was told of the repository's own
// configuration, which is the instructions of its Stage and its Profile, and the
// outcomes that its prompt offers. While GitHub has no Issue at all, it checks
// the whole prompt; otherwise that rightly quotes what was said about the Issue.
// The built-in guidance is TestBuiltInGuidanceSpeaksOfTheWorkItem of
// internal/agentinstructions.
func (run *shippedRun) wantNeutral() {
	run.t.Helper()
	const offered = "\nWhen the Stage is done, call complete_stage"
	linked := len(run.GitHub().Projection().Issues) != 0
	found := map[string][]string{}
	var sentences []string
	for _, turn := range run.AgentTurns() {
		_, own, composed := strings.Cut(turn.Instructions, "\n## Current Stage: ")
		if !composed {
			run.t.Fatalf("the instructions of %s have no section of the Stage:\n%s", turn.Profile, turn.Instructions)
		}
		stage, prompt := requestedFor.FindStringSubmatch(turn.Prompt), turn.Prompt
		if _, outcomes, found := strings.Cut(prompt, offered); !found {
			run.t.Fatalf("the prompt of %s offers no outcomes:\n%s", turn.Profile, prompt)
		} else if linked {
			prompt = outcomes
		}
		for line := range strings.Lines(own + "\n" + prompt) {
			for _, sentence := range strings.SplitAfter(line, ". ") {
				if sentence = strings.TrimSpace(sentence); !aboutIssues.MatchString(sentence) {
					continue
				}
				if found[sentence] == nil {
					sentences = append(sentences, sentence)
				}
				if told := stage[2] + " " + stage[1]; !slices.Contains(found[sentence], told) {
					found[sentence] = append(found[sentence], told)
				}
			}
		}
	}
	for _, sentence := range sentences {
		run.t.Errorf("%q are told of an Issue or a native review, want the Work Item, its description, its conversation, or a Review (UI-Q8, Q24, Q25):\n%s", found[sentence], sentence)
	}
}

// wantTold checks that what turn was asked holds every one of texts, as a prompt
// reports what somebody wrote.
func wantTold(t *testing.T, turn requested, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if quoted := strings.Trim(reported(text), `"`); !strings.Contains(turn.Prompt, quoted) {
			t.Errorf("the prompt of %s on %s lacks %q:\n%s", turn.stage, turn.workItem, quoted, turn.Prompt)
		}
	}
}

// wantAnswered checks that turn is told the answer A1 to R1 with every one of
// texts. The question itself, which shows every option, does not count.
func wantAnswered(t *testing.T, turn requested, texts ...string) {
	t.Helper()
	for line := range strings.Lines(turn.Prompt) {
		if strings.Contains(line, " gave the answer A1 to R1: ") {
			if missing := holds(texts...)(line); missing != "" {
				t.Errorf("the answer in the prompt of %s on %s %s:\n%s", turn.stage, turn.workItem, missing, line)
			}
			return
		}
	}
	t.Errorf("the prompt of %s on %s holds no answer A1 to R1:\n%s", turn.stage, turn.workItem, turn.Prompt)
}

// wantSlicesListed checks that answer, of list_work_items, lists exactly want in this
// order, each as "<key> <Work Item> <what it depends on>", and names no Issue.
func wantSlicesListed(t *testing.T, answer string, want ...string) {
	t.Helper()
	var list struct {
		WorkItems []listedItem `json:"work_items"`
	}
	if err := json.Unmarshal([]byte(answer), &list); err != nil {
		t.Fatalf("list_work_items = %s: %v", answer, err)
	}
	var got []string
	for _, item := range list.WorkItems {
		var dependsOn []string
		if err := json.Unmarshal(item.DependsOn, &dependsOn); err != nil {
			t.Fatalf("the depends_on of %s in list_work_items = %s: %v", item.Key, item.DependsOn, err)
		}
		got = append(got, fmt.Sprintf("%s %s %q", item.Key, item.WorkItem, dependsOn))
	}
	if !slices.Equal(got, want) || anIssue.MatchString(answer) {
		t.Errorf("list_work_items lists %q, want %q, and no Issue (M8 plan section 2.7):\n%s", got, want, answer)
	}
}

// wantPlansOf checks that answer, of get_plan, holds the plan of the slice
// reference as its own and pins that of W-1 alone, and names no Issue.
func wantPlansOf(t *testing.T, answer, reference string) {
	t.Helper()
	type plan struct {
		Level    int    `json:"level"`
		WorkItem string `json:"work_item"`
		Text     string `json:"text"`
	}
	var plans struct {
		Current plan   `json:"current_plan"`
		Pinned  []plan `json:"pinned_plans"`
	}
	if err := json.Unmarshal([]byte(answer), &plans); err != nil {
		t.Fatalf("get_plan = %s: %v", answer, err)
	}
	if plans.Current != (plan{WorkItem: reference, Text: s9SlicePlan}) || !slices.Equal(plans.Pinned, []plan{{Level: 1, WorkItem: "W-1"}}) || anIssue.MatchString(answer) {
		t.Errorf("get_plan = %s, want the plan of %s, the pinned plan of W-1 at level 1, and no Issue (M8 plan section 2.7)", answer, reference)
	}
}

// wantDescriptionIsTheRequirement checks that the Stage of turn tells its agent
// in one sentence to take the description as the requirement. The built-in guidance makes a text
// that an agent wrote a requirement only when the Stage says so.
func wantDescriptionIsTheRequirement(t *testing.T, turn requested) {
	t.Helper()
	_, own, _ := strings.Cut(turn.Instructions, "\n## Current Stage: ")
	stage, _, _ := strings.Cut(own, "\n## ")
	if !slices.ContainsFunc(strings.SplitAfter(strings.Join(strings.Fields(stage), " "), ". "), func(sentence string) bool {
		return strings.Contains(sentence, "requirement") && strings.Contains(sentence, "description")
	}) {
		t.Errorf("the instructions of %s on %s do not name the description as the requirement:\n%s", turn.stage, turn.workItem, stage)
	}
}

// runs runs the declared action name on the Work Item reference as Ann, with
// text. It stops the test unless the query offers it, with a description that
// says what it does, and the core accepts it.
func (run *shippedRun) runs(reference, name, text string) {
	run.t.Helper()
	actions, err := run.core.Available(run.t.Context(), reference)
	run.must(err)
	index := slices.IndexFunc(actions, func(action configurabletarget.AvailableAction) bool {
		return action.Kind == configurabletarget.ActionDeclared && action.Name == name
	})
	if index < 0 || !actions[index].Admissible || actions[index].Description == "" {
		run.t.Fatalf("the actions of %s = %+v, want %s admissible, with its description (UI-Q11)", reference, actions, name)
	}
	result, err := run.core.Act(run.t.Context(), reference, configurabletarget.HumanAction{
		Kind: configurabletarget.ActionDeclared, Name: name, By: ann, Key: actions[index].Key, Text: text,
	})
	if run.must(err); !result.Accepted {
		run.t.Fatalf("%s on %s = %+v, want it accepted", name, reference, result)
	}
	run.settled()
}

// answers answers the round R1 of the Work Item reference as Ann in Omnigrex.
func (run *shippedRun) answers(reference string, answer configurabletarget.RoundAnswer) {
	run.t.Helper()
	answer.Round, answer.By, answer.Key = "R1", ann, "answer-"+reference
	result, err := configurabletarget.AnswerRound(run.t.Context(), run.reviewed.observed, reference, answer)
	if run.must(err); !result.Accepted {
		run.t.Fatalf("the answer to R1 of %s = %+v, want it accepted", reference, result)
	}
	run.settled()
}

// wantWaits stops the test unless the Work Item reference waits for an answer.
func (run *shippedRun) wantWaits(reference string) {
	run.t.Helper()
	item := run.itemOf(reference)
	if len(item.Waits) != 1 || !item.Waits[0].Open() {
		run.t.Fatalf("the waits of %s = %+v, want it to wait for one answer; Attempts %s", reference, item.Waits, described(item.Attempts))
	}
}

// wantIdle stops the test unless W-1 has one active Attempt with nothing that
// runs, is queued, or waits.
func (run *shippedRun) wantIdle() {
	run.t.Helper()
	item := run.item(1)
	idle := len(item.Attempts) == 1 && item.Attempts[0].State == repository.AttemptActive &&
		!slices.ContainsFunc(item.Waits, func(wait repository.Wait) bool { return wait.Open() }) &&
		!slices.ContainsFunc(item.Attempts[0].Activations, func(activation repository.Activation) bool {
			return activation.Outcome == "" && activation.Dropped == ""
		})
	if !idle {
		run.t.Fatalf("W-1 has the Attempts %s and the waits %+v, want one idle Attempt", described(item.Attempts), item.Waits)
	}
}

// outputs are the Stage outputs of the agent of profile that the conversation of
// W-1 shows. An entry names the activation that holds its text (UI-Q7).
func (run *shippedRun) outputs(profile string) []string {
	run.t.Helper()
	texts := map[string]string{}
	for _, attempt := range run.item(1).Attempts {
		for _, activation := range attempt.Activations {
			texts[activation.ID] = activation.OutcomeOutput
		}
	}
	var outputs []string
	for _, entry := range run.conversation() {
		if entry.Kind == configurabletarget.EntryStageOutput && entry.Author.Name == profile {
			outputs = append(outputs, texts[entry.Activation])
		}
	}
	return outputs
}

// wantGitHubWithoutIssues checks that nothing on GitHub is an Issue, and that
// Omnigrex never asked for one, for a label, or for the comments of anything but
// a pull request.
func (run *shippedRun) wantGitHubWithoutIssues() {
	run.t.Helper()
	projection := run.GitHub().Projection()
	if len(projection.Issues) != 0 {
		run.t.Errorf("Issues on GitHub = %+v, want none (UI-Q31, Q51)", projection.Issues)
	}
	pulls := map[string]bool{}
	for _, pull := range projection.PullRequests {
		pulls[issuePathOf(pull.Number)+"/comments"] = true
		if len(pull.Labels) != 0 {
			run.t.Errorf("labels of the pull request #%d = %q, want none (UI-Q14)", pull.Number, pull.Labels)
		}
	}
	for _, request := range run.GitHub().Requests() {
		if !pulls[request.Path] && (strings.HasPrefix(request.Path, issuesPath) || strings.Contains(request.Path, "/labels")) {
			run.t.Errorf("Omnigrex called %s %s, want no call about an Issue, a label, or an Issue comment (UI-Q14, Q31)", request.Method, request.Path)
		}
	}
}

// wantNothingLeft checks that no action of the Work Item reference waits or
// failed: one that is skipped is over (UI-Q14).
func (run *shippedRun) wantNothingLeft(reference string) {
	run.t.Helper()
	for _, effect := range run.itemOf(reference).Effects {
		if effect.State == repository.EffectPending || effect.State == repository.EffectFailed {
			run.t.Errorf("the action %s %q of %s is %s, want it over (UI-Q14)", effect.Kind, effect.Value, reference, effect.State)
		}
	}
}

// changeProposal is the pull request from the branch of the Work Item reference.
// It stops the test when there is none, and checks that the pull request names
// the Work Item and closes exactly the Issues closes (UI-Q32, Q50).
func (run *shippedRun) changeProposal(reference string, closes ...int) fakegithub.ProjectedPullRequest {
	run.t.Helper()
	head := "omnigrex/" + strings.ToLower(reference)
	for _, pull := range run.pullRequestsOf(run.GitHub(), scenario.Repository) {
		if pull.Head.Ref == head {
			wantNamed(run.t, pull, reference, closes...)
		}
	}
	for _, pull := range run.GitHub().Projection().PullRequests {
		if pull.Head == head {
			return pull
		}
	}
	run.t.Fatalf("no pull request comes from %s; Attempts of %s: %s", head, reference, described(run.itemOf(reference).Attempts))
	return fakegithub.ProjectedPullRequest{}
}

// approvedBy checks that the Reviews of the Work Item reference are one approval
// of the merged head by each of profiles, in Omnigrex's own record (UI-Q25).
func (run *shippedRun) approvedBy(reference, head string, profiles ...string) {
	run.t.Helper()
	reviews, err := configurabletarget.Reviews(run.t.Context(), run.repositories(), reference)
	run.must(err)
	var authors []string
	for _, review := range reviews {
		if review.Verdict != configurabletarget.VerdictApproved || review.Commit != head {
			run.t.Errorf("a Review of %s = %+v, want an approval of %s", reference, review, head)
		}
		authors = append(authors, review.Author.Name)
	}
	if !slices.Equal(authors, profiles) {
		run.t.Errorf("the Reviews of %s are by %q, want %q", reference, authors, profiles)
	}
}

// publishedFile is the file path on the default branch.
func (run *shippedRun) publishedFile(path string) string {
	run.t.Helper()
	client, token := developerClient(run.t, run.Run)
	content, err := client.FetchRepositoryFile(run.t.Context(), token, scenario.Owner, scenario.Repository, path, run.GitHub().DefaultBranchHead())
	run.must(err)
	return string(content)
}

// updates is the Dispatcher's Turn that reads the plan and its slices, performs
// creates, and declares dispatched with update, its status for the people.
func updates(update string, creates ...scriptedagent.Intent) []scriptedagent.Intent {
	intents := append([]scriptedagent.Intent{getPlan(nil), listWorkItems()}, creates...)
	return append(intents, scriptedagent.FinishWithOutput("dispatched", dispatchedSum, update))
}

// slicePlanning is the Planner's Turn that ends with the slice's plan.
func slicePlanning() []scriptedagent.Intent {
	return []scriptedagent.Intent{getPlan(map[string]any{"level": 1}), planned(s9SlicePlan)}
}

// builds scripts what follows the plan of a slice up to its merge: the ATDD
// commit, the implementation, whose CI passes, and both Reviews. The integrity
// Reviewer reads the conversation, where the ATDD commit is.
func (run *shippedRun) builds(during ...scriptedagent.Intent) {
	run.Script(atddProfile,
		scriptedagent.OpenChangeProposal("Acceptance tests of the slice", "Adds the failing acceptance tests of the slice."),
		scriptedagent.FinishWithOutput("published", "Committed the failing acceptance tests.", s9ATDDOutput))
	run.Script(baseline.Developer, append(during, getPlan(nil), scriptedagent.PublishChanges("Implement the slice."), run.milestone.passCI(),
		scriptedagent.Finish("published", "Implemented the slice."))...)
	run.Script(integrityReviewer, scriptedagent.Read(listConversation, nil), scriptedagent.Finish("approved", "The tests are those of the ATDD commit."))
	run.Script(correctnessReviewer, scriptedagent.Finish("approved", "The slice matches the approved record."))
}

// The Turns of a slice after its plan.
var sliceTurns = []string{"atdd " + atddProfile, "development " + baseline.Developer, "integrity_review " + integrityReviewer, "correctness_review " + correctnessReviewer}

// milestoneRound is what the Planner of the milestone asks. No text holds another.
var milestoneRound = []askedQuestion{
	{ID: "language", Body: "Which tongue should the greeting use?", Recommended: "en", Options: []askedOption{{"pl", "Polish with diacritics"}, {"en", "Plain English"}}},
	{ID: "file", Body: "What is the file called?"},
}

// milestone-delivers-on-native-work-items (UI-Q47 and Q49, and Q9 to Q11, Q14,
// Q25, Q28 to Q33, Q37, Q38, Q50; M8 plan section 4.1): Ann starts the shipped
// milestone Workflow on W-1, which has no Linked Issue, and nobody uses GitHub.
//
//   - The Planner asks a round, whose questions Ann answers one by one in
//     Omnigrex, with an option and with text. Its plan becomes the description,
//     and the Attempt is idle until Ann runs the declared action dispatch.
//   - The plan reaches the default branch through a Side Pull Request, and the
//     Dispatcher, which reads Ann's guidance, starts S1 as W-2. The Planner of
//     W-2 asks, which the Dispatcher relays, and Ann answers on W-2.
//   - W-2 runs the shipped slice Workflow to its merge, which closes it. Both
//     events wake the Dispatcher: it starts S2, which depends on S1, as W-3, and
//     then has nothing to do. W-3 runs to its merge without a question.
//   - The checks of the default branch pass, the Planner accepts, the final plan
//     is published, and the Attempt is COMPLETED. W-1 has no Change Proposal, so
//     it stays open (UI-Q30).
//   - GitHub sees no Issue, label, or Issue comment.
//
// All of that is a guard. wantNeutral was red.
func TestMilestoneDeliversOnNativeWorkItems(t *testing.T) {
	t.Parallel()
	const (
		fileName      = "Call it GREETING.md."
		sliceAnswer   = "English, as in the milestone."
		startedFirst  = "Started S1 W-2 \"S1: a slice of the greeting\"."
		relayed       = "S1 W-2 waits for an answer in planning."
		startedSecond = "Started S2 W-3 \"S2: a slice of the greeting\"; S1 W-2 merged."
	)
	shippedScenario(t, "milestone-delivers-on-native-work-items", func(t *testing.T, run *shippedRun) {
		run.create(false)
		run.Script(planner, askRound(t, milestoneRound), scriptedagent.Finish("needs_input", "Asked about the greeting."))
		run.start(milestoneFlow, ann)
		run.wantWaits("W-1")

		run.Script(planner, scriptedagent.AssessInput("Ann chose English and named the file."), scriptedagent.FinishWithOutput("designed", "Designed the milestone.", s9PlanOne))
		run.answers("W-1", configurabletarget.RoundAnswer{Questions: []configurabletarget.QuestionAnswer{{Question: "language", Option: "en"}, {Question: "file", Text: fileName}}})
		run.wantIdle()
		run.wantCurrentTexts(unlinkedTitle, strings.TrimSpace(s9PlanOne))
		if pulls := run.GitHub().Projection().PullRequests; len(pulls) != 0 {
			t.Errorf("pull requests after the design = %+v, want none before Ann approved it", pulls)
		}

		run.Script(dispatcher, updates(startedFirst, s9Slice("S1"))...)
		run.Script(planner, append([]scriptedagent.Intent{getPlan(map[string]any{"level": 1})}, run.milestone.ask(run.milestone.sliceDefinition, "planning", sliceQuestion)...)...)
		run.Script(dispatcher, updates(relayed)...)
		run.runs("W-1", "dispatch", dispatchText)
		side := run.milestone.sidePullsOf("publish_plan")
		if len(side) != 1 {
			t.Fatalf("Side Pull Requests of the plan = %+v, want one; Attempts %s", side, described(run.item(1).Attempts))
		}
		run.milestone.wantPublished("the approved plan", side[0], s9PlanOne)
		if content := run.publishedFile("docs/plans/milestone-w-1.md"); content != s9PlanOne {
			t.Errorf("docs/plans/milestone-w-1.md on the default branch = %q, want the approved plan (UI-Q32)", content)
		}
		run.wantWritten(run.created(1)[0], "S1: a slice of the greeting", "## S1\n\nDeliver S1 of the milestone plan.")
		run.wantWaits("W-2")
		run.wantIdle()

		var head string
		run.Script(planner, append([]scriptedagent.Intent{scriptedagent.AssessInput("Ann chose English.")}, slicePlanning()...)...)
		run.builds()
		run.Script(dispatcher, updates(startedSecond, s9Slice("S2", "S1"))...)
		run.Script(planner, slicePlanning()...)
		run.builds()
		run.Script(dispatcher, waitingTurn()...)
		run.Script(dispatcher, run.milestone.resolved(&head, mainPassed)...)
		run.Script(dispatcher, waitingTurn()...)
		run.Script(planner, scriptedagent.FinishWithOutput("accepted", "The milestone is delivered and accepted.", s9AcceptedPlan))
		run.answers("W-2", configurabletarget.RoundAnswer{Text: sliceAnswer})

		// Which Stages ran, on which Work Item and Profile, and what woke the
		// Dispatcher.
		slicesMade := run.created(2)
		run.ran("W-1", milestoneFlow, repository.AttemptCompleted)
		milestoneTurns := run.wantRequests("W-1", milestoneFlow,
			"design planner", "design planner", "dispatch dispatcher", "dispatch dispatcher", "dispatch dispatcher", "dispatch dispatcher",
			"dispatch dispatcher", "dispatch dispatcher", "acceptance planner")
		first := run.wantRequests("W-2", sliceFlow, append([]string{"planning planner", "planning planner"}, sliceTurns...)...)
		second := run.wantRequests("W-3", sliceFlow, append([]string{"planning planner"}, sliceTurns...)...)
		attempt := run.item(1).Attempts[0]
		wakes := activationsOf(attempt, "dispatch")
		if outcomes := outcomesOf(attempt, "dispatch"); !slices.Equal(outcomes, []string{"dispatched", "dispatched", "dispatched", "waiting", "all_resolved", "waiting"}) {
			t.Fatalf("dispatch outcomes = %q, want the start of S1, the relay, the start of S2, nothing to do, all resolved, and nothing to do; Attempts %s", outcomes, described(run.item(1).Attempts))
		}
		for index, want := range []struct{ event, sender string }{
			{"plan.published", ""}, {"slice.asks", "W-2"}, {sliceFinished, "W-2"}, {workItemClosed, "W-2"}, {sliceFinished, "W-3"}, {workItemClosed, "W-3"},
		} {
			if wakes[index].Trigger != want.event {
				t.Errorf("the Dispatcher was woken %d by %s, want %s", index+1, wakes[index].Trigger, want.event)
			}
			event, _, _ := strings.Cut(eventSection(milestoneTurns[index+2].Prompt, want.event), "\n")
			if want.sender != "" && !names(want.sender).MatchString(event) {
				t.Errorf("the Dispatcher's Turn %d is told of the event %q, want %s from %s", index+1, event, want.event, want.sender)
			}
		}
		for stage, want := range map[string][]string{"publish_plan": {"published"}, "main_checks": {"passed"}, "acceptance": {"accepted"}, "publish_final": {"published"}} {
			if outcomes := outcomesOf(attempt, stage); !slices.Equal(outcomes, want) {
				t.Errorf("%s outcomes = %q, want %q", stage, outcomes, want)
			}
		}
		if checks := activationsOf(attempt, "main_checks"); len(checks) == 1 && (checks[0].Checks == nil || checks[0].Checks.Head != head) {
			t.Errorf("main_checks evaluated %+v, want the default branch's head %s", checks[0].Checks, head)
		}

		// What the agents were asked.
		wantTold(t, milestoneTurns[0], unlinkedTitle, unlinkedDescription)
		wantAnswered(t, milestoneTurns[1], "Plain English", fileName)
		wantTold(t, milestoneTurns[2], dispatchText)
		wantTold(t, first[0], "S1: a slice of the greeting", "Deliver S1 of the milestone plan.")
		wantAnswered(t, first[1], sliceAnswer)
		wantTold(t, second[0], "S2: a slice of the greeting", "Deliver S2 of the milestone plan.")
		run.milestone.wantPlanReads(s9PlanOne, s9PlanOne, s9PlanOne)
		for index, plan := range wantToolAnswers(t, run.Run, baseline.Developer, toolGetPlan, nil, nil) {
			wantPlansOf(t, plan.Text, []string{"W-2", "W-3"}[index])
		}
		for index, read := range wantToolAnswers(t, run.Run, integrityReviewer, listConversation, nil, nil) {
			if holds("ATDD commit: 0123456789abcdef0123456789abcdef01234567")(read.Text) != "" {
				t.Errorf("list_conversation of the integrity Reviewer %d lacks the ATDD commit, which nothing else holds without an Issue:\n%s", index+1, read.Text)
			}
		}
		lists := wantToolAnswers(t, run.Run, dispatcher, toolListWorkItems, nil, nil, nil, nil, nil, nil)
		firstListed, secondListed := `S1 W-2 []`, `S2 W-3 ["W-2"]`
		for index, want := range [][]string{nil, {firstListed}, {firstListed}, {secondListed, firstListed}, {secondListed, firstListed}, {secondListed, firstListed}} {
			wantSlicesListed(t, lists[index].Text, want...)
		}
		run.wantNeutral()

		// What people find in Omnigrex, since the github_comment actions are
		// skipped: the plan is the description above, and the Dispatcher's three
		// updates, the slices' plans, and the ATDD commits are Stage outputs.
		if outputs, want := run.outputs(dispatcher), []string{startedFirst, relayed, startedSecond}; !slices.Equal(outputs, want) {
			t.Errorf("the conversation of W-1 shows the updates %q of the Dispatcher, want %q (UI-Q7, Q33)", outputs, want)
		}

		// The slices: merged, closed, and named by their Work Items alone.
		for index, reviewed := range []string{"W-2", "W-3"} {
			run.ran(reviewed, sliceFlow, repository.AttemptCompleted)
			if slicesMade[index].LinkedIssue != 0 || !run.itemOf(reviewed).Closed {
				t.Errorf("%s has the Issue #%d and is closed: %t, want no Issue, and it closed by its merge (UI-Q30, Q31)", reviewed, slicesMade[index].LinkedIssue, run.itemOf(reviewed).Closed)
			}
			pull := run.changeProposal(reviewed)
			if !pull.Merged {
				t.Errorf("the Change Proposal of %s = %+v, want it merged", reviewed, pull)
			}
			run.approvedBy(reviewed, pull.HeadSHA, integrityReviewer, correctnessReviewer)
			run.wantNothingLeft(reviewed)
		}
		run.wantNothingLeft("W-1")
		final := run.milestone.sidePullsOf("publish_final")
		if len(final) != 1 {
			t.Fatalf("Side Pull Requests of the final plan = %+v, want one", final)
		}
		run.milestone.wantPublished("the accepted plan", final[0], s9AcceptedPlan)
		if content := run.publishedFile("docs/plans/milestone-w-1.md"); content != s9AcceptedPlan {
			t.Errorf("docs/plans/milestone-w-1.md on the default branch = %q, want the accepted plan", content)
		}
		if run.item(1).Closed {
			t.Error("W-1 is closed, want it open: no Change Proposal of its own was merged (UI-Q30)")
		}
		run.wantGitHubWithoutIssues()
	})
}

// milestone-delivers-on-native-work-items on a Linked Issue (UI-Q14, Q17, Q31,
// Q33, Q37, Q50): Ann starts the same Workflow in Omnigrex on W-1, which is
// linked to an Issue, and runs dispatch there. One slice is delivered. The Issue
// shows what Ann did and said, the plan as its body, the comments of the shipped
// actions, which say how to go on there, and the label of the running Stage. The
// slice gets a sub-issue with its own plan, its ATDD commit, and its labels,
// which its pull request closes.
//
// What the shipped files do on a Linked Issue whoever uses GitHub alone is
// proved by M7: TestMergeClosingASliceStartsOneAcceptance has the two wakes of a
// slice that its merge closed and the one acceptance,
// TestSliceQuestionRelayedOnMilestone the relay on the Issue, and
// TestHumanBoundSliceRunsWithoutAMilestone the comments of a slice that a person
// bound. TestMilestoneDeliversThreeSlices runs the whole delivery, but with
// close_on_merge off.
//
// All of that is a guard. wantNeutral was red.
func TestMilestoneDeliversOnALinkedIssue(t *testing.T) {
	t.Parallel()
	const note, started = "The README needs no change yet.", "Started S1 W-2 \"S1: a slice of the greeting\"."
	shippedScenario(t, "milestone-delivers-on-native-work-items/with a Linked Issue", func(t *testing.T, run *shippedRun) {
		number := run.create(true)
		status := func(issue func() int, labels *[]string) scriptedagent.Intent {
			return hooked(func() {
				*labels = slices.DeleteFunc(labelsOn(run.Run, issue()), func(label string) bool { return strings.HasPrefix(label, "omnigrex:workflow:") })
			})
		}
		milestoneIssue := func() int { return number }
		var designing, dispatching, developing []string
		run.Script(planner, status(milestoneIssue, &designing), scriptedagent.FinishWithOutput("designed", "Designed the milestone.", s9PlanOne))
		run.start(milestoneFlow, ann)
		run.wantIdle()
		if issue := run.issue(number); issue.Title != unlinkedTitle || !strings.HasPrefix(issue.Body, strings.TrimSpace(s9PlanOne)) {
			t.Errorf("the Issue is %q with the body\n%s\nwant it to follow the description of W-1, the plan (UI-Q37)", issue.Title, issue.Body)
		}
		run.says(ann, note)

		var head string
		run.Script(dispatcher, append([]scriptedagent.Intent{status(milestoneIssue, &dispatching)}, updates(started, s9Slice("S1"))...)...)
		run.Script(planner, slicePlanning()...)
		run.builds(status(func() int { return createdOnGitHub(t, run.Run)[0] }, &developing))
		run.Script(dispatcher, run.milestone.resolved(&head, mainPassed)...)
		run.Script(dispatcher, waitingTurn()...)
		run.Script(planner, scriptedagent.FinishWithOutput("accepted", "The milestone is delivered and accepted.", s9AcceptedPlan))
		run.runs("W-1", "dispatch", dispatchText)

		made := run.created(1)[0]
		run.ran("W-1", milestoneFlow, repository.AttemptCompleted)
		run.ran("W-2", sliceFlow, repository.AttemptCompleted)
		turns := run.wantRequests("W-1", milestoneFlow, "design planner", "dispatch dispatcher", "dispatch dispatcher", "dispatch dispatcher", "acceptance planner")
		wantTold(t, turns[1], note, dispatchText)
		run.wantRequests("W-2", sliceFlow, append([]string{"planning planner"}, sliceTurns...)...)
		run.wantNeutral()

		// The Issue of the milestone. Omnigrex itself says that it opened a Side
		// Pull Request, and from which Stage.
		side := func(stage string) func(string) string {
			return holds("Side Pull Request", "docs/plans/milestone-w-1.md", "`"+stage+"`")
		}
		wantComments(t, run.mirrored(number),
			didBy(ann, "milestone"), holds("/omnigrex dispatch", "/omnigrex redesign"), saidBy(ann, note, ""),
			holds("**"+ann.Name+"** in Omnigrex:", "dispatch", dispatchText), side("publish_plan"), holds(started), holds(resolvedComment), side("publish_final"))
		for _, shown := range []struct {
			stage        string
			labels, want []string
		}{{"design", designing, []string{"omnigrex:planning"}}, {"dispatch", dispatching, []string{"omnigrex:dispatching"}}, {"development", developing, []string{"omnigrex:developing"}}} {
			if !slices.Equal(shown.labels, shown.want) {
				t.Errorf("labels of the Issue during %s = %q, want %q", shown.stage, shown.labels, shown.want)
			}
		}
		if issue := run.issue(number); issue.State != "open" || slices.ContainsFunc(labelNames(issue), func(label string) bool { return !strings.HasPrefix(label, "omnigrex:workflow:") }) {
			t.Errorf("the Issue of W-1 is %s with the labels %q at the end, want it open and without a status", issue.State, labelNames(issue))
		}

		// The Issue of the slice.
		created := createdOnGitHub(t, run.Run)
		if len(created) != 1 || made.LinkedIssue != created[0] || !slices.Equal(run.GitHub().SubIssues(number), created) {
			t.Fatalf("Omnigrex created the Issues %v, W-2 is linked to #%d, and the sub-issues of #%d are %v, want one, linked and nested (UI-Q31)", created, made.LinkedIssue, number, run.GitHub().SubIssues(number))
		}
		if issue := run.issue(created[0]); issue.State != "closed" || issue.Title != "S1: a slice of the greeting" || holds("Deliver S1 of the milestone plan.")(visible(issue.Body)) != "" {
			t.Errorf("the Issue of W-2 is %q, %s, with the body\n%s\nwant the slice, closed after its merge", issue.Title, issue.State, issue.Body)
		}
		wantComments(t, run.mirrored(created[0]), holds(planPhrase(s9SlicePlan)), holds("ATDD commit: 0123456789abcdef0123456789abcdef01234567"))
		if pull := run.changeProposal("W-2", created[0]); !pull.Merged {
			t.Errorf("the Change Proposal of W-2 = %+v, want it merged", pull)
		}
	})
}

// developsTo scripts and runs what the shipped development Stages do once
// something started development on the Work Item reference: the Change Proposal,
// CI, the approval, which completes the Attempt, and the merge by bob on GitHub,
// which closes the Work Item (UI-Q30). It returns the Turns of development and
// review. start is what starts development.
func (run *shippedRun) developsTo(reference string, start func()) []requested {
	run.t.Helper()
	before := len(run.requests(reference))
	run.Script(baseline.Developer, scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."), run.milestone.passCI(), scriptedagent.Finish("published", "Published it."))
	run.approves()
	start()
	run.settled()

	turns := run.requests(reference)[before:]
	if len(turns) != 2 || turns[0].stage != "development" || turns[1].stage != "review" {
		run.t.Fatalf("Turns on %s after the start of development = %+v, want development and review; Attempts %s", reference, turns, described(run.itemOf(reference).Attempts))
	}
	for _, turn := range turns {
		wantDescriptionIsTheRequirement(run.t, turn)
	}
	item, pull := run.itemOf(reference), run.changeProposal(reference)
	if len(item.Attempts) != 1 || item.Attempts[0].State != repository.AttemptCompleted || item.Closed || pull.Merged {
		run.t.Fatalf("%s is closed: %t, with the Attempts %s, and its Change Proposal %+v, want it completed and open for the merge by a person", reference, item.Closed, described(item.Attempts), pull)
	}
	run.approvedBy(reference, pull.HeadSHA, baseline.Reviewer)
	run.must(run.GitHub().MergePullRequest(run.bob, pull.Number))
	run.settled()
	if !run.itemOf(reference).Closed {
		run.t.Errorf("%s is open after the merge of its Change Proposal, want it closed (UI-Q30)", reference)
	}
	run.wantNothingLeft(reference)
	return turns
}

// native-work-items-run-every-shipped-workflow (UI-Q47 and Q49, and Q9 to Q11,
// Q14, Q25, Q28 to Q30, Q37, Q38; M8 plan section 4.1): the three other shipped
// Workflows on W-1, which has no Linked Issue, from their start in Omnigrex to
// the merge. GitHub sees no Issue, label, or Issue comment.
//
//   - development. The scenario integration-off-runs-development-to-merge of S9
//     has a Workflow of its own, so it proves nothing of the shipped file.
//   - planned-development: the plan becomes the description, and the Attempt is
//     idle until Ann runs implement. The Developer implements that plan.
//   - planning: the plan becomes W-2, on which nobody started a Workflow, and
//     which the conversation of W-1 names. Ann starts development on it.
//
// All of that is a guard. wantNeutral was red.
func TestShippedWorkflowsRunOnNativeWorkItems(t *testing.T) {
	t.Parallel()
	shippedScenario(t, "native-work-items-run-every-shipped-workflow/"+developmentFlow, func(t *testing.T, run *shippedRun) {
		run.create(false)
		turns := run.developsTo("W-1", func() { run.startOn("W-1", developmentFlow) })
		wantTold(t, turns[0], unlinkedTitle, unlinkedDescription)
		run.wantNeutral()
		run.wantGitHubWithoutIssues()
	})
	shippedScenario(t, "native-work-items-run-every-shipped-workflow/"+plannedFlow, func(t *testing.T, run *shippedRun) {
		run.create(false)
		run.Script(planner, scriptedagent.FinishWithOutput("planned", planSummary, plan))
		run.start(plannedFlow, ann)
		run.wantIdle()
		run.wantCurrentTexts(unlinkedTitle, plan)
		turns := run.developsTo("W-1", func() { run.runs("W-1", "implement", "") })
		wantTold(t, run.requests("W-1")[0], unlinkedTitle, unlinkedDescription)
		wantTold(t, turns[0], plan)
		run.wantNeutral()
		run.wantGitHubWithoutIssues()
	})
	shippedScenario(t, "native-work-items-run-every-shipped-workflow/"+planningFlow, func(t *testing.T, run *shippedRun) {
		run.create(false)
		run.Script(planner, scriptedagent.FinishWithOutput("planned", planSummary, plan))
		run.start(planningFlow, ann)
		run.ran("W-1", planningFlow, repository.AttemptCompleted)
		run.wantWritten(run.created(1)[0], unlinkedTitle, plan)
		run.wantNotStarted("W-2")
		if !run.said(names("W-2")) {
			t.Errorf("the conversation of W-1 = %+v, want an entry that names W-2, which nothing else tells a person without an Issue", run.conversation())
		}
		turns := run.developsTo("W-2", func() { run.startOn("W-2", developmentFlow) })
		wantTold(t, turns[0], unlinkedTitle, plan)
		if run.item(1).Closed {
			t.Error("W-1 is closed, want it open: the merge was of the Change Proposal of W-2")
		}
		run.wantNothingLeft("W-1")
		run.wantNeutral()
		run.wantGitHubWithoutIssues()
	})
}
