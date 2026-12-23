package fakegithub_test

// M8 slice S1 test support: the Apps are installed on more than one
// repository of an owner, so a scenario can show what Omnigrex shares
// between repositories.

import (
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// An added repository has its own Issues and number sequence behind the same
// API, tokens, collaborators, and webhook receiver, and its objects and
// deliveries share no identity with those of the first repository.
func TestAnAddedRepositorySharesTheInstallation(t *testing.T) {
	t.Parallel()
	fixture := newFixture(t)
	alice := fixture.fake.AddUser("alice", fakegithub.Write)
	gadgets, err := fixture.fake.AddRepository("gadgets", repositoryID+1, map[string]string{"README.md": "gadgets\n"})
	fixture.must(err)

	first, err := fixture.fake.CreateIssue(alice, "Of widgets", "")
	fixture.must(err)
	second, err := gadgets.CreateIssue(alice, "Of gadgets", "")
	fixture.must(err)
	ofWidgets, err := fixture.client.GetIssue(t.Context(), fixture.token, owner, repository, first)
	fixture.must(err)
	ofGadgets, err := fixture.client.GetIssue(t.Context(), fixture.token, owner, "gadgets", second)
	fixture.must(err)
	if first != 1 || second != 1 || ofWidgets.Title != "Of widgets" || ofGadgets.Title != "Of gadgets" {
		t.Errorf("Issues = %+v and %+v, want #1 of each repository", ofWidgets, ofGadgets)
	}
	if ofWidgets.ID == ofGadgets.ID || ofWidgets.User.ID != ofGadgets.User.ID {
		t.Errorf("Issues = %+v and %+v, want distinct Issue IDs by one account", ofWidgets, ofGadgets)
	}

	for {
		processed, err := fixture.fake.ProcessNext(t.Context())
		fixture.must(err)
		if !processed {
			break
		}
	}
	if deliveries := fixture.inbox.deliveries; len(deliveries) != 2 || deliveries[0].RepositoryID != repositoryID || deliveries[1].RepositoryID != repositoryID+1 {
		t.Errorf("deliveries = %+v, want one of each repository", deliveries)
	}
	if _, err := fixture.fake.AddRepository("gadgets", repositoryID+2, nil); err == nil {
		t.Error("AddRepository() of an existing name succeeded, want an error")
	}
}
