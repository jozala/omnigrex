package configurabletarget_test

// M8 slice S8, answers to single questions as Human Actions (decision 0108):
// a repeated key, two people who answer one round, a crash between the accepted
// answer and its entry, and answers that their caller must not submit.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// answer submits questions to the round R1 of W-1 as by, under key.
func (run *questionRun) answer(by configurabletarget.Person, key string, questions ...configurabletarget.QuestionAnswer) (configurabletarget.AnswerResult, error) {
	return configurabletarget.AnswerRound(run.t.Context(), run.observed, "W-1", configurabletarget.RoundAnswer{Round: "R1", By: by, Key: key, Questions: questions})
}

// wantAccepted checks that the answer to questions is accepted.
func (run *questionRun) wantAccepted(by configurabletarget.Person, key string, questions ...configurabletarget.QuestionAnswer) {
	run.t.Helper()
	if result, err := run.answer(by, key, questions...); err != nil || result != (configurabletarget.AnswerResult{Accepted: true}) {
		run.t.Errorf("the answer of %s under %s = %+v, %v, want it accepted", by.Name, key, result, err)
	}
}

// inputs are the stored human inputs of W-1.
func (run *questionRun) inputs() []collaboration.Input {
	run.t.Helper()
	id, err := run.repositories().WorkItems.Numbered(run.t.Context(), 1)
	run.must(err)
	state, err := run.repositories().Collaboration.Get(run.t.Context(), id)
	run.must(err)
	return state.Inputs
}

// answersOf are the entries of answers in the conversation of W-1, by the name
// of their authors.
func (run *questionRun) answersOf() []string {
	run.t.Helper()
	var names []string
	for _, entry := range run.conversation() {
		if entry.Kind == "answer" {
			names = append(names, entry.Author.Name)
		}
	}
	return names
}

