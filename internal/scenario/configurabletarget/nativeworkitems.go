package configurabletarget

import (
	"context"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// NativeWorkItem is what Omnigrex itself stores about one Work Item (M8
// slice S1), as the acceptance scenarios read it where no effect shows it.
type NativeWorkItem struct {
	// Reference is the Work Item's reference, such as W-1 (UI-Q2).
	Reference string
	// Repository is the one repository it belongs to, as owner/name
	// (UI-Q3).
	Repository string
	// LinkedIssue is the number of its Linked Issue in Repository, 0 when
	// it has none (UI-Q15, Q27).
	LinkedIssue int
	// Titles and Descriptions are the revisions of its title and of its
	// description, the oldest first (UI-Q5). An edit that Omnigrex stores
	// as one revision of both is an entry of each.
	Titles, Descriptions []Revision
}

// Revision is one stored text of a title or description: who wrote it, and
// when.
type Revision struct {
	Text   string
	Author Person
	At     time.Time
}

// Person is who acted: its kind, its name, which for a GitHub account is the
// login, and its external ID, which for a GitHub account is the account's
// numeric ID in decimal.
type Person struct {
	Kind             PersonKind
	Name, ExternalID string
}

// PersonKind is the kind of a Person (M8 plan section 2.1; UI-Q18).
type PersonKind string

const (
	PersonOmnigrexUser PersonKind = "Omnigrex user"
	PersonGitHubUser   PersonKind = "GitHub user"
	PersonOmnigrex     PersonKind = "Omnigrex"
	PersonAgent        PersonKind = "agent"
	PersonBot          PersonKind = "bot"
)

// NativeWorkItems reads every stored Work Item of repositories, in the order
// they were created. It is the one storage query of the M8 S1 acceptance
// scenarios (m8_s1_test.go).
//
// Omnigrex stores no native Work Item yet, so it finds none. The
// implementation of S1 supplies the query over its own repositories, for
// the memory and the PostgreSQL binding alike.
func NativeWorkItems(context.Context, repository.Repositories) ([]NativeWorkItem, error) {
	return nil, nil
}
