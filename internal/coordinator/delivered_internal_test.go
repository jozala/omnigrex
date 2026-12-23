package coordinator

import (
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
)

// The prompt names the questions that a delivered input answers. Of an answer
// to single questions, these are only the ones that it answers, and it tells
// the agent which ones stay open, so it settles none with an answer that
// nobody gave (UI-Q9, Q39).
func TestThePromptNamesTheQuestionsThatAnAnswerLeavesOpen(t *testing.T) {
	var state collaboration.State
	if _, err := state.Request("round-1", "developer", "turn-1", "head", []collaboration.Question{
		{ID: "language", Body: "Which language?", Options: []collaboration.Option{{ID: "pl", Label: "Polish"}}}, {ID: "licence", Body: "Which licence?"}, {ID: "file", Body: "Which file?"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := state.Publish("round-1", collaboration.Source{Channel: "fixture", ID: "round"}); err != nil {
		t.Fatal(err)
	}
	language, licence, file := collaboration.QuestionAnswer{QuestionID: "language", Option: "pl"}, collaboration.QuestionAnswer{QuestionID: "licence", Text: "MIT"}, collaboration.QuestionAnswer{QuestionID: "file", Text: "a.txt"}
	for id, command := range []collaboration.Command{
		{Kind: "answer", Target: "R1", Answers: []collaboration.QuestionAnswer{language}},
		{Kind: "answer", Target: "R1", Answers: []collaboration.QuestionAnswer{file, licence, language}},
		{Kind: "answer", Target: "R1", Body: "Polish. The licence is open."},
		{Kind: "steer", Body: "Go on."},
	} {
		name := string(rune('a' + id))
		if receipt := state.Accept(name, command, collaboration.Admission{Active: true, ParticipantID: "developer", Actor: collaboration.Actor{ID: "1"}, Source: collaboration.Source{Channel: "fixture", ID: name}, At: time.Now()}); receipt.ResponseID == "" {
			t.Fatalf("Accept(%+v) = %+v, want it accepted", command, receipt)
		}
	}
	state.Prepare("developer", "turn-2")
	batch, err := deliveredInput(state.Project("developer", "turn-2"))
	if err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	prompt{delivered: batch}.renderDelivered(&text)
	_, inputs, _ := strings.Cut(text.String(), "before you call complete_stage.\n")
	want := `- Human input A1 (id a) answers round R1 (id round-1, questions language).
  It leaves open the questions licence, file: this answer does not settle them unless what the person wrote does.
- Human input A2 (id b) answers round R1 (id round-1, questions language, licence, file).
- Human input A3 (id c) answers round R1 (id round-1, questions language, licence, file).
- Human input A4 (id d).
`
	if inputs != want {
		t.Errorf("the prompt lists the delivered input as\n%s\nwant\n%s", inputs, want)
	}
}
