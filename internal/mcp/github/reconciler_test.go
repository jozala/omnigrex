package github_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
	"github.com/jozala/omnigrex/internal/publication"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/workflow"
	"github.com/jozala/omnigrex/internal/workspace"
)

func TestProductionReconcilerFindsExactCommentArtifactUsingReservationIdentity(t *testing.T) {
	marker, err := githubapi.RenderMarker(githubapi.Marker{
		WorkflowID: "workflow-1", AgentParticipantID: "assignment-1", OperationID: mcptest.ReconciliationMutationID,
	})
	if err != nil {
		t.Fatal(err)
	}
	api := &mcptest.ReconciliationGitHub{IssueComments: []githubapi.IssueComment{
		{ID: 701, NodeID: "IC_701", Body: "Visible update\n\n" + marker, HTMLURL: "https://github.test/acme/widgets/issues/12#issuecomment-701"},
		{ID: 702, NodeID: "IC_702", Body: "Visible update\n\n<!-- omnigrex:v1 workflow=workflow-1 assignment=assignment-1 operation=caller-key -->"},
	}}
	reconciler := mcptest.NewReconciler(t, api, &mcptest.ReconciliationPublications{})
	mutation := mcptest.ReconciliationMutation(mcp.ToolCommentOnIssue, `{"operation_id":"caller-key","body":"Visible update"}`)
	mutation.ExternalResourceID = "9123:456"
	mutation.State = store.MutationSucceeded

	result, err := reconciler.Reconcile(context.Background(), mcptest.ReconciliationContext(), mutation)
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if result.Disposition != mcpgithub.ReconciliationFound || result.Outcome.State != store.MutationSucceeded ||
		string(result.Outcome.Result) != `{"comment_id":701,"node_id":"IC_701","html_url":"https://github.test/acme/widgets/issues/12#issuecomment-701"}` {
		t.Fatalf("Reconcile() = %#v", result)
	}
	if api.IssueNumber != 12 || api.Credential != "developer-secret" {
		t.Fatalf("GitHub lookup = credential %q, Issue %d", api.Credential, api.IssueNumber)
	}
}

func TestProductionReconcilerFindsSignedCommentFromPersistedSignature(t *testing.T) {
	marker, err := githubapi.RenderMarker(githubapi.Marker{
		WorkflowID: "workflow-1", AgentParticipantID: "assignment-1", OperationID: mcptest.ReconciliationMutationID,
	})
	if err != nil {
		t.Fatal(err)
	}
	signature := "_By Omnigrex: `implementation-specialist` [Developer]_"
	reservation := `{"operation_id":"caller-key","body":"Visible update","signature":"` + signature + `"}`

	t.Run("signed match", func(t *testing.T) {
		api := &mcptest.ReconciliationGitHub{IssueComments: []githubapi.IssueComment{
			{ID: 701, NodeID: "IC_701", Body: "Visible update\n\n" + signature + "\n\n" + marker, HTMLURL: "https://github.test/acme/widgets/issues/12#issuecomment-701"},
		}}
		reconciler := mcptest.NewReconciler(t, api, &mcptest.ReconciliationPublications{})
		mutation := mcptest.ReconciliationMutation(mcp.ToolCommentOnIssue, reservation)
		mutation.ExternalResourceID = "9123:456"
		mutation.State = store.MutationSucceeded

		result, err := reconciler.Reconcile(context.Background(), mcptest.ReconciliationContext(), mutation)
		if err != nil {
			t.Fatalf("Reconcile() error = %v", err)
		}
		if result.Disposition != mcpgithub.ReconciliationFound || result.Outcome.State != store.MutationSucceeded ||
			string(result.Outcome.Result) != `{"comment_id":701,"node_id":"IC_701","html_url":"https://github.test/acme/widgets/issues/12#issuecomment-701"}` {
			t.Fatalf("Reconcile() = %#v", result)
		}
	})

	t.Run("changed signature does not match", func(t *testing.T) {
		api := &mcptest.ReconciliationGitHub{IssueComments: []githubapi.IssueComment{
			{ID: 703, NodeID: "IC_703", Body: "Visible update\n\n_By Omnigrex: `other-profile` [Developer]_\n\n" + marker, HTMLURL: "https://github.test/acme/widgets/issues/12#issuecomment-703"},
		}}
		reconciler := mcptest.NewReconciler(t, api, &mcptest.ReconciliationPublications{})
		mutation := mcptest.ReconciliationMutation(mcp.ToolCommentOnIssue, reservation)
		mutation.ExternalResourceID = "9123:456"
		mutation.State = store.MutationSucceeded

		result, err := reconciler.Reconcile(context.Background(), mcptest.ReconciliationContext(), mutation)
		if err != nil {
			t.Fatalf("Reconcile() error = %v", err)
		}
		if result.Disposition != mcpgithub.ReconciliationUnresolved {
			t.Fatalf("Reconcile() = %#v, want unresolved", result)
		}
	})
}

