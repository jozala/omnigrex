package configurabletarget_test

// M8 slice S4 "Human Actions" (M8 plan sections 2.4 and 4.1; design record
// UI-Q10, Q11, Q12, Q18, Q40, Q42; decision 0108). The scenarios run on every
// target (memory, and postgres in the integration tier). They are written
// from the plan and the record before the implementation.
//
// Expected behaviour of the targets:
//
//   - A Stage declares omnigrex_action: <name> with a required description,
//     an input of none, optional (the default), or required, and reactivates
//     (UI-Q11). /omnigrex <name> runs it on the Linked Issue and on the Work
//     Item's Change Proposal without further declaration, whatever a person
//     made of the Pull Request's description. github_command is gone, and
//     github_label stays beside the action. The feedback on an unknown
//     command lists the declared actions with their descriptions.
//   - The core runs a declared action, and the built-in ones (UI-Q10), for
//     the person who acts. It checks no repository role and maps no Omnigrex
//     user to a GitHub login (UI-Q12, Q18); GitHub triggers keep their role
//     check.
//   - A query says for every action whether it is admissible now and, if not,
//     why, by the rules that admit it: a refused action changes nothing and
//     gives the same reason (UI-Q12).
//   - An action with a repeated idempotency key changes nothing and returns
//     the first result with the person who acted. Two people who see the same
//     Work Item have the same key for the same action, and a message has a
//     key of its own per submission (UI-Q12).
//   - Resuming takes an optional note, which the agent gets in its next Turn
//     (UI-Q40). On GitHub, omnigrex:run resumes, and a comment is the note.
//
// Closing, reopening, and editing title and description belong to S3, and
// starting another Workflow to S6, so no scenario here calls those.
//
// The operations and the query are called through configurabletarget.HumanActions,
// and what Omnigrex stores is read through configurabletarget.Conversation and
// the Attempts of the repositories.

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// Two Omnigrex users, who have no GitHub account.
var (
	ala = configurabletarget.Person{Kind: configurabletarget.PersonOmnigrexUser, Name: "Ala Nowak", ExternalID: "ala"}
	jan = configurabletarget.Person{Kind: configurabletarget.PersonOmnigrexUser, Name: "Jan Lis", ExternalID: "jan"}
)

// entryHumanAction is the kind of the record of a human action (UI-Q7).
const entryHumanAction configurabletarget.EntryKind = "human action"

// The descriptions of the declared actions of actionsWorkflow, and the label
// that polishes on GitHub.
const (
	polishDescription    = "Polish the wording of the greeting."
	translateDescription = "Translate the greeting into the language that you name."
	revisitDescription   = "Look at the finished greeting once more."
	polishActionLabel    = "work:polish"
)

// actionsWorkflow looks at the Work Item when it is bound, in every way a
// Stage can end, and declares three actions: polish says nothing about its
// input, translate requires it, and revisit takes none and also starts a
// finished or handed-off Work Item again. Without an outcome that ends the
// Attempt, the Attempt is idle between Stages.
const actionsWorkflow = `version: 1
stages:
  look:
    profile: developer
    instructions: Look at the Work Item.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      looked:
        kind: done
      finished:
        kind: done
        ends_attempt: true
      needs_input:
        kind: needs_human_input
      opened:
        kind: change_proposal_published
      published:
        kind: change_proposal_published
        ends_attempt: true
      blocked:
        kind: blocked
  polish:
    profile: developer
    instructions: Polish the greeting.
    inputs: [work_item]
    max_activations_per_attempt: 9
    triggers:
      - omnigrex_action: polish
        description: ` + polishDescription + `
      - github_label: ` + polishActionLabel + `
      - github_label: ` + polishActionLabel + `
        on: change_proposal
    outcomes:
      looked:
        kind: done
      blocked:
        kind: blocked
  translate:
    profile: developer
    instructions: Translate the greeting.
    inputs: [work_item]
    max_activations_per_attempt: 9
    triggers:
      - omnigrex_action: translate
        description: ` + translateDescription + `
        input: required
    outcomes:
      looked:
        kind: done
  revisit:
    profile: developer
    instructions: Look at the greeting once more.
    inputs: [work_item]
    max_activations_per_attempt: 9
    triggers:
      - omnigrex_action: revisit
        description: ` + revisitDescription + `
        input: none
        reactivates: [completed, human_handoff]
    outcomes:
      looked:
        kind: done
`

// parses reports why workflow is no valid Workflow Definition, or nil.
func parses(workflow string) error {
	_, err := definition.Parse(".omnigrex/workflows/x.yaml", []byte(workflow))
	return err
}

// actionFields are the members of an omnigrex_action trigger that
// github_command never had.
var actionFields = regexp.MustCompile(`(?m)^        (?:description|input): .*\n`)

