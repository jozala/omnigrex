package configurabletarget_test

// M8 slice S8 "Structured questions" (M8 plan sections 2.9 and 4.1; design
// record UI-Q9, Q39, Q42). The scenarios run on every target of the stored
// conversation (memory, and postgres in the integration tier). They are
// written from the plan and the record before the implementation, and assert
// what a text says, not its exact wording.
//
// Expected behaviour of the targets:
//
//   - A question of request_clarification takes optional options, each with
//     an id and a label, and an optional recommended, the ID of one of them.
//     A round whose recommendation names no option of its question, or whose
//     question has two options with one ID, is rejected like every other
//     invalid round: a result that is no tool error, with the status
//     rejected, the publication not_applied, a reason, the one-based
//     question_index, and the next_action correct_arguments_new_operation.
//     Nothing of it is published.
//   - GitHub shows the round as Markdown: each question with its options as
//     a list, in their order, the recommended one marked with a word that
//     starts with recommend.
//   - The core operation (configurabletarget.AnswerRound) answers each
//     question with a chosen option, free text, or both, or the whole round
//     with one free text. One submission is one answer. On GitHub
//     /omnigrex answer R1 stays one free text, which Omnigrex does not
//     interpret.
//   - Agents see an answer to single questions with each question, the
//     option chosen for it by its label, and what was written; and after
//     them the questions left open, said to be so (openNotice).
//   - Agents see the round itself with its options by their labels and with
//     the recommendation, because "as you recommend" is a free-text answer.

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/coordinator/workitem"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// questionsWorkflow may ask and wait for the answer, which its label shows.
const questionsWorkflow = "version: 1\n" + formerDefaultStates + `stages:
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
`

// askedOption and askedQuestion are the arguments of request_clarification
// that S8 names.
type askedOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type askedQuestion struct {
	ID          string        `json:"id"`
	Body        string        `json:"body"`
	Options     []askedOption `json:"options,omitempty"`
	Recommended string        `json:"recommended,omitempty"`
}

// greetingRound asks with options and a recommendation, which is not the
// first option, with options alone, and without options. No ID, body, or
// label holds another one, so a text that holds one says it.
var greetingRound = []askedQuestion{
	{ID: "q-language", Body: "Which tongue should the greeting use?", Recommended: "en", Options: []askedOption{{"pl", "Polish with diacritics"}, {"en", "Plain English"}, {"de", "Formal German"}}},
	{ID: "q-tone", Body: "How should it sound?", Options: []askedOption{{"warm", "Warm and personal"}, {"dry", "Short and dry"}}},
	{ID: "q-file", Body: "What is the file called?"},
	{ID: "q-place", Body: "Where does the link to it go?", Options: []askedOption{{"readme", "Into the README"}, {"guide", "Into the contributor guide"}}},
	{ID: "q-licence", Body: "Under which terms is it published?", Options: []askedOption{{"mit", "MIT terms"}, {"cc0", "Public domain"}}},
}

// mariusz is a person of the UI, whom Omnigrex never maps to a GitHub user
// (UI-Q18).
var mariusz = configurabletarget.Person{Kind: configurabletarget.PersonOmnigrexUser, Name: "Mariusz", ExternalID: "user-17"}

// jsonOf is value as decoded JSON.
func jsonOf(t *testing.T, value any) any {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var decoded any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}

// askRound requests a clarification round of questions.
func askRound(t *testing.T, questions []askedQuestion) scriptedagent.Intent {
	t.Helper()
	return scriptedagent.Invoke(mcp.ToolRequestClarification, map[string]any{"questions": jsonOf(t, questions)})
}

// questionRun is a conversationRun on the Issue number, whose question rounds
// a person can answer through the core.
type questionRun struct {
	*conversationRun
	observed *configurabletarget.Intake
	number   int
}

