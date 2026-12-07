package fakegithub_test

import (
	"context"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// A push to the head branch of an open Pull Request synchronizes it, as
// GitHub does: the projection follows the new head and a
// pull_request.synchronize delivery names the previous one.
func TestPushToAnOpenPullRequestHeadSynchronizesIt(t *testing.T) {
	fixture := newFixture(t)
	alice := fixture.fake.AddUser("alice", fakegithub.Write)
	issue, err := fixture.fake.CreateIssue(alice, "Add widgets", "Please add widgets.")
	fixture.must(err)
	first, err := fixture.fake.PushBranch(alice, "omnigrex/issue-1", map[string]string{"widgets.go": "package widgets\n"})
	fixture.must(err)
	marker, err := githubapi.RenderMarker(githubapi.Marker{WorkflowID: "70000000-0000-4000-8000-000000000001"})
	fixture.must(err)
	opened, err := fixture.client.OpenPullRequest(context.Background(), fixture.token, owner, repository, githubapi.OpenPullRequestRequest{
		Title: "Add widgets", Body: "Adds widgets.", Head: "omnigrex/issue-1", Base: "main", IssueNumber: issue, Marker: marker,
	})
	fixture.must(err)

	second, err := fixture.fake.PushBranch(alice, "omnigrex/issue-1", map[string]string{"widgets.go": "package widgets\n\nconst Count = 2\n"})
	fixture.must(err)
	if _, err := fixture.fake.PushBranch(alice, "omnigrex/issue-1", map[string]string{"widgets.go": "package widgets\n\nconst Count = 2\n"}); err == nil {
		t.Fatal("PushBranch() accepted a commit that changes nothing")
	}

	if got := fixture.fake.Projection().PullRequests[0].HeadSHA; got != second {
		t.Fatalf("projected head = %s, want the pushed %s", got, second)
	}
	pullRequest, err := fixture.client.GetPullRequest(context.Background(), fixture.token, owner, repository, opened.Number)
	fixture.must(err)
	if pullRequest.Head.SHA != second {
		t.Fatalf("GetPullRequest() head = %s, want %s", pullRequest.Head.SHA, second)
	}
	fixture.deliver()
	synchronized := normalize(t, fixture.delivery("pull_request", "synchronize"))
	if synchronized.PullRequest == nil || synchronized.PullRequest.BeforeSHA != first || synchronized.PullRequest.HeadSHA != second || synchronized.Sender == nil || synchronized.Sender.Login != "alice" {
		t.Fatalf("normalized pull_request.synchronize = %+v, want alice moving the head from %s to %s", synchronized, first, second)
	}
}
