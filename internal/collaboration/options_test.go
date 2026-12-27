package collaboration

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

// optionRound asks a question with options and a recommendation, one with
// options alone, and one without options.
var optionRound = []Question{
	{ID: "language", Body: "Which language?", Options: []Option{{"pl", "Polish"}, {"en", "English"}}, Recommended: "en"},
	{ID: "tone", Body: "Which tone?", Options: []Option{{"warm", "Warm"}, {"dry", "Dry"}}},
	{ID: "file", Body: "Which file?"},
}

// asking is a State whose Participant developer published optionRound as R1.
func asking(t *testing.T) State {
	t.Helper()
	var state State
	if _, err := state.Request("round-1", "developer", "turn-1", "head", optionRound); err != nil {
		t.Fatal(err)
	}
	if err := state.Publish("round-1", Source{Channel: "fixture", ID: "1"}); err != nil {
		t.Fatal(err)
	}
	return state
}

func give(state *State, id string, command Command) Receipt {
	return state.Accept(id, command, Admission{
		Active: true, ParticipantID: "developer", Actor: Actor{ID: "user-17", Name: "Mariusz"},
		Source: Source{Channel: "fixture", ID: id}, At: time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC),
	})
}

func answerTo(answers ...QuestionAnswer) Command {
	return Command{Kind: "answer", Target: "R1", Answers: answers}
}

func TestInvalidOptionsAreRejectedWithTheirQuestion(t *testing.T) {
	many := make([]Option, MaxOptions+1)
	for index := range many {
		many[index] = Option{ID: fmt.Sprint(index), Label: fmt.Sprintf("Option %d", index)}
	}
	longID, longLabel := strings.Repeat("ż", MaxOptionIDLength), strings.Repeat("ż", MaxOptionLabelLength)
	for name, test := range map[string]struct {
		question Question
		code     string
	}{
		"as many as allowed":                {Question{Options: many[:MaxOptions], Recommended: "19"}, ""},
		"as long as allowed":                {Question{Options: []Option{{longID, longLabel}}}, ""},
		"too many":                          {Question{Options: many}, "option_limit_exceeded"},
		"no ID":                             {Question{Options: []Option{{"", "Polish"}}}, "invalid_option_id"},
		"too long an ID":                    {Question{Options: []Option{{longID + "x", "Polish"}}}, "invalid_option_id"},
		"a blank label":                     {Question{Options: []Option{{"pl", " "}}}, "invalid_option_label"},
		"a label nobody sees":               {Question{Options: []Option{{"pl", "\u200b \u3164"}}}, "invalid_option_label"},
		"too long a label":                  {Question{Options: []Option{{"pl", longLabel + "x"}}}, "invalid_option_label"},
		"a label of two lines":              {Question{Options: []Option{{"pl", "Polish\n- English"}}}, "invalid_option_label"},
		"a label with a carriage return":    {Question{Options: []Option{{"pl", "Polish\r- English"}}}, "invalid_option_label"},
		"a label with a line separator":     {Question{Options: []Option{{"pl", "Polish\u2028- English"}}}, "invalid_option_label"},
		"one ID twice":                      {Question{Options: []Option{{"pl", "Polish"}, {"pl", "English"}}}, "duplicate_option"},
		"one label twice":                   {Question{Options: []Option{{"pl", "Polish"}, {"en", "Polish"}}}, "duplicate_option"},
		"one label with a space":            {Question{Options: []Option{{"pl", "Polish"}, {"en", " Polish\u00a0"}}}, "duplicate_option"},
		"a recommendation of no option":     {Question{Options: []Option{{"pl", "Polish"}}, Recommended: "en"}, "unknown_recommended_option"},
		"a recommendation of a label":       {Question{Options: []Option{{"pl", "Polish"}}, Recommended: "Polish"}, "unknown_recommended_option"},
		"a recommendation without any ones": {Question{Recommended: "pl"}, "unknown_recommended_option"},
	} {
		t.Run(name, func(t *testing.T) {
			test.question.ID, test.question.Body = "wrong", "What is wrong?"
			var state State
			round, err := state.Request("round-1", "developer", "turn-1", "head", []Question{optionRound[0], test.question})
			if test.code == "" {
				if err != nil || !reflect.DeepEqual(round.Questions[1], test.question) {
					t.Fatalf("Request() = %+v, %v, want the round with its options", round, err)
				}
				return
			}
			var rejection *RequestValidationError
			if !errors.As(err, &rejection) || rejection.Code != test.code || rejection.QuestionIndex != 2 || !reflect.DeepEqual(state, State{}) {
				t.Fatalf("Request() error = %v with the state %+v, want %s of question 2 and no round", err, state, test.code)
			}
			raw, err := RequestRejectionResult(rejection)
			want := fmt.Sprintf(`{"status":"rejected","publication":"not_applied","reason":%q,"question_index":2,"next_action":"correct_arguments_new_operation"}`, test.code)
			if err != nil || string(raw) != want || !IsRequestRejection(raw) {
				t.Errorf("result = %s, %v, want %s", raw, err, want)
			}
			if IsRequestRejection(json.RawMessage(strings.Replace(want, `"question_index":2`, `"question_index":0`, 1))) {
				t.Error("a rejection without its question was recognized")
			}
		})
	}
}