// actionFiles is actionsWorkflow. While the Definition language does not
// know omnigrex_action, its actions are the former github_command, so that a
// scenario fails for its own behaviour instead of a Workflow that never
// starts; TestDeclaredActionStartsStage alone requires the new kind.
func actionFiles() map[string]string {
	if parses(actionsWorkflow) != nil {
		return workflowFile(strings.ReplaceAll(actionFields.ReplaceAllString(actionsWorkflow, ""), "omnigrex_action:", "github_command:"))
	}
	return workflowFile(actionsWorkflow)
}

// actionRun is a conversationRun whose Human Actions can be called.
type actionRun struct {
	*conversationRun
	observed *configurabletarget.Intake
}

// actionScenario runs play as the scenario name on every target, each on a
// new Run of files.
func actionScenario(t *testing.T, name string, files map[string]string, play func(t *testing.T, run *actionRun)) {
	t.Helper()
	t.Run(name, func(t *testing.T) {
		names := slices.Sorted(maps.Keys(conversationTargets))
		if !slices.Equal(names, slices.Sorted(maps.Keys(targets))) {
			t.Fatalf("M8 S4 targets = %q, want every target", names)
		}
		for _, target := range names {
			t.Run(target, func(t *testing.T) {
				run := &actionRun{}
				run.conversationRun = newConversationRun(t, func(t *testing.T, observed *configurabletarget.Intake) (scenario.TargetFactory, func() repository.Repositories) {
					run.observed = observed
					return conversationTargets[target](t, observed)
				}, files)
				play(t, run)
			})
		}
	})
}

// begin opens an Issue, binds it to the Workflow, whose first Turn makes the
// intents, and returns its number. The Work Item is W-1.
func (run *actionRun) begin(intents ...scriptedagent.Intent) int {
	run.t.Helper()
	number := run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors.")
	run.Script(baseline.Developer, intents...)
	run.bind(run.GitHub(), number, bindingLabelX)
	settle(run.Run)
	return number
}

// proposal is the number of the Work Item's one Pull Request.
func (run *actionRun) proposal() int {
	run.t.Helper()
	pulls := run.GitHub().Projection().PullRequests
	if len(pulls) != 1 {
		run.t.Fatalf("Pull Requests = %+v, want the one Change Proposal", pulls)
	}
	return pulls[0].Number
}

// attempts are the stored Attempts of W-1.
func (run *actionRun) attempts() []repository.Attempt {
	run.t.Helper()
	id, err := run.repositories().WorkItems.Numbered(run.t.Context(), 1)
	run.must(err)
	item, err := run.repositories().WorkItems.Get(run.t.Context(), id)
	run.must(err)
	return item.Attempts
}

// inState stops the test unless W-1 has count Attempts and the latest is in
// state, so that what follows happens in the state that it names.
func (run *actionRun) inState(count int, state repository.AttemptState) {
	run.t.Helper()
	attempts := run.attempts()
	if len(attempts) != count || attempts[count-1].State != state {
		run.t.Fatalf("Attempts = %s, want %d, the latest %s", described(attempts), count, state)
	}
}

// act runs action on W-1.
func (run *actionRun) act(action configurabletarget.HumanAction) configurabletarget.ActionResult {
	run.t.Helper()
	result, err := configurabletarget.HumanActionsOf(run.observed).Act(run.t.Context(), "W-1", action)
	if err != nil {
		run.t.Errorf("%s: %v", describedAction(action), err)
	}
	return result
}

// describedAction names action for a failure message.
func describedAction(action configurabletarget.HumanAction) string {
	return strings.TrimSpace(fmt.Sprintf("%s %s", action.Kind, action.Name+action.Target)) + " by " + action.By.Name
}

// accepted runs action on W-1 and checks that it is accepted as an action of
// by, who acted first.
func (run *actionRun) accepted(action configurabletarget.HumanAction, by configurabletarget.Person) {
	run.t.Helper()
	if result, want := run.act(action), (configurabletarget.ActionResult{Accepted: true, By: by}); result != want {
		run.t.Errorf("%s = %+v, want %+v (UI-Q12)", describedAction(action), result, want)
	}
}

// available are the actions of W-1 that the query returns.
func (run *actionRun) available() []configurabletarget.AvailableAction {
	run.t.Helper()
	actions, err := configurabletarget.HumanActionsOf(run.observed).Available(run.t.Context(), "W-1")
	if err != nil {
		run.t.Errorf("read the actions of W-1: %v", err)
	}
	return actions
}

// seen is the action that the query returns now for name: a declared action,
// or resume for the built-in one. One that it does not return is reported,
// and is the zero value.
func (run *actionRun) seen(name string) configurabletarget.AvailableAction {
	run.t.Helper()
	wanted := clicked(name, configurabletarget.Person{}, "", "")
	for _, action := range run.available() {
		if action.Kind == wanted.Kind && action.Name == wanted.Name {
			if action.Key == "" {
				run.t.Errorf("the action %s has no idempotency key: %+v", name, action)
			}
			return action
		}
	}
	run.t.Errorf("the query of the actions of W-1 does not return %s (UI-Q12)", name)
	return configurabletarget.AvailableAction{}
}

