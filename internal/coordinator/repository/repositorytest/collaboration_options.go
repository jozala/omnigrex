package repositorytest

// M8 slice S8: the round of a request keeps its introduction, and its
// questions their options, and an answer to single questions reads alike in
// every binding (UI-Q9, Q39).

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// optionQuestions ask with options and a recommendation, and without.
var optionQuestions = []collaboration.Question{
	{ID: "language", Body: "Which language?", Options: []collaboration.Option{{ID: "pl", Label: "Polish"}, {ID: "en", Label: "English"}}, Recommended: "en"},
	{ID: "file", Body: "Which file?"},
	{ID: "place", Body: "Which place?"},
}

// request requests a round of the developer's Turn.
func (c collaborating) request(t *testing.T, introduction string, questions []collaboration.Question, preflight func(collaboration.Round) error) (collaboration.Round, error) {
	t.Helper()
	encoded, err := json.Marshal(questions)
	if err != nil {
		t.Fatal(err)
	}
	var decoded []any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	operation := c.developer.Reserve(t, "request_clarification", map[string]any{"introduction": introduction, "questions": decoded})
	return c.repositories.Collaboration.Request(t.Context(), c.developer.Fence, collaborationWorkItem, operation, introduction, questions, preflight)
}

// record is the whole record of the delivered input at index, as the
// developer's prepared Turn reads it.
func (c collaborating) record(t *testing.T, index int) collaboration.Input {
	t.Helper()
	var content strings.Builder
	for offset := 0; ; {
		page, err := c.repositories.Collaboration.Record(t.Context(), collaborationWorkItem, c.developer.Participant, c.developer.ID, "human_input", index, offset)
		if err != nil {
			t.Fatalf("Record(%d, %d) error = %v", index, offset, err)
		}
		content.WriteString(page.Content)
		if page.NextOffset == nil {
			break
		}
		offset = *page.NextOffset
	}
	var input collaboration.Input
	if err := json.Unmarshal([]byte(content.String()), &input); err != nil {
		t.Fatal(err)
	}
	return input
}