// continues plays the one Turn that the given answers continue, and returns
// its prompt.
func (run *questionRun) continues() string {
	run.t.Helper()
	run.Script(baseline.Developer, scriptedagent.AssessInputUnresolved("Read the answer."),
		scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."), scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
	run.Step()
	settle(run.Run)
	if turns := run.AgentTurns(); len(turns) != 2 {
		run.t.Fatalf("Turns = %d, want one more after the answers", len(turns))
	}
	return run.AgentTurns()[1].Prompt
}

// repeated-answer-acts-once (UI-Q12): answers that are refused leave the key
// free. Ala's then counts once, whoever repeats its key and whatever that says,
// also at the same time and after the work ended. A text that a store could
// not hold is made storable.
func TestARepeatedAnswerToQuestionsReturnsTheFirstResult(t *testing.T) {
	t.Parallel()
	const key = "answer-1"
	polish := configurabletarget.QuestionAnswer{Question: "q-language", Option: "pl", Text: "Keep\x00 it \xff."}
	english := configurabletarget.QuestionAnswer{Question: "q-language", Option: "en"}
	questionScenario(t, "repeated-answer-acts-once", func(t *testing.T, run *questionRun) {
		run.asks(greetingRound)
		for what, refused := range map[string]configurabletarget.RoundAnswer{
			"nothing":              {},
			"a blank text":         {Text: " \n"},
			"a blank answer":       {Questions: []configurabletarget.QuestionAnswer{{Question: "q-file", Text: " \x00"}}},
			"a question twice":     {Questions: []configurabletarget.QuestionAnswer{polish, english}},
			"answers and one text": {Questions: []configurabletarget.QuestionAnswer{polish}, Text: "As you recommend."},
		} {
			refused.Round, refused.By, refused.Key = "R1", ala, key
			if result, err := configurabletarget.AnswerRound(t.Context(), run.observed, "W-1", refused); err != nil || result.Accepted || result.Reason == "" {
				t.Errorf("an answer with %s = %+v, %v, want it refused with a reason", what, result, err)
			}
		}
		if inputs, answers := run.inputs(), run.answersOf(); len(inputs) != 0 || len(answers) != 0 {
			t.Errorf("the refused answers left the inputs %+v and entries by %q, want none", inputs, answers)
		}

		var submissions sync.WaitGroup
		for range 3 {
			submissions.Go(func() { run.wantAccepted(ala, key, polish) })
		}
		submissions.Wait()
		repeat := func() {
			t.Helper()
			run.wantAccepted(jan, key, english)
			run.wantAccepted(jan, key, configurabletarget.QuestionAnswer{Question: "q-colour", Text: "Blue."})
			run.wantAccepted(jan, key)
			want := []collaboration.QuestionAnswer{{QuestionID: "q-language", Option: "pl", Text: "Keep it \uFFFD."}}
			if inputs := run.inputs(); len(inputs) != 1 || inputs[0].Actor.Name != ala.Name || !reflect.DeepEqual(inputs[0].Answers, want) {
				t.Errorf("inputs = %+v, want ala's with %+v alone", inputs, want)
			}
			if answers := run.answersOf(); !slices.Equal(answers, []string{ala.Name}) {
				t.Errorf("entries of answers by %q, want one by ala", answers)
			}
		}
		repeat()
		run.continues()
		repeat()
		if result, err := run.answer(jan, "answer-2", english); err != nil || result.Accepted || result.Reason == "" {
			t.Errorf("a new answer once the work ended = %+v, %v, want it refused with a reason", result, err)
		}
	})
}

// two-people-answer-one-round (UI-Q9, Q39): ala and jan answer the same round
// at once, with different options for one question. Both answers count, each
// with its author, and one Turn gets both: it learns what each of them answered
// and left open, and Omnigrex chooses between them for nobody.
func TestTwoPeopleAnswerOneRound(t *testing.T) {
	t.Parallel()
	questionScenario(t, "two-people-answer-one-round", func(t *testing.T, run *questionRun) {
		run.asks(greetingRound)
		var submissions sync.WaitGroup
		submissions.Go(func() {
			run.wantAccepted(ala, "answer-ala", configurabletarget.QuestionAnswer{Question: "q-language", Option: "pl"})
		})
		submissions.Go(func() {
			run.wantAccepted(jan, "answer-jan", configurabletarget.QuestionAnswer{Question: "q-file", Text: "welcome.txt"}, configurabletarget.QuestionAnswer{Question: "q-language", Option: "de"})
		})
		submissions.Wait()

		prompt := run.continues()
		inputs := run.inputs()
		if len(inputs) != 2 {
			t.Fatalf("inputs = %+v, want one of each person", inputs)
		}
		for _, input := range inputs {
			answered, open, said := `"q-language"`, `"q-tone", "q-file", "q-place", "q-licence"`, `chose the option \"Polish with diacritics\"`
			if input.Actor.Name == jan.Name {
				answered, open, said = `"q-language", "q-file"`, `"q-tone", "q-place", "q-licence"`, `chose the option \"Formal German\"`
			}
			delivered := fmt.Sprintf("- Human input %s (id %s) answers round R1 (id %s, questions %s).\n  It leaves open the questions %s:", input.Reference, input.ID, input.RoundID, answered, open)
			if !strings.Contains(prompt, delivered) {
				t.Errorf("the prompt does not contain\n%s\nfor %s:\n%s", delivered, input.Actor.Name, prompt)
			}
			if !strings.Contains(prompt, said) {
				t.Errorf("the prompt does not say that %s %s:\n%s", input.Actor.Name, said, prompt)
			}
			wantSaid(t, prompt, said, input.Actor.Name)
		}
		answers := run.answersOf()
		slices.Sort(answers)
		if !slices.Equal(answers, []string{ala.Name, jan.Name}) {
			t.Errorf("entries of answers by %q, want one by each person", answers)
		}
	})
}

// amended-answer-settles-nothing-else (UI-Q9, Q39): ala answers one question of
// the round, the agent asks the round again, and ala amends her answer. The next
// Turn is told what she amends and which questions her answer left open, and
// that none of them is answered. In the history it reads her answer as the
// Turn before did, by its labels.
func TestTheAmendmentOfAnAnswerAnswersNoOtherQuestion(t *testing.T) {
	t.Parallel()
	questionScenario(t, "amended-answer-settles-nothing-else", func(t *testing.T, run *questionRun) {
		run.asks(greetingRound)
		run.Script(baseline.Developer, scriptedagent.AssessInput("Ala chose Polish."), askRound(t, greetingRound), scriptedagent.Finish("waiting", "Asked about the rest."))
		run.wantAccepted(ala, "answer-1", configurabletarget.QuestionAnswer{Question: "q-language", Option: "pl"})
		run.Step()
		settle(run.Run)
		if turns := len(run.AgentTurns()); turns != 2 {
			t.Fatalf("Turns = %d, want the one that asks again", turns)
		}

		run.Script(baseline.Developer, scriptedagent.Read(mcp.ToolGetCollaborationRecord, map[string]any{"collection": "human_input_history", "index": 0}),
			scriptedagent.AssessInput("Ala chose English."), scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
		amendment := configurabletarget.HumanAction{Kind: configurabletarget.ActionAmend, Target: "A1", Text: "English after all.", By: ala, Key: "amend-1"}
		if result, err := configurabletarget.HumanActionsOf(run.observed).Act(t.Context(), "W-1", amendment); err != nil || !result.Accepted {
			t.Fatalf("the amendment = %+v, %v, want it accepted", result, err)
		}
		run.Step()
		settle(run.Run)
		inputs, turns := run.inputs(), run.AgentTurns()
		if len(inputs) != 2 || len(turns) != 3 {
			t.Fatalf("inputs = %+v and Turns = %d, want the answer, its amendment, and one Turn that gets it", inputs, len(turns))
		}
		want := fmt.Sprintf("\n- Human input A2 (id %s) amends A1 of round R1 (id %s).\n"+
			`  A1 left open the questions "q-tone", "q-file", "q-place", "q-licence": this amendment does not settle them unless what the person wrote does.`+"\n", inputs[1].ID, inputs[0].RoundID)
		if prompt := turns[2].Prompt; !strings.Contains(prompt, want) || strings.Contains(prompt, " answers round ") {
			t.Errorf("the prompt does not say\n%s\nor names questions as answered:\n%s", want, prompt)
		}
		var earlier collaboration.Input
		run.must(json.Unmarshal([]byte(run.recordContent(0)), &earlier))
		open := []string{"q-tone", "q-file", "q-place", "q-licence"}
		if earlier.ID != inputs[0].ID || !strings.HasPrefix(earlier.Body, `Question "q-language": chose the option "Polish with diacritics".`) || !slices.Equal(earlier.OpenQuestions, open) || earlier.Answers != nil {
			t.Errorf("the record of the earlier answer = %+v, want its text by labels and the open questions %q", earlier, open)
		}
	})
}

// stoppedAfterInput fails every read of the collaboration after it accepted a
// human input while armed, as if Omnigrex stopped there.
type stoppedAfterInput struct {
	repository.Collaboration
	armed, stopped bool
}

var errAfterInput = errors.New("Omnigrex stopped")

func (stops *stoppedAfterInput) AdmitHumanInput(ctx context.Context, input collaboration.HumanInput) (collaboration.Receipt, error) {
	receipt, err := stops.Collaboration.AdmitHumanInput(ctx, input)
	stops.stopped = stops.armed && receipt.ResponseID != ""
	return receipt, err
}

func (stops *stoppedAfterInput) Get(ctx context.Context, workItem string) (collaboration.State, error) {
	if stops.stopped {
		return collaboration.State{}, errAfterInput
	}
	return stops.Collaboration.Get(ctx, workItem)
}

// answer-without-its-entry (UI-Q12, Q42): Omnigrex stops after it accepted
// ala's answer and before it recorded the entry. The agent still gets the
// answer, once. When jan repeats the submission after the work ended, the
// conversation gets the one entry, which is ala's.
func TestARepeatedAnswerCompletesItsEntry(t *testing.T) {
	t.Parallel()
	for target, build := range inputTargets {
		t.Run(target, func(t *testing.T) {
			stops, run := &stoppedAfterInput{}, &questionRun{}
			run.conversationRun = newConversationRun(t, func(t *testing.T, observed *configurabletarget.Intake) (scenario.TargetFactory, func() repository.Repositories) {
				run.observed = observed
				return build(t, observed, func(own repository.Collaboration) repository.Collaboration {
					stops.Collaboration = own
					return stops
				})
			}, workflowFile(questionsWorkflow))
			run.number = run.openIssueAfter(run.GitHub(), 0, "Add a greeting", "Greet new contributors.")
			run.asks(greetingRound)

			polish := configurabletarget.QuestionAnswer{Question: "q-language", Option: "pl"}
			stops.armed = true
			if result, err := run.answer(ala, "answer-1", polish); !errors.Is(err, errAfterInput) || result.Accepted {
				t.Fatalf("the answer after which Omnigrex stopped = %+v, %v, want the failure", result, err)
			}
			stops.armed, stops.stopped = false, false
			if answers := run.answersOf(); len(answers) != 0 {
				t.Fatalf("entries of answers by %q after the stop, want none yet", answers)
			}

			if prompt := run.continues(); strings.Count(prompt, "- Human input ") != 1 || !strings.Contains(prompt, ", questions \"q-language\").\n  It leaves open the questions \"q-tone\", \"q-file\", \"q-place\", \"q-licence\":") {
				t.Errorf("the prompt does not deliver ala's one answer:\n%s", prompt)
			}
			run.wantAccepted(jan, "answer-1", polish)
			run.wantAccepted(ala, "answer-1", polish)
			if answers := run.answersOf(); !slices.Equal(answers, []string{ala.Name}) {
				t.Errorf("entries of answers by %q, want one by ala", answers)
			}
			if inputs := run.inputs(); len(inputs) != 1 {
				t.Errorf("inputs = %+v, want ala's alone", inputs)
			}
		})
	}
}

// Answers to questions with another action than an answer are a failure of the
// caller, which must not lose them, and do nothing.
func TestOnlyAnAnswerTakesAnswersToQuestions(t *testing.T) {
	t.Parallel()
	composed := &composition{}
	run, maintainer, issue := composedRun(t, composed, workflowFile(questionsWorkflow))
	run.Script(baseline.Developer, askRound(t, greetingRound), scriptedagent.Finish("waiting", "Asked about the greeting."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	settle(run)
	id, core := composedWorkItem(t, composed).ID, composed.coordinator()
	submission := coordinator.Submission{
		By: repository.Person{Kind: repository.PersonOmnigrexUser, Name: "ala", ExternalID: "ala"}, Key: "the-key", Text: "Go on.",
		Answers: []collaboration.QuestionAnswer{{QuestionID: "q-language", Option: "pl"}},
	}
	for action, act := range map[string]func() (coordinator.ActionResult, error){
		"steer": func() (coordinator.ActionResult, error) {
			return core.GiveInput(t.Context(), id, coordinator.ActionSteer, "", submission)
		},
		"amend": func() (coordinator.ActionResult, error) {
			return core.GiveInput(t.Context(), id, coordinator.ActionAmend, "A1", submission)
		},
		"comment": func() (coordinator.ActionResult, error) { return core.Comment(t.Context(), id, submission) },
		"resume":  func() (coordinator.ActionResult, error) { return core.ResumeWork(t.Context(), id, submission) },
		"action":  func() (coordinator.ActionResult, error) { return core.RunAction(t.Context(), id, "polish", submission) },
		"review": func() (coordinator.ActionResult, error) {
			return core.SubmitReview(t.Context(), id, submission, repository.Review{Verdict: definition.ReviewApproved})
		},
	} {
		if result, err := act(); !errors.Is(err, repository.ErrInvalid) || result != (coordinator.ActionResult{}) {
			t.Errorf("%s with answers to questions = %+v, %v, want ErrInvalid", action, result, err)
		}
	}
	// The core repairs the texts of its own copy of the answers.
	repaired := coordinator.Submission{By: submission.By, Key: "the-key", Answers: []collaboration.QuestionAnswer{{QuestionID: "q-colour", Text: "Blue\x00."}}}
	if result, err := core.GiveInput(t.Context(), id, coordinator.ActionAnswer, "R1", repaired); err != nil || result.Accepted || repaired.Answers[0].Text != "Blue\x00." {
		t.Errorf("an answer to another question = %+v, %v with the answers %+v after it, want it refused and the caller's answers as they were", result, err, repaired.Answers)
	}
	if state, err := composed.repositories.Collaboration.Get(t.Context(), id); err != nil || len(state.Inputs) != 0 {
		t.Errorf("inputs = %+v, %v, want none", state.Inputs, err)
	}
	if reviews, err := configurabletarget.Reviews(t.Context(), composed.repositories, "W-1"); err != nil || len(reviews) != 0 {
		t.Errorf("Reviews = %+v, %v, want none", reviews, err)
	}
}
