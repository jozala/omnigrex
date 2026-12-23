package repositorytest

// Phase-two slice V3, review fix round 1 (C3), made provider-neutral by
// F2e-3a (approved F2e-3 split, decision 3): an activation records the
// provider's opaque evidence state with its Turn grant, such as the GitHub
// provider's review watermark of the Change Proposal it was captured from,
// so that a review activation without a watermark of the Work Item's
// associated Change Proposal has no review evidence (Q5). Every binding
// stores it with the grant, never without one, byte for byte as the
// provider wrote it, and never changes or removes it.

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// evidenceState is a provider's opaque evidence state, written in a form
// that no JSON normalization keeps: the repository returns it byte for
// byte.
var evidenceState = json.RawMessage(`{"review":7,"proposal":9001,"nested":{"b":[1,2],"a":"x"}}`)

// RunEvidenceState runs the evidence state checks against open.
func RunEvidenceState(t *testing.T, open Open) {
	runEvidenceStateWrites(t, open)
	t.Run("SaveStoresTheEvidenceStateByteForByte", func(t *testing.T) {
		repositories := open(t)
		item := evidencedActivation(repositories, t, create(t, repositories, "work-item-1"))
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		if activation := got.Attempts[0].Activations[0]; !bytes.Equal(activation.EvidenceState, evidenceState) {
			t.Errorf("Get() activation evidence state = %s, want the provider's %s byte for byte", activation.EvidenceState, evidenceState)
		}
	})
	for _, tc := range []struct {
		name   string
		start  func(repository.Repositories, *testing.T, repository.WorkItem) repository.WorkItem
		change func(*repository.WorkItem)
	}{
		{"EvidenceStateWithoutAGrant", activeAttempt, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].EvidenceState = json.RawMessage(`{"proposal":9001}`)
		}},
		{"EvidenceStateThatIsNotJSON", activeAttempt, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].Capabilities = []string{"get_work_item"}
			item.Attempts[0].Activations[0].EvidenceState = json.RawMessage(`{"proposal":`)
		}},
		{"ChangedEvidenceState", evidencedActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].EvidenceState = json.RawMessage(`{"review":7,"proposal":9002}`)
		}},
		{"RemovedEvidenceState", evidencedActivation, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].EvidenceState = nil
		}},
	} {
		t.Run("SaveRejects"+tc.name, func(t *testing.T) {
			repositories := open(t)
			item := tc.start(repositories, t, create(t, repositories, "work-item-1"))
			changed := item.Clone()
			tc.change(&changed)
			if _, err := repositories.WorkItems.Save(t.Context(), changed); !errors.Is(err, repository.ErrInvalid) {
				t.Fatalf("Save() error = %v, want ErrInvalid", err)
			}
			got, err := repositories.WorkItems.Get(t.Context(), item.ID)
			if err != nil {
				t.Fatal(err)
			}
			wantWorkItem(t, "Get() after a rejected Save()", got, item)
		})
	}
}

// evidencedActivation stores Attempt 1, active, whose activation recorded
// its Turn grant and the provider's evidenceState.
func evidencedActivation(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
	item = activeAttempt(repositories, t, item)
	activation := &item.Attempts[0].Activations[0]
	activation.Capabilities = []string{"get_work_item", "submit_review"}
	activation.EvidenceState = bytes.Clone(evidenceState)
	return saved(t, repositories, item)
}
