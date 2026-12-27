package configurabletarget

import (
	"context"
	"errors"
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

// personKinds are the kinds of the acceptance scenarios by the stored kind.
var personKinds = map[repository.PersonKind]PersonKind{
	repository.PersonOmnigrexUser: PersonOmnigrexUser,
	repository.PersonGitHubUser:   PersonGitHubUser,
	repository.PersonOmnigrex:     PersonOmnigrex,
	repository.PersonAgent:        PersonAgent,
	repository.PersonBot:          PersonBot,
}

// maxNumberGap is how many numbers in a row NativeWorkItems takes for unused
// before it ends: a binding whose write fails can use up a number.
const maxNumberGap = 100

// NativeWorkItems reads every stored Work Item of repositories, in the order
// they were created, which is the order of their numbers. It is the one
// storage query of the M8 S1 acceptance scenarios (m8_s1_test.go).
func NativeWorkItems(ctx context.Context, repositories repository.Repositories) ([]NativeWorkItem, error) {
	var items []NativeWorkItem
	for number, last := int64(1), int64(0); number <= last+maxNumberGap; number++ {
		id, err := repositories.WorkItems.Numbered(ctx, number)
		if errors.Is(err, repository.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		stored, err := repositories.WorkItems.Get(ctx, id)
		if err != nil {
			return nil, err
		}
		item := NativeWorkItem{
			Reference: repository.WorkItemName(stored.Number), Repository: stored.Repository.Owner + "/" + stored.Repository.Name, LinkedIssue: int(stored.Issue.Number),
		}
		for _, text := range stored.Texts {
			author := Person{Kind: personKinds[text.Author.Kind], Name: text.Author.Name, ExternalID: text.Author.ExternalID}
			item.Titles = append(item.Titles, Revision{Text: text.Title, Author: author, At: text.At})
			item.Descriptions = append(item.Descriptions, Revision{Text: text.Description, Author: author, At: text.At})
		}
		items, last = append(items, item), number
	}
	return items, nil
}