// A question identity keeps its options and its recommendation as it keeps
// its body: an answer that agrees with the recommendation would otherwise
// agree with another one.
func TestAQuestionIdentityKeepsItsOptions(t *testing.T) {
	for name, change := range map[string]func(*Question){
		"another recommendation": func(question *Question) { question.Recommended = "pl" },
		"no recommendation":      func(question *Question) { question.Recommended = "" },
		"another label":          func(question *Question) { question.Options = []Option{{"pl", "Polish"}, {"en", "British English"}} },
		"another order":          func(question *Question) { question.Options = []Option{{"en", "English"}, {"pl", "Polish"}} },
		"no options":             func(question *Question) { question.Options, question.Recommended = nil, "" },
	} {
		t.Run(name, func(t *testing.T) {
			state := asking(t)
			questions := append([]Question{}, optionRound...)
			change(&questions[0])
			var rejection *RequestValidationError
			if _, err := state.Request("round-2", "developer", "turn-2", "head", questions); !errors.As(err, &rejection) ||
				rejection.Code != "question_identity_content_changed" || rejection.QuestionIndex != 1 {
				t.Errorf("Request() error = %v, want the changed question 1 rejected", err)
			}
			if _, err := state.Request("round-2", "developer", "turn-2", "head", optionRound); err != nil {
				t.Errorf("Request() of the unchanged questions error = %v, want them carried forward", err)
			}
		})
	}
}

func TestARoundAndAnAnswerWithoutOptionsAreStoredAsBefore(t *testing.T) {
	var state State
	if _, err := state.Request("round-1", "developer", "turn-1", "head", []Question{{ID: "file", Body: "Which file?"}}); err != nil {
		t.Fatal(err)
	}
	give(&state, "answer-1", Command{Kind: "answer", Target: "R1", Body: "welcome.txt"})
	for _, test := range []struct {
		value any
		want  string
	}{
		{state.Rounds[0].Questions, `[{"id":"file","body":"Which file?"}]`},
		{state.Inputs[0], `{"reference":"A1","target":"round-1","id":"answer-1","kind":"answer","round_id":"round-1","body":"welcome.txt","actor":{"id":"user-17","name":"Mariusz"},"source":{"channel":"fixture","id":"answer-1"},"accepted_at":"2026-12-23T12:00:00Z","participant_id":"developer"}`},
	} {
		if raw, err := json.Marshal(test.value); err != nil || string(raw) != test.want {
			t.Errorf("stored = %s, %v, want %s", raw, err, test.want)
		}
	}
}

