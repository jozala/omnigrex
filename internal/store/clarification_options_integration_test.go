//go:build integration

package store_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/store"
)

// A round is stored only as its operation reserved it, with its introduction,
// options, and recommendation, since recovery compares them.
func TestARoundIsStoredOnlyAsItWasReserved(t *testing.T) {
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