func TestProductionReconcilerUsesDeveloperCredentialsForReviewerPullRequestComments(t *testing.T) {
	marker := mcptest.ReconciliationMarker(t, mcptest.ReconciliationMutationID)
	api := &mcptest.ReconciliationGitHub{IssueComments: []githubapi.IssueComment{{
		ID: 702, NodeID: "IC_702", Body: "Reviewer update\n\n" + marker,
		HTMLURL: "https://github.test/acme/widgets/pull/23#issuecomment-702",
	}}}
	reconciler := mcptest.NewReconciler(t, api, &mcptest.ReconciliationPublications{})
	reconciliation := mcptest.ReconciliationContext()
	reconciliation.Role = workflow.RoleReviewer
	mutation := mcptest.ReconciliationMutation(mcp.ToolCommentOnPullRequest, `{"operation_id":"caller-key","body":"Reviewer update"}`)
	mutation.ExternalResourceID = "9123:654"
	mutation.State = store.MutationSucceeded

	result, err := reconciler.Reconcile(context.Background(), reconciliation, mutation)
	if err != nil || result.Disposition != mcpgithub.ReconciliationFound {
		t.Fatalf("Reconcile(comment_on_pull_request) = (%#v, %v)", result, err)
	}
	if api.IssueNumber != 23 || api.Credential != "developer-secret" {
		t.Fatalf("GitHub lookup = credential %q, Pull Request %d", api.Credential, api.IssueNumber)
	}
}

func TestProductionReconcilerFindsExactPullRequestAndReviewArtifacts(t *testing.T) {
	reconciliation := mcptest.ReconciliationContext()
	marker := mcptest.ReconciliationMarker(t, mcptest.ReconciliationMutationID)
	t.Run("open Pull Request", func(t *testing.T) {
		api := &mcptest.ReconciliationGitHub{PullRequests: []githubapi.PullRequest{{
			ID: 654, NodeID: "PR_654", Number: 23, Title: "Implement it",
			Body: "Description\n\nCloses #12\n\n" + marker, State: "closed",
			HTMLURL: "https://github.test/acme/widgets/pull/23",
			Head:    githubapi.PullRequestBranch{Ref: "omnigrex/issue-12", SHA: mcptest.HeadSHA},
			Base:    githubapi.PullRequestBranch{Ref: "main", SHA: "1123456789abcdef0123456789abcdef01234567"},
		}}}
		reconciler := mcptest.NewReconciler(t, api, &mcptest.ReconciliationPublications{})
		mutation := mcptest.ReconciliationMutation(mcp.ToolOpenPR, `{"operation_id":"caller-open","title":"Implement it","body":"Description"}`)
		mutation.ExternalResourceID = "9123:omnigrex/issue-12:main"
		mutation.State = store.MutationSucceeded

		result, err := reconciler.Reconcile(context.Background(), reconciliation, mutation)
		if err != nil || result.Disposition != mcpgithub.ReconciliationFound {
			t.Fatalf("Reconcile(open_pr) = (%#v, %v)", result, err)
		}
		evidence, err := publication.DecodeOpenResult(result.Outcome.Result)
		want := publication.OpenResult{Version: 1, PullRequestID: 654, NodeID: "PR_654", Number: 23, HTMLURL: "https://github.test/acme/widgets/pull/23", HeadSHA: mcptest.HeadSHA, RepositoryID: 9123, RepositoryOwner: "acme", RepositoryName: "widgets", BaseRef: "main", BaseSHA: "1123456789abcdef0123456789abcdef01234567", HeadRef: "omnigrex/issue-12", Status: "CLOSED"}
		if err != nil || evidence != want {
			t.Fatalf("recovered open evidence = %#v, %v; want %#v", evidence, err, want)
		}
		if api.PullRequestQuery != (githubapi.ListPullRequestsRequest{Head: "omnigrex/issue-12", Base: "main"}) {
			t.Fatalf("ListPullRequests request = %#v", api.PullRequestQuery)
		}
	})

	t.Run("submitted review", func(t *testing.T) {
		reconciliation.Role = workflow.RoleReviewer
		reconciliation.ReviewerActorID = 91
		api := &mcptest.ReconciliationGitHub{Reviews: []githubapi.Review{{
			ID: 801, NodeID: "PRR_801", State: "CHANGES_REQUESTED", Body: "Fix this\n\n" + marker,
			CommitID: mcptest.HeadSHA, User: githubapi.User{ID: 91, Login: "reviewer-app"},
			HTMLURL: "https://github.test/acme/widgets/pull/23#pullrequestreview-801",
		}}}
		reconciler := mcptest.NewReconciler(t, api, &mcptest.ReconciliationPublications{})
		mutation := mcptest.ReconciliationMutation(mcp.ToolSubmitReview, `{"operation_id":"caller-review","event":"REQUEST_CHANGES","body":"Fix this","comments":[]}`)
		mutation.ExternalResourceID = "9123:654"
		mutation.State = store.MutationSucceeded

		result, err := reconciler.Reconcile(context.Background(), reconciliation, mutation)
		if err != nil || result.Disposition != mcpgithub.ReconciliationFound ||
			string(result.Outcome.Result) != `{"review_id":801,"node_id":"PRR_801","state":"CHANGES_REQUESTED","commit_id":"0123456789abcdef0123456789abcdef01234567","actor_id":91,"html_url":"https://github.test/acme/widgets/pull/23#pullrequestreview-801"}` {
			t.Fatalf("Reconcile(submit_review) = (%#v, %v)", result, err)
		}
		if api.ReviewNumber != 23 || api.Credential != "reviewer-secret" {
			t.Fatalf("review lookup = credential %q, Pull Request %d", api.Credential, api.ReviewNumber)
		}
	})
}