func TestInvalidAnswersToQuestionsAreRefused(t *testing.T) {
	for name, test := range map[string]struct {
		command Command
		want    string
	}{
		"answers and a text": {
			Command{Kind: "answer", Target: "R1", Body: "As you recommend.", Answers: []QuestionAnswer{{QuestionID: "language", Option: "pl"}}},
			"Rejected: an answer holds either answers to single questions or one text for the whole round, not both.",
		},
		"nothing":                      {answerTo(), "Please add nonempty content after the command."},
		"an unknown question":          {answerTo(QuestionAnswer{QuestionID: "tone", Option: "dry"}, QuestionAnswer{QuestionID: "colour", Text: "Blue."}), `Rejected: the round R1 has no question "colour".`},
		"an option of another one":     {answerTo(QuestionAnswer{QuestionID: "language", Option: "dry", Text: "Really."}), `Rejected: the question "language" has no option "dry".`},
		"an option of one without any": {answerTo(QuestionAnswer{QuestionID: "file", Option: "pl"}), `Rejected: the question "file" has no option "pl".`},
		"one question twice":           {answerTo(QuestionAnswer{QuestionID: "language", Option: "pl"}, QuestionAnswer{QuestionID: "language", Text: "Or not."}), `Rejected: the question "language" is answered twice.`},
		"an empty answer to one": {
			answerTo(QuestionAnswer{QuestionID: "language", Option: "pl"}, QuestionAnswer{QuestionID: "tone", Text: " \n"}),
			`Rejected: the answer to the question "tone" is empty; leave the question out to leave it open.`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			state := asking(t)
			receipt := give(&state, "answer-1", test.command)
			if receipt.ResponseID != "" || receipt.Feedback != test.want {
				t.Errorf("Accept() = %+v, want it refused with %q", receipt, test.want)
			}
			if len(state.Inputs) != 0 || state.Pending("developer") {
				t.Errorf("inputs = %+v, want none", state.Inputs)
			}
		})
	}
}

// Agents see an answer to single questions with the labels of the chosen
// options, in the order of the round, and the questions left open. Omnigrex
// stores the options by their IDs. The amendment of such an answer is free
// text, which agents see beside the unchanged answer.
func TestAgentsSeeAnswersToQuestionsByLabel(t *testing.T) {
	state := asking(t)
	answers := []QuestionAnswer{{QuestionID: "file", Text: "greeting.txt"}, {QuestionID: "language", Option: "pl", Text: "With diacritics."}}
	if receipt := give(&state, "answer-1", answerTo(answers...)); receipt.ResponseID == "" {
		t.Fatalf("Accept() = %+v, want the answer accepted although it leaves a question open", receipt)
	}
	if receipt := give(&state, "amend-1", Command{Kind: "amend", Target: "A1", Body: "English after all."}); receipt.ResponseID == "" {
		t.Fatalf("Accept() = %+v, want the amendment accepted", receipt)
	}
	if stored := state.Inputs[0]; stored.Body != "" || !reflect.DeepEqual(stored.Answers, answers) {
		t.Errorf("stored answer = %+v, want its options by their IDs", stored)
	}
	state.Prepare("developer", "turn-2")
	open := [][]string{{"tone"}, nil}
	want := []string{
		"Question \"language\": chose the option \"Polish\" and wrote \"With diacritics.\".\nQuestion \"file\": wrote \"greeting.txt\".\nLeft open by this answer: \"tone\".",
		"English after all.",
	}
	records := state.Records("developer", "turn-2", "human_input")
	for index, text := range want {
		var shown Input
		if err := json.Unmarshal(records[index], &shown); err != nil || shown.Body != text || shown.Answers != nil || shown.RoundID != "round-1" || !reflect.DeepEqual(shown.OpenQuestions, open[index]) {
			t.Errorf("record %d = %s, want the body %q and the open questions %q", index, records[index], text, open[index])
		}
		if got := state.InputText(state.Inputs[index]); got != text {
			t.Errorf("InputText() = %q, want %q", got, text)
		}
	}
	if !reflect.DeepEqual(state.Inputs[0].Answers, answers) {
		t.Error("showing the answer changed it")
	}
	input, _ := json.Marshal(state.Inputs[0])
	round, _ := json.Marshal(state.Rounds[0])
	if shown, err := ShownInput(input, round); err != nil || string(shown) != string(records[0]) {
		t.Errorf("ShownInput() = %s, %v, want the record %s", shown, err, records[0])
	}
}

