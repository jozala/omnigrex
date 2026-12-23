package configurabletarget_test

// M8 slice S2, scenarios added by the implementation step: the kinds of
// conversation entries (UI-Q7) that the acceptance scenarios of m8_s2_test.go
// do not name, and the text that Omnigrex adds to an Issue it opened.

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// kindsWorkflow may ask, wait for the answer, and stop for a human.
const kindsWorkflow = `version: 1
stages:
  development:
    profile: developer
    instructions: Implement the Work Item and open one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
      waiting:
        kind: needs_human_input
      blocked:
        kind: blocked
`

// summary names each entry of the conversation as "<kind> by <author>:
// <text>", without the text of an entry that references its record.
func (run *conversationRun) summary() []string {
	run.t.Helper()
	var lines []string
	for _, entry := range run.conversation() {
		line := string(entry.Kind) + " by " + entry.Author.Name
		if entry.Text != "" {
			line += ": " + entry.Text
		}
		lines = append(lines, line)
	}
	return lines
}

// conversation-holds-every-kind (UI-Q7): the start by a label, a question
// round, its answer, an amendment, a steering message, a refused command, an
// agent's message on the Change Proposal, an outcome summary, a Human Handoff,
// and the resume are entries of the one conversation, each once and by who
// said it. Omnigrex's receipts and its comment with the questions are none.
// A round, an input, an outcome, and a handoff keep their text in their
// record; list_conversation shows it.
func TestConversationHoldsEveryKind(t *testing.T) {
	t.Parallel()
	const (
		onProposal = "The greeting is in welcome.txt."
		reason     = "The licence of the greeting needs a decision."
	)
	conversationScenario(t, "conversation-holds-every-kind", workflowFile(kindsWorkflow), func(t *testing.T, run *conversationRun) {
		number := run.openIssueAfter(run.GitHub(), 0, "Add a greeting", "Greet new contributors.")
		run.Script(baseline.Developer,
			scriptedagent.Ask("language", baseline.Question),
			commentLive(run.Run, run.alice, number, "/omnigrex answer R1\nUse English."),
			commentLive(run.Run, run.alice, number, "/omnigrex amend A1\nUse Polish."),
			commentLive(run.Run, run.bob, number, "/omnigrex steer\nKeep it short."),
			commentLive(run.Run, run.bob, number, "/omnigrex answer R9\nYes."),
			scriptedagent.Finish("waiting", "Reading the answers."))
		run.Script(baseline.Developer,
			scriptedagent.AssessInput("The greeting is a short Polish one."),
			scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."),
			scriptedagent.Read(listConversation, nil),
			scriptedagent.Finish(baseline.OutcomeBlocked, reason))
		run.bind(run.GitHub(), number, bindingLabelX)
		settle(run.Run)
		run.Script(baseline.Developer,
			scriptedagent.Invoke("comment_on_pull_request", map[string]any{"body": onProposal}), scriptedagent.Retry(),
			scriptedagent.Read(listConversation, nil),
			scriptedagent.PublishChanges("Adds the licence."), scriptedagent.Finish(baseline.OutcomePublished, "Added it."))
		run.AdvanceClock(time.Minute)
		run.AddLabel(run.alice, number, legacyStartLabel)
		run.Step()
		settle(run.Run)

		got := run.summary()
		want := []string{
			"human action by bob: Started the Workflow x.",
			"question round by developer",
			"answer by alice",
			"amendment by alice",
			"steering by bob",
			"human message by bob: /omnigrex answer R9\nYes.",
			"refusal by Omnigrex",
			"outcome summary by developer",
			"outcome summary by developer",
			"Human Handoff notice by Omnigrex",
			"human action by alice: Resumed the work at the Stage development.",
			"agent message by developer: " + onProposal,
			"outcome summary by developer",
		}
		for index := range got {
			if strings.HasPrefix(got[index], "refusal by Omnigrex: ") {
				got[index] = "refusal by Omnigrex"
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("the conversation =\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
		}
		wantToolShows(t, listConversation, run.succeeded(baseline.Developer, listConversation, 0),
			[]string{baseline.Question, "Use English.", "Use Polish.", "Keep it short.", "answer R9", "Reading the answers."}, nil)
		wantToolShows(t, listConversation, run.succeeded(baseline.Developer, listConversation, 1), []string{reason, onProposal}, nil)
	})
}

// a-command-is-the-record-of-its-action (UI-Q7): the comment with the command
// that starts a Stage is one entry, the record of the action, with the ID and
// the text of the comment, and a label that asks for a Stage is another.
func TestAStageRequestIsAHumanAction(t *testing.T) {
	t.Parallel()
	const polish = "/omnigrex polish\nMake it shine."
	conversationScenario(t, "a-command-is-the-record-of-its-action", conversationFiles(), func(t *testing.T, run *conversationRun) {
		number := run.openIssueAfter(run.GitHub(), 0, "Add a greeting", "Greet new contributors.")
		run.look()
		run.look()
		run.look()
		run.bind(run.GitHub(), number, bindingLabelX)
		run.again(number, againLabel)
		run.Comment(run.alice, number, polish)
		run.Step()
		settle(run.Run)

		comment := run.commentsOn(number)[0]
		var actions []configurabletarget.ConversationEntry
		for _, entry := range run.conversation() {
			if entry.CommentID != 0 && entry.CommentID != comment.ID {
				t.Errorf("entry %+v, want alice's comment alone", entry)
			}
			if entry.Kind == "human action" {
				actions = append(actions, entry)
			}
		}
		if len(actions) != 3 || actions[1].Text != "Asked for the Stage look_again with the label work:again." || actions[1].Author.Name != "bob" ||
			actions[2].CommentID != comment.ID || actions[2].Text != polish || actions[2].Author.Name != baseline.Maintainer {
			t.Errorf("human actions = %+v, want the start, bob's label, and alice's command with its comment", actions)
		}
	})
}

// closing-is-a-human-action (UI-Q7): a person who closes and reopens the Issue
// leaves both in the conversation.
func TestClosingAndReopeningAreHumanActions(t *testing.T) {
	t.Parallel()
	conversationScenario(t, "closing-is-a-human-action", conversationFiles(), func(t *testing.T, run *conversationRun) {
		number := run.openIssueAfter(run.GitHub(), 0, "Add a greeting", "Greet new contributors.")
		run.look()
		run.bind(run.GitHub(), number, bindingLabelX)
		run.must(run.GitHub().CloseIssue(run.alice, number))
		run.Step()
		run.must(run.GitHub().ReopenIssue(run.bob, number))
		run.Step()
		settle(run.Run)

		var actions []string
		for _, line := range run.summary() {
			if action, found := strings.CutPrefix(line, "human action by "); found {
				actions = append(actions, action)
			}
		}
		if len(actions) != 3 || !strings.HasPrefix(actions[1], baseline.Maintainer+": Closed") || !strings.HasPrefix(actions[2], "bob: Reopened") {
			t.Errorf("human actions = %q, want the start, alice's closing, and bob's reopening", actions)
		}
	})
}

// what-omnigrex-adds-is-no-description (UI-Q5; M8 plan section 2.3): the
// "Started from" line and the marker of an Issue that Omnigrex opened reach
// neither the stored revision, nor the prompt, nor get_work_item, also after
// a human edited the description around them.
func TestWhatOmnigrexAddsToAnIssueIsNoDescription(t *testing.T) {
	t.Parallel()
	const (
		task   = "Write the greeting."
		edited = "Write the greeting in Polish."
	)
	added := regexp.MustCompile(`Started from|omnigrex:v1`)
	conversationScenario(t, "what-omnigrex-adds-is-no-description", conversationFiles(), func(t *testing.T, run *conversationRun) {
		client, token := developerClient(t, run.Run)
		_, err := client.CreateIssue(t.Context(), token, scenario.Owner, scenario.Repository, githubapi.CreateIssueRequest{
			Title: "Greeting", Body: task +
				"\n\n<!-- omnigrex:v1 workflow=70000000-0000-4000-8000-000000000001 operation=added -->" +
				"\n\nStarted from #7.\nDepends on #8." +
				"\n\n<!-- omnigrex:v1 workflow=70000000-0000-4000-8000-000000000001 operation=added:end -->" +
				"\n\n<!-- omnigrex:v1 workflow=70000000-0000-4000-8000-000000000001 operation=start-greeting -->",
		})
		run.must(err)
		run.look(scriptedagent.Read(getWorkItem, nil), scriptedagent.Hook(func(context.Context) error {
			body := issueBody(t, run.Run)
			return run.GitHub().EditIssueBody(run.bob, 1, strings.Replace(body, task, edited, 1))
		}))
		run.bind(run.GitHub(), 1, bindingLabelX)
		run.look(scriptedagent.Read(getWorkItem, nil))
		run.again(1, againLabel)

		item := run.storedWorkItems()[0]
		if len(item.Descriptions) != 2 || item.Descriptions[0].Text != task || item.Descriptions[1].Text != edited || item.Descriptions[1].Author.Name != "bob" {
			t.Errorf("descriptions = %+v, want %q by Omnigrex and %q by bob", item.Descriptions, task, edited)
		}
		for index, turn := range run.AgentTurns() {
			if found := added.FindString(turn.Prompt + run.succeeded(baseline.Developer, getWorkItem, index)); found != "" {
				t.Errorf("Turn %d is shown %q, which Omnigrex added to the Issue:\n%s", index+1, found, turn.Prompt)
			}
		}
	})
}