// clicked is the action name, as seen names it, by a person who sees it with
// key and gives text.
func clicked(name string, by configurabletarget.Person, key, text string) configurabletarget.HumanAction {
	action := configurabletarget.HumanAction{Kind: configurabletarget.ActionDeclared, Name: name, Text: text, By: by, Key: key}
	if name == string(configurabletarget.ActionResume) {
		action.Kind, action.Name = configurabletarget.ActionResume, ""
	}
	return action
}

// starts does what, runs to quiescence, and checks that it started exactly
// the Stages want.
func (run *actionRun) starts(what string, do func(), want ...string) {
	run.t.Helper()
	before := len(run.Effects().Admissions)
	do()
	run.Step()
	settle(run.Run)
	if started := admittedStages(run.Run)[before:]; !slices.Equal(started, append([]string{}, want...)) {
		run.t.Errorf("%s started the Stages %q, want %q", what, started, want)
	}
}

// looks scripts one Developer Turn that finishes at once.
func (run *actionRun) looks() {
	run.t.Helper()
	run.Script(baseline.Developer, scriptedagent.Finish("looked", "Looked at the greeting."))
}

// entriesOf are the entries of kind by person in the conversation of W-1.
func (run *actionRun) entriesOf(kind configurabletarget.EntryKind, by configurabletarget.Person) []configurabletarget.ConversationEntry {
	run.t.Helper()
	return slices.DeleteFunc(run.conversation(), func(entry configurabletarget.ConversationEntry) bool {
		return entry.Kind != kind || entry.Author != by
	})
}

// wantEntry checks that person has exactly one entry of kind, which holds
// text.
func (run *actionRun) wantEntry(kind configurabletarget.EntryKind, by configurabletarget.Person, text string) {
	run.t.Helper()
	if entries := run.entriesOf(kind, by); len(entries) != 1 || !strings.Contains(entries[0].Text, text) {
		run.t.Errorf("entries of the kind %s by %+v = %+v, want one with the text %q (UI-Q7, Q18): %+v", kind, by, entries, text, run.conversation())
	}
}

// wantResumed checks that person has one entry of a human action, the resume,
// and that the conversation holds the note once, as said by person, whether
// in that entry or in one of its own.
func (run *actionRun) wantResumed(by configurabletarget.Person, note string) {
	run.t.Helper()
	run.wantEntry(entryHumanAction, by, "")
	noted := slices.DeleteFunc(run.conversation(), func(entry configurabletarget.ConversationEntry) bool { return !strings.Contains(entry.Text, note) })
	if len(noted) != 1 || noted[0].Author != by {
		run.t.Errorf("entries with the note %q = %+v, want one by %+v", note, noted, by)
	}
}

// latestPrompt is the prompt of the Developer's latest Turn.
func (run *actionRun) latestPrompt() string {
	run.t.Helper()
	prompts := profilePrompts(run.Run, baseline.Developer)
	return onlyPrompt(run.t, prompts, len(prompts)-1, "Developer")
}

// wantSaid checks that a line of prompt has text as said by the human name.
func wantSaid(t *testing.T, prompt, text, name string) {
	t.Helper()
	for _, line := range strings.Split(prompt, "\n") {
		if strings.Contains(line, text) && strings.Contains(line, name) && commentKinds[kindHuman].MatchString(line) {
			return
		}
	}
	t.Errorf("no line of the prompt says that the human %s wrote %q:\n%s", name, text, prompt)
}

