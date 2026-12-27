package repository

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// WorkItemName is the reference of the Work Item of number, such as W-12
// (UI-Q2), by which people and agents name it.
func WorkItemName(number int64) string { return fmt.Sprintf("W-%d", number) }

// WorkItemNumber is the number of the Work Item that reference names, if it is
// the reference of any.
func WorkItemNumber(reference string) (int64, bool) {
	number, err := strconv.ParseInt(strings.TrimPrefix(reference, "W-"), 10, 64)
	return number, err == nil && number > 0 && WorkItemName(number) == reference
}

// CodeRepository is a repository of the Code Host by its identity there and
// its owner and name as last stored: every new Work Item in the repository
// stores the ones its binding names, and so does every list of the installed
// repositories, so a rename shows only then.
type CodeRepository struct {
	ID    int64  `json:"id"`
	Owner string `json:"owner"`
	Name  string `json:"name"`
}

// FullName is the repository as people write it, owner/name.
func (repository CodeRepository) FullName() string { return repository.Owner + "/" + repository.Name }

// LinkedIssue is the Issue a Work Item is linked to (UI-Q15), by its
// identity on the Code Host, which no other Issue has in any repository,
// and its number in the Work Item's repository; the zero value is none.
type LinkedIssue struct {
	ID     int64 `json:"id"`
	Number int64 `json:"number"`
}

func (issue LinkedIssue) valid() bool { return issue.ID > 0 && issue.Number > 0 }

// PersonKind is the kind of a Person (UI-Q18).
type PersonKind string

const (
	PersonOmnigrexUser PersonKind = "OMNIGREX_USER"
	PersonGitHubUser   PersonKind = "GITHUB_USER"
	PersonOmnigrex     PersonKind = "OMNIGREX"
	PersonAgent        PersonKind = "AGENT"
	PersonBot          PersonKind = "BOT"
)

var personKinds = []PersonKind{PersonOmnigrexUser, PersonGitHubUser, PersonOmnigrex, PersonAgent, PersonBot}

// Person is who acted: its kind, its name, and its identity outside
// Omnigrex, such as the numeric ID of a GitHub account, or "" for none. An
// Omnigrex user and a GitHub user are never mapped to each other (UI-Q18).
type Person struct {
	Kind             PersonKind
	Name, ExternalID string
}

// OmnigrexPerson is Omnigrex itself as an author.
var OmnigrexPerson = Person{Kind: PersonOmnigrex, Name: "Omnigrex"}

// TextRevision is one revision of a Work Item's title and description: both
// texts as they are after it, who wrote it, and when.
type TextRevision struct {
	Title, Description string
	Author             Person
	At                 time.Time
	// Updated is when the Code Host last changed the Issue that the texts
	// were read from, or zero when that is unknown.
	Updated time.Time
	// Operation names the submission that wrote the revision in Omnigrex, so
	// that a repeated one writes none, or is "" for any other revision.
	Operation string
}

func sameText(left, right TextRevision) bool {
	return left.Title == right.Title && left.Description == right.Description && left.Author == right.Author && left.At.Equal(right.At) && left.Updated.Equal(right.Updated) && left.Operation == right.Operation
}
