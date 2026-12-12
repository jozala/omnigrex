package agentprofile_test

import (
	"errors"
	"testing"

	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/role"
)

func TestCatalogOwnsMultipleProfileIdentitiesPerRole(t *testing.T) {
	catalog, err := agentprofile.NewCatalog([]agentprofile.Identity{
		{Name: "primary-developer", Role: role.Developer, Path: ".omnigrex/team/primary.md"},
		{Name: "release-developer", Role: role.Developer, Path: ".omnigrex/team/release.md"},
		{Name: "reviewer", Role: role.Reviewer, Path: ".omnigrex/team/reviewer.md"},
	})
	if err != nil {
		t.Fatalf("NewCatalog() error = %v", err)
	}
	identities := catalog.Identities()
	if len(identities) != 3 || identities[1].Name != "release-developer" || identities[1].Role != role.Developer {
		t.Fatalf("Identities() = %#v", identities)
	}
	identities[0].Path = "changed"
	identity, _ := catalog.Identity("primary-developer")
	if identity.Path != ".omnigrex/team/primary.md" {
		t.Fatal("Catalog identity was mutated through returned slice")
	}
}

func TestCatalogRejectsInvalidAndDuplicateIdentities(t *testing.T) {
	for _, identities := range [][]agentprofile.Identity{
		nil,
		{{Name: "Developer", Role: role.Developer, Path: ".omnigrex/team/developer.md"}},
		{{Name: "developer", Role: role.ID("developer"), Path: ".omnigrex/team/developer.md"}},
		{{Name: "developer", Role: role.Developer, Path: "../developer.md"}},
		{{Name: "developer", Role: role.Developer, Path: ".omnigrex/team/nested/developer.md"}},
		{{Name: "developer", Role: role.Developer, Path: ".omnigrex/team/developer.MD"}},
		{{Name: "developer", Role: role.Developer, Path: ".omnigrex/team/developer.md"}, {Name: "developer", Role: role.Reviewer, Path: ".omnigrex/team/other.md"}},
	} {
		if _, err := agentprofile.NewCatalog(identities); !errors.Is(err, agentprofile.ErrInvalidCatalog) {
			t.Errorf("NewCatalog(%#v) error = %v", identities, err)
		}
	}
}