func TestProductionReconcilerVerifiesReservedInlineComments(t *testing.T) {
	marker := mcptest.ReconciliationMarker(t, mcptest.ReconciliationMutationID)
	signature := "_By Omnigrex: `review-specialist` [Reviewer]_"
	line := 12
	reviewID := int64(801)
	reviewBody := "Fix this\n\n" + signature + "\n\n" + marker

	signedComment := func(body string) githubapi.ReviewComment {
		return githubapi.ReviewComment{
			ID: 9001, NodeID: "PRRC_9001", PullRequestReviewID: &reviewID,
			Body: body, Path: "review.go", Side: "RIGHT", Line: &line,
		}
	}
	reconciliation := mcptest.ReconciliationContext()
	reconciliation.Role = workflow.RoleReviewer
	reconciliation.ReviewerActorID = 91
	reservation := func(signed bool) string {
		request := `{"operation_id":"caller-review","event":"REQUEST_CHANGES","body":"Fix this","comments":[{"path":"review.go","line":12,"side":"RIGHT","body":"added"}]}`
		if !signed {
			return request
		}
		return `{"operation_id":"caller-review","event":"REQUEST_CHANGES","body":"Fix this","signature":"` + signature + `","comments":[{"path":"review.go","line":12,"side":"RIGHT","body":"added"}]}`
	}
	inlineBody := func(signed bool) string {
		if !signed {
			return "added"
		}
		return "added\n\n" + signature
	}
	run := func(t *testing.T, signed bool, threads []githubapi.ReviewThread, want mcpgithub.MutationReconciliationDisposition) {
		t.Helper()
		body := reviewBody
		if !signed {
			body = "Fix this\n\n" + marker
		}
		api := &mcptest.ReconciliationGitHub{
			Reviews: []githubapi.Review{{
				ID: 801, NodeID: "PRR_801", State: "CHANGES_REQUESTED", Body: body,
				CommitID: mcptest.HeadSHA, User: githubapi.User{ID: 91, Login: "reviewer-app"},
				HTMLURL: "https://github.test/acme/widgets/pull/23#pullrequestreview-801",
			}},
			Threads: threads,
		}
		reconciler := mcptest.NewReconciler(t, api, &mcptest.ReconciliationPublications{})
		mutation := mcptest.ReconciliationMutation(mcp.ToolSubmitReview, reservation(signed))
		mutation.ExternalResourceID = "9123:654"
		mutation.State = store.MutationSucceeded

		result, err := reconciler.Reconcile(context.Background(), reconciliation, mutation)
		if err != nil {
			t.Fatalf("Reconcile() error = %v", err)
		}
		if result.Disposition != want {
			t.Fatalf("Reconcile() = %#v, want %s", result, want)
		}
	}

	t.Run("signed inline present", func(t *testing.T) {
		run(t, true, []githubapi.ReviewThread{{ID: "PRRT_1", Path: "review.go", Comments: []githubapi.ReviewComment{signedComment(inlineBody(true))}}}, mcpgithub.ReconciliationFound)
	})
	t.Run("legacy inline present", func(t *testing.T) {
		run(t, false, []githubapi.ReviewThread{{ID: "PRRT_1", Path: "review.go", Comments: []githubapi.ReviewComment{signedComment(inlineBody(false))}}}, mcpgithub.ReconciliationFound)
	})
	t.Run("missing inline unresolved", func(t *testing.T) {
		run(t, true, []githubapi.ReviewThread{{ID: "PRRT_1", Path: "review.go", Comments: nil}}, mcpgithub.ReconciliationUnresolved)
	})
	t.Run("outdated thread matches original location", func(t *testing.T) {
		outdated := signedComment(inlineBody(true))
		outdated.Line = nil
		outdated.StartLine = nil
		originalLine := 12
		outdated.OriginalLine = &originalLine
		run(t, true, []githubapi.ReviewThread{{ID: "PRRT_1", Path: "review.go", Outdated: true, Comments: []githubapi.ReviewComment{outdated}}}, mcpgithub.ReconciliationFound)
	})
	t.Run("changed inline unresolved", func(t *testing.T) {
		run(t, true, []githubapi.ReviewThread{{ID: "PRRT_1", Path: "review.go", Comments: []githubapi.ReviewComment{signedComment("added")}}}, mcpgithub.ReconciliationUnresolved)
	})
}

func TestProductionReconcilerRecoversMutationsForRoleRemovedFromPolicyCatalog(t *testing.T) {
	const retiredRole workflow.Role = "RETIRED_REVIEWER"
	marker := mcptest.ReconciliationMarker(t, mcptest.ReconciliationMutationID)

	t.Run("orchestrator-authority operation", func(t *testing.T) {
		api := &mcptest.ReconciliationGitHub{IssueComments: []githubapi.IssueComment{{
			ID: 703, NodeID: "IC_703", Body: "Retired update\n\n" + marker,
			HTMLURL: "https://github.test/acme/widgets/issues/12#issuecomment-703",
		}}}
		reconciliation := mcptest.ReconciliationContext()
		reconciliation.Role = retiredRole
		mutation := mcptest.ReconciliationMutation(mcp.ToolCommentOnIssue, `{"operation_id":"retired-comment","body":"Retired update"}`)
		mutation.ExternalResourceID = "9123:456"

		result, err := mcptest.NewReconciler(t, api, &mcptest.ReconciliationPublications{}).Reconcile(context.Background(), reconciliation, mutation)
		if err != nil || result.Disposition != mcpgithub.ReconciliationFound || api.Credential != "developer-secret" {
			t.Fatalf("Reconcile(retired comment) = (%#v, %v), credential %q", result, err, api.Credential)
		}
	})

	t.Run("reviewer-authority operation", func(t *testing.T) {
		api := &mcptest.ReconciliationGitHub{Reviews: []githubapi.Review{{
			ID: 802, NodeID: "PRR_802", State: "APPROVED", Body: marker,
			CommitID: mcptest.HeadSHA, User: githubapi.User{ID: 92, Login: "retired-reviewer-app"},
			HTMLURL: "https://github.test/acme/widgets/pull/23#pullrequestreview-802",
		}}}
		reconciliation := mcptest.ReconciliationContext()
		reconciliation.Role = retiredRole
		mutation := mcptest.ReconciliationMutation(mcp.ToolSubmitReview, `{"operation_id":"retired-review","event":"APPROVE","body":"","comments":[]}`)
		mutation.ExternalResourceID = "9123:654"

		result, err := mcptest.NewReconciler(t, api, &mcptest.ReconciliationPublications{}).Reconcile(context.Background(), reconciliation, mutation)
		if err != nil || result.Disposition != mcpgithub.ReconciliationFound || api.Credential != "reviewer-secret" {
			t.Fatalf("Reconcile(retired review) = (%#v, %v), credential %q", result, err, api.Credential)
		}
	})
}

