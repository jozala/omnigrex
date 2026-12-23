package github_test

// M7 slice S2 (M7-Q40, Q64, Q72): the GitHub provider's side of relating
// Started Work Items. A Started Work Item's Issue shows a "Depends on #N"
// line for each Work Item it depends on, which counts toward the size that
// CheckStart checks; it is shown as a sub-issue of the Source Issue by its
// Issue ID; and the report on a closed Source Issue links the Started Work
// Items that stay open, once under its key, a refused comment being
// permanent.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	githubapi "github.com/jozala/omnigrex/internal/github"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
)

// startedGitHub records the sub-issues and comments the provider adds, and
// answers each with err.
type startedGitHub struct {
	githubprovider.GitHub
	mutex     sync.Mutex
	subIssues []string
	comments  []githubapi.IssueComment
	err       error
}

func (github *startedGitHub) AddSubIssue(_ context.Context, credential, owner, repository string, number int, subIssue int64) error {
	github.mutex.Lock()
	defer github.mutex.Unlock()
	github.subIssues = append(github.subIssues, fmt.Sprintf("%s %s/%s#%d <- %d", credential, owner, repository, number, subIssue))
	return github.err
}

func (github *startedGitHub) ListIssueComments(context.Context, string, string, string, int) ([]githubapi.IssueComment, error) {
	github.mutex.Lock()
	defer github.mutex.Unlock()
	return append([]githubapi.IssueComment{}, github.comments...), nil
}

func (github *startedGitHub) CreateIssueComment(_ context.Context, _, _, _ string, _ int, comment githubapi.CommentRequest) (githubapi.IssueComment, error) {
	github.mutex.Lock()
	defer github.mutex.Unlock()
	if github.err != nil {
		return githubapi.IssueComment{}, github.err
	}
	created := githubapi.IssueComment{ID: int64(len(github.comments) + 1), Body: githubapi.JoinBodyParts(comment.Body, comment.Marker), User: githubapi.User{Login: "developer[bot]"}}
	github.comments = append(github.comments, created)
	return created, nil
}

func startedProvider(t *testing.T, github *startedGitHub) *githubprovider.Integration {
	t.Helper()
	config := completeConfig(t)
	config.GitHub = github
	provider, err := githubprovider.New(config)
	if err != nil {
		t.Fatal(err)
	}
	return provider
}

var startedRepository = githubprovider.Repository{ID: 9123, Owner: "acme", Name: "widgets"}

func issueReference(t *testing.T, id, number int64) integration.WorkItemReference {
	t.Helper()
	return integration.WorkItemReference{
		ID: fmt.Sprintf("work-item-%d", id), Number: number + 10, Repository: startedRepository, Issue: githubprovider.Issue{ID: id, Number: number},
	}
}

func TestNestStartedWorkItemAddsItsIssueAsASubIssueByID(t *testing.T) {
	t.Parallel()
	github := &startedGitHub{}
	provider := startedProvider(t, github)
	link := integration.StartedLink{Source: issueReference(t, 7001, 1), Key: "S1", Workflow: "slice", Started: issueReference(t, 7002, 2)}
	if err := provider.NestStartedWorkItem(t.Context(), link); err != nil {
		t.Fatalf("NestStartedWorkItem() error = %v", err)
	}
	if want := []string{"installation-token acme/widgets#1 <- 7002"}; strings.Join(github.subIssues, "\n") != strings.Join(want, "\n") {
		t.Errorf("sub-issues added = %q, want %q", github.subIssues, want)
	}
	github.err = &githubapi.APIError{StatusCode: http.StatusForbidden, Message: "Resource not accessible by integration"}
	if err := provider.NestStartedWorkItem(t.Context(), link); err == nil || !strings.Contains(err.Error(), "add Issue #2 as a sub-issue of Issue #1") {
		t.Errorf("NestStartedWorkItem() of a refused sub-issue error = %v, want it to name both Issues", err)
	}
}

func TestReportOpenStartedLinksTheOpenStartedWorkItemsOnce(t *testing.T) {
	t.Parallel()
	github := &startedGitHub{}
	provider := startedProvider(t, github)
	report := integration.OpenStartedReport{Key: "act.1.1:started.1:0", Source: issueReference(t, 7001, 1), Open: []integration.StartedLink{
		{Key: "S1", Workflow: "slice", Started: issueReference(t, 7002, 2)},
		{Key: "S3", Workflow: "feature", Started: issueReference(t, 7004, 4)},
	}}
	for range 2 {
		if _, err := provider.ReportOpenStarted(t.Context(), report); err != nil {
			t.Fatalf("ReportOpenStarted() error = %v", err)
		}
	}
	if len(github.comments) != 1 {
		t.Fatalf("comments = %+v, want one: the report is posted once under its key", github.comments)
	}
	body := github.comments[0].Body
	for _, want := range []string{"- #2, `S1` in the Workflow `slice`", "- #4, `S3` in the Workflow `feature`", "stay open", "closes none of the Work Items"} {
		if !strings.Contains(body, want) {
			t.Errorf("the report %q does not say %q", body, want)
		}
	}
	if !regexp.MustCompile(`operation=`+regexp.QuoteMeta(report.Key)).MatchString(body) && !strings.Contains(body, strconv.Quote(report.Key)) {
		t.Errorf("the report %q carries no marker of its key %s", body, report.Key)
	}

	refused := &startedGitHub{err: &githubapi.APIError{StatusCode: http.StatusUnprocessableEntity, Message: "Validation Failed"}}
	if _, err := startedProvider(t, refused).ReportOpenStarted(t.Context(), report); !errors.Is(err, integration.ErrPermanent) {
		t.Errorf("ReportOpenStarted() on a Source Issue that refuses comments error = %v, want ErrPermanent", err)
	}
	unavailable := &startedGitHub{err: &githubapi.APIError{StatusCode: http.StatusBadGateway, Message: "Bad Gateway"}}
	if _, err := startedProvider(t, unavailable).ReportOpenStarted(t.Context(), report); err == nil || errors.Is(err, integration.ErrPermanent) {
		t.Errorf("ReportOpenStarted() on an unavailable GitHub error = %v, want a failure that a retry may cure", err)
	}
}

// The "Depends on #N" lines count toward the size of the new Issue's body,
// which is refused, never cut, when it would not publish whole.
func TestCheckStartCountsTheDependsOnLines(t *testing.T) {
	t.Parallel()
	provider := startedProvider(t, &startedGitHub{})
	start := integration.WorkItemStart{Source: issueReference(t, 7001, 1), Key: "S3", Body: strings.Repeat("a", githubapi.MaxPostedBodyLength)}
	reason := provider.CheckStart(start)
	size := regexp.MustCompile(`publish it in (\d+) bytes`).FindStringSubmatch(reason)
	if size == nil {
		t.Fatalf("CheckStart() of a body of GitHub's limit = %q, want it refused with its size", reason)
	}
	published, _ := strconv.Atoi(size[1])
	start.Body = strings.Repeat("a", 2*githubapi.MaxPostedBodyLength-published)
	if reason := provider.CheckStart(start); reason != "" {
		t.Fatalf("CheckStart() of a body that fits exactly = %q, want it accepted", reason)
	}
	start.DependsOn = []integration.WorkItemReference{issueReference(t, 7002, 2)}
	if reason := provider.CheckStart(start); !strings.Contains(reason, "the body is too large") {
		t.Errorf("CheckStart() of the same body with a Depends on line = %q, want it refused as too large", reason)
	}
}