// questionScenario runs play as the scenario name on every target, each on a
// new Run of questionsWorkflow with an Issue that is not bound yet.
func questionScenario(t *testing.T, name string, play func(t *testing.T, run *questionRun)) {
	t.Helper()
	t.Run(name, func(t *testing.T) {
		for target, build := range conversationTargets {
			t.Run(target, func(t *testing.T) {
				run := &questionRun{}
				run.conversationRun = newConversationRun(t, func(t *testing.T, observed *configurabletarget.Intake) (scenario.TargetFactory, func() repository.Repositories) {
					run.observed = observed
					return build(t, observed)
				}, workflowFile(questionsWorkflow))
				run.number = run.openIssueAfter(run.GitHub(), 0, "Add a greeting", "Greet new contributors.")
				play(t, run)
			})
		}
	})
}

// asks plays the first Turn, which asks questions and waits, and returns the
// body of the comment with the round. It stops the test unless the round was
// published and the Work Item waits for the answer.
func (run *questionRun) asks(questions []askedQuestion) string {
	run.t.Helper()
	run.Script(baseline.Developer, askRound(run.t, questions), scriptedagent.Finish("waiting", "Asked about the greeting."))
	run.bind(run.GitHub(), run.number, bindingLabelX)
	settle(run.Run)
	return run.published(0)
}

// published returns the body of the comment with the round R1, after checking
// that the request numbered at of the Developer published it and that the
// Work Item waits. Otherwise it stops the test.
func (run *questionRun) published(at int) string {
	run.t.Helper()
	calls := toolResults(run.Run, baseline.Developer, mcp.ToolRequestClarification)
	if len(calls) <= at || calls[at].Status != scriptedagent.Succeeded || !strings.Contains(calls[at].Text, `"reference":"R1"`) {
		run.t.Fatalf("request_clarification = %+v, want request %d to publish the round R1 with its options (UI-Q9)", calls, at+1)
	}
	var rounds []string
	for _, body := range omnigrexCommentsOn(run.t, run.Run, run.number) {
		if strings.Contains(body, "/omnigrex answer R") {
			rounds = append(rounds, body)
		}
	}
	if len(rounds) != 1 || !strings.Contains(rounds[0], "/omnigrex answer R1") {
		run.t.Fatalf("comments with a question round = %q, want R1 alone", rounds)
	}
	run.wantWaiting()
	return rounds[0]
}

// wantWaiting stops the test unless one Turn ran and its Stage waits for a
// person.
func (run *questionRun) wantWaiting() {
	run.t.Helper()
	if turns, labels := len(run.AgentTurns()), issueLabelsOf(run.Run); turns != 1 || !slices.Contains(labels, waitingLabel) {
		run.t.Fatalf("Turns = %d and labels = %q, want one Turn that waits for the answer", turns, labels)
	}
}

// entriesOf are the entries of kind that a result of list_conversation holds.
func entriesOf(t *testing.T, result string, kind repository.EntryKind) []workitem.Entry {
	t.Helper()
	var listed struct {
		Entries []workitem.Entry `json:"entries"`
	}
	if err := json.Unmarshal([]byte(result), &listed); err != nil {
		t.Fatalf("list_conversation = %q: %v", result, err)
	}
	return slices.DeleteFunc(listed.Entries, func(entry workitem.Entry) bool { return !strings.EqualFold(entry.Kind, string(kind)) })
}