func TestProductionReconcilerFindsTurnScopedArtifactsAfterProposalHeadAdvances(t *testing.T) {
	reconciliation := mcptest.ReconciliationContext()
	reconciliation.ChangeProposal.HeadSHA = mcptest.AdvancedHeadSHA
	marker := mcptest.ReconciliationMarker(t, mcptest.ReconciliationMutationID)

	t.Run("open Pull Request", func(t *testing.T) {
		api := &mcptest.ReconciliationGitHub{PullRequests: []githubapi.PullRequest{{
			ID: 654, NodeID: "PR_654", Number: 23, Title: "Implement it", State: "open",
			Body: "Description\n\nCloses #12\n\n" + marker, HTMLURL: "https://github.test/acme/widgets/pull/23",
			Head: githubapi.PullRequestBranch{Ref: "omnigrex/issue-12", SHA: mcptest.AdvancedHeadSHA},
			Base: githubapi.PullRequestBranch{Ref: "main", SHA: mcptest.HeadSHA},
		}}}
		mutation := mcptest.ReconciliationMutation(mcp.ToolOpenPR, `{"operation_id":"caller-open","title":"Implement it","body":"Description"}`)
		mutation.ExternalResourceID = "9123:omnigrex/issue-12:main"

		result, err := mcptest.NewReconciler(t, api, &mcptest.ReconciliationPublications{}).Reconcile(context.Background(), reconciliation, mutation)
		if err != nil || result.Disposition != mcpgithub.ReconciliationFound ||
			!strings.Contains(string(result.Outcome.Result), `"head_sha":"`+mcptest.HeadSHA+`"`) {
			t.Fatalf("Reconcile(open_pr) = (%#v, %v)", result, err)
		}
	})

	t.Run("Pull Request comment", func(t *testing.T) {
		api := &mcptest.ReconciliationGitHub{IssueComments: []githubapi.IssueComment{{
			ID: 702, NodeID: "IC_702", Body: "Update\n\n" + marker,
			HTMLURL: "https://github.test/acme/widgets/pull/23#issuecomment-702",
		}}}
		mutation := mcptest.ReconciliationMutation(mcp.ToolCommentOnPullRequest, `{"operation_id":"caller-comment","body":"Update"}`)
		mutation.ExternalResourceID = "9123:654"

		result, err := mcptest.NewReconciler(t, api, &mcptest.ReconciliationPublications{}).Reconcile(context.Background(), reconciliation, mutation)
		if err != nil || result.Disposition != mcpgithub.ReconciliationFound {
			t.Fatalf("Reconcile(comment_on_pull_request) = (%#v, %v)", result, err)
		}
	})

	t.Run("submitted review", func(t *testing.T) {
		reviewContext := reconciliation
		reviewContext.Role = workflow.RoleReviewer
		reviewContext.ReviewerActorID = 91
		api := &mcptest.ReconciliationGitHub{Reviews: []githubapi.Review{{
			ID: 801, NodeID: "PRR_801", State: "APPROVED", Body: "Looks good\n\n" + marker,
			CommitID: mcptest.HeadSHA, User: githubapi.User{ID: 91, Login: "reviewer-app"},
			HTMLURL: "https://github.test/acme/widgets/pull/23#pullrequestreview-801",
		}}}
		mutation := mcptest.ReconciliationMutation(mcp.ToolSubmitReview, `{"operation_id":"caller-review","event":"APPROVE","body":"Looks good","comments":[]}`)
		mutation.ExternalResourceID = "9123:654"

		result, err := mcptest.NewReconciler(t, api, &mcptest.ReconciliationPublications{}).Reconcile(context.Background(), reviewContext, mutation)
		if err != nil || result.Disposition != mcpgithub.ReconciliationFound {
			t.Fatalf("Reconcile(submit_review) = (%#v, %v)", result, err)
		}
	})

	t.Run("review request", func(t *testing.T) {
		mutation := mcptest.ReconciliationMutation(mcp.ToolRequestReview, `{"operation_id":"caller-request-review","summary":"Ready"}`)
		mutation.ExternalService = "omnigrex"
		mutation.ExternalResourceID = "9123:omnigrex/issue-12"

		result, err := mcptest.NewReconciler(t, &mcptest.ReconciliationGitHub{}, &mcptest.ReconciliationPublications{}).Reconcile(context.Background(), reconciliation, mutation)
		if err != nil || result.Disposition != mcpgithub.ReconciliationFound ||
			!strings.Contains(string(result.Outcome.Result), `"head_sha":"`+mcptest.HeadSHA+`"`) {
			t.Fatalf("Reconcile(request_review) = (%#v, %v)", result, err)
		}
	})
}

