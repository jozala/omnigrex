package configurabletarget_test

// Phase-two slice F2e-3a (approved F2e-3 split, decision 2): what the GitHub
// provider records of a github_checks evaluation is its opaque state, which
// the scenarios read through the provider's decode helper.

import (
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
)

// checksState is the GitHub provider's state of a github_checks
// activation's evaluation, the zero state without one.
func checksState(t *testing.T, activation repository.Activation) githubprovider.ChecksState {
	t.Helper()
	if activation.Checks == nil {
		return githubprovider.ChecksState{}
	}
	state, err := githubprovider.DecodeChecksState(activation.Checks.State)
	if err != nil {
		t.Fatalf("decode the checks state of activation %s: %v", activation.ID, err)
	}
	return state
}