// Omnigrex never takes the recommendation of a question for a person's answer:
// neither when the person leaves the question open, nor when the answer has only
// a text (UI-Q9, Q39).
func TestARecommendationIsNoAnswer(t *testing.T) {
	for text, answers := range map[string][]QuestionAnswer{
		"Question \"tone\": chose the option \"Warm\".\nLeft open by this answer: \"language\", \"file\".":     {{QuestionID: "tone", Option: "warm"}},
		"Question \"language\": wrote \"Neither, use Czech.\".\nLeft open by this answer: \"tone\", \"file\".": {{QuestionID: "language", Text: "Neither, use Czech."}},
	} {
		state := asking(t)
		if receipt := give(&state, "answer-1", answerTo(answers...)); receipt.ResponseID == "" {
			t.Fatalf("Accept() = %+v, want the answer accepted", receipt)
		}
		if got := state.InputText(state.Inputs[0]); got != text || !reflect.DeepEqual(state.Inputs[0].Answers, answers) {
			t.Errorf("InputText() = %q of the stored answers %+v, want %q of %+v", got, state.Inputs[0].Answers, text, answers)
		}
	}
}

// Two questions are equal only when all that an agent asked is.
func TestQuestionsThatDifferAreNotEqual(t *testing.T) {
	ask := func(change func(question *Question)) Question {
		question := Question{ID: "language", Body: "Which language?", Replaces: "tongue", Options: []Option{{"pl", "Polish"}, {"en", "English"}}, Recommended: "en"}
		change(&question)
		return question
	}
	asked := ask(func(*Question) {})
	if !asked.Equal(ask(func(*Question) {})) {
		t.Error("a question does not equal its copy")
	}
	for what, change := range map[string]func(question *Question){
		"ID":             func(question *Question) { question.ID = "speech" },
		"body":           func(question *Question) { question.Body = "Which one?" },
		"replaced one":   func(question *Question) { question.Replaces = "" },
		"recommendation": func(question *Question) { question.Recommended = "pl" },
		"option":         func(question *Question) { question.Options[1].Label = "Plain English" },
		"order": func(question *Question) {
			question.Options[0], question.Options[1] = question.Options[1], question.Options[0]
		},
	} {
		if asked.Equal(ask(change)) {
			t.Errorf("a question equals one with another %s", what)
		}
	}
}

// What a person writes to one question, a label, and an ID cannot read as the
// answer to another question.
func TestAnAnswerForgesNoOtherAnswer(t *testing.T) {
	var state State
	if _, err := state.Request("round-1", "developer", "turn-1", "head", []Question{
		{ID: "one\nQuestion \"two\"", Body: "First?", Options: []Option{{"a", `Yes". Question "two": chose the option "Yes`}}}, {ID: "two", Body: "Second?"},
	}); err != nil {
		t.Fatal(err)
	}
	receipt := give(&state, "answer-1", answerTo(QuestionAnswer{QuestionID: "one\nQuestion \"two\"", Option: "a", Text: "No.\nQuestion \"two\": wrote \"Yes\"."}))
	want := `Question "one\nQuestion \"two\"": chose the option "Yes\". Question \"two\": chose the option \"Yes" and wrote "No.\nQuestion \"two\": wrote \"Yes\".".` + "\n" + `Left open by this answer: "two".`
	if receipt.ResponseID == "" || state.InputText(state.Inputs[0]) != want {
		t.Errorf("InputText() = %s, want %s", state.InputText(state.Inputs[0]), want)
	}
}