func TestProductionReconcilerOpenPullRequestRequiresPersistedExactBase(t *testing.T) {
	marker := mcptest.ReconciliationMarker(t, mcptest.ReconciliationMutationID)
	matching := githubapi.PullRequest{
		ID: 654, NodeID: "PR_654", Number: 23, Title: "Implement it", State: "open",
		Body: "Description\n\nCloses #12\n\n" + marker, HTMLURL: "https://github.test/acme/widgets/pull/23",
		Head: githubapi.PullRequestBranch{Ref: "omnigrex/issue-12", SHA: mcptest.HeadSHA},
		Base: githubapi.PullRequestBranch{Ref: "main", SHA: mcptest.HeadSHA},
	}
	newMutation := func(resource string) store.MutationReservation {
		mutation := mcptest.ReconciliationMutation(mcp.ToolOpenPR, `{"operation_id":"caller-open","title":"Implement it","body":"Description"}`)
		mutation.ExternalResourceID = resource
		return mutation
	}

	t.Run("Change Proposal absent", func(t *testing.T) {
		reconciliation := mcptest.ReconciliationContext()
		reconciliation.ChangeProposal = nil
		reconciliation.Turn.ChangeProposalID = ""
		reconciliation.Turn.ExpectedHeadSHA = ""
		api := &mcptest.ReconciliationGitHub{PullRequests: []githubapi.PullRequest{matching}}
		result, err := mcptest.NewReconciler(t, api, &mcptest.ReconciliationPublications{}).Reconcile(
			context.Background(), reconciliation, newMutation("9123:omnigrex/issue-12:main"),
		)
		if err != nil || result.Disposition != mcpgithub.ReconciliationFound {
			t.Fatalf("Reconcile() = (%#v, %v)", result, err)
		}
		if api.PullRequestQuery != (githubapi.ListPullRequestsRequest{Head: "omnigrex/issue-12", Base: "main"}) {
			t.Fatalf("ListPullRequests request = %#v", api.PullRequestQuery)
		}
	})

	t.Run("malformed resource", func(t *testing.T) {
		for _, resource := range []string{
			"9123:omnigrex/issue-12", "9123:omnigrex/issue-12:", "9123::main",
			"9123:omnigrex/issue-12:main:extra", "9124:omnigrex/issue-12:main",
		} {
			_, err := mcptest.NewReconciler(t, &mcptest.ReconciliationGitHub{}, &mcptest.ReconciliationPublications{}).Reconcile(
				context.Background(), mcptest.ReconciliationContext(), newMutation(resource),
			)
			if !errors.Is(err, mcpgithub.ErrInvalidMutationReconciliation) {
				t.Errorf("resource %q error = %v, want ErrInvalidMutationReconciliation", resource, err)
			}
		}
	})

	t.Run("marked Pull Request retargeted", func(t *testing.T) {
		retargeted := matching
		retargeted.Base.Ref = "release"
		api := &mcptest.ReconciliationGitHub{PullRequests: []githubapi.PullRequest{retargeted}}
		result, err := mcptest.NewReconciler(t, api, &mcptest.ReconciliationPublications{}).Reconcile(
			context.Background(), mcptest.ReconciliationContext(), newMutation("9123:omnigrex/issue-12:main"),
		)
		if err != nil || result.Disposition != mcpgithub.ReconciliationUnresolved {
			t.Fatalf("Reconcile() = (%#v, %v)", result, err)
		}
	})

	t.Run("Change Proposal base mismatches persisted intent", func(t *testing.T) {
		reconciliation := mcptest.ReconciliationContext()
		reconciliation.ChangeProposal.BaseRef = "release"
		api := &mcptest.ReconciliationGitHub{PullRequests: []githubapi.PullRequest{matching}}
		result, err := mcptest.NewReconciler(t, api, &mcptest.ReconciliationPublications{}).Reconcile(
			context.Background(), reconciliation, newMutation("9123:omnigrex/issue-12:main"),
		)
		if err != nil || result.Disposition != mcpgithub.ReconciliationUnresolved {
			t.Fatalf("Reconcile() = (%#v, %v)", result, err)
		}
	})
}

func TestProductionReconcilerBootstrapsReviewerActorFromOneExactReview(t *testing.T) {
	reconciliation := mcptest.ReconciliationContext()
	reconciliation.Role = workflow.RoleReviewer
	reconciliation.ReviewerActorID = 0
	marker := mcptest.ReconciliationMarker(t, mcptest.ReconciliationMutationID)
	api := &mcptest.ReconciliationGitHub{Reviews: []githubapi.Review{{
		ID: 801, NodeID: "PRR_801", State: "CHANGES_REQUESTED", Body: "Fix this\n\n" + marker,
		CommitID: mcptest.HeadSHA, User: githubapi.User{ID: 91, Login: "reviewer-app"},
		HTMLURL: "https://github.test/acme/widgets/pull/23#pullrequestreview-801",
	}}}
	reconciler := mcptest.NewReconciler(t, api, &mcptest.ReconciliationPublications{})
	mutation := mcptest.ReconciliationMutation(mcp.ToolSubmitReview, `{"operation_id":"caller-review","event":"REQUEST_CHANGES","body":"Fix this","comments":[]}`)
	mutation.ExternalResourceID = "9123:654"

	result, err := reconciler.Reconcile(context.Background(), reconciliation, mutation)
	if err != nil || result.Disposition != mcpgithub.ReconciliationFound || result.Outcome.State != store.MutationSucceeded ||
		!strings.Contains(string(result.Outcome.Result), `"actor_id":91`) {
		t.Fatalf("Reconcile(submit_review) = (%#v, %v)", result, err)
	}
}

