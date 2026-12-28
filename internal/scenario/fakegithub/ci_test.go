package fakegithub_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/workspace"
)

// openPullRequest opens #2 from omnigrex/w-1, which adds widgets.go and
// changes README.md, as the developer App.
func openPullRequest(fixture *fixture) (githubapi.PullRequest, string) {
	fixture.t.Helper()
	alice := fixture.fake.AddUser("alice", fakegithub.Write)
	issue, err := fixture.fake.CreateIssue(alice, "Add widgets", "Please add widgets.")
	fixture.must(err)
	head, err := fixture.fake.PushBranch(alice, "omnigrex/w-1", map[string]string{"widgets.go": "package widgets\n", "README.md": "widgets!\n"})
	fixture.must(err)
	marker, err := githubapi.RenderMarker(githubapi.Marker{WorkflowID: "70000000-0000-4000-8000-000000000001"})
	fixture.must(err)
	opened, err := fixture.client.OpenPullRequest(context.Background(), fixture.token, owner, repository, githubapi.OpenPullRequestRequest{
		Title: "Add widgets", Body: "Adds widgets.", Head: "omnigrex/w-1", Base: "main", IssueNumber: issue, Marker: marker,
	})
	fixture.must(err)
	return opened, head
}

func TestOpenPullRequestsHaveAVerifiableTestMergeAndCheckRunOnlyCI(t *testing.T) {
	fixture := newFixture(t)
	ctx := context.Background()
	opened, head := openPullRequest(fixture)
	fixture.must(fixture.fake.SetCheckRun(head, "ci", "completed", "success"))

	mapping := fixture.client.VerifyCITarget(ctx, fixture.token, owner, repository, repositoryID, opened.ID, opened.Number, head, "omnigrex/w-1", "main")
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
	head, err := fixture.fake.PushBranch(alice, "omnigrex/w-1", map[string]string{"widgets.go": "package widgets\n"})
	fixture.must(err)
	const remote = "https://github.com/acme/widgets.git"
	for branch, want := range map[string]string{"omnigrex/w-1": head, "omnigrex/absent": ""} {
		got, err := publisher.ObserveRemoteBranch(ctx, remote, fixture.token, branch)
		if err != nil || got != want {
			t.Errorf("ObserveRemoteBranch(%s) = (%q, %v), want %q", branch, got, err, want)
		}
	}
	if _, err := publisher.ObserveRemoteBranch(ctx, remote, "not-a-token", "omnigrex/w-1"); err == nil {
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
		inventory := fixture.client.DiscoverRequiredCI(ctx, fixture.token, owner, repository, repositoryID, "main")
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

// The fake serves commit statuses, newest first and with their links, and
// check runs and statuses of a Pull Request's test merge commit, as the
// real client's CI observation reads them.
func TestCommitStatusesAndTestMergeResults(t *testing.T) {
	fixture := newFixture(t)
	ctx := context.Background()
	opened, head := openPullRequest(fixture)
	merge, err := fixture.fake.TestMergeSHA(opened.Number)
	fixture.must(err)
	mapping := fixture.client.VerifyCITarget(ctx, fixture.token, owner, repository, repositoryID, opened.ID, opened.Number, head, "omnigrex/w-1", "main")
	if mapping.State != "verified" || mapping.TestMergeSHA != merge {
		t.Fatalf("VerifyCITarget() = %+v, want the verified test merge %s", mapping, merge)
	}
	link := "https://ci.example/" + strings.Repeat("x", 1500)
	fixture.must(fixture.fake.SetCommitStatus(head, "ci/build", "pending", ""))
	fixture.must(fixture.fake.SetCommitStatus(head, "ci/build", "failure", link))
	fixture.must(fixture.fake.SetCheckRun(merge, "e2e", "completed", "success"))
	observed := fixture.client.ObserveCI(ctx, fixture.token, owner, repository, head, repositoryID)
	if observed.Availability != githubapi.CIAvailable || len(observed.Statuses) != 2 || observed.Statuses[0].State != "failure" ||
		observed.Statuses[0].TargetURL != link || observed.Statuses[0].ID <= observed.Statuses[1].ID || len(observed.Checks) != 0 {
		t.Fatalf("ObserveCI(head) = %+v, want its two statuses, newest first with its link", observed)
	}
	merged := fixture.client.ObserveCI(ctx, fixture.token, owner, repository, merge, repositoryID)
	if merged.Availability != githubapi.CIAvailable || len(merged.Checks) != 1 || merged.Checks[0].Name != "e2e" || len(merged.Statuses) != 0 {
		t.Fatalf("ObserveCI(test merge) = %+v, want its e2e check run", merged)
	}
	for name, err := range map[string]error{
		"an unknown commit": fixture.fake.SetCommitStatus(strings.Repeat("0", 40), "ci/build", "success", ""),
		"a blank context":   fixture.fake.SetCommitStatus(head, " ", "success", ""),
		"an unknown state":  fixture.fake.SetCommitStatus(head, "ci/build", "neutral", ""),
	} {
		if err == nil {
			t.Errorf("SetCommitStatus() with %s succeeded", name)
		}
	}
}

// A Pull Request can be closed, merged, retargeted, and have its head branch
// renamed, and the real client reads each change.
func TestPullRequestsCloseMergeRetargetAndFollowRenames(t *testing.T) {
	ctx := context.Background()
	read := func(fixture *fixture, number int) githubapi.PullRequest {
		t.Helper()
		pull, err := fixture.client.GetPullRequest(ctx, fixture.token, owner, repository, number)
		fixture.must(err)
		return pull
	}

	fixture := newFixture(t)
	alice := fixture.fake.AddUser("maintainer", fakegithub.Write)
	opened, _ := openPullRequest(fixture)
	fixture.must(fixture.fake.ClosePullRequest(alice, opened.Number))
	if pull := read(fixture, opened.Number); pull.State != "closed" || pull.Merged {
		t.Errorf("closed Pull Request = %+v, want closed and not merged", pull)
	}
	if err := fixture.fake.ClosePullRequest(alice, opened.Number); err == nil {
		t.Error("ClosePullRequest() of a closed Pull Request succeeded")
	}

	fixture = newFixture(t)
	alice = fixture.fake.AddUser("maintainer", fakegithub.Write)
	opened, head := openPullRequest(fixture)
	base := fixture.fake.DefaultBranchHead()
	fixture.must(fixture.fake.MergePullRequest(alice, opened.Number))
	if pull := read(fixture, opened.Number); pull.State != "closed" || !pull.Merged {
		t.Errorf("merged Pull Request = %+v, want closed and merged", pull)
	}
	if tip := fixture.fake.DefaultBranchHead(); tip == base || tip == head {
		t.Errorf("default branch after the merge = %s, want a new commit on %s", tip, base)
	}

	fixture = newFixture(t)
	alice = fixture.fake.AddUser("maintainer", fakegithub.Write)
	opened, _ = openPullRequest(fixture)
	_, err := fixture.fake.PushBranch(alice, "release", map[string]string{"RELEASE.md": "1.0\n"})
	fixture.must(err)
	fixture.must(fixture.fake.RetargetPullRequest(alice, opened.Number, "release"))
	if pull := read(fixture, opened.Number); pull.State != "open" || pull.Base.Ref != "release" {
		t.Errorf("retargeted Pull Request = %+v, want open onto release", pull)
	}
	fixture.must(fixture.fake.RenameBranch(alice, "omnigrex/w-1", "renamed/issue-1"))
	if pull := read(fixture, opened.Number); pull.State != "open" || pull.Head.Ref != "renamed/issue-1" {
		t.Errorf("Pull Request after its head branch was renamed = %+v, want its head ref renamed/issue-1", pull)
	}
	if err := fixture.fake.RenameBranch(alice, "main", "trunk"); err == nil {
		t.Error("RenameBranch() of the default branch succeeded")
	}
	if err := fixture.fake.RetargetPullRequest(alice, opened.Number, "missing"); err == nil {
		t.Error("RetargetPullRequest() onto a missing branch succeeded")
	}
}

// The fake serves the effective ruleset rules of a branch, which the real
// client's discovery reads as required checks or as rules it cannot
// resolve, and they replace and clear like branch protection.
func TestBranchRulesServeRulesetRequirements(t *testing.T) {
	fixture := newFixture(t)
	ctx := context.Background()
	fixture.must(fixture.fake.SetBranchRules("main",
		fakegithub.RulesetRule{Type: "required_status_checks", RulesetID: 41, Required: []fakegithub.RequiredCheck{{Context: "lint", AppID: 7}}},
		fakegithub.RulesetRule{Type: "workflows", RulesetID: 42}))
	inventory := fixture.client.DiscoverRequiredCI(ctx, fixture.token, owner, repository, repositoryID, "main")
	want := []githubapi.CIRequirement{{Context: "lint", AppID: 7, Source: owner + "/" + repository, SourceType: "Repository", RulesetID: 41}}
	if !slices.Equal(inventory.Requirements, want) || len(inventory.Unresolved) != 1 || inventory.Unresolved[0].RulesetID != 42 || len(inventory.Failures) != 0 {
		t.Fatalf("DiscoverRequiredCI() = %+v, want the ruleset's lint and its unresolved workflows rule", inventory)
	}
	fixture.must(fixture.fake.SetBranchRules("main"))
	if inventory := fixture.client.DiscoverRequiredCI(ctx, fixture.token, owner, repository, repositoryID, "main"); len(inventory.Requirements) != 0 || len(inventory.Unresolved) != 0 {
		t.Errorf("DiscoverRequiredCI() after clearing the rules = %+v, want none", inventory)
	}
	for name, rule := range map[string]fakegithub.RulesetRule{
		"no type":                     {RulesetID: 1},
		"no ruleset":                  {Type: "workflows"},
		"checks of a non-checks rule": {Type: "workflows", RulesetID: 1, Required: []fakegithub.RequiredCheck{{Context: "ci"}}},
	} {
		if err := fixture.fake.SetBranchRules("main", rule); err == nil {
			t.Errorf("SetBranchRules() with %s succeeded", name)
		}
	}
	if err := fixture.fake.SetBranchRules("missing"); err == nil {
		t.Error("SetBranchRules() of a missing branch succeeded")
	}
}

// The fake lists a commit's check runs at most 100 at a time and links the
// next page by the repository's ID, as GitHub does, so the real client
// reads a head with more than 100 check runs across both pages.
func TestCheckRunsArePagedByTheRepositoryID(t *testing.T) {
	fixture := newFixture(t)
	ctx := context.Background()
	head := fixture.fake.DefaultBranchHead()
	for i := range 101 {
		fixture.must(fixture.fake.SetCheckRun(head, fmt.Sprintf("check-%03d", i), "completed", "success"))
	}
	observed := fixture.client.ObserveCI(ctx, fixture.token, owner, repository, head, repositoryID)
	if len(observed.Failures) != 0 || len(observed.Checks) != 101 || observed.Checks[100].Name != "check-100" {
		t.Fatalf("ObserveCI() = %d check runs, failures %+v, want all 101 of them", len(observed.Checks), observed.Failures)
	}
	var pages []string
	for _, request := range fixture.fake.Requests() {
		if strings.HasSuffix(request.Path, "/commits/"+head+"/check-runs") {
			pages = append(pages, request.Path)
		}
	}
	want := []string{
		"/repos/" + owner + "/" + repository + "/commits/" + head + "/check-runs",
		fmt.Sprintf("/repositories/%d/commits/%s/check-runs", repositoryID, head),
	}
	if !slices.Equal(pages, want) {
		t.Errorf("check-run pages read = %q, want the first by the repository's name and the second by its ID %q", pages, want)
	}
}

// Check runs of different Apps with one name are different check runs, each
// served with its App, and SetCheckRun's are GitHub Actions'.
func TestCheckRunsOfDifferentApps(t *testing.T) {
	fixture := newFixture(t)
	ctx := context.Background()
	head := fixture.fake.DefaultBranchHead()
	fixture.must(fixture.fake.SetCheckRun(head, "ci", "completed", "success"))
	fixture.must(fixture.fake.SetAppCheckRun(7, head, "ci", "completed", "failure"))
	fixture.must(fixture.fake.SetAppCheckRun(7, head, "ci", "completed", "success"))
	observed := fixture.client.ObserveCI(ctx, fixture.token, owner, repository, head, repositoryID)
	apps := map[int64]string{}
	for _, run := range observed.Checks {
		if run.Name == "ci" && run.App != nil {
			apps[run.App.ID] = run.Conclusion
		}
	}
	if len(observed.Checks) != 2 || apps[fakegithub.ActionsAppID] != "success" || apps[7] != "success" {
		t.Fatalf("ObserveCI() check runs = %+v, want ci of GitHub Actions and ci of App 7, both succeeded", observed.Checks)
	}
	if err := fixture.fake.SetAppCheckRun(0, head, "ci", "completed", "success"); err == nil {
		t.Error("SetAppCheckRun() without an App succeeded")
	}
}

// A GitHub Actions check suite is served per workflow run of a commit, with
// a conclusion only once it completed, independently of its check runs: a
// suite whose existing check runs all succeeded stays in progress while
// jobs chained through needs: have not run.
func TestCheckSuitesOfACommit(t *testing.T) {
	fixture := newFixture(t)
	head := fixture.fake.DefaultBranchHead()
	fixture.must(fixture.fake.SetCheckRun(head, "deploy-smoke", "completed", "success"))
	fixture.must(fixture.fake.SetCheckSuite(head, "CI", "completed", "success"))
	fixture.must(fixture.fake.SetCheckSuite(head, "Deploy", "queued", ""))
	fixture.must(fixture.fake.SetCheckSuite(head, "Deploy", "in_progress", ""))

	var listed struct {
		TotalCount  int `json:"total_count"`
		CheckSuites []struct {
			ID         int64   `json:"id"`
			HeadSHA    string  `json:"head_sha"`
			HeadBranch *string `json:"head_branch"`
			Status     string  `json:"status"`
			Conclusion *string `json:"conclusion"`
			App        struct {
				ID int64 `json:"id"`
			} `json:"app"`
		} `json:"check_suites"`
	}
	if status := fixture.getJSON(path("/commits/"+head+"/check-suites"), &listed); status != http.StatusOK {
		t.Fatalf("GET check-suites status = %d, want 200", status)
	}
	suites := listed.CheckSuites
	if listed.TotalCount != 2 || len(suites) != 2 || suites[0].ID == suites[1].ID {
		t.Fatalf("check suites = %+v, want CI and Deploy", listed)
	}
	for _, suite := range suites {
		if suite.HeadSHA != head || suite.HeadBranch == nil || *suite.HeadBranch != "main" || suite.App.ID != fakegithub.ActionsAppID {
			t.Errorf("check suite %+v, want a GitHub Actions suite of the head of main", suite)
		}
	}
	if suites[0].Status != "completed" || suites[0].Conclusion == nil || *suites[0].Conclusion != "success" {
		t.Errorf("CI suite = %+v, want completed with success", suites[0])
	}
	if suites[1].Status != "in_progress" || suites[1].Conclusion != nil {
		t.Errorf("Deploy suite = %+v, want in progress without a conclusion", suites[1])
	}

	for name, set := range map[string]func() error{
		"an unknown commit":           func() error { return fixture.fake.SetCheckSuite("deadbeef", "CI", "queued", "") },
		"no workflow":                 func() error { return fixture.fake.SetCheckSuite(head, " ", "queued", "") },
		"a conclusion before the end": func() error { return fixture.fake.SetCheckSuite(head, "CI", "in_progress", "success") },
		"no conclusion at the end":    func() error { return fixture.fake.SetCheckSuite(head, "CI", "completed", "") },
		"an unknown status":           func() error { return fixture.fake.SetCheckSuite(head, "CI", "done", "") },
	} {
		if err := set(); err == nil {
			t.Errorf("SetCheckSuite() with %s succeeded", name)
		}
	}
}

// Retaining a merge caches its actual parents, not a desired verification
// result. Base history advances independently; a changed head regenerates it.
func TestRetainedTestMergeKeepsAncestorProvenanceUntilHeadMoves(t *testing.T) {
	fixture := newFixture(t)
	opened, head := openPullRequest(fixture)
	base := fixture.fake.DefaultBranchHead()
	merge, err := fixture.fake.TestMergeSHA(opened.Number)
	fixture.must(err)
	fixture.must(fixture.fake.RetainTestMerge(opened.Number))
	alice := fixture.fake.AddUser("base-maintainer", fakegithub.Write)
	tip, err := fixture.fake.CommitDefaultBranch(alice, map[string]string{"base.txt": "advance"})
	fixture.must(err)
	verify := func(head string) githubapi.CITargetMapping {
		return fixture.client.VerifyCITarget(context.Background(), fixture.token, owner, repository, repositoryID, opened.ID, opened.Number, head, "omnigrex/w-1", "main")
	}
	mapping := verify(head)
	if mapping.State != "verified" || mapping.TestMergeSHA != merge || mapping.BaseSHA != tip || mapping.TestMergeBaseSHA != base {
		t.Fatalf("ancestor mapping = %+v", mapping)
	}
	head, err = fixture.fake.PushBranch(alice, "omnigrex/w-1", map[string]string{"head.txt": "advance"})
	fixture.must(err)
	mapping = verify(head)
	if mapping.State != "verified" || mapping.TestMergeSHA == merge || mapping.BaseSHA != tip || mapping.TestMergeBaseSHA != tip {
		t.Fatalf("regenerated mapping = %+v", mapping)
	}
}
