package fakegithub_test

// Issue state and object identities. An App closes and reopens an Issue as
// GitHub's REST API does, with PATCH /repos/{owner}/{repo}/issues/{number}
// and a "state" field; the fake records the mutation with Details "state",
// projects the state, and emits issues.closed and issues.reopened, which the
// real Handler accepts and webhook.Normalize parses. Each kind of object
// identity has its own sequence, so an extra token mint or an unrelated
// comment changes the identity of no Issue, Pull Request, review, or check
// run.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

func (fixture *fixture) setIssueState(number int, state string) {
	fixture.t.Helper()
	body, err := json.Marshal(map[string]string{"state": state})
	fixture.must(err)
	request, err := http.NewRequestWithContext(context.Background(), http.MethodPatch, fixture.fake.URL()+path(fmt.Sprintf("/issues/%d", number)), bytes.NewReader(body))
	fixture.must(err)
	request.Header.Set("Authorization", "Bearer "+fixture.token)
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("Content-Type", "application/json")
	response, err := http.DefaultClient.Do(request)
	fixture.must(err)
	defer response.Body.Close()
	var issue struct {
		Number int    `json:"number"`
		State  string `json:"state"`
	}
	if err := json.NewDecoder(response.Body).Decode(&issue); err != nil || response.StatusCode != http.StatusOK || issue.Number != number || issue.State != state {
		fixture.t.Fatalf("PATCH Issue #%d state=%s = %d %+v (%v), want 200 with the Issue in state %s", number, state, response.StatusCode, issue, err, state)
	}
}

func (fixture *fixture) issueState(number int) string {
	fixture.t.Helper()
	for _, issue := range fixture.fake.Projection().Issues {
		if issue.Number == number {
			return issue.State
		}
	}
	fixture.t.Fatalf("projection has no Issue #%d", number)
	return ""
}

func TestAppClosesAndReopensAnIssue(t *testing.T) {
	fixture := newFixture(t)
	alice := fixture.fake.AddUser("alice", fakegithub.Write)
	issue, err := fixture.fake.CreateIssue(alice, "Close me", "Body")
	fixture.must(err)

	fixture.setIssueState(issue, "closed")
	if state := fixture.issueState(issue); state != "closed" {
		t.Fatalf("projected state = %q after the App closed the Issue, want closed", state)
	}
	fixture.setIssueState(issue, "open")
	if state := fixture.issueState(issue); state != "open" {
		t.Fatalf("projected state = %q after the App reopened the Issue, want open", state)
	}
	fixture.deliver()

	requireMutations(t, fixture.fake.Mutations(), []semanticMutation{
		{actorRequest{"alice", http.MethodPost, path("/issues")}, nil},
		{actorRequest{developerBot, http.MethodPatch, path("/issues/1")}, map[string]string{"state": "closed"}},
		{actorRequest{developerBot, http.MethodPatch, path("/issues/1")}, map[string]string{"state": "open"}},
	})
	for _, action := range []string{"closed", "reopened"} {
		event := normalize(t, fixture.delivery("issues", action))
		if event.Issue == nil || event.Issue.Number != int64(issue) || event.Sender == nil || event.Sender.Login != developerBot {
			t.Fatalf("normalized issues.%s = %+v, want %s acting on #%d", action, event, developerBot, issue)
		}
	}
}

// identities returns the identities of the Issue, Pull Request, review, and
// check run a fixed sequence of operations creates. With noise it first
// mints another installation token and comments on the Issue.
func identities(t *testing.T, noise bool) map[string]int64 {
	t.Helper()
	fixture := newFixture(t)
	ctx := context.Background()
	alice := fixture.fake.AddUser("alice", fakegithub.Write)
	bob := fixture.fake.AddUser("bob", fakegithub.Write)
	issue, err := fixture.fake.CreateIssue(alice, "Identities", "Body")
	fixture.must(err)
	if noise {
		if _, err := fixture.client.CreateInstallationToken(ctx, fixture.fake.AppJWT(developerApp), installationID); err != nil {
			t.Fatal(err)
		}
		fixture.must(fixture.fake.Comment(alice, issue, "Unrelated comment."))
	}
	head, err := fixture.fake.PushBranch(alice, "omnigrex/issue-1", map[string]string{"widgets.go": "package widgets\n"})
	fixture.must(err)
	opened, err := fixture.client.OpenPullRequest(ctx, fixture.token, owner, repository, githubapi.OpenPullRequestRequest{
		Title: "Widgets", Body: "Adds widgets.", Head: "omnigrex/issue-1", Base: "main", IssueNumber: issue,
	})
	fixture.must(err)
	fixture.must(fixture.fake.SubmitReview(bob, opened.Number, githubapi.ReviewApprove, "Looks good."))
	fixture.must(fixture.fake.SetCheckRun(head, "ci/test", "completed", "success"))
	fixture.deliver()

	read, err := fixture.client.GetIssue(ctx, fixture.token, owner, repository, issue)
	fixture.must(err)
	checks, err := fixture.client.GetCheckRuns(ctx, fixture.token, owner, repository, repositoryID, head)
	fixture.must(err)
	if len(checks) != 1 {
		t.Fatalf("GetCheckRuns() = %+v, want one", checks)
	}
	var submitted struct {
		Review struct {
			ID int64 `json:"id"`
		} `json:"review"`
	}
	fixture.must(json.Unmarshal(fixture.delivery("pull_request_review", "submitted").Payload, &submitted))
	return map[string]int64{"issue": read.ID, "pull request": opened.ID, "review": submitted.Review.ID, "check run": checks[0].ID}
}

func TestUnrelatedTokensAndCommentsChangeNoOtherIdentity(t *testing.T) {
	quiet, noisy := identities(t, false), identities(t, true)
	for kind, id := range quiet {
		if id <= 0 {
			t.Fatalf("%s identity = %d, want an allocated identity", kind, id)
		}
		if noisy[kind] != id {
			t.Errorf("%s identity = %d with an extra token and comment, want %d", kind, noisy[kind], id)
		}
	}
}