func runCollaborationOptions(t *testing.T, binding Binding) {
	t.Run("ARoundKeepsItsIntroductionAndOptions", func(t *testing.T) {
		c := collaborate(t, binding, repository.AttemptActive, "development", false)
		var preflighted collaboration.Round
		round, err := c.request(t, "Two choices.", optionQuestions, func(round collaboration.Round) error { preflighted = round; return nil })
		if err != nil {
			t.Fatalf("Request() error = %v", err)
		}
		stored, err := c.repositories.Collaboration.GetClarificationRound(t.Context(), collaborationWorkItem, round.ID)
		if err != nil {
			t.Fatal(err)
		}
		for what, got := range map[string]collaboration.Round{"returned": round, "preflighted": preflighted, "stored": stored, "listed": c.state(t).Rounds[0]} {
			if got.ID != round.ID || got.Introduction != "Two choices." || !reflect.DeepEqual(got.Questions, optionQuestions) {
				t.Errorf("the %s round = %+v, want its introduction and its questions as they were asked", what, got)
			}
		}
	})
	t.Run("AStoredRoundAndAnswerAreTheirOwnCopies", func(t *testing.T) {
		c := collaborate(t, binding, repository.AttemptActive, "development", false)
		deface := func(questions []collaboration.Question) {
			questions[1].Body, questions[0].Options[0].Label = "Changed?", "Changed"
		}
		asked := slices.Clone(optionQuestions)
		asked[0].Options = slices.Clone(asked[0].Options)
		round, err := c.request(t, "", asked, func(round collaboration.Round) error { deface(round.Questions); return nil })
		if err != nil {
			t.Fatalf("Request() error = %v", err)
		}
		wantStored := func(after string) {
			t.Helper()
			if stored, err := c.repositories.Collaboration.GetClarificationRound(t.Context(), collaborationWorkItem, round.ID); err != nil || !reflect.DeepEqual(stored.Questions, optionQuestions) {
				t.Errorf("the stored questions after a change of %s = %+v, %v, want them as they were asked", after, stored.Questions, err)
			}
		}
		wantStored("the preflighted round")
		deface(round.Questions)
		wantStored("the returned round")
		deface(asked)
		wantStored("the request's questions")
		repeated, err := c.repositories.Collaboration.Request(t.Context(), c.developer.Fence, collaborationWorkItem, strings.TrimPrefix(round.ID, "R"), "", optionQuestions, nil)
		if err != nil || repeated.ID != round.ID {
			t.Fatalf("the repeated Request() = %+v, %v, want the round %s", repeated, err, round.ID)
		}
		deface(repeated.Questions)
		wantStored("the round of a repeated request")

		if err := c.repositories.Collaboration.ConfirmPublication(t.Context(), collaborationWorkItem, round.ID, collaboration.Source{Channel: "github_issue_comment", ID: "3000"}); err != nil {
			t.Fatal(err)
		}
		answers := []collaboration.QuestionAnswer{{QuestionID: "language", Option: "pl"}}
		receipt := c.admit(t, collaboration.Command{Kind: "answer", Target: round.Reference, Answers: answers})
		answers[0].Option = "en"
		if stored := c.input(t, receipt); len(stored.Answers) != 1 || stored.Answers[0].Option != "pl" {
			t.Errorf("the stored answers after a change of the command = %+v, want the option as it was chosen", stored.Answers)
		}
		read := c.state(t)
		deface(read.Rounds[0].Questions)
		read.Rounds[0].Introduction, read.Inputs[0].Answers[0].Option = "Changed", "en"
		wantStored("a state that was read")
		if again := c.state(t); again.Rounds[0].Introduction != "" || again.Inputs[0].Answers[0].Option != "pl" {
			t.Errorf("Get() after a change of what it returned before = %+v, want the round and the answer as stored", again)
		}
	})
	t.Run("AnInvalidOptionLeavesNoRound", func(t *testing.T) {
		c := collaborate(t, binding, repository.AttemptActive, "development", false)
		_, err := c.request(t, "", []collaboration.Question{optionQuestions[1], {ID: "language", Body: "Which language?", Recommended: "en"}}, nil)
		var rejection *collaboration.RequestValidationError
		if !errors.As(err, &rejection) || *rejection != (collaboration.RequestValidationError{Code: "unknown_recommended_option", QuestionIndex: 2}) {
			t.Fatalf("Request() error = %v, want the recommendation of question 2 rejected", err)
		}
		if state := c.state(t); len(state.Rounds) != 0 || len(state.References) != 0 {
			t.Errorf("rounds = %+v and references = %+v, want none", state.Rounds, state.References)
		}
		if round, err := c.request(t, "", optionQuestions, nil); err != nil || round.Reference != "R1" {
			t.Errorf("the corrected Request() = %+v, %v, want R1", round, err)
		}
	})
	t.Run("AnAnswerToQuestionsReadsByItsLabels", func(t *testing.T) {
		c := collaborate(t, binding, repository.AttemptActive, "development", false)
		round, err := c.request(t, "", optionQuestions, nil)
		if err != nil {
			t.Fatalf("Request() error = %v", err)
		}
		if err := c.repositories.Collaboration.ConfirmPublication(t.Context(), collaborationWorkItem, round.ID, collaboration.Source{Channel: "github_issue_comment", ID: "3000"}); err != nil {
			t.Fatal(err)
		}
		give := func(answers ...collaboration.QuestionAnswer) collaboration.Receipt {
			t.Helper()
			return c.admit(t, collaboration.Command{Kind: "answer", Target: round.Reference, Answers: answers})
		}
		before := c.current(t).Revision
		if refused := give(collaboration.QuestionAnswer{QuestionID: "language", Option: "de"}); refused.ResponseID != "" || refused.Feedback != `Rejected: the question "language" has no option "de".` {
			t.Errorf("AdmitHumanInput() = %+v, want the unknown option refused", refused)
		}
		if state := c.state(t); len(state.Inputs) != 0 || c.current(t).Revision != before {
			t.Errorf("the refused answer changed the inputs to %+v and the revision from %d to %d", state.Inputs, before, c.current(t).Revision)
		}

		// The note makes the record longer than one page.
		note := strings.Repeat("Keep \"ż\".\n", collaboration.RecordChunkRunes/8)
		answers := []collaboration.QuestionAnswer{{QuestionID: "language", Option: "pl", Text: note}, {QuestionID: "file", Text: "welcome.txt"}}
		accepted := c.input(t, give(answers...))
		if accepted.Body != "" || !reflect.DeepEqual(accepted.Answers, answers) {
			t.Errorf("stored answer = %+v, want its options by their IDs", accepted)
		}
		c.input(t, c.admit(t, answer(round, "As you recommend.")))
		c.input(t, c.admit(t, collaboration.Command{Kind: "amend", Target: accepted.Reference, Body: "English after all."}))
		c.prepare(t, c.developer)
		text := `Question "language": chose the option "Polish" and wrote "` + strings.Repeat(`Keep \"ż\".\n`, collaboration.RecordChunkRunes/8) + `".` +
			"\n" + `Question "file": wrote "welcome.txt".` + "\n" + `Left open by this answer: "place".`
		open := [][]string{{"place"}, nil, nil}
		for index, want := range []string{text, "As you recommend.", "English after all."} {
			if shown := c.record(t, index); shown.Body != want || shown.Answers != nil || !slices.Equal(shown.OpenQuestions, open[index]) || shown.RoundID != round.ID || shown.Actor.Name != "alice" {
				t.Errorf("record %d = %+v, want alice's text %q for %s and the open questions %q", index, shown, want, round.Reference, open[index])
			}
		}
	})
	t.Run("ARecommendationIsNoAnswer", func(t *testing.T) {
		// Each answer reads with the questions of its own round.
		c := collaborate(t, binding, repository.AttemptActive, "development", false)
		ask := func(questions []collaboration.Question) collaboration.Round {
			t.Helper()
			round, err := c.request(t, "", questions, nil)
			if err != nil {
				t.Fatalf("Request() error = %v", err)
			}
			if err := c.repositories.Collaboration.ConfirmPublication(t.Context(), collaborationWorkItem, round.ID, collaboration.Source{Channel: "github_issue_comment", ID: "3000" + round.Reference}); err != nil {
				t.Fatal(err)
			}
			return round
		}
		give := func(round collaboration.Round, answer collaboration.QuestionAnswer) {
			t.Helper()
			c.input(t, c.admit(t, collaboration.Command{Kind: "answer", Target: round.Reference, Answers: []collaboration.QuestionAnswer{answer}}))
		}
		first := ask(optionQuestions)
		give(first, collaboration.QuestionAnswer{QuestionID: "file", Text: "welcome.txt"})
		second := ask(append(slices.Clone(optionQuestions), collaboration.Question{ID: "tone", Body: "Which tone?"}))
		give(second, collaboration.QuestionAnswer{QuestionID: "language", Text: "Neither, use Czech."})
		c.prepare(t, c.developer)
		for index, want := range []struct {
			round collaboration.Round
			text  string
			open  []string
		}{
			{first, "Question \"file\": wrote \"welcome.txt\".\nLeft open by this answer: \"language\", \"place\".", []string{"language", "place"}},
			{second, "Question \"language\": wrote \"Neither, use Czech.\".\nLeft open by this answer: \"file\", \"place\", \"tone\".", []string{"file", "place", "tone"}},
		} {
			if shown := c.record(t, index); shown.Body != want.text || !slices.Equal(shown.OpenQuestions, want.open) || shown.Answers != nil || shown.RoundID != want.round.ID {
				t.Errorf("record %d = %+v, want the answer to %s with the text %q and the open questions %q", index, shown, want.round.Reference, want.text, want.open)
			}
		}
	})
}