func TestProductionReconcilerLeavesReviewerActorBootstrapConflictsUnresolved(t *testing.T) {
	reconciliation := mcptest.ReconciliationContext()
	reconciliation.Role = workflow.RoleReviewer
	reconciliation.ReviewerActorID = 0
	marker := mcptest.ReconciliationMarker(t, mcptest.ReconciliationMutationID)
	exactReview := githubapi.Review{
		ID: 801, NodeID: "PRR_801", State: "CHANGES_REQUESTED", Body: "Fix this\n\n" + marker,
		CommitID: mcptest.HeadSHA, User: githubapi.User{ID: 91, Login: "reviewer-app"},
		HTMLURL: "https://github.test/acme/widgets/pull/23#pullrequestreview-801",
	}
	mutation := mcptest.ReconciliationMutation(mcp.ToolSubmitReview, `{"operation_id":"caller-review","event":"REQUEST_CHANGES","body":"Fix this","comments":[]}`)
	mutation.ExternalResourceID = "9123:654"

	for name, reviews := range map[string][]githubapi.Review{
		"duplicate": {exactReview, exactReview},
		"different marked actor": {exactReview, {
			ID: 802, NodeID: "PRR_802", State: "CHANGES_REQUESTED", Body: "Fix this\n\n" + marker,
			CommitID: mcptest.HeadSHA, User: githubapi.User{ID: 92, Login: "other-reviewer-app"},
			HTMLURL: "https://github.test/acme/widgets/pull/23#pullrequestreview-802",
		}},
	} {
		t.Run(name, func(t *testing.T) {
			result, err := mcptest.NewReconciler(t, &mcptest.ReconciliationGitHub{Reviews: reviews}, &mcptest.ReconciliationPublications{}).Reconcile(
				context.Background(), reconciliation, mutation,
			)
			if err != nil || result.Disposition != mcpgithub.ReconciliationUnresolved || result.Outcome.State != "" {
				t.Fatalf("Reconcile(submit_review) = (%#v, %v)", result, err)
			}
		})
	}
}

func TestProductionReconcilerLeavesReviewUnresolvedForDifferentReviewerActor(t *testing.T) {
	reconciliation := mcptest.ReconciliationContext()
	reconciliation.Role = workflow.RoleReviewer
	reconciliation.ReviewerActorID = 92
	marker := mcptest.ReconciliationMarker(t, mcptest.ReconciliationMutationID)
	api := &mcptest.ReconciliationGitHub{Reviews: []githubapi.Review{{
		ID: 801, NodeID: "PRR_801", State: "CHANGES_REQUESTED", Body: "Fix this\n\n" + marker,
		CommitID: mcptest.HeadSHA, User: githubapi.User{ID: 91, Login: "other-reviewer-app"},
		HTMLURL: "https://github.test/acme/widgets/pull/23#pullrequestreview-801",
	}}}
	reconciler := mcptest.NewReconciler(t, api, &mcptest.ReconciliationPublications{})
	mutation := mcptest.ReconciliationMutation(mcp.ToolSubmitReview, `{"operation_id":"caller-review","event":"REQUEST_CHANGES","body":"Fix this","comments":[]}`)
	mutation.ExternalResourceID = "9123:654"

	result, err := reconciler.Reconcile(context.Background(), reconciliation, mutation)
	if err != nil || result.Disposition != mcpgithub.ReconciliationUnresolved || result.Outcome.State != "" {
		t.Fatalf("Reconcile(submit_review) = (%#v, %v)", result, err)
	}
}

