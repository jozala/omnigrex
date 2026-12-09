package fakegithub_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/workspace"
)

// openPullRequest opens #2 from omnigrex/issue-1, which adds widgets.go and
// changes README.md, as the developer App.
func openPullRequest(fixture *fixture) (githubapi.PullRequest, string) {
	fixture.t.Helper()
	alice := fixture.fake.AddUser("alice", fakegithub.Write)
	issue, err := fixture.fake.CreateIssue(alice, "Add widgets", "Please add widgets.")
	fixture.must(err)
	head, err := fixture.fake.PushBranch(alice, "omnigrex/issue-1", map[string]string{"widgets.go": "package widgets\n", "README.md": "widgets!\n"})
	fixture.must(err)
	marker, err := githubapi.RenderMarker(githubapi.Marker{WorkflowID: "70000000-0000-4000-8000-000000000001"})
	fixture.must(err)
	opened, err := fixture.client.OpenPullRequest(context.Background(), fixture.token, owner, repository, githubapi.OpenPullRequestRequest{
		Title: "Add widgets", Body: "Adds widgets.", Head: "omnigrex/issue-1", Base: "main", IssueNumber: issue, Marker: marker,
	})
	fixture.must(err)
	return opened, head
}

func TestOpenPullRequestsHaveAVerifiableTestMergeAndCheckRunOnlyCI(t *testing.T) {
	fixture := newFixture(t)
	ctx := context.Background()
	opened, head := openPullRequest(fixture)
	fixture.must(fixture.fake.SetCheckRun(head, "ci", "completed", "success"))

	mapping := fixture.client.VerifyCITarget(ctx, fixture.token, owner, repository, repositoryID, opened.ID, opened.Number, head, "omnigrex/issue-1", "main")
	if mapping.State != "verified" || len(mapping.Failures) != 0 || mapping.TestMergeSHA == "" || mapping.TestMergeSHA == head ||
		mapping.BaseSHA != fixture.fake.DefaultBranchHead() {
		t.Fatalf("VerifyCITarget() = %+v, want a verified test merge onto the default branch head", mapping)
	}
	observed := fixture.client.ObserveCI(ctx, fixture.token, owner, repository, head, repositoryID)
	if observed.Availability != githubapi.CIAvailable || len(observed.Failures) != 0 || len(observed.Checks) != 1 || observed.Checks[0].Name != "ci" || len(observed.Statuses) != 0 {
		t.Fatalf("ObserveCI(head) = %+v, want the one ci check run and no statuses", observed)
	}
	merged := fixture.client.ObserveCI(ctx, fixture.token, owner, repository, mapping.TestMergeSHA, repositoryID)
	if merged.Availability != githubapi.CIAvailable || len(merged.Failures) != 0 || len(merged.Checks) != 0 || len(merged.Statuses) != 0 {
		t.Fatalf("ObserveCI(test merge) = %+v, want no CI results", merged)
	}

	files, err := fixture.client.ListPullRequestFiles(ctx, fixture.token, owner, repository, opened.Number)
	fixture.must(err)
	want := []githubapi.PullRequestFile{{Filename: "README.md", Status: "modified"}, {Filename: "widgets.go", Status: "added"}}
	if len(files) != len(want) {
		t.Fatalf("ListPullRequestFiles() = %+v, want %+v", files, want)
	}
	for index := range want {
		if files[index].Filename != want[index].Filename || files[index].Status != want[index].Status || files[index].Patch != nil {
			t.Fatalf("ListPullRequestFiles() = %+v, want %+v without patches", files, want)
		}
	}
	if mutations := fixture.fake.Mutations(); mutations[len(mutations)-1].Path != path("/check-runs") {
		t.Errorf("CI observation recorded mutations: %+v", mutations)
	}
}

func TestCommentEditsAndDeletionsAreLoggedByMarkerClassAndEmitWebhooks(t *testing.T) {
	fixture := newFixture(t)
	ctx := context.Background()
	alice := fixture.fake.AddUser("alice", fakegithub.Write)
	issue, err := fixture.fake.CreateIssue(alice, "Add widgets", "Please add widgets.")
	fixture.must(err)
	marker, err := githubapi.RenderMarker(githubapi.Marker{WorkflowID: "70000000-0000-4000-8000-000000000001", OperationID: "70000000-0000-4000-8000-000000000001"})
	fixture.must(err)
	posted, err := fixture.client.CreateIssueComment(ctx, fixture.token, owner, repository, issue, githubapi.CommentRequest{Body: "Waiting for CI.", Marker: marker})
	fixture.must(err)
	edited, err := fixture.client.UpdateIssueComment(ctx, fixture.token, owner, repository, issue, posted.ID, githubapi.CommentRequest{Body: "CI passed.", Marker: marker})
	fixture.must(err)
	if edited.ID != posted.ID || edited.Body != githubapi.JoinBodyParts("CI passed.", marker) {
		t.Fatalf("UpdateIssueComment() = %+v", edited)
	}
	fixture.must(fixture.client.DeleteIssueComment(ctx, fixture.token, owner, repository, posted.ID))
	if err := fixture.client.DeleteIssueComment(ctx, fixture.token, owner, repository, posted.ID); err == nil {
		t.Error("DeleteIssueComment() of a deleted comment succeeded, want Not Found")
	}
	comments, err := fixture.client.ListIssueComments(ctx, fixture.token, owner, repository, issue)
	fixture.must(err)
	if len(comments) != 0 {
		t.Errorf("ListIssueComments() = %+v, want none", comments)
	}

	mutations := fixture.fake.Mutations()
	requireMutations(t, mutations[len(mutations)-3:], []semanticMutation{
		{actorRequest{developerBot, http.MethodPost, path("/issues/1/comments")}, map[string]string{"class": "omnigrex"}},
		{actorRequest{developerBot, http.MethodPatch, path("/issues/comments")}, map[string]string{"class": "omnigrex", "number": "1"}},
		{actorRequest{developerBot, http.MethodDelete, path("/issues/comments")}, map[string]string{"class": "omnigrex", "number": "1"}},
	})
	fixture.deliver()
	var payload struct {
		Comment struct {
			ID   int64  `json:"id"`
			Body string `json:"body"`
		} `json:"comment"`
	}
	fixture.must(json.Unmarshal(fixture.delivery("issue_comment", "edited").Payload, &payload))
	if payload.Comment.ID != posted.ID || payload.Comment.Body != edited.Body {
		t.Errorf("issue_comment.edited comment = %+v, want the edited comment", payload.Comment)
	}
	fixture.must(json.Unmarshal(fixture.delivery("issue_comment", "deleted").Payload, &payload))
	if payload.Comment.ID != posted.ID {
		t.Errorf("issue_comment.deleted comment = %+v, want the deleted comment", payload.Comment)
	}
}

