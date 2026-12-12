package repositorytest

// Phase-two slice V4, decision D2: the Change Proposal association records
// the head ref, the base ref, and the base repository ID of the Pull
// Request at its publication, and they are the durable values every read
// of its checks verifies the Pull Request against. Once recorded they never
// change: Save refuses an association that changes or drops any of them
// with ErrInvalid, on every binding.
//
// Expected encoding, beside the V2 association's integration,
// pull_request_id, and number:
//
//	{"integration": "github", "pull_request_id": 2000002, "number": 2,
//	 "head_ref": "omnigrex/issue-1", "base_ref": "main", "base_repository_id": 9123}

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// changeProposalWithRefs is the association of Pull Request #number with
// its refs recorded, changed by change.
func changeProposalWithRefs(number int, change func(map[string]any)) json.RawMessage {
	association := map[string]any{
		"integration": "github", "pull_request_id": 2_000_000 + number, "number": number,
		"head_ref": "omnigrex/issue-1", "base_ref": "main", "base_repository_id": 9123,
	}
	if change != nil {
		change(association)
	}
	encoded, _ := json.Marshal(association)
	return encoded
}

func runChangeProposalRefs(t *testing.T, binding Binding) {
	open := binding.Open
	stored := func(t *testing.T, repositories repository.Repositories) repository.WorkItem {
		t.Helper()
		item := withAttempt(repositories, t, create(t, repositories, "work-item-1"), repository.AttemptActive)
		item.ChangeProposal = changeProposalWithRefs(2, nil)
		return saved(t, repositories, item)
	}
	t.Run("SaveStoresTheChangeProposalRefs", func(t *testing.T) {
		repositories := open(t)
		item := stored(t, repositories)
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantChangeProposal(t, "Get()", got, changeProposalWithRefs(2, nil))
		got.Attempts[0].Activations[0].State = repository.ActivationEnded
		if _, err := repositories.WorkItems.Save(t.Context(), got); err != nil {
			t.Fatalf("Save() keeping the refs error = %v", err)
		}
	})
	for name, change := range map[string]func(map[string]any){
		"HeadRefChanged":          func(association map[string]any) { association["head_ref"] = "renamed/issue-1" },
		"BaseRefChanged":          func(association map[string]any) { association["base_ref"] = "release" },
		"BaseRepositoryIDChanged": func(association map[string]any) { association["base_repository_id"] = 9124 },
		"RefsDropped": func(association map[string]any) {
			delete(association, "head_ref")
			delete(association, "base_ref")
			delete(association, "base_repository_id")
		},
	} {
		t.Run("SaveRejectsAChangeProposal"+name, func(t *testing.T) {
			repositories := open(t)
			item := stored(t, repositories)
			changed := item.Clone()
			changed.ChangeProposal = changeProposalWithRefs(2, change)
			if _, err := repositories.WorkItems.Save(t.Context(), changed); !errors.Is(err, repository.ErrInvalid) {
				t.Fatalf("Save() error = %v, want ErrInvalid", err)
			}
			got, err := repositories.WorkItems.Get(t.Context(), item.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Revision != item.Revision {
				t.Errorf("Get() after a rejected Save() at revision %d, want %d", got.Revision, item.Revision)
			}
			wantChangeProposal(t, "Get() after a rejected Save()", got, changeProposalWithRefs(2, nil))
		})
	}
}

// runChangeProposalReplacement is V4's nit N-a: the refs are immutable for
// one Change Proposal only. A Save that associates another Change Proposal,
// a different pull_request_id, records that one's own refs, as a resumed
// Work Item does (V5); the same Pull Request with changed refs still fails.
func runChangeProposalReplacement(t *testing.T, binding Binding) {
	t.Run("SaveStoresAnotherChangeProposalWithItsOwnRefs", func(t *testing.T) {
		repositories := binding.Open(t)
		item := withAttempt(repositories, t, create(t, repositories, "work-item-1"), repository.AttemptActive)
		item.ChangeProposal = changeProposalWithRefs(2, nil)
		item = saved(t, repositories, item)
		replaced := item.Clone()
		another := changeProposalWithRefs(3, func(association map[string]any) {
			association["head_ref"], association["base_ref"] = "omnigrex/issue-1-resumed", "release"
		})
		replaced.ChangeProposal = another
		if _, err := repositories.WorkItems.Save(t.Context(), replaced); err != nil {
			t.Fatalf("Save() of another Change Proposal with its own refs error = %v", err)
		}
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantChangeProposal(t, "Get()", got, another)

		changed := got.Clone()
		changed.ChangeProposal = changeProposalWithRefs(3, func(association map[string]any) {
			association["head_ref"], association["base_ref"] = "omnigrex/issue-1-resumed", "main"
		})
		if _, err := repositories.WorkItems.Save(t.Context(), changed); !errors.Is(err, repository.ErrInvalid) {
			t.Fatalf("Save() of the new Change Proposal with a changed base ref error = %v, want ErrInvalid", err)
		}
	})
}
