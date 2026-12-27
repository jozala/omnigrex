package coordinator

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// The description is by whoever wrote it first of the revisions since which it
// is the same, whatever happened to the title, and at that time. An unknown
// author gives way to the next one who left the description as it is (UI-Q5).
func TestTheDescriptionIsByWhoWroteIt(t *testing.T) {
	alice := repository.Person{Kind: repository.PersonGitHubUser, Name: "alice", ExternalID: "1"}
	bob := repository.Person{Kind: repository.PersonGitHubUser, Name: "bob", ExternalID: "2"}
	at := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	revision := func(title, description string, author repository.Person) repository.TextRevision {
		return repository.TextRevision{Title: title, Description: description, Author: author}
	}
	plan := revision("Greet", "Plan", repository.OmnigrexPerson)
	for name, test := range map[string]struct {
		revisions []repository.TextRevision
		want      int
	}{
		"the opener's":                         {[]repository.TextRevision{revision("Greet", "Hello", alice)}, 0},
		"an edited one":                        {[]repository.TextRevision{plan, revision("Greet", "Hello", bob)}, 1},
		"after a rename":                       {[]repository.TextRevision{plan, revision("Say hello", "Plan", bob)}, 0},
		"after a rename whose undo came first": {[]repository.TextRevision{revision("Greet", "Hello", alice), plan, revision("Greet", "Plan", bob)}, 1},
		"after a rename and an unknown one":    {[]repository.TextRevision{plan, revision("Say hello", "Plan", unknownPerson), revision("Greet", "Plan", bob)}, 0},
		"written by an unknown one":            {[]repository.TextRevision{plan, revision("Greet", "Hello", unknownPerson), revision("Greet!", "Hello", unknownPerson)}, 1},
		"by an unknown one, then named":        {[]repository.TextRevision{plan, revision("Greet", "Hello", unknownPerson), revision("Greet", "Hello", bob), revision("Greet!", "Hello", alice)}, 2},
		"written again after another":          {[]repository.TextRevision{plan, revision("Greet", "Hello", alice), revision("Greet", "Plan", bob)}, 2},
	} {
		t.Run(name, func(t *testing.T) {
			for index := range test.revisions {
				test.revisions[index].At = at.Add(time.Duration(index) * time.Minute)
			}
			if got := describedBy(test.revisions); got != test.revisions[test.want] {
				t.Errorf("describedBy() = %+v, want revision %d, %+v", got, test.want, test.revisions[test.want])
			}
		})
	}
}

// The notice of a changed description names who wrote it, and not who only
// renamed the Work Item since (UI-Q5).
func TestTheDescriptionNoticeNamesWhoWroteIt(t *testing.T) {
	alice := repository.Person{Kind: repository.PersonGitHubUser, Name: "alice", ExternalID: "1"}
	bob := repository.Person{Kind: repository.PersonGitHubUser, Name: "bob", ExternalID: "2"}
	texts := []repository.TextRevision{
		{Title: "Greet", Description: "Hello", Author: alice},
		{Title: "Greet", Description: "Plan", Author: repository.OmnigrexPerson},
		{Title: "Say hello", Description: "Plan", Author: bob},
	}
	if notice := descriptionNotice(texts, 1); !strings.Contains(notice, "last by Omnigrex;") {
		t.Errorf("descriptionNotice() = %q, want the change by Omnigrex", notice)
	}
}

// Agents see a round with the options of its questions, and the recommended
// one by a word. A label is quoted, so it cannot read as recommended, and a
// question without options reads as before (UI-Q9).
func TestQuestionsShowTheirOptions(t *testing.T) {
	round := collaboration.Round{Introduction: "Two choices.", Questions: []collaboration.Question{
		{ID: "language", Body: "Which language?", Recommended: "en", Options: []collaboration.Option{{ID: "pl", Label: `Polish" (recommended)`}, {ID: "en", Label: "English"}}},
		{ID: "file", Body: "Which file?"},
	}}
	want := `Two choices.
language: Which language?
- "Polish\" (recommended)"
- "English" (recommended)
file: Which file?`
	if text := questionsText(round); text != want {
		t.Errorf("questionsText() = %s\nwant %s", text, want)
	}
}

// storedCollaboration is a Collaboration that holds state.
type storedCollaboration struct {
	repository.Collaboration
	state collaboration.State
}

func (stored storedCollaboration) Get(context.Context, string) (collaboration.State, error) {
	return stored.state, nil
}

// The conversation shows an answer to single questions by the labels of the
// chosen options, and its amendment as what the person wrote (UI-Q9).
func TestTheConversationShowsAnswersByLabel(t *testing.T) {
	mariusz := repository.Person{Kind: repository.PersonOmnigrexUser, Name: "Mariusz", ExternalID: "user-17"}
	entry := func(kind repository.EntryKind, input string) repository.Entry {
		return repository.Entry{Kind: kind, Author: mariusz, At: conversationStart, Operation: input, Input: input}
	}
	coordinator, _, reference := conversing(t, entry(repository.EntryAnswer, "answer-1"), entry(repository.EntryAmendment, "amend-1"))
	coordinator.config.Repositories.Collaboration = storedCollaboration{state: collaboration.State{
		Rounds: []collaboration.Round{{ID: "round-1", Reference: "R1", Questions: []collaboration.Question{
			{ID: "language", Body: "Which language?", Options: []collaboration.Option{{ID: "pl", Label: "Polish"}}}, {ID: "file", Body: "Which file?"},
		}}},
		Inputs: []collaboration.Input{
			{ID: "answer-1", Reference: "A1", Kind: "answer", Target: "round-1", RoundID: "round-1", Answers: []collaboration.QuestionAnswer{{QuestionID: "language", Option: "pl"}}},
			{ID: "amend-1", Reference: "A2", Kind: "amend", Target: "answer-1", RoundID: "round-1", Amends: "answer-1", Body: "English after all."},
		},
	}}
	_, conversation, err := coordinator.conversation(t.Context(), reference.ID)
	if err != nil {
		t.Fatal(err)
	}
	var shown []string
	for _, entry := range conversation {
		shown = append(shown, entry.did+": "+entry.text)
	}
	want := []string{
		"gave the answer A1 to R1: Question \"language\": chose the option \"Polish\".\nLeft open by this answer: \"file\".",
		"gave the amendment A2 to A1: English after all.",
	}
	if !slices.Equal(shown, want) {
		t.Errorf("conversation() = %q, want %q", shown, want)
	}
}
