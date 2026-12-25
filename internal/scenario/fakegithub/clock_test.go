package fakegithub_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// GitHub stamps an Issue's creation and a comment with one clock, so a
// target that stamps comments with its platform's clock stamps the Issues
// and Pull Requests created from then on with it too, whether a human or an
// App creates them, and moves their creation back when its clock advances.
func TestTheCommentClockStampsTheCreationOfIssues(t *testing.T) {
	fixture := newFixture(t)
	platform := start.Add(72 * time.Hour)
	fixture.fake.UseCommentClock(func() time.Time { return platform })
	alice := fixture.fake.AddUser("alice", fakegithub.Write)
	human, err := fixture.fake.CreateIssue(alice, "Human", "By a human.")
	fixture.must(err)
	var created listedIssue
	if status, _ := fixture.call(http.MethodPost, path("/issues"), map[string]any{"title": "By the App"}, &created); status != http.StatusCreated {
		t.Fatalf("POST /issues = %d, want 201", status)
	}
	fixture.fake.ShiftCommentTimes(time.Hour)
	for _, number := range []int{human, created.Number} {
		issue, err := fixture.client.GetIssue(context.Background(), fixture.token, owner, repository, number)
		fixture.must(err)
		if want := platform.Add(-time.Hour); !issue.CreatedAt.Equal(want) {
			t.Errorf("Issue #%d created_at = %s, want the comment clock's %s moved back an hour", number, issue.CreatedAt, want)
		}
	}
}

// A review has the clock of the comments too, so that a target finds its time
// among those that its platform recorded.
func TestTheCommentClockStampsReviews(t *testing.T) {
	fixture := newFixture(t)
	platform := start.Add(72 * time.Hour)
	fixture.fake.UseCommentClock(func() time.Time { return platform })
	pull, _ := openPullRequest(fixture)
	bob := fixture.fake.AddUser("bob", fakegithub.Write)
	fixture.must(fixture.fake.SubmitInlineReview(bob, pull.Number, "COMMENT", "A remark."))
	fixture.fake.ShiftCommentTimes(time.Hour)
	reviews, err := fixture.client.ListPullRequestReviews(context.Background(), fixture.token, owner, repository, pull.Number)
	fixture.must(err)
	if want := platform.Add(-time.Hour); len(reviews) != 1 || !reviews[0].SubmittedAt.Equal(want) {
		t.Errorf("the reviews are %+v, want one submitted at the comment clock's %s moved back an hour", reviews, want)
	}
}

// GitHub moves updated_at of an Issue with every edit, label, and comment,
// and of a Pull Request too, whose description a human may replace with the
// marker it carried.
func TestEveryChangeMovesUpdatedAt(t *testing.T) {
	fixture := newFixture(t)
	now := start
	fixture.fake.UseCommentClock(func() time.Time { return now })
	alice := fixture.fake.AddUser("alice", fakegithub.Write)
	number, err := fixture.fake.CreateIssue(alice, "Greeting", "Greet.")
	fixture.must(err)
	updated := func() time.Time {
		issue, err := fixture.client.GetIssue(context.Background(), fixture.token, owner, repository, number)
		fixture.must(err)
		return issue.UpdatedAt
	}
	if !updated().Equal(start) {
		t.Errorf("updated_at of a new Issue = %s, want its creation %s", updated(), start)
	}
	for name, change := range map[string]func() error{
		"edit":    func() error { return fixture.fake.EditIssueBody(alice, number, "Greet in Polish.") },
		"label":   func() error { return fixture.fake.AddLabel(alice, number, "later") },
		"comment": func() error { return fixture.fake.Comment(alice, number, "Soon.") },
	} {
		now = now.Add(time.Minute)
		fixture.must(change())
		if !updated().Equal(now) {
			t.Errorf("updated_at after a %s = %s, want %s", name, updated(), now)
		}
	}
	if err := fixture.fake.EditPullRequestBody(alice, number, "No Pull Request."); err == nil {
		t.Error("EditPullRequestBody() of an Issue succeeded")
	}
}
