package fakegithub_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// The fake records every change of a branch in its repository activity,
// with its time to the second, and serves it newest first across pages
// that it links by the repository's ID, as GitHub does, so a github_checks
// Stage on the default branch can tell the branch's head at a time
// (M7-Q66).
func TestTheActivityOfABranchRecordsEveryChangeNewestFirst(t *testing.T) {
	now := start
	fake, err := fakegithub.New(fakegithub.Config{
		Owner: owner, Repository: repository, RepositoryID: repositoryID, DefaultBranch: "main",
		Files:         map[string]string{"README.md": "widgets\n"},
		Apps:          []fakegithub.App{{Slug: developerApp, ID: 101, InstallationID: installationID}},
		WebhookSecret: secret,
		Now:           func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("fakegithub.New() error = %v", err)
	}
	t.Cleanup(fake.Close)
	client, err := githubapi.NewAPIClient(nil, fake.URL())
	if err != nil {
		t.Fatal(err)
	}
	created := fake.DefaultBranchHead()
	alice := fake.AddUser("alice", fakegithub.Write)
	heads := []string{created}
	for index := range 101 {
		now = now.Add(time.Minute + 300*time.Millisecond)
		head, err := fake.CommitDefaultBranch(alice, map[string]string{"README.md": fmt.Sprintf("widgets %d\n", index)})
		if err != nil {
			t.Fatal(err)
		}
		heads = append(heads, head)
	}
	if _, err := fake.PushBranch(alice, "feature", map[string]string{"feature.md": "elsewhere\n"}); err != nil {
		t.Fatal(err)
	}

	token, err := client.CreateInstallationToken(context.Background(), fake.AppJWT(developerApp), installationID)
	if err != nil {
		t.Fatal(err)
	}
	activities, err := client.ListBranchActivity(context.Background(), token.Token, owner, repository, repositoryID, "main", start)
	if err != nil {
		t.Fatalf("ListBranchActivity() error = %v", err)
	}
	if len(activities) != 102 {
		t.Fatalf("ListBranchActivity() = %d activities, want the creation of main and its 101 pushes, and none of feature", len(activities))
	}
	newest, oldest := activities[0], activities[101]
	if newest.Before != heads[100] || newest.After != heads[101] || newest.ActivityType != "push" || newest.Timestamp.Nanosecond() != 0 ||
		!newest.Timestamp.Equal(now.Truncate(time.Second)) {
		t.Errorf("the newest activity = %+v, want the last push at %s to the second", newest, now)
	}
	if oldest.ActivityType != "branch_creation" || oldest.After != created || !oldest.Timestamp.Equal(start) {
		t.Errorf("the oldest activity = %+v, want the creation of main at %s", oldest, start)
	}

	// A read back to a time stops at the change that left the head then.
	since := start.Add(90 * time.Second)
	activities, err = client.ListBranchActivity(context.Background(), token.Token, owner, repository, repositoryID, "main", since)
	if err != nil || len(activities) != 101 || activities[100].After != heads[1] {
		t.Errorf("ListBranchActivity(since %s) = %d activities, %v, want 101 ending with the first push", since, len(activities), err)
	}
}

// A delayed activity withholds the changes recorded since, while the branch
// already shows them, until it is released.
func TestADelayedActivityWithholdsNewerChanges(t *testing.T) {
	fixture := newFixture(t)
	alice := fixture.fake.AddUser("alice", fakegithub.Write)
	// Every change happens at start on the fixture clock, so the reads go
	// back before it.
	before := start.Add(-time.Second)
	release := fixture.fake.DelayActivity()
	head, err := fixture.fake.CommitDefaultBranch(alice, map[string]string{"README.md": "widgets 2\n"})
	fixture.must(err)
	activities, err := fixture.client.ListBranchActivity(context.Background(), fixture.token, owner, repository, repositoryID, "main", before)
	if err != nil || len(activities) != 1 || activities[0].ActivityType != "branch_creation" || fixture.fake.DefaultBranchHead() != head {
		t.Errorf("delayed ListBranchActivity() = %+v, %v, want only the creation of main while main is at %s", activities, err, head)
	}
	release()
	activities, err = fixture.client.ListBranchActivity(context.Background(), fixture.token, owner, repository, repositoryID, "main", before)
	if err != nil || len(activities) != 2 || activities[0].After != head {
		t.Errorf("released ListBranchActivity() = %+v, %v, want the push to %s first", activities, err, head)
	}
}

// The fake answers a commit with its committer's date, to the second, by
// the clock that stamps the activity, and a shift of the comment times moves
// it with the activity, so a Stage on the default branch can tell a head
// committed after its start while the activity records nothing (M7-Q66).
func TestACommitCarriesItsCommitterDate(t *testing.T) {
	now := start
	fake, err := fakegithub.New(fakegithub.Config{
		Owner: owner, Repository: repository, RepositoryID: repositoryID, DefaultBranch: "main",
		Files:         map[string]string{"README.md": "widgets\n"},
		Apps:          []fakegithub.App{{Slug: developerApp, ID: 101, InstallationID: installationID}},
		WebhookSecret: secret,
		Now:           func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("fakegithub.New() error = %v", err)
	}
	t.Cleanup(fake.Close)
	client, err := githubapi.NewAPIClient(nil, fake.URL())
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(5*time.Minute + 300*time.Millisecond)
	head, err := fake.CommitDefaultBranch(fake.AddUser("alice", fakegithub.Write), map[string]string{"README.md": "widgets 2\n"})
	if err != nil {
		t.Fatal(err)
	}
	token, err := client.CreateInstallationToken(context.Background(), fake.AppJWT(developerApp), installationID)
	if err != nil {
		t.Fatal(err)
	}
	branch, err := client.ResolveDefaultBranch(context.Background(), token.Token, owner, repository)
	if err != nil || branch.CommitSHA != head || !branch.CommittedAt.Equal(now.Truncate(time.Second)) {
		t.Fatalf("ResolveDefaultBranch() = %+v, %v, want %s committed at %s", branch, err, head, now.Truncate(time.Second))
	}

	fake.ShiftCommentTimes(time.Hour)
	branch, err = client.ResolveDefaultBranch(context.Background(), token.Token, owner, repository)
	activities, activityErr := client.ListBranchActivity(context.Background(), token.Token, owner, repository, repositoryID, "main", start.Add(-2*time.Hour))
	if err != nil || activityErr != nil || !branch.CommittedAt.Equal(now.Truncate(time.Second).Add(-time.Hour)) || !activities[0].Timestamp.Equal(branch.CommittedAt) {
		t.Errorf("after a shift, ResolveDefaultBranch() = %+v, %v and activity %+v, %v, want both moved back an hour", branch, err, activities, activityErr)
	}
}

// A withheld activity records no change at all, while the branch shows
// every change, until it is released.
func TestAWithheldActivityRecordsNothing(t *testing.T) {
	fixture := newFixture(t)
	before := start.Add(-time.Second)
	release := fixture.fake.WithholdActivity()
	head, err := fixture.fake.CommitDefaultBranch(fixture.fake.AddUser("alice", fakegithub.Write), map[string]string{"README.md": "widgets 2\n"})
	fixture.must(err)
	activities, err := fixture.client.ListBranchActivity(context.Background(), fixture.token, owner, repository, repositoryID, "main", before)
	if err != nil || len(activities) != 0 || fixture.fake.DefaultBranchHead() != head {
		t.Errorf("withheld ListBranchActivity() = %+v, %v, want none while main is at %s", activities, err, head)
	}
	release()
	activities, err = fixture.client.ListBranchActivity(context.Background(), fixture.token, owner, repository, repositoryID, "main", before)
	if err != nil || len(activities) != 2 || activities[0].After != head {
		t.Errorf("released ListBranchActivity() = %+v, %v, want the push to %s first", activities, err, head)
	}
}
