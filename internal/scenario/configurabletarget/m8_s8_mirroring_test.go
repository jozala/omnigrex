package configurabletarget_test

// M8 slices S8 and S3 together: what a question round offers, and the answers
// that a person gives to its single questions in Omnigrex, reach the Linked
// Issue as entries of the conversation, once each.

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// structured-questions-are-mirrored-once (UI-Q9, Q17, Q33, Q39): GitHub loses
// the response to the comment with the round and to the one with ala's
// answers. The Issue shows both once: the round with its options and the
// recommendation, and the answers under her name with the label of the option
// that she chose, what she wrote, and the questions that she left open, by the
// numbers that the round has there. Neither shows an ID of an option, and the
// conversation holds each once.
func TestARoundAndItsAnswersAreMirroredOnce(t *testing.T) {
	t.Parallel()
	questionScenario(t, "structured-questions-are-mirrored-once", func(t *testing.T, run *questionRun) {
		lose := func(text string) func() int {
			return run.GitHub().InjectFault(fakegithub.Fault{
				Method: http.MethodPost, Path: issuePathOf(run.number) + "/comments", Body: text, Status: http.StatusBadGateway, AfterApply: true, Times: 1,
			})
		}
		lostRound, lostAnswers := lose(greetingRound[0].Body), lose(ala.Name)
		run.asks(greetingRound)
		run.wantAccepted(ala, "answer-1",
			configurabletarget.QuestionAnswer{Question: "q-tone", Option: "dry", Text: "As short as\n- one line."},
			configurabletarget.QuestionAnswer{Question: "q-file", Text: "greeting.txt"},
			configurabletarget.QuestionAnswer{Question: "q-licence", Option: "cc0"})
		run.continues()

		comments := omnigrexCommentsOn(t, run.Run, run.number)
		for index, comment := range comments {
			comments[index] = visible(comment)
		}
		round := func(comment string) string {
			want := "1. " + greetingRound[0].Body + "\n\nOptions:\n\n- `Polish with diacritics`\n- `Plain English` **(recommended)**\n- `Formal German`\n\n2. " + greetingRound[1].Body
			return holds(want, "3. "+greetingRound[2].Body, "5. "+greetingRound[4].Body, "`"+baseline.Developer+"` [Developer]")(comment)
		}
		answers := saidBy(ala, "Answers to R1:\n\n**Question 2:** `Short and dry`\n\nAs short as\n- one line.\n\n**Question 3:**\n\ngreeting.txt\n\n**Question 5:** `Public domain`\n\n**Left open:** question 1, 4", "")
		wantComments(t, comments, round, answers)
		if lostRound() != 1 || lostAnswers() != 1 {
			t.Errorf("GitHub lost the response to %d comments with the round and %d with the answers, want one of each", lostRound(), lostAnswers())
		}

		var kinds []string
		for _, entry := range run.conversation() {
			if entry.CommentID != 0 {
				t.Errorf("the entry %+v is of a comment, want none that Omnigrex posted", entry)
			}
			if entry.Kind == "question round" || entry.Kind == "answer" {
				kinds = append(kinds, string(entry.Kind))
			}
		}
		if !slices.Equal(kinds, []string{"question round", "answer"}) {
			t.Errorf("rounds and answers in the conversation = %q, want one of each", kinds)
		}
		if strings.Contains(strings.Join(comments, "\n"), "cc0") {
			t.Errorf("the Issue shows the ID of an option:\n%q", comments)
		}
	})
}
