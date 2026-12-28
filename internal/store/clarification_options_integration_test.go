//go:build integration

package store_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/store"
)

// A round is stored only as its operation reserved it, with its introduction,
// options, and recommendation, since recovery compares them.
func TestARoundIsStoredOnlyAsItWasReserved(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database, ctx := databases[0], t.Context()
	fixture, lease, _ := openCollaborationTurn(t, database, pool, ctx, 981, role.Developer, "")
	question := func(label, recommended string) []collaboration.Question {
		return []collaboration.Question{{ID: "language", Body: "Which language?", Options: []collaboration.Option{{ID: "pl", Label: label}, {ID: "en", Label: "English"}}, Recommended: recommended}}
	}
	request, err := json.Marshal(map[string]any{"introduction": "One choice.", "questions": question("Polish", "en")})
	if err != nil {
		t.Fatal(err)
	}
	mutation, err := database.ReserveMutation(ctx, lease, store.MutationSpec{OperationID: "ask", ToolName: "request_clarification", Request: request, ExternalService: "github", ExternalResourceID: "fixture-issue"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.StartMutation(ctx, lease, mutation.ID); err != nil {
		t.Fatal(err)
	}
	for what, changed := range map[string]struct {
		introduction string
		questions    []collaboration.Question
	}{
		"introduction":   {"Another choice.", question("Polish", "en")},
		"label":          {"One choice.", question("Polski", "en")},
		"recommendation": {"One choice.", question("Polish", "pl")},
	} {
		if round, err := database.RequestClarification(ctx, lease, mutation.ID, changed.introduction, changed.questions, nil); !errors.Is(err, store.ErrMutationOperationConflict) {
			t.Errorf("RequestClarification() with another %s = %+v, %v, want ErrMutationOperationConflict", what, round, err)
		}
	}
	if state := storedCollaboration(t, pool, ctx, fixture.owner.ID); len(state.Rounds) != 0 {
		t.Errorf("rounds = %+v, want none", state.Rounds)
	}
	if _, err := database.RequestClarification(ctx, lease, mutation.ID, "One choice.", question("Polish", "en"), nil); err != nil {
		t.Errorf("RequestClarification() as reserved error = %v", err)
	}
}

// A structured answer that its Turn can only retrieve in chunks stays pending
// until the Turn has read every chunk of the text that shows the answer.
func TestALargeAnswerToQuestionsIsDeliveredByItsChunks(t *testing.T) {
	t.Parallel()
	databases, pool := openPhaseFiveStores(t, 1)
	database, ctx := databases[0], t.Context()
	fixture, lease, _ := openCollaborationTurn(t, database, pool, ctx, 982, role.Developer, "head")
	var state collaboration.State
	if _, err := state.Request("R1", lease.AgentParticipantID, "previous-turn", "old-head", []collaboration.Question{
		{ID: "language", Body: "Which language?", Options: []collaboration.Option{{ID: "pl", Label: "Polish"}}}, {ID: "file", Body: "Which file?"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := state.Publish("R1", collaboration.Source{Channel: "fixture", ID: "round"}); err != nil {
		t.Fatal(err)
	}
	note := strings.Repeat("\\\"界\n", collaboration.MaxProjectionBytes/12)
	answer := collaboration.Command{Kind: "answer", Target: "R1", Answers: []collaboration.QuestionAnswer{{QuestionID: "language", Option: "pl", Text: note}}}
	if receipt := state.Accept("A1", answer, collaboration.Admission{Active: true, ParticipantID: lease.AgentParticipantID, Actor: collaboration.Actor{ID: "maintainer"}, Source: collaboration.Source{Channel: "fixture", ID: "answer"}, At: time.Now()}); receipt.ResponseID != "A1" {
		t.Fatal(receipt)
	}
	saveCollaborationState(t, pool, ctx, fixture.owner, state)
	if _, err := database.PrepareCollaboration(ctx, fixture.owner, lease.AgentParticipantID, lease.ID); err != nil {
		t.Fatal(err)
	}
	var content strings.Builder
	for offset, more := 0, true; more; {
		wantDelivery(t, storedCollaboration(t, pool, ctx, fixture.owner.ID), lease.AgentParticipantID, lease.ID, true, "partly retrieved answer", "A1")
		page, err := database.GetCollaborationRecord(ctx, fixture.owner.ID, lease.AgentParticipantID, lease.ID, "human_input", 0, offset)
		if err != nil {
			t.Fatal(err)
		}
		request, _ := json.Marshal(map[string]any{"collection": "human_input", "index": 0, "offset": offset})
		result, _ := json.Marshal(page)
		if _, err := database.RecordReadInvocation(ctx, lease, store.ReadInvocation{ToolName: "get_collaboration_record", Request: request, Result: result, StartedAt: time.Now(), FinishedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		content.WriteString(page.Content)
		if more = page.NextOffset != nil; more {
			offset = *page.NextOffset
		}
	}
	wantDelivery(t, storedCollaboration(t, pool, ctx, fixture.owner.ID), lease.AgentParticipantID, lease.ID, false, "completely retrieved answer", "A1")
	var shown collaboration.Input
	if err := json.Unmarshal([]byte(content.String()), &shown); err != nil {
		t.Fatal(err)
	}
	want := "Question \"language\": chose the option \"Polish\" and wrote " + strconv.Quote(note) + ".\nLeft open by this answer: \"file\"."
	if shown.Body != want || shown.Answers != nil || !slices.Equal(shown.OpenQuestions, []string{"file"}) {
		t.Errorf("the retrieved answer has %d characters, the answers %+v, and the open questions %q, want its whole text with %d and file open", len(shown.Body), shown.Answers, shown.OpenQuestions, len(want))
	}
}
