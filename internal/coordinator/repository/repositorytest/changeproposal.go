package repositorytest

// Phase-two V2 (carry-over 1 of V1): the Work Item's Change Proposal
// association is persisted on the Work Item aggregate (Q20), so a later Turn
// of another Participant, such as the Reviewer's, and later fix Stages find
// the Change Proposal that the Developer's Turn opened, after any restart.
//
// Expected API of package internal/coordinator/repository:
//
//	type WorkItem struct {
//		...
//		// ChangeProposal is the integration's reference to the Work Item's
//		// one active Change Proposal (Q20), a JSON object the repository
//		// stores without interpreting, like Subject; nil before the Work
//		// Item has one.
//		ChangeProposal json.RawMessage
//	}
//
// Validate rejects a ChangeProposal that is set but no JSON object with
// ErrInvalid, and Clone copies it.

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

func runChangeProposalAssociation(t *testing.T, binding Binding) {
	open := binding.Open
	t.Run("SaveStoresTheChangeProposalAssociation", func(t *testing.T) {
		repositories := open(t)
		item := withAttempt(repositories, t, create(t, repositories, "work-item-1"), repository.AttemptActive)
		if len(item.ChangeProposal) != 0 {
			t.Fatalf("a new Work Item has the Change Proposal %s, want none", item.ChangeProposal)
		}
		item.ChangeProposal = changeProposal(2)
		saved, err := repositories.WorkItems.Save(t.Context(), item)
		if err != nil {
			t.Fatalf("Save() of the association error = %v", err)
		}
		wantChangeProposal(t, "Save()", saved, changeProposal(2))
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantChangeProposal(t, "Get()", got, changeProposal(2))

		// The association stays with later changes of the aggregate.
		got.Attempts[0].Activations[0].State = repository.ActivationEnded
		if _, err := repositories.WorkItems.Save(t.Context(), got); err != nil {
			t.Fatalf("Save() of the ended activation error = %v", err)
		}
		again, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantChangeProposal(t, "Get() after a later Save()", again, changeProposal(2))

		// Get returns a copy.
		again.ChangeProposal[0] = ' '
		fresh, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantChangeProposal(t, "Get() after a caller changed its copy", fresh, changeProposal(2))
	})
	t.Run("SaveRejectsAChangeProposalThatIsNoJSONObject", func(t *testing.T) {
		for name, reference := range map[string]json.RawMessage{
			"array":   json.RawMessage(`[2]`),
			"invalid": json.RawMessage(`{`),
			"string":  json.RawMessage(`"#2"`),
		} {
			repositories := open(t)
			item := create(t, repositories, "work-item-1")
			item.ChangeProposal = reference
			if _, err := repositories.WorkItems.Save(t.Context(), item); !errors.Is(err, repository.ErrInvalid) {
				t.Errorf("%s: Save() error = %v, want ErrInvalid", name, err)
			}
			stored, err := repositories.WorkItems.Get(t.Context(), item.ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(stored.ChangeProposal) != 0 || stored.Revision != 1 {
				t.Errorf("%s: a rejected Save stored %+v", name, stored)
			}
		}
	})
	runChangeProposalRefs(t, binding)
	runChangeProposalReplacement(t, binding)
}

func changeProposal(number int) json.RawMessage {
	encoded, _ := json.Marshal(map[string]any{"integration": "github", "pull_request_id": 2_000_000 + number, "number": number})
	return encoded
}

// wantChangeProposal compares the association as JSON data, so that an
// implementation may store it in a normalizing JSON column.
func wantChangeProposal(t *testing.T, what string, got repository.WorkItem, want json.RawMessage) {
	t.Helper()
	var gotValue, wantValue any
	if err := json.Unmarshal(got.ChangeProposal, &gotValue); err != nil {
		t.Fatalf("%s: Change Proposal %s is not JSON: %v", what, got.ChangeProposal, err)
	}
	if err := json.Unmarshal(want, &wantValue); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotValue, wantValue) {
		t.Errorf("%s: Change Proposal = %s, want %s", what, got.ChangeProposal, want)
	}
}