// answered plays the Turn that the answer continues, in which the agent reads
// what it was given, and returns the text of the answer as the agent sees it
// in the conversation. It checks that the answer is one entry by author
// without a text of its own (UI-Q7), that the prompt reports the same text
// with its author, and that the agent still sees the round as it was asked.
func (run *questionRun) answered(author configurabletarget.Person, answer func()) string {
	run.t.Helper()
	t := run.t
	record := func(collection string) scriptedagent.Intent {
		return scriptedagent.Read(mcp.ToolGetCollaborationRecord, map[string]any{"collection": collection, "index": 0})
	}
	run.Script(baseline.Developer,
		scriptedagent.Read(listConversation, nil), record("human_input"), record("clarification_history"),
		scriptedagent.AssessInputUnresolved("Read the answer."),
		scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."),
		scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
	answer()
	run.Step()
	settle(run.Run)
	if turns, labels := len(run.AgentTurns()), issueLabelsOf(run.Run); turns != 2 || slices.Contains(labels, waitingLabel) {
		t.Fatalf("Turns = %d and labels = %q, want the one answer to continue the Stage in one more Turn", turns, labels)
	}

	var stored []configurabletarget.ConversationEntry
	for _, entry := range run.conversation() {
		if entry.Kind == "answer" {
			stored = append(stored, entry)
		}
	}
	if len(stored) != 1 || stored[0].Author != author || stored[0].Text != "" {
		t.Errorf("stored answers = %+v, want one by %+v that references its record (UI-Q7, Q39)", stored, author)
	}

	listed := run.succeeded(baseline.Developer, listConversation, 0)
	if listed == "" {
		t.FailNow()
	}
	rounds, answers := entriesOf(t, listed, repository.EntryQuestions), entriesOf(t, listed, repository.EntryAnswer)
	if len(rounds) != 1 || len(answers) != 1 {
		t.Fatalf("list_conversation shows the rounds %+v and the answers %+v, want one of each", rounds, answers)
	}
	wantRoundShown(t, rounds[0].Text, greetingRound)
	wantAttributedAs(t, "the answer", run.AgentTurns()[1].Prompt, answers[0].Text, author.Name, kindHuman)

	var asked struct {
		Reference string `json:"reference"`
		Questions any    `json:"questions"`
	}
	if err := json.Unmarshal([]byte(run.recordContent(1)), &asked); err != nil {
		t.Fatal(err)
	}
	if want := jsonOf(t, greetingRound); asked.Reference != "R1" || !reflect.DeepEqual(asked.Questions, want) {
		t.Errorf("the record of the round %s holds the questions\n%v\nwant them as they were asked\n%v", asked.Reference, asked.Questions, want)
	}
	return answers[0].Text
}

// recordContent is the whole record that the call of get_collaboration_record
// numbered at returned.
func (run *questionRun) recordContent(at int) string {
	run.t.Helper()
	var page collaboration.RecordPage
	if result := run.succeeded(baseline.Developer, mcp.ToolGetCollaborationRecord, at); result == "" {
		run.t.FailNow()
	} else if err := json.Unmarshal([]byte(result), &page); err != nil || page.NextOffset != nil || page.Total != 1 {
		run.t.Fatalf("get_collaboration_record = %s (%v), want the one record whole", result, err)
	}
	return page.Content
}

// recommendation matches the mark of a recommended option.
var recommendation = regexp.MustCompile(`(?i)\brecommend`)

// wantRoundShown checks that text, in which an agent sees a round, holds
// every question with its options by their labels, in order, and marks the
// recommended option, on its line, and nothing else.
func wantRoundShown(t *testing.T, text string, questions []askedQuestion) {
	t.Helper()
	var parts, recommended []string
	for _, question := range questions {
		parts = append(parts, question.Body)
		for _, option := range question.Options {
			parts = append(parts, option.Label)
			if option.ID == question.Recommended {
				recommended = append(recommended, option.Label)
			}
		}
	}
	wantInOrder(t, "the round as the agent sees it", text, parts...)
	var marked []string
	for line := range strings.Lines(text) {
		if recommendation.MatchString(line) {
			marked = append(marked, line)
		}
	}
	if len(marked) != len(recommended) {
		t.Errorf("the agent sees the recommendations %q, want one for each of %q:\n%s", marked, recommended, text)
		return
	}
	for index, label := range recommended {
		if !strings.Contains(marked[index], label) {
			t.Errorf("the agent sees the recommendation %q, want it at %q (UI-Q9)", marked[index], label)
		}
	}
}

// listItem matches an item of a Markdown list.
var listItem = regexp.MustCompile(`^\s*(?:[-*+]|\d+[.)])\s+\S`)

// round-renders-options-and-recommendation (UI-Q9; M8 plan section 2.9): the
// Developer asks one round of questions with and without options. The comment
// on the Issue shows each question, in order. The items of the list below a
// question are its options, each with its whole label, in order, and the
// recommended one alone is marked; a question without options has no list. The
// round is still answered with the one command /omnigrex answer R1.
func TestRoundRendersOptionsAndRecommendation(t *testing.T) {
	t.Parallel()
	questionScenario(t, "round-renders-options-and-recommendation", func(t *testing.T, run *questionRun) {
		body := run.asks(greetingRound)
		var parts []string
		for _, question := range greetingRound {
			parts = append(parts, question.Body)
		}
		wantInOrder(t, "the comment with the round", body, append(parts, "/omnigrex answer R1")...)
		if t.Failed() {
			return
		}
		for index, question := range greetingRound {
			_, section, _ := strings.Cut(body, question.Body)
			next := "/omnigrex answer R1"
			if index+1 < len(greetingRound) {
				next = greetingRound[index+1].Body
			}
			section, _, _ = strings.Cut(section, next)
			// The last line is the beginning of the next question's.
			lines := strings.Split(section, "\n")
			items := slices.DeleteFunc(lines[:len(lines)-1], func(line string) bool { return !listItem.MatchString(line) })
			if len(items) != len(question.Options) {
				t.Errorf("the list of %s = %q, want an item for each of its %d options (UI-Q9):\n%s", question.ID, items, len(question.Options), body)
				continue
			}
			for at, option := range question.Options {
				if !strings.Contains(items[at], option.Label) {
					t.Errorf("option %d of %s is shown as %q, want its label %q", at+1, question.ID, items[at], option.Label)
				}
				if marked := recommendation.MatchString(items[at]); marked != (option.ID == question.Recommended) {
					t.Errorf("the option %q of %s is marked as recommended: %t, want %t", items[at], question.ID, marked, !marked)
				}
			}
		}
	})
}

// invalid-options-are-rejected (UI-Q9; M8 plan section 2.9): the Developer
// asks with a recommendation that names no option of its question, though it
// names one of another; with a recommendation and no options; and with two
// options of one ID. Each is rejected with the question that is wrong and a
// reason that tells an unknown recommendation from a duplicate option. The
// corrected request, with the same question IDs, publishes the one round.
func TestInvalidOptionsAreRejected(t *testing.T) {
	t.Parallel()
	invalid := func(at int, change func(question *askedQuestion)) []askedQuestion {
		questions := slices.Clone(greetingRound)
		change(&questions[at])
		return questions
	}
	rounds := []struct {
		what      string
		questions []askedQuestion
		index     int
	}{
		{"a recommendation of another question's option", invalid(1, func(question *askedQuestion) { question.Recommended = "en" }), 2},
		{"a recommendation without options", invalid(2, func(question *askedQuestion) { question.Recommended = "txt" }), 3},
		{"two options with one ID", invalid(3, func(question *askedQuestion) {
			question.Options = []askedOption{{"readme", "Into the README"}, {"readme", "Into the contributor guide"}}
		}), 4},
	}
	questionScenario(t, "invalid-options-are-rejected", func(t *testing.T, run *questionRun) {
		var script []scriptedagent.Intent
		for _, round := range rounds {
			script = append(script, askRound(t, round.questions))
		}
		run.Script(baseline.Developer, append(script, askRound(t, greetingRound), scriptedagent.Finish("waiting", "Asked about the greeting."))...)
		run.bind(run.GitHub(), run.number, bindingLabelX)
		settle(run.Run)

		calls := toolResults(run.Run, baseline.Developer, mcp.ToolRequestClarification)
		if len(calls) < len(rounds) {
			t.Fatalf("request_clarification calls = %+v, want %d", calls, len(rounds)+1)
		}
		var reasons []string
		for index, round := range rounds {
			call := calls[index]
			var result struct {
				Status        string `json:"status"`
				Publication   string `json:"publication"`
				Reason        string `json:"reason"`
				QuestionIndex int    `json:"question_index"`
				NextAction    string `json:"next_action"`
			}
			if err := json.Unmarshal([]byte(call.Text), &result); err != nil || call.Status != scriptedagent.Succeeded {
				t.Errorf("%s: request_clarification = %s %q, want a rejection that the agent can act on", round.what, call.Status, call.Text)
				continue
			}
			if result.Status != "rejected" || result.Publication != "not_applied" || result.Reason == "" || result.QuestionIndex != round.index ||
				result.NextAction != "correct_arguments_new_operation" {
				t.Errorf("%s: request_clarification = %s, want question %d rejected with a reason, for the agent to correct", round.what, call.Text, round.index)
			}
			reasons = append(reasons, result.Reason)
		}
		if len(reasons) == len(rounds) && (reasons[0] == reasons[2] || reasons[1] == reasons[2]) {
			t.Errorf("reasons = %q, want a duplicate option told from a recommendation that names no option", reasons)
		}
		run.published(len(rounds))
		if asked := slices.DeleteFunc(run.summary(), func(line string) bool { return !strings.HasPrefix(line, "question round") }); len(asked) != 1 {
			t.Errorf("question rounds of the conversation = %q, want the corrected one alone", asked)
		}
	})
}

// openNotice matches what says that questions were left open.
var openNotice = regexp.MustCompile(`(?i)\bunanswered\b|\b(?:not|never|without an|no) answer(?:ed)?\b|\b(?:left|still|remains?) open\b|\bopen questions?\b`)

// option-answer-reaches-agent (UI-Q9, Q39; M8 plan section 2.9): Mariusz
// answers the round in one submission through the core: an option other than
// the recommended one, an option with a note, free text to a question without
// options, and free text instead of the options; one question he leaves open.
// The submission is one answer, which continues the waiting Stage once. The
// agent sees each chosen option by its label at its question, every note, and
// no option that was not chosen, and that the last question was left open.
//
// Before, the same submission with an option of another question, and with a
// question that the round does not have, is refused with a reason, and
// neither changes anything.
func TestOptionAnswerReachesAgent(t *testing.T) {
	t.Parallel()
	const (
		note   = "Keep one exclamation mark."
		file   = "Call it welcome.txt."
		place  = "Neither, link it from the website."
		option = "Polish with diacritics"
		noted  = "Warm and personal"
	)
	questionScenario(t, "option-answer-reaches-agent", func(t *testing.T, run *questionRun) {
		run.asks(greetingRound)
		submission := func(key string, first configurabletarget.QuestionAnswer) configurabletarget.RoundAnswer {
			return configurabletarget.RoundAnswer{Round: "R1", By: mariusz, Key: key, Questions: []configurabletarget.QuestionAnswer{
				first, {Question: "q-tone", Option: "warm", Text: note}, {Question: "q-file", Text: file}, {Question: "q-place", Text: place},
			}}
		}
		before := run.summary()
		for index, wrong := range []configurabletarget.QuestionAnswer{{Question: "q-language", Option: "dry"}, {Question: "q-colour", Text: "Blue."}} {
			result, err := configurabletarget.AnswerRound(t.Context(), run.observed, "W-1", submission(fmt.Sprintf("wrong-%d", index+1), wrong))
			run.must(err)
			if result.Accepted || result.Reason == "" {
				t.Errorf("the answer with %+v = %+v, want it refused with a reason", wrong, result)
			}
			run.Step()
			settle(run.Run)
			run.wantWaiting()
			if after := run.summary(); !slices.Equal(after, before) {
				t.Errorf("the conversation after the refused answer = %q, want it unchanged: %q", after, before)
			}
		}

		text := run.answered(mariusz, func() {
			result, err := configurabletarget.AnswerRound(t.Context(), run.observed, "W-1",
				submission("answer-1", configurabletarget.QuestionAnswer{Question: "q-language", Option: "pl"}))
			run.must(err)
			if !result.Accepted {
				t.Fatalf("the answer = %+v, want it accepted although it leaves a question open (UI-Q39)", result)
			}
		})
		rest := text
		for index, given := range [][]string{{option}, {noted, note}, {file}, {place}} {
			question := greetingRound[index]
			at := namedAt(rest, question)
			if at < 0 {
				t.Fatalf("the answer that the agent sees does not name %s after the questions before it:\n%s", question.ID, text)
			}
			rest = rest[at:]
			for _, part := range given {
				_, after, found := strings.Cut(rest, part)
				if next := namedAt(rest, greetingRound[index+1]); !found || next >= 0 && next < len(rest)-len(after) {
					t.Fatalf("the agent does not see %q as the answer to %s (UI-Q9):\n%s", part, question.ID, text)
				}
				rest = after
			}
		}
		for _, question := range greetingRound {
			for _, other := range question.Options {
				if other.Label != option && other.Label != noted && strings.Contains(text, other.Label) {
					t.Errorf("the agent sees %q in the answer, which was not chosen:\n%s", other.Label, text)
				}
			}
		}
		if answered := strings.TrimSuffix(text, rest); openNotice.MatchString(answered) {
			t.Errorf("the agent is told %q before the open question", openNotice.FindString(answered))
		}
		if namedAt(rest, greetingRound[4]) < 0 || !openNotice.MatchString(rest) {
			t.Errorf("the agent is not told that q-licence was left open:\n%s", text)
		}
		record := run.recordContent(0)
		for _, part := range []string{option, noted, note, file, place} {
			if !strings.Contains(record, part) {
				t.Errorf("the record of the answer does not hold %q, want the chosen options by their labels: %s", part, record)
			}
		}
	})
}

// namedAt is where text first names question by its ID or its body, or -1.
func namedAt(text string, question askedQuestion) int {
	id, body := strings.Index(text, question.ID), strings.Index(text, question.Body)
	if id < 0 || body >= 0 && body < id {
		return body
	}
	return id
}

// free-text-answers-whole-round (UI-Q9; M8 plan section 2.9): one free text
// answers the whole round, once by alice's /omnigrex answer R1 on the Issue
// and once by Mariusz through the core. It names the recommendation, an
// option by its ID, and a file. The agent gets exactly that text to
// interpret: Omnigrex translates no option and calls no question open. The
// agent sees the round with its options and the recommendation beside it.
func TestFreeTextAnswersWholeRound(t *testing.T) {
	t.Parallel()
	const text = "As you recommend for the first one.\ndry, and call it welcome.txt; the rest is up to you."
	for surface, answer := range map[string]struct {
		author func(run *questionRun) configurabletarget.Person
		send   func(t *testing.T, run *questionRun)
	}{
		"github": {
			func(run *questionRun) configurabletarget.Person {
				return configurabletarget.Person{Kind: configurabletarget.PersonGitHubUser, Name: run.alice.Login, ExternalID: fmt.Sprint(run.alice.ID)}
			},
			func(_ *testing.T, run *questionRun) { run.Comment(run.alice, run.number, "/omnigrex answer R1\n"+text) },
		},
		"core": {
			func(*questionRun) configurabletarget.Person { return mariusz },
			func(t *testing.T, run *questionRun) {
				result, err := configurabletarget.AnswerRound(t.Context(), run.observed, "W-1", configurabletarget.RoundAnswer{Round: "R1", Text: text, By: mariusz, Key: "answer-1"})
				run.must(err)
				if !result.Accepted {
					t.Fatalf("the answer = %+v, want it accepted", result)
				}
			},
		},
	} {
		t.Run(surface, func(t *testing.T) {
			questionScenario(t, "free-text-answers-whole-round", func(t *testing.T, run *questionRun) {
				run.asks(greetingRound)
				if shown := run.answered(answer.author(run), func() { answer.send(t, run) }); shown != text {
					t.Errorf("the agent sees the answer %q, want exactly %q (UI-Q9)", shown, text)
				}
				var record struct {
					Body string `json:"body"`
				}
				if err := json.Unmarshal([]byte(run.recordContent(0)), &record); err != nil || record.Body != text {
					t.Errorf("the record of the answer holds %q (%v), want exactly %q", record.Body, err, text)
				}
			})
		})
	}
}
