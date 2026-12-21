package fakegithub_test

import (
	"net/http"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// pullHead is the head part of the single Pull Request answer.
type pullHead struct {
	Head struct {
		SHA string `json:"sha"`
	} `json:"head"`
}

// GitHub updates a Pull Request after a push asynchronously, so a read
// right after a push may still report the head before it. A lag of the
// Pull Request's head holds for reads after the head moved only, as many
// as the scenario set, and then reads report the head as it is.
func TestALaggedPullRequestHeadIsReportedForTheReadsAfterAPush(t *testing.T) {
	fixture := newFixture(t)
	opened, head := openPullRequest(fixture)
	bob := fixture.fake.AddUser("bob", fakegithub.Write)
	read := func() string {
		var answer pullHead
		fixture.call(http.MethodGet, path("/pulls/2"), nil, &answer)
		return answer.Head.SHA
	}
	if err := fixture.fake.LagPullRequestHead(opened.Number, 0); err == nil {
		t.Error("LagPullRequestHead() of no reads succeeded")
	}
	fixture.must(fixture.fake.LagPullRequestHead(opened.Number, 2))
	if got := read(); got != head {
		t.Errorf("a read before the head moved = %s, want the head %s", got, head)
	}
	moved, err := fixture.fake.PushBranch(bob, "omnigrex/issue-1", map[string]string{"widgets.go": "package widgets // moved\n"})
	fixture.must(err)
	for index := range 2 {
		if got := read(); got != head {
			t.Errorf("read %d after the push = %s, want the stale head %s", index+1, got, head)
		}
	}
	if got := read(); got != moved {
		t.Errorf("a read after the lag = %s, want the moved head %s", got, moved)
	}
}

// A list of Pull Requests may lag too: a lag of the list holds for the
// lists after the head moved only, as many as the scenario set, and leaves
// the single Pull Request endpoint current.
func TestALaggedPullRequestListReportsTheStaleHead(t *testing.T) {
	fixture := newFixture(t)
	opened, head := openPullRequest(fixture)
	bob := fixture.fake.AddUser("bob", fakegithub.Write)
	list := func() string {
		var answer []pullHead
		fixture.call(http.MethodGet, path("/pulls?head="+owner+":omnigrex/issue-1"), nil, &answer)
		if len(answer) != 1 {
			t.Fatalf("listed %d Pull Requests, want one", len(answer))
		}
		return answer[0].Head.SHA
	}
	single := func() string {
		var answer pullHead
		fixture.call(http.MethodGet, path("/pulls/2"), nil, &answer)
		return answer.Head.SHA
	}
	if err := fixture.fake.LagPullRequestListHead(opened.Number, 0); err == nil {
		t.Error("LagPullRequestListHead() of no reads succeeded")
	}
	fixture.must(fixture.fake.LagPullRequestListHead(opened.Number, 1))
	if got := list(); got != head {
		t.Errorf("a list before the head moved = %s, want the head %s", got, head)
	}
	moved, err := fixture.fake.PushBranch(bob, "omnigrex/issue-1", map[string]string{"widgets.go": "package widgets // moved\n"})
	fixture.must(err)
	if got := single(); got != moved {
		t.Errorf("the single Pull Request after the push = %s, want the moved head %s", got, moved)
	}
	if got := list(); got != head {
		t.Errorf("the list after the push = %s, want the stale head %s", got, head)
	}
	if got := list(); got != moved {
		t.Errorf("a list after the lag = %s, want the moved head %s", got, moved)
	}
}