func TestProductionReconcilerReconcilesPublicationAndInternalMutations(t *testing.T) {
	reconciliation := mcptest.ReconciliationContext()
	t.Run("publication", func(t *testing.T) {
		publications := &mcptest.ReconciliationPublications{Result: workspace.PublicationReconciliationResult{
			Outcome: workspace.PublicationReconciliationFound, Head: "2123456789abcdef0123456789abcdef01234567",
		}}
		reconciler := mcptest.NewReconciler(t, &mcptest.ReconciliationGitHub{}, publications)
		mutation := mcptest.ReconciliationMutation(mcp.ToolPublishChanges, `{"operation_id":"caller-publish","message":"Publish"}`)
		mutation.ExternalService = "git"
		mutation.ExternalResourceID = "9123:omnigrex/issue-12"
		mutation.State = store.MutationSucceeded

		result, err := reconciler.Reconcile(context.Background(), reconciliation, mutation)
		if err != nil || result.Disposition != mcpgithub.ReconciliationFound ||
			string(result.Outcome.Result) != `{"head":"2123456789abcdef0123456789abcdef01234567","branch":"omnigrex/issue-12","changed":true}` {
			t.Fatalf("Reconcile(publish_changes) = (%#v, %v)", result, err)
		}
		input := publications.Input
		if input.AssignmentID != "assignment-1" || input.RepositoryURL != "https://github.com/acme/widgets.git" ||
			input.Credential != "developer-secret" || input.BaseRevision != mcptest.HeadSHA || input.ExpectedOldHead != mcptest.HeadSHA ||
			input.Branch != "omnigrex/issue-12" || input.OperationID != mcptest.ReconciliationMutationID {
			t.Fatalf("ReconcilePublication input = %#v", input)
		}
	})

	t.Run("interrupted multi-commit publication", func(t *testing.T) {
		const proposed = "2123456789abcdef0123456789abcdef01234567"
		publications := &mcptest.ReconciliationPublications{Result: workspace.PublicationReconciliationResult{
			Outcome: workspace.PublicationReconciliationFound, Head: proposed,
		}}
		reconciler := mcptest.NewReconciler(t, &mcptest.ReconciliationGitHub{}, publications)
		mutation := mcptest.ReconciliationMutation(mcp.ToolPublishChanges, `{"operation_id":"caller-publish"}`)
		mutation.ExternalService = "git"
		mutation.ExternalResourceID = "9123:omnigrex/issue-12"
		mutation.State = store.MutationUnknown
		mutation.ProposedSHA = proposed
		mutation.HistoryPublication = true
		result, err := reconciler.Reconcile(context.Background(), reconciliation, mutation)
		if err != nil || result.Disposition != mcpgithub.ReconciliationFound || result.Outcome.State != store.MutationSucceeded ||
			publications.Input.ProposedRevision != proposed || publications.Input.BaseRevision != mcptest.HeadSHA {
			t.Fatalf("reconcile interrupted publication = (%#v, %#v, %v)", result, publications.Input, err)
		}
		mutation.ProposedSHA = ""
		result, err = reconciler.Reconcile(context.Background(), reconciliation, mutation)
		if err != nil || result.Disposition != mcpgithub.ReconciliationUnresolved {
			t.Fatalf("unrecorded new publication = (%#v, %v)", result, err)
		}
	})

	t.Run("report blocked", func(t *testing.T) {
		reconciler := mcptest.NewReconciler(t, &mcptest.ReconciliationGitHub{}, &mcptest.ReconciliationPublications{})
		mutation := mcptest.ReconciliationMutation(mcp.ToolReportBlocked, `{"operation_id":"caller-blocked","reason":"Unavailable","details":"External dependency"}`)
		mutation.ExternalService = "omnigrex"
		mutation.ExternalResourceID = "workflow-1"
		mutation.ExpectedSHA = ""
		mutation.State = store.MutationSucceeded

		result, err := reconciler.Reconcile(context.Background(), reconciliation, mutation)
		if err != nil || result.Disposition != mcpgithub.ReconciliationFound ||
			string(result.Outcome.Result) != `{"outcome":"BLOCKED","reason":"Unavailable","details":"External dependency"}` {
			t.Fatalf("Reconcile(report_blocked) = (%#v, %v)", result, err)
		}
	})

	t.Run("legacy blocked omission", func(t *testing.T) {
		reconciler := mcptest.NewReconciler(t, &mcptest.ReconciliationGitHub{}, &mcptest.ReconciliationPublications{})
		for _, request := range []string{`{"operation_id":"caller-blocked","reason":"Unavailable"}`, `{"operation_id":"caller-blocked","reason":"Unavailable","details":""}`} {
			mutation := mcptest.ReconciliationMutation(mcp.ToolReportBlocked, request)
			mutation.ExternalService, mutation.ExternalResourceID, mutation.ExpectedSHA = "omnigrex", "workflow-1", ""
			result, err := reconciler.Reconcile(context.Background(), reconciliation, mutation)
			if err != nil || string(result.Outcome.Result) != `{"outcome":"BLOCKED","reason":"Unavailable"}` {
				t.Fatalf("legacy recovery changed omitted fields: %#v, %v", result, err)
			}
		}
	})

	t.Run("report blocked with context", func(t *testing.T) {
		reconciler := mcptest.NewReconciler(t, &mcptest.ReconciliationGitHub{}, &mcptest.ReconciliationPublications{})
		mutation := mcptest.ReconciliationMutation(mcp.ToolReportBlocked, `{"operation_id":"caller-blocked","reason":"Unavailable","context":{"explanation":"First paragraph.\n\n- Action","evidence":"Flexible evidence"}}`)
		mutation.ExternalService = "omnigrex"
		mutation.ExternalResourceID = "workflow-1"
		mutation.ExpectedSHA = ""
		result, err := reconciler.Reconcile(context.Background(), reconciliation, mutation)
		if err != nil || string(result.Outcome.Result) != `{"outcome":"BLOCKED","reason":"Unavailable","context":{"explanation":"First paragraph.\n\n- Action","evidence":"Flexible evidence"}}` {
			t.Fatalf("context recovery = (%#v, %v)", result, err)
		}
	})

	t.Run("request review from Change Proposal", func(t *testing.T) {
		reconciler := mcptest.NewReconciler(t, &mcptest.ReconciliationGitHub{}, &mcptest.ReconciliationPublications{})
		mutation := mcptest.ReconciliationMutation(mcp.ToolRequestReview, `{"operation_id":"caller-request-review","summary":"Ready"}`)
		mutation.ExternalService = "omnigrex"
		mutation.ExternalResourceID = "9123:omnigrex/issue-12"
		mutation.State = store.MutationSucceeded

		result, err := reconciler.Reconcile(context.Background(), reconciliation, mutation)
		if err != nil || result.Disposition != mcpgithub.ReconciliationFound ||
			string(result.Outcome.Result) != `{"outcome":"REVIEW_REQUESTED","pull_request_id":654,"pull_request_number":23,"head_sha":"0123456789abcdef0123456789abcdef01234567"}` {
			t.Fatalf("Reconcile(request_review) = (%#v, %v)", result, err)
		}
	})
}