func TestPublisherObservesRemoteBranchesAndRefusesUnmodeledRecovery(t *testing.T) {
	fixture := newFixture(t)
	ctx := context.Background()
	publisher, err := fakegithub.NewPublisher(fixture.fake)
	fixture.must(err)
	alice := fixture.fake.AddUser("alice", fakegithub.Write)
	head, err := fixture.fake.PushBranch(alice, "omnigrex/issue-1", map[string]string{"widgets.go": "package widgets\n"})
	fixture.must(err)
	const remote = "https://github.com/acme/widgets.git"
	for branch, want := range map[string]string{"omnigrex/issue-1": head, "omnigrex/absent": ""} {
		got, err := publisher.ObserveRemoteBranch(ctx, remote, fixture.token, branch)
		if err != nil || got != want {
			t.Errorf("ObserveRemoteBranch(%s) = (%q, %v), want %q", branch, got, err, want)
		}
	}
	if _, err := publisher.ObserveRemoteBranch(ctx, remote, "not-a-token", "omnigrex/issue-1"); err == nil {
		t.Error("ObserveRemoteBranch() with an unknown token succeeded")
	}
	if _, err := publisher.ReconcilePublication(ctx, workspace.PublicationReconciliation{}); !errors.Is(err, fakegithub.ErrNotModeled) {
		t.Errorf("ReconcilePublication() error = %v, want ErrNotModeled", err)
	}
	if err := publisher.PrepareRecoveredPublication(ctx, "assignment", remote, fixture.token, head); !errors.Is(err, fakegithub.ErrNotModeled) {
		t.Errorf("PrepareRecoveredPublication() error = %v, want ErrNotModeled", err)
	}
}

// The real client's required-CI discovery reads the fake's branch
// protection: an unprotected default branch requires nothing, a protected
// one exactly its required status checks with their producer App, and the
// repository has no rulesets. Protection is configuration, not a mutation.
func TestBranchProtectionServesTheRequiredStatusChecks(t *testing.T) {
	fixture := newFixture(t)
	ctx := context.Background()
	head := fixture.fake.DefaultBranchHead()
	mutations := len(fixture.fake.Mutations())
	discover := func() githubapi.CIInventory {
		t.Helper()
		inventory := fixture.client.DiscoverRequiredCI(ctx, fixture.token, owner, repository, "main")
		if inventory.Availability != githubapi.CIAvailable || len(inventory.Failures) != 0 || len(inventory.Unresolved) != 0 || inventory.BranchSHA != head {
			t.Fatalf("DiscoverRequiredCI() = %+v, want an available inventory of %s", inventory, head)
		}
		return inventory
	}

	if inventory := discover(); len(inventory.Requirements) != 0 {
		t.Errorf("requirements of the unprotected branch = %+v, want none", inventory.Requirements)
	}
	fixture.must(fixture.fake.ProtectBranch("main", fakegithub.RequiredCheck{Context: "ci", AppID: 15368}, fakegithub.RequiredCheck{Context: "e2e"}))
	want := []githubapi.CIRequirement{{Context: "ci", AppID: 15368, Source: "classic"}, {Context: "e2e", Source: "classic"}}
	if inventory := discover(); !slices.Equal(inventory.Requirements, want) {
		t.Errorf("requirements of the protected branch = %+v, want %+v", inventory.Requirements, want)
	}
	fixture.must(fixture.fake.ProtectBranch("main"))
	if inventory := discover(); len(inventory.Requirements) != 0 {
		t.Errorf("requirements of a branch protected without required checks = %+v, want none", inventory.Requirements)
	}

	for name, required := range map[string][]fakegithub.RequiredCheck{
		"a blank context":     {{Context: " "}},
		"a duplicate context": {{Context: "ci"}, {Context: "ci", AppID: 15368}},
		"a negative App":      {{Context: "ci", AppID: -1}},
	} {
		if err := fixture.fake.ProtectBranch("main", required...); err == nil {
			t.Errorf("ProtectBranch() with %s succeeded", name)
		}
	}
	if err := fixture.fake.ProtectBranch("missing", fakegithub.RequiredCheck{Context: "ci"}); err == nil {
		t.Error("ProtectBranch() of a missing branch succeeded")
	}
	if got := len(fixture.fake.Mutations()); got != mutations {
		t.Errorf("mutations = %d after protecting the branch, want %d", got, mutations)
	}
}
