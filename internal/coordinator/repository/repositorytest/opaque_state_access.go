package repositorytest

// The provider's opaque state as the conditional-write checks
// (opaque_state_writes.go) set and compare it: the checks state of the ci
// activation 2 of Attempt 1.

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
