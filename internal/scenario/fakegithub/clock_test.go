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