// declared-action-starts-stage (UI-Q10, Q11, Q12, Q18): the query returns the
// actions of the Workflow as they are declared. carol, an Omnigrex user, runs
// one with a text, and its Stage starts and reads what she wrote, as said by
// her. The GitHub user carol, who may only read the repository, is somebody
// else, and Omnigrex asks GitHub for nobody's role. The label that the Stage
// declares beside the action starts it too. An action that requires an input
// is refused without one, which leaves its key free, and an optional input
// may be missing. An action that no Stage declares is refused.
func TestDeclaredActionStartsStage(t *testing.T) {
	t.Parallel()
	const (
		wish     = "Mention the licence too."
		language = "Into Polish."
	)
	carol := configurabletarget.Person{Kind: configurabletarget.PersonOmnigrexUser, Name: "carol", ExternalID: "carol"}
	actionScenario(t, "declared-action-starts-stage", actionFiles(), func(t *testing.T, run *actionRun) {
		run.User("carol", fakegithub.Read)
		number := run.begin(scriptedagent.Finish("looked", "Looked at the greeting."))
		run.inState(1, repository.AttemptActive)

		var declared []configurabletarget.AvailableAction
		keys := map[string]bool{}
		for _, action := range run.available() {
			if action.Kind == configurabletarget.ActionDeclared {
				keys[action.Key] = true
				action.Key = ""
				declared = append(declared, action)
			}
		}
		slices.SortFunc(declared, func(a, b configurabletarget.AvailableAction) int { return strings.Compare(a.Name, b.Name) })
		want := []configurabletarget.AvailableAction{
			{Kind: configurabletarget.ActionDeclared, Name: "polish", Description: polishDescription, Input: "optional", Admissible: true},
			{Kind: configurabletarget.ActionDeclared, Name: "revisit", Description: revisitDescription, Input: "none", Admissible: true},
			{Kind: configurabletarget.ActionDeclared, Name: "translate", Description: translateDescription, Input: "required", Admissible: true},
		}
		if !slices.Equal(declared, want) {
			t.Errorf("the declared actions = %+v, want %+v (UI-Q11, Q12)", declared, want)
		}
		if len(keys) != len(want) || keys[""] {
			t.Errorf("the declared actions have the keys %v, want one for each", slices.Collect(maps.Keys(keys)))
		}

		requests := len(run.GitHub().Requests())
		run.looks()
		run.starts("carol's action polish", func() { run.accepted(clicked("polish", carol, run.seen("polish").Key, wish), carol) }, "polish")
		wantSaid(t, run.latestPrompt(), wish, "carol")
		run.wantEntry(entryHumanAction, carol, wish)
		for _, request := range run.GitHub().Requests()[requests:] {
			if strings.Contains(request.Path, "/collaborators/") {
				t.Errorf("Omnigrex read %s for an action of an Omnigrex user, want no repository role checked (UI-Q12)", request.Path)
			}
		}

		run.looks()
		run.starts("the label "+polishActionLabel, func() { run.AddLabel(run.bob, number, polishActionLabel) }, "polish")
		run.looks()
		run.starts("polish without its optional input", func() { run.accepted(clicked("polish", ala, run.seen("polish").Key, ""), ala) }, "polish")

		key := run.seen("translate").Key
		run.starts("translate without its required input", func() {
			if result := run.act(clicked("translate", ala, key, "")); result.Accepted || !regexp.MustCompile(`(?i)input|text|requir`).MatchString(result.Reason) {
				t.Errorf("translate without a text = %+v, want it refused because it requires an input (UI-Q11)", result)
			}
		})
		run.looks()
		run.starts("translate with its input", func() { run.accepted(clicked("translate", jan, key, language), jan) }, "translate")
		wantSaid(t, run.latestPrompt(), language, jan.Name)

		run.starts("an action that no Stage declares", func() {
			if result := run.act(clicked("dance", ala, "dance", "")); result.Accepted || !strings.Contains(result.Reason, "dance") {
				t.Errorf("the undeclared action dance = %+v, want it refused by name", result)
			}
		})

		if err := parses(actionsWorkflow); err != nil {
			t.Errorf("a Stage cannot declare omnigrex_action (UI-Q11): %v", err)
			return
		}
		for what, change := range map[string][2]string{
			"an omnigrex_action without a description":     {"        description: " + polishDescription + "\n", ""},
			"an omnigrex_action with the input sometimes":  {"input: none", "input: sometimes"},
			"github_command, which omnigrex_action is now": {"      - omnigrex_action: polish\n        description: " + polishDescription + "\n", "      - github_command: polish\n"},
		} {
			if parses(v4Replace(t, actionsWorkflow, change[0], change[1])) == nil {
				t.Errorf("a Definition with %s is valid, want it rejected (UI-Q11)", what)
			}
		}
	})
}

