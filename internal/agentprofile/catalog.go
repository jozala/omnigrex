package agentprofile

import (
	"errors"
	"fmt"
	"strings"

	"github.com/jozala/omnigrex/internal/role"
)

var ErrInvalidCatalog = errors.New("invalid Agent Profile catalog")

// Identity identifies an Agent Profile and its repository location.
type Identity struct {
	Name Name
	Role role.ID
	Path string
}

// Catalog is an immutable set of Agent Profile identities.
type Catalog struct {
	ordered []Name
	entries map[Name]Identity
}

func NewCatalog(identities []Identity) (Catalog, error) {
	if len(identities) == 0 {
		return Catalog{}, fmt.Errorf("%w: no identities", ErrInvalidCatalog)
	}
	catalog := Catalog{
		ordered: make([]Name, 0, len(identities)), entries: make(map[Name]Identity, len(identities)),
	}
	for _, identity := range identities {
		if !validName(identity.Name) || !role.ValidID(identity.Role) || !validPath(identity.Path) {
			return Catalog{}, fmt.Errorf("%w: invalid identity %q", ErrInvalidCatalog, identity.Name)
		}
		if _, duplicate := catalog.entries[identity.Name]; duplicate {
			return Catalog{}, fmt.Errorf("%w: duplicate name %q", ErrInvalidCatalog, identity.Name)
		}
		catalog.ordered = append(catalog.ordered, identity.Name)
		catalog.entries[identity.Name] = identity
	}
	return catalog, nil
}

func (catalog Catalog) Identity(name Name) (Identity, bool) {
	identity, ok := catalog.entries[name]
	return identity, ok
}

func (catalog Catalog) Identities() []Identity {
	identities := make([]Identity, 0, len(catalog.ordered))
	for _, name := range catalog.ordered {
		identities = append(identities, catalog.entries[name])
	}
	return identities
}

func validName(name Name) bool {
	value := string(name)
	if len(value) == 0 || len(value) > 64 || value[0] < 'a' || value[0] > 'z' || strings.TrimSpace(value) != value {
		return false
	}
	for _, character := range value[1:] {
		if !((character >= 'a' && character <= 'z') || (character >= '0' && character <= '9') || character == '-' || character == '_') {
			return false
		}
	}
	return true
}

func validPath(value string) bool {
	const prefix = ".omnigrex/team/"
	if !strings.HasPrefix(value, prefix) || !strings.HasSuffix(value, ".md") || strings.TrimSpace(value) != value {
		return false
	}
	name := strings.TrimPrefix(value, prefix)
	if len(name) <= len(".md") || strings.ContainsAny(name, "/\\") {
		return false
	}
	for _, character := range name {
		if character < 0x20 || character == 0x7f {
			return false
		}
	}
	return true
}