func TestProductionReconcilerTreatsAbsentExternalArtifactAsUnresolved(t *testing.T) {
	reconciliation := mcptest.ReconciliationContext()
	mutation := mcptest.ReconciliationMutation(mcp.ToolCommentOnIssue, `{"operation_id":"caller-key","body":"Visible update"}`)
	mutation.ExternalResourceID = "9123:456"

	t.Run("not yet visible", func(t *testing.T) {
		reconciler := mcptest.NewReconciler(t, &mcptest.ReconciliationGitHub{}, &mcptest.ReconciliationPublications{})
		result, err := reconciler.Reconcile(context.Background(), reconciliation, mutation)
		if err != nil || result.Disposition != mcpgithub.ReconciliationUnresolved || result.Outcome.State != "" {
			t.Fatalf("Reconcile(absent) = (%#v, %v)", result, err)
		}
	})

	t.Run("marker collision", func(t *testing.T) {
		marker := mcptest.ReconciliationMarker(t, mcptest.ReconciliationMutationID)
		api := &mcptest.ReconciliationGitHub{IssueComments: []githubapi.IssueComment{
			{ID: 701, NodeID: "IC_701", Body: "first\n\n" + marker, HTMLURL: "https://github.test/1"},
			{ID: 702, NodeID: "IC_702", Body: "second\n\n" + marker, HTMLURL: "https://github.test/2"},
		}}
		reconciler := mcptest.NewReconciler(t, api, &mcptest.ReconciliationPublications{})
		result, err := reconciler.Reconcile(context.Background(), reconciliation, mutation)
		if err != nil || result.Disposition != mcpgithub.ReconciliationUnresolved || result.Outcome.State != "" {
			t.Fatalf("Reconcile(collision) = (%#v, %v)", result, err)
		}
	})

	t.Run("dependency", func(t *testing.T) {
		api := &mcptest.ReconciliationGitHub{Err: errors.New("credential-super-secret transport")}
		reconciler := mcptest.NewReconciler(t, api, &mcptest.ReconciliationPublications{})
		_, err := reconciler.Reconcile(context.Background(), reconciliation, mutation)
		if !errors.Is(err, mcpgithub.ErrMutationReconciliationDependency) || strings.Contains(err.Error(), "super-secret") {
			t.Fatalf("Reconcile(dependency) error = %v", err)
		}
	})
}

func TestProductionReconcilerDiscoversRequestReviewPullRequestWithoutChangeProposal(t *testing.T) {
	reconciliation := mcptest.ReconciliationContext()
	reconciliation.ChangeProposal = nil
	reconciliation.Turn.ChangeProposalID = ""
	reconciliation.Turn.ExpectedHeadSHA = ""
	marker, err := githubapi.RenderMarker(githubapi.Marker{WorkflowID: "workflow-1", AgentParticipantID: "assignment-1", OperationID: "10000000-0000-4000-8000-000000000099"})
	if err != nil {
		t.Fatal(err)
	}
	api := &mcptest.ReconciliationGitHub{PullRequests: []githubapi.PullRequest{{
		ID: 654, NodeID: "PR_654", Number: 23, Title: "Implement", Body: "Closes #12\n\n" + marker,
		HTMLURL: "https://github.test/acme/widgets/pull/23", Head: githubapi.PullRequestBranch{Ref: "omnigrex/issue-12", SHA: mcptest.HeadSHA},
		Base: githubapi.PullRequestBranch{Ref: "main", SHA: mcptest.HeadSHA},
	}}}
	reconciler := mcptest.NewReconciler(t, api, &mcptest.ReconciliationPublications{})
	mutation := mcptest.ReconciliationMutation(mcp.ToolRequestReview, `{"operation_id":"caller-review","summary":"Ready"}`)
	mutation.ExternalService = "omnigrex"
	mutation.ExternalResourceID = "9123:omnigrex/issue-12"

	result, err := reconciler.Reconcile(context.Background(), reconciliation, mutation)
	if err != nil || result.Disposition != mcpgithub.ReconciliationFound || !strings.Contains(string(result.Outcome.Result), `"pull_request_id":654`) {
		t.Fatalf("Reconcile(discovered request_review) = (%#v, %v)", result, err)
	}
}

func TestInterruptedDefaultSnapshotRecoveryDoesNotReobserveOrInferSuccess(t *testing.T) {
	api := &mcptest.ReconciliationGitHub{}
	reconciler := mcptest.NewReconciler(t, api, &mcptest.ReconciliationPublications{})
	mutation := mcptest.ReconciliationMutation(mcp.ToolRefreshDefaultBranch, `{"operation_id":"caller-key"}`)
	mutation.ExternalService = "workspace"
	result, err := reconciler.Reconcile(t.Context(), mcptest.ReconciliationContext(), mutation)
	if err != nil || result.Disposition != mcpgithub.ReconciliationUnresolved || len(result.Outcome.Result) != 0 {
		t.Fatalf("interrupted installation became evidence: %+v %v", result, err)
	}
	if api.Credential != "" {
		t.Fatal("recovery fetched or reobserved a newer snapshot")
	}
}
