package coordinator

import (
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// The description is by whoever wrote it first of the revisions since which it
// is the same, whatever happened to the title, and at that time. An unknown
// author gives way to the next one who left the description as it is (UI-Q5).
func TestTheDescriptionIsByWhoWroteIt(t *testing.T) {
	alice := repository.Person{Kind: repository.PersonGitHubUser, Name: "alice", ExternalID: "1"}
	bob := repository.Person{Kind: repository.PersonGitHubUser, Name: "bob", ExternalID: "2"}
	at := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	revision := func(title, description string, author repository.Person) repository.TextRevision {
		return repository.TextRevision{Title: title, Description: description, Author: author}
	}
	plan := revision("Greet", "Plan", repository.OmnigrexPerson)
	for name, test := range map[string]struct {
		revisions []repository.TextRevision
		want      int
	}{
		"the opener's":                         {[]repository.TextRevision{revision("Greet", "Hello", alice)}, 0},
		"an edited one":                        {[]repository.TextRevision{plan, revision("Greet", "Hello", bob)}, 1},
		"after a rename":                       {[]repository.TextRevision{plan, revision("Say hello", "Plan", bob)}, 0},
		"after a rename whose undo came first": {[]repository.TextRevision{revision("Greet", "Hello", alice), plan, revision("Greet", "Plan", bob)}, 1},
		"after a rename and an unknown one":    {[]repository.TextRevision{plan, revision("Say hello", "Plan", unknownPerson), revision("Greet", "Plan", bob)}, 0},
		"written by an unknown one":            {[]repository.TextRevision{plan, revision("Greet", "Hello", unknownPerson), revision("Greet!", "Hello", unknownPerson)}, 1},
		"by an unknown one, then named":        {[]repository.TextRevision{plan, revision("Greet", "Hello", unknownPerson), revision("Greet", "Hello", bob), revision("Greet!", "Hello", alice)}, 2},
		"written again after another":          {[]repository.TextRevision{plan, revision("Greet", "Hello", alice), revision("Greet", "Plan", bob)}, 2},
	} {
		t.Run(name, func(t *testing.T) {
			for index := range test.revisions {
				test.revisions[index].At = at.Add(time.Duration(index) * time.Minute)
			}
			if got := describedBy(test.revisions); got != test.revisions[test.want] {
				t.Errorf("describedBy() = %+v, want revision %d, %+v", got, test.want, test.revisions[test.want])
			}
		})
	}
}

// The notice of a changed description names who wrote it, and not who only
// renamed the Work Item since (UI-Q5).
func TestTheDescriptionNoticeNamesWhoWroteIt(t *testing.T) {
	alice := repository.Person{Kind: repository.PersonGitHubUser, Name: "alice", ExternalID: "1"}
	bob := repository.Person{Kind: repository.PersonGitHubUser, Name: "bob", ExternalID: "2"}
	texts := []repository.TextRevision{
		{Title: "Greet", Description: "Hello", Author: alice},
		{Title: "Greet", Description: "Plan", Author: repository.OmnigrexPerson},
		{Title: "Say hello", Description: "Plan", Author: bob},
	}
	if notice := descriptionNotice(texts, 1); !strings.Contains(notice, "last by Omnigrex;") {
		t.Errorf("descriptionNotice() = %q, want the change by Omnigrex", notice)
	}
}