// command-runs-declared-action (UI-Q11, Q12; M8 plan section 2.4): bob runs
// the action polish, which declares nothing about GitHub, with a command on
// the Linked Issue and on the Work Item's Pull Request, also after alice
// replaced the Pull Request's description and with it Omnigrex's marker;
// then the label works there as well. Each command is the one record of its
// action. carol, who may only read the repository, starts nothing, and
// neither does a command on another Pull Request that copies the marker. An
// unknown command gets feedback that lists every declared action with its
// description.
func TestCommandRunsDeclaredAction(t *testing.T) {
	t.Parallel()
	const command = "/omnigrex polish\n"
	actionScenario(t, "command-runs-declared-action", actionFiles(), func(t *testing.T, run *actionRun) {
		carol := run.User("carol", fakegithub.Read)
		number := run.begin(scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."), scriptedagent.Finish("opened", "Added the greeting."))
		run.inState(1, repository.AttemptActive)
		pull := run.proposal()
		marked := run.pullRequestsOf(run.GitHub(), scenario.Repository)[0].Body

		ran := map[int64]string{}
		runs := func(what string, on int, text string) {
			t.Helper()
			run.looks()
			run.starts(what, func() { ran[run.commented(run.bob, on, command+text).ID] = command + text }, "polish")
			wantSaid(t, run.latestPrompt(), text, "bob")
		}
		runs("the command on the Linked Issue", number, "Make it shine.")
		runs("the command on the Pull Request", pull, "Shorten the first line.")

		run.must(run.GitHub().EditPullRequestBody(run.alice, pull, "Alice explains it herself."))
		run.Step()
		if body := run.pullRequestsOf(run.GitHub(), scenario.Repository)[0].Body; body != "Alice explains it herself." {
			t.Fatalf("description of the Pull Request = %q, want only alice's", body)
		}
		runs("the command on the Pull Request without Omnigrex's marker", pull, "Greet everyone.")
		run.looks()
		run.starts("the label on the Pull Request without Omnigrex's marker", func() { run.AddLabel(run.bob, pull, polishActionLabel) }, "polish")

		var recorded []string
		for _, entry := range run.conversation() {
			if entry.CommentID == 0 || entry.Kind != entryHumanAction {
				continue
			}
			recorded = append(recorded, entry.Text)
			if entry.Author.Kind != configurabletarget.PersonGitHubUser || entry.Author.Name != "bob" || ran[entry.CommentID] != entry.Text {
				t.Errorf("the entry %+v records a human action, want only bob's commands %v as such", entry, ran)
			}
		}
		if len(recorded) != len(ran) {
			t.Errorf("human actions recorded with a comment = %q, want bob's %d commands, each once", recorded, len(ran))
		}

		run.PushBranch(run.bob, "bobs-greeting", map[string]string{"bob.txt": "Hello.\n"})
		other, err := run.GitHub().OpenPullRequest(run.bob, "bobs-greeting", "main", "Another greeting", marked)
		run.must(err)
		run.Step()
		run.starts("a command on a Pull Request that is not the Work Item's", func() { run.Comment(run.bob, other, command+"This one.") })
		run.starts("a command by someone who may only read the repository", func() { run.Comment(carol, number, command+"I may not.") })

		before := len(omnigrexCommentsOn(t, run.Run, number))
		run.starts("an unknown command", func() { run.Comment(run.bob, number, "/omnigrex polsh") })
		feedback := omnigrexCommentsOn(t, run.Run, number)[before:]
		if len(feedback) != 1 {
			t.Fatalf("Omnigrex answered an unknown command with %q, want one comment", feedback)
		}
		for name, description := range map[string]string{"polish": polishDescription, "translate": translateDescription, "revisit": revisitDescription} {
			if !slices.ContainsFunc(strings.Split(feedback[0], "\n"), func(line string) bool {
				return strings.Contains(line, "/omnigrex "+name) && strings.Contains(line, description)
			}) {
				t.Errorf("no line of the feedback on an unknown command lists /omnigrex %s with its description %q (UI-Q11): %s", name, description, feedback[0])
			}
		}
	})
}

// inadmissible-action-names-reason (UI-Q12; M8 plan section 2.4): in every
// state that a Work Item can be left in, the query says of each action
// whether it is admissible and, if not, why. The operation agrees both ways:
// it refuses exactly what the query calls inadmissible, for the same reason
// and without any change, and the command on GitHub starts nothing either,
// while an action that the query calls admissible starts its Stage. The
// states: a Stage runs, the Attempt is idle, in Human Handoff, or completed,
// the Issue is closed, or open again, and the Change Proposal was merged.
func TestInadmissibleActionNamesReason(t *testing.T) {
	t.Parallel()
	var (
		handoff = regexp.MustCompile(`(?i)human handoff`)
		ended   = regexp.MustCompile(`(?i)complet`)
		closed  = regexp.MustCompile(`(?i)closed`)
		merged  = regexp.MustCompile(`(?i)merged`)
		stated  = regexp.MustCompile(`\w`)
		propose = scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked.")
	)
	for _, tc := range []struct {
		name string
		// turn is the first Turn, and then what happens after it.
		turn  []scriptedagent.Intent
		then  func(run *actionRun, number int)
		state repository.AttemptState
		// refused are the inadmissible actions with what their reason
		// says, and admitted the admissible ones, whose first one starts
		// the Stage of its name. An action in neither is one whose
		// admissibility the record does not settle.
		refused  map[string]*regexp.Regexp
		admitted []string
	}{
		{
			name:     "idle",
			turn:     []scriptedagent.Intent{scriptedagent.Finish("looked", "Looked at the greeting.")},
			state:    repository.AttemptActive,
			refused:  map[string]*regexp.Regexp{"resume": stated},
			admitted: []string{"polish", "translate", "revisit"},
		},
		{
			name:     "human-handoff",
			turn:     []scriptedagent.Intent{scriptedagent.Finish(baseline.OutcomeBlocked, "The file name needs a decision.")},
			state:    repository.AttemptHumanHandoff,
			refused:  map[string]*regexp.Regexp{"polish": handoff, "translate": handoff},
			admitted: []string{"revisit", "resume"},
		},
		{
			name:     "completed",
			turn:     []scriptedagent.Intent{scriptedagent.Finish("finished", "Finished the greeting.")},
			state:    repository.AttemptCompleted,
			refused:  map[string]*regexp.Regexp{"polish": ended, "translate": ended},
			admitted: []string{"revisit"},
		},
		{
			name:    "closed",
			turn:    []scriptedagent.Intent{scriptedagent.Finish("looked", "Looked at the greeting.")},
			then:    func(run *actionRun, number int) { run.CloseIssue(run.bob, number) },
			state:   repository.AttemptCancelled,
			refused: map[string]*regexp.Regexp{"polish": closed, "translate": closed, "revisit": closed, "resume": closed},
		},
		{
			name: "reopened",
			turn: []scriptedagent.Intent{scriptedagent.Finish("looked", "Looked at the greeting.")},
			then: func(run *actionRun, number int) {
				run.CloseIssue(run.bob, number)
				run.Step()
				run.ReopenIssue(run.bob, number)
			},
			state:    repository.AttemptCancelled,
			refused:  map[string]*regexp.Regexp{"polish": stated, "translate": stated},
			admitted: []string{"revisit"},
		},
		{
			name: "merged",
			turn: []scriptedagent.Intent{propose, scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting.")},
			then: func(run *actionRun, _ int) {
				run.MergePullRequest(run.bob, run.proposal())
			},
			state:   repository.AttemptCompleted,
			refused: map[string]*regexp.Regexp{"polish": stated, "translate": stated, "revisit": merged, "resume": merged},
		},
	} {
		files := actionFiles()
		if tc.name == "merged" {
			for path, content := range files {
				files[path] = keptOpen(content)
			}
		}
		actionScenario(t, "inadmissible-action-names-reason/"+tc.name, files, func(t *testing.T, run *actionRun) {
			number := run.begin(tc.turn...)
			if tc.then != nil {
				tc.then(run, number)
				run.Step()
				settle(run.Run)
			}
			run.inState(1, tc.state)

			for _, name := range slices.Sorted(maps.Keys(tc.refused)) {
				seen := run.seen(name)
				if seen.Admissible || !tc.refused[name].MatchString(seen.Reason) {
					t.Errorf("the query says of %s that it is admissible: %t, with the reason %q, want it inadmissible with a reason that matches %s (UI-Q12)", name, seen.Admissible, seen.Reason, tc.refused[name])
				}
				// Only the action that requires a text gets one, so that the
				// state alone refuses every action.
				text, command := "", "/omnigrex "+name
				if name == "translate" {
					text, command = "Into Polish.", command+"\nInto Polish."
				}
				run.starts("the inadmissible action "+name, func() {
					result := run.act(clicked(name, ala, seen.Key, text))
					if result.Accepted || result.Reason == "" || result.Reason != seen.Reason {
						t.Errorf("the action %s = %+v, want it refused for the reason that the query gives, %q (UI-Q12)", name, result, seen.Reason)
					}
				})
				if name != "resume" {
					run.starts("the command of the inadmissible action "+name, func() { run.Comment(run.bob, number, command) })
				}
			}
			if entries := run.entriesOf(entryHumanAction, ala); len(entries) != 0 {
				t.Errorf("refused actions are recorded as done: %+v", entries)
			}
			run.inState(1, tc.state)

			for _, name := range tc.admitted {
				if seen := run.seen(name); !seen.Admissible || seen.Reason != "" {
					t.Errorf("the query says of %s that it is admissible: %t, with the reason %q, want it admissible without one (UI-Q12)", name, seen.Admissible, seen.Reason)
				}
			}
			if len(tc.admitted) != 0 {
				run.looks()
				run.starts("the admissible action "+tc.admitted[0], func() { run.accepted(clicked(tc.admitted[0], ala, run.seen(tc.admitted[0]).Key, ""), ala) }, tc.admitted[0])
			}
		})
	}

	// While a Stage runs, a declared action is admissible and its Stage
	// waits for its turn, and there is nothing to resume.
	actionScenario(t, "inadmissible-action-names-reason/running", actionFiles(), func(t *testing.T, run *actionRun) {
		run.Script(baseline.Developer, scriptedagent.Hook(func(context.Context) error {
			polish, resume := run.seen("polish"), run.seen("resume")
			if !polish.Admissible || polish.Reason != "" || resume.Admissible || resume.Reason == "" {
				t.Errorf("while a Stage runs, the query returns %+v and %+v, want polish admissible and resume not, with a reason", polish, resume)
			}
			if result := run.act(clicked("resume", ala, resume.Key, "")); result.Accepted || result.Reason != resume.Reason {
				t.Errorf("resume while a Stage runs = %+v, want it refused for the reason %q", result, resume.Reason)
			}
			run.accepted(clicked("polish", ala, polish.Key, ""), ala)
			return nil
		}), scriptedagent.Finish("looked", "Looked at the greeting."))
		run.looks()
		run.bind(run.GitHub(), run.openIssueAfter(run.GitHub(), 1, "Add a greeting", "Greet new contributors."), bindingLabelX)
		settle(run.Run)
		if stages := admittedStages(run.Run); !slices.Equal(stages, []string{"look", "polish"}) {
			t.Errorf("admitted Stages = %q, want polish after look", stages)
		}
	})
}

// same-action-by-two-people-acts-once (UI-Q12): two people who see the same
// Work Item have the same key for an action. When both use it, one after the
// other or at once, the action happens once, and both learn who acted; what
// the other wrote is nowhere. That stays so after the Work Item moved on,
// although the action would be refused then. A person who sees the Work Item
// as it is now can act again.
func TestSameActionByTwoPeopleActsOnce(t *testing.T) {
	t.Parallel()
	actionScenario(t, "same-action-by-two-people-acts-once/declared", actionFiles(), func(t *testing.T, run *actionRun) {
		const byAla, byJan, later = "Mention the licence too.", "Drop the second line.", "Greet everyone."
		run.begin(scriptedagent.Finish("looked", "Looked at the greeting."))
		run.inState(1, repository.AttemptActive)

		first, second := run.seen("polish"), run.seen("polish")
		if first.Key != second.Key {
			t.Errorf("the keys of polish for two people who see the same Work Item = %q and %q, want one", first.Key, second.Key)
		}
		run.looks()
		run.starts("polish by two people", func() {
			run.accepted(clicked("polish", ala, first.Key, byAla), ala)
			run.accepted(clicked("polish", jan, second.Key, byJan), ala)
		}, "polish")
		run.wantEntry(entryHumanAction, ala, byAla)
		run.starts("polish with the key of before it ran", func() { run.accepted(clicked("polish", jan, second.Key, byJan), ala) })
		for _, entry := range run.conversation() {
			if strings.Contains(entry.Text, byJan) {
				t.Errorf("the conversation holds the entry %+v of the duplicate, want none", entry)
			}
		}

		again := run.seen("polish")
		if again.Key == first.Key {
			t.Errorf("the key of polish after it ran = %q, want another than before", again.Key)
		}
		run.looks()
		run.starts("polish by someone who sees that it ran", func() { run.accepted(clicked("polish", jan, again.Key, later), jan) }, "polish")
		run.wantEntry(entryHumanAction, jan, later)
	})

	actionScenario(t, "same-action-by-two-people-acts-once/at-once", actionFiles(), func(t *testing.T, run *actionRun) {
		run.begin(scriptedagent.Finish("looked", "Looked at the greeting."))
		run.inState(1, repository.AttemptActive)
		key := run.seen("polish").Key
		people := []configurabletarget.Person{ala, jan}
		results := make([]configurabletarget.ActionResult, len(people))
		run.looks()
		run.starts("polish by two people at once", func() {
			var clicks sync.WaitGroup
			for index, person := range people {
				clicks.Go(func() { results[index] = run.act(clicked("polish", person, key, "")) })
			}
			clicks.Wait()
		}, "polish")
		if results[0] != results[1] || !results[0].Accepted || !slices.Contains(people, results[0].By) {
			t.Fatalf("results of two people at once = %+v, want both accepted as the action of one of them", results)
		}
		if entries := len(run.entriesOf(entryHumanAction, ala)) + len(run.entriesOf(entryHumanAction, jan)); entries != 1 {
			t.Errorf("entries of the action = %d, want one: %+v", entries, run.conversation())
		}
	})

	actionScenario(t, "same-action-by-two-people-acts-once/resume", workflowFile(resumableWorkflow), func(t *testing.T, run *actionRun) {
		const byAla, byJan = "Call it welcome.txt.", "Call it hello.txt."
		run.begin(scriptedagent.Finish(baseline.OutcomeBlocked, "The file name needs a decision."))
		run.inState(1, repository.AttemptHumanHandoff)
		first, second := run.seen("resume"), run.seen("resume")
		run.Script(baseline.Developer, scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
		run.starts("resume by two people", func() {
			run.accepted(clicked("resume", ala, first.Key, byAla), ala)
			run.accepted(clicked("resume", jan, second.Key, byJan), ala)
		}, "development")
		run.starts("resume with the key of the Human Handoff that ended", func() { run.accepted(clicked("resume", jan, second.Key, byJan), ala) })
		run.wantResumed(ala, byAla)
		if attempts := run.attempts(); len(attempts) != 2 || attempts[1].State != repository.AttemptCompleted {
			t.Errorf("Attempts = %s, want one new Attempt, COMPLETED", described(attempts))
		}
		wantAbsent(t, "the duplicate's note", run.latestPrompt(), byJan)
	})
}

// same-action-by-two-people-acts-once, for messages (UI-Q10, Q12; M8 plan
// section 2.4): an agent waits for an answer. ala comments, answers, amends
// her answer, and steers through the core, and each submission arrives twice.
// Each is one entry of hers, and the agent gets the three inputs once. The
// same text under a new key is a new comment, and an answer to a round that
// nobody asked is refused.
func TestSameSubmissionActsOnce(t *testing.T) {
	t.Parallel()
	const (
		remark  = "The greeting is for the website."
		answer  = "In Polish."
		amended = "In Polish and in English."
		steer   = "Keep it to one line."
	)
	actionScenario(t, "same-action-by-two-people-acts-once/messages", actionFiles(), func(t *testing.T, run *actionRun) {
		run.begin(scriptedagent.Finish(baseline.OutcomeNeedsInput, "Which language?"))
		run.inState(1, repository.AttemptActive)
		if !slices.ContainsFunc(run.conversation(), func(entry configurabletarget.ConversationEntry) bool { return entry.Kind == "question round" }) {
			t.Fatalf("the conversation holds no question round: %+v", run.conversation())
		}

		run.starts("an answer to a round that nobody asked", func() {
			if result := run.act(configurabletarget.HumanAction{Kind: configurabletarget.ActionAnswer, Target: "R9", Text: answer, By: ala, Key: "answer-0"}); result.Accepted || result.Reason == "" {
				t.Errorf("an answer to R9 = %+v, want it refused with a reason", result)
			}
		})
		run.Script(baseline.Developer, scriptedagent.AssessInput("Ala chose the languages."), scriptedagent.Finish("looked", "Looked at the greeting."))
		run.starts("ala's messages", func() {
			for _, action := range []configurabletarget.HumanAction{
				{Kind: configurabletarget.ActionComment, Text: remark, Key: "comment-1"},
				{Kind: configurabletarget.ActionAnswer, Target: "R1", Text: answer, Key: "answer-1"},
				{Kind: configurabletarget.ActionAmend, Target: "A1", Text: amended, Key: "amend-1"},
				{Kind: configurabletarget.ActionSteer, Text: steer, Key: "steer-1"},
			} {
				action.By = ala
				run.accepted(action, ala)
				run.accepted(action, ala)
			}
		}, "look")

		run.wantEntry(configurabletarget.EntryHumanMessage, ala, remark)
		// These reference their record instead of holding the text (M8 plan
		// section 2.2), which the prompt shows.
		for _, kind := range []configurabletarget.EntryKind{"answer", "amendment", "steering"} {
			run.wantEntry(kind, ala, "")
		}
		prompt := run.latestPrompt()
		if delivered := regexp.MustCompile(`(?m)^- Human input (\S+)`).FindAllString(prompt, -1); len(delivered) != 3 {
			t.Errorf("the Turn after ala's messages is delivered the inputs %q, want the answer, its amendment, and the steering, each once:\n%s", delivered, prompt)
		}
		for _, text := range []string{remark, answer, amended, steer} {
			wantSaid(t, prompt, text, ala.Name)
		}

		run.accepted(configurabletarget.HumanAction{Kind: configurabletarget.ActionComment, Text: remark, By: ala, Key: "comment-2"}, ala)
		if entries := run.entriesOf(configurabletarget.EntryHumanMessage, ala); len(entries) != 2 {
			t.Errorf("messages by ala = %+v, want two after she sent the comment again under a new key", entries)
		}
	})
}

// resume-note-reaches-agent (UI-Q40; M8 plan section 2.4): ala resumes a
// Human Handoff with a note, and the next Turn gets it as said by her, in a
// Stage without inputs, so through the resume context alone. The note is in
// the conversation once. After the next Human Handoff jan resumes without
// a note, and that Turn does not get ala's again.
func TestResumeNoteReachesAgent(t *testing.T) {
	t.Parallel()
	const note = "Call the file welcome.txt."
	actionScenario(t, "resume-note-reaches-agent/note", workflowFile(resumableWorkflow), func(t *testing.T, run *actionRun) {
		run.begin(scriptedagent.Finish(baseline.OutcomeBlocked, "The file name needs a decision."))
		run.inState(1, repository.AttemptHumanHandoff)

		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "The wording needs a decision."))
		run.starts("resume with a note", func() { run.accepted(clicked("resume", ala, run.seen("resume").Key, note), ala) }, "development")
		wantSaid(t, run.latestPrompt(), note, ala.Name)
		run.wantResumed(ala, note)
		run.inState(2, repository.AttemptHumanHandoff)

		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "The licence needs a decision."))
		run.starts("resume without a note", func() { run.accepted(clicked("resume", jan, run.seen("resume").Key, ""), jan) }, "development")
		wantAbsent(t, "the note of the earlier resume", run.latestPrompt(), note)
		run.inState(3, repository.AttemptHumanHandoff)
	})

	// On GitHub, omnigrex:run stays the resume action, and a comment is the
	// note: here on the Change Proposal's Pull Request, whose description
	// alice replaced, so that Omnigrex's marker is gone.
	actionScenario(t, "resume-note-reaches-agent/on-pull-request", actionFiles(), func(t *testing.T, run *actionRun) {
		number := run.begin(scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."), scriptedagent.Finish("opened", "Added the greeting."))
		pull := run.proposal()
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "The file name needs a decision."))
		run.starts("the label "+polishActionLabel, func() { run.AddLabel(run.bob, number, polishActionLabel) }, "polish")
		run.inState(1, repository.AttemptHumanHandoff)
		run.must(run.GitHub().EditPullRequestBody(run.alice, pull, "Alice explains it herself."))
		run.Step()

		run.looks()
		run.starts("omnigrex:run on the Pull Request without Omnigrex's marker", func() {
			run.Comment(run.bob, pull, note)
			run.AddLabel(run.bob, pull, legacyStartLabel)
		}, "polish")
		wantSaid(t, run.latestPrompt(), note, "bob")
		run.inState(2, repository.AttemptActive)
	})
}
