package github

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	githubapi "github.com/jozala/omnigrex/internal/github"
)

// issuesGitHub serves the source Issue #3 and the repository's newest
// Issues, newest first, counts the listings and the Issues they visited,
// and records the Issues it creates.
type issuesGitHub struct {
	*participantsGitHub
	newest   []githubapi.Issue
	listings int
	visited  int
	created  []githubapi.CreateIssueRequest
}

func (fake *issuesGitHub) VisitNewestIssues(_ context.Context, _, _, _ string, visit func(githubapi.Issue) bool) error {
	fake.listings++
	for _, issue := range fake.newest {
		fake.visited++
		if !visit(issue) {
			return nil
		}
	}
	return nil
}

func (fake *issuesGitHub) CreateIssue(_ context.Context, _, _, _ string, request githubapi.CreateIssueRequest) (githubapi.Issue, error) {
	fake.created = append(fake.created, request)
	return githubapi.Issue{Number: 1000 + len(fake.created)}, nil
}

// firstTry is when the effect of the scenarios below first ran.
var firstTry = time.Date(2026, time.December, 15, 12, 0, 0, 0, time.UTC)

// olderIssues are count Issues and Pull Requests of humans, numbered down
// from top to the source Issue #3's successor, all created a day before the
// effect's first try.
func olderIssues(top, count int) []githubapi.Issue {
	var issues []githubapi.Issue
	for number := top; number > top-count; number-- {
		issues = append(issues, githubapi.Issue{Number: number, User: human("alice"), Body: "An older Issue.", CreatedAt: firstTry.Add(-24 * time.Hour)})
	}
	return issues
}

// issueCreateRequest is a github_issue_create request of the Work Item of
// Issue #3 under the key k, on its try.
func issueCreateRequest(t *testing.T, try int, first time.Time) integration.ActionRequest {
	t.Helper()
	reference := integration.WorkItemReference{ID: "work-item-1", Number: 1, Repository: Repository{ID: 1, Owner: "acme", Name: "app"}, Issue: Issue{ID: 30, Number: 3}}
	return integration.ActionRequest{
		Kind: ActionIssueCreate, Key: "k", WorkItem: reference, IncludeAgentOutput: true, Try: try, FirstTry: first,
		Context: integration.ActionContext{AgentOutput: "Planned.", Output: "# Plan"},
	}
}

func issuesProvider(fake *issuesGitHub) *Integration {
	fake.participantsGitHub = &participantsGitHub{issues: map[int]githubapi.Issue{3: {Number: 3, Title: "Greet", User: human("alice")}}}
	return participantsProvider(fake.participantsGitHub).withGitHub(fake)
}

// withGitHub is the provider reading and writing through github.
func (provider *Integration) withGitHub(github GitHub) *Integration {
	config := provider.config
	config.GitHub = github
	return &Integration{config: config}
}

// The first try of the effect lists no Issue, since no earlier try can
// have created one, however many Issues the repository holds.
func TestTheFirstTryOfAnIssueCreationListsNoIssue(t *testing.T) {
	fake := &issuesGitHub{newest: olderIssues(200, 150)}
	if _, err := issuesProvider(fake).Act(t.Context(), issueCreateRequest(t, 1, firstTry)); err != nil {
		t.Fatal(err)
	}
	if fake.listings != 0 || len(fake.created) != 1 || len(fake.posted[3]) != 1 {
		t.Errorf("listings %d, creations %d, back-links %q; want no listing, one creation, and one back-link", fake.listings, len(fake.created), fake.posted[3])
	}
}

// A retry reads only the Issues created since the effect first ran, less
// the clock skew: it finds the Issue an earlier try created behind a newer
// Issue of a human, and with none it stops at the first older Issue instead
// of reading more than a hundred older Issues and Pull Requests.
func TestARetryOfAnIssueCreationReadsOnlyTheIssuesSinceItsFirstTry(t *testing.T) {
	marker, err := githubapi.RenderMarker(githubapi.Marker{WorkflowID: issueCreateRequest(t, 2, firstTry).WorkItem.ID, OperationID: "k"})
	if err != nil {
		t.Fatal(err)
	}
	recent := []githubapi.Issue{
		{Number: 202, User: human("bob"), Body: "A newer Issue.\n\n" + marker, CreatedAt: firstTry.Add(5 * time.Minute)},
		{Number: 201, User: bot("developer[bot]"), Body: "# Plan\n\n" + marker, CreatedAt: firstTry.Add(-30 * time.Minute)},
	}
	created := &issuesGitHub{newest: append(recent, olderIssues(200, 150)...)}
	if _, err := issuesProvider(created).Act(t.Context(), issueCreateRequest(t, 2, firstTry)); err != nil {
		t.Fatal(err)
	}
	if created.visited != 2 || len(created.created) != 0 || len(created.posted[3]) != 1 || created.posted[3][0] != "Omnigrex created #201 from this Issue." {
		t.Errorf("visited %d, creations %d, back-links %q; want the earlier try's #201 found after 2 Issues, linked, and no creation",
			created.visited, len(created.created), created.posted[3])
	}

	none := &issuesGitHub{newest: olderIssues(200, 150)}
	if _, err := issuesProvider(none).Act(t.Context(), issueCreateRequest(t, 2, firstTry)); err != nil {
		t.Fatal(err)
	}
	if none.visited != 1 || len(none.created) != 1 {
		t.Errorf("visited %d, creations %d; want the lookup stopped at the first Issue created before the first try, then one creation", none.visited, len(none.created))
	}
}

// Without the time of the first try, the lookup stops at the Work Item's
// Issue, which GitHub numbered before any Issue created from it.
func TestAnIssueLookupWithoutAFirstTryStopsAtTheWorkItemsIssue(t *testing.T) {
	fake := &issuesGitHub{newest: olderIssues(10, 10)}
	if _, err := issuesProvider(fake).Act(t.Context(), issueCreateRequest(t, 0, time.Time{})); err != nil {
		t.Fatal(err)
	}
	if want := 10 - 3 + 1; fake.visited != want || len(fake.created) != 1 {
		t.Errorf("visited %d, creations %d; want %d Issues visited, down to #3, then one creation", fake.visited, len(fake.created), want)
	}
	if got := fmt.Sprint(fake.created[0].Title); got != "Greet" {
		t.Errorf("title = %q, want the source Issue's", got)
	}
}
