package identity_test

// F2e-1 fix round 1 (correctness nit 5): the GitHub provider's Issue channel
// names its provider and the Issue's repository and Issue identities, and a
// non-positive identity names no Issue, so no collaboration can be opened or
// found on it.

import (
	"errors"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/provider/github/identity"
)

func TestIssueChannelNamesTheProviderAndTheIssueIdentities(t *testing.T) {
	channel, err := identity.IssueChannel(9123, 1001)
	if err != nil {
		t.Fatalf("IssueChannel() error = %v", err)
	}
	if want := (repository.CollaborationChannel{Provider: identity.Name, ID: "repositories/9123/issues/1001"}); channel != want || !channel.Valid() {
		t.Errorf("IssueChannel() = %+v, want the valid %+v", channel, want)
	}
	if other, _ := identity.IssueChannel(9123, 1002); other == channel {
		t.Errorf("IssueChannel() of two Issues = %+v, want distinct channels", other)
	}
}

func TestIssueChannelRejectsANonPositiveIdentity(t *testing.T) {
	for name, ids := range map[string][2]int64{
		"no repository": {0, 1001}, "negative repository": {-1, 1001},
		"no Issue": {9123, 0}, "negative Issue": {9123, -1},
	} {
		channel, err := identity.IssueChannel(ids[0], ids[1])
		if !errors.Is(err, repository.ErrInvalid) || channel != (repository.CollaborationChannel{}) {
			t.Errorf("%s: IssueChannel(%d, %d) = (%+v, %v), want ErrInvalid and no channel", name, ids[0], ids[1], channel, err)
		}
	}
}
