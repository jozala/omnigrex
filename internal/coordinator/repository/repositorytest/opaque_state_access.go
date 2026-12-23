package repositorytest

// The provider's opaque states as the conditional-write checks
// (opaque_state_writes.go) set and compare them: the checks state of the
// ci activation 2 of Attempt 1, and the evidence state, with the Turn grant
// it needs, of the activation 1 of Attempt 1.

import (
	"bytes"
	"encoding/json"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

func setChecksState(item *repository.WorkItem, state json.RawMessage) {
	item.Attempts[0].Activations[1].Checks.State = bytes.Clone(state)
}

func checksStateIs(item repository.WorkItem, state json.RawMessage) bool {
	checks := item.Attempts[0].Activations[1].Checks
	return checks != nil && bytes.Equal(checks.State, state)
}

func setEvidenceState(item *repository.WorkItem, state json.RawMessage) {
	activation := &item.Attempts[0].Activations[0]
	activation.Capabilities = []string{"get_work_item", "submit_review"}
	activation.EvidenceState = bytes.Clone(state)
}

func evidenceStateIs(item repository.WorkItem, state json.RawMessage) bool {
	return bytes.Equal(item.Attempts[0].Activations[0].EvidenceState, state)
}
