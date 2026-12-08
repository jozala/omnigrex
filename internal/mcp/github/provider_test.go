package github_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
	"github.com/jozala/omnigrex/internal/publication"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/workspace"
)

func TestProductionBackendUsesDeveloperCredentialsForNonReviewOperations(t *testing.T) {
	api := &mcptest.GitHub{}
	credentials := &mcptest.Credentials{Developer: "developer-secret", Reviewer: "reviewer-secret"}
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies: mcptest.HandoffPolicies(),
		GitHub:   api, Credentials: credentials, Publisher: &mcptest.Publisher{}, Workflow: &mcptest.Workflow{},
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	scope := mcptest.ToolScope(role.Reviewer)
	tools := []string{
		mcp.ToolGetIssue, mcp.ToolListIssueComments, mcp.ToolGetPullRequest,
		mcp.ToolListPullRequestReviews, mcp.ToolListReviewThreads, mcp.ToolGetCheckRuns,
	}
	for _, name := range tools {
		result, err := mcptest.Direct(t, backend).Execute(context.Background(), mcp.Invocation{Name: name, Arguments: json.RawMessage(`{}`), Scope: mcptest.Bind(scope), Class: mcp.ReadTool})
		if err != nil || !json.Valid(result) {
			t.Fatalf("Execute(%s) = %s, %v", name, result, err)
		}
	}
	wantCalls := []mcptest.GitHubCall{
		{Name: mcp.ToolGetIssue, Credential: "developer-secret", Owner: "acme", Repository: "widgets", Number: 12},
		{Name: mcp.ToolListIssueComments, Credential: "developer-secret", Owner: "acme", Repository: "widgets", Number: 12},
		{Name: mcp.ToolGetPullRequest, Credential: "developer-secret", Owner: "acme", Repository: "widgets", Number: 23},
		{Name: mcp.ToolGetPullRequest, Credential: "developer-secret", Owner: "acme", Repository: "widgets", Number: 23},
		{Name: mcp.ToolListPullRequestReviews, Credential: "developer-secret", Owner: "acme", Repository: "widgets", Number: 23},
		{Name: mcp.ToolGetPullRequest, Credential: "developer-secret", Owner: "acme", Repository: "widgets", Number: 23},
		{Name: mcp.ToolListReviewThreads, Credential: "developer-secret", Owner: "acme", Repository: "widgets", Number: 23},
		{Name: mcp.ToolGetCheckRuns, Credential: "developer-secret", Owner: "acme", Repository: "widgets", Head: mcptest.HeadSHA},
	}
	if !reflect.DeepEqual(api.Calls, wantCalls) {
		t.Fatalf("GitHub read calls = %#v, want %#v", api.Calls, wantCalls)
	}
	if credentials.DeveloperCalls != 6 || credentials.ReviewerCalls != 0 {
		t.Fatalf("credential calls = developer %d, reviewer %d", credentials.DeveloperCalls, credentials.ReviewerCalls)
	}
}

func TestProductionBackendUsesDeveloperCredentialsForAllComments(t *testing.T) {
	api := &mcptest.GitHub{}
	credentials := &mcptest.Credentials{Developer: "developer-secret", Reviewer: "reviewer-secret"}
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies: mcptest.HandoffPolicies(),
		GitHub:   api, Credentials: credentials, Publisher: &mcptest.Publisher{}, Workflow: &mcptest.Workflow{},
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	scope := mcptest.ToolScope(role.Reviewer)
	invocations := []mcp.Invocation{
		{Name: mcp.ToolCommentOnIssue, Arguments: json.RawMessage(`{"operation_id":"issue-comment","body":"Issue"}`), Scope: mcptest.Bind(scope), Class: mcp.MutationTool, OperationID: "issue-comment"},
		{Name: mcp.ToolCommentOnPullRequest, Arguments: json.RawMessage(`{"operation_id":"pr-comment","body":"Pull Request"}`), Scope: mcptest.Bind(scope), Class: mcp.MutationTool, OperationID: "pr-comment"},
	}
	for _, invocation := range invocations {
		if _, err := mcptest.Direct(t, backend).Execute(context.Background(), invocation); err != nil {
			t.Fatalf("Execute(%s) error = %v", invocation.Name, err)
		}
	}
	if api.IssueCommentCredential != "developer-secret" || api.PullRequestCommentCredential != "developer-secret" {
		t.Fatalf("comment credentials = Issue %q, Pull Request %q", api.IssueCommentCredential, api.PullRequestCommentCredential)
	}
	if credentials.DeveloperCalls != 2 || credentials.ReviewerCalls != 0 {
		t.Fatalf("credential calls = developer %d, reviewer %d", credentials.DeveloperCalls, credentials.ReviewerCalls)
	}
}

func TestProductionBackendPublishesOrderedCommittedHeads(t *testing.T) {
	firstHead := "1123456789abcdef0123456789abcdef01234567"
	secondHead := "2123456789abcdef0123456789abcdef01234567"
	publisher := &mcptest.Publisher{Results: []workspace.PublicationResult{{Head: firstHead, Changed: true}, {Head: secondHead, Changed: true}}}
	credentials := &mcptest.Credentials{Developer: "developer-secret", Reviewer: "reviewer-secret"}
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies: mcptest.HandoffPolicies(),
		GitHub:   &mcptest.GitHub{}, Credentials: credentials, Publisher: publisher, Workflow: &mcptest.Workflow{},
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	scope := mcptest.ToolScope(role.Developer)
	for index, operationID := range []string{"publish-1", "publish-2"} {
		arguments := json.RawMessage(`{"operation_id":"` + operationID + `","message":"Publish changes"}`)
		result, err := mcptest.Direct(t, backend).Execute(context.Background(), mcp.Invocation{
			Name: mcp.ToolPublishChanges, Arguments: arguments, Scope: mcptest.Bind(scope), Class: mcp.MutationTool, OperationID: operationID,
		})
		if err != nil || !json.Valid(result) {
			t.Fatalf("publish %d = %s, %v", index+1, result, err)
		}
	}
	if len(publisher.Publications) != 2 {
		t.Fatalf("publications = %#v", publisher.Publications)
	}
	first := publisher.Publications[0]
	second := publisher.Publications[1]
	if first.RepositoryURL != "https://github.com/acme/widgets.git" || first.BaseRevision != mcptest.HeadSHA || first.ExpectedOldHead != mcptest.HeadSHA ||
		first.Branch != scope.Branch || first.DefaultBranch != scope.DefaultBranch || first.Credential != "developer-secret" {
		t.Fatalf("first publication = %#v", first)
	}
	if second.BaseRevision != firstHead || second.ExpectedOldHead != firstHead || second.RepositoryURL != first.RepositoryURL {
		t.Fatalf("second publication = %#v", second)
	}
	if credentials.DeveloperCalls != 2 || credentials.ReviewerCalls != 0 {
		t.Fatalf("credential calls = developer %d, reviewer %d", credentials.DeveloperCalls, credentials.ReviewerCalls)
	}
}

func TestRecoveredBranchPublicationUsesVerifiedOldHead(t *testing.T) {
	publisher := &mcptest.Publisher{Results: []workspace.PublicationResult{{Head: mcptest.AdvancedHeadSHA, Changed: true}}}
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies: mcptest.HandoffPolicies(),
		GitHub:   &mcptest.GitHub{}, Credentials: &mcptest.Credentials{Developer: "developer-secret"},
		Publisher: publisher, Workflow: &mcptest.Workflow{},
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatal(err)
	}
	scope := mcptest.ToolScope(role.Developer)
	scope.PullRequest = nil
	scope.BranchExists = true
	_, err = mcptest.Direct(t, backend).Execute(context.Background(), mcp.Invocation{
		Name: mcp.ToolPublishChanges, Arguments: json.RawMessage(`{"operation_id":"next","message":"Continue"}`),
		Scope: mcptest.Bind(scope), Class: mcp.MutationTool, OperationID: "next",
	})
	if err != nil || len(publisher.Publications) != 1 || publisher.Publications[0].ExpectedOldHead != scope.HeadSHA ||
		publisher.Publications[0].BaseRevision != scope.HeadSHA {
		t.Fatalf("recovered branch publication = %#v, error %v", publisher.Publications, err)
	}
}

func TestRecoveredPublicationReplayDoesNotRewindVerifiedHead(t *testing.T) {
	const first = "1123456789abcdef0123456789abcdef01234567"
	const verified = "2123456789abcdef0123456789abcdef01234567"
	const next = "3123456789abcdef0123456789abcdef01234567"
	for _, test := range []struct {
		name         string
		replaySecond bool
	}{
		{name: "replay first publish only"},
		{name: "replay both earlier publishes", replaySecond: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			publisher := &mcptest.Publisher{Results: []workspace.PublicationResult{{Head: next, Changed: true}}}
			backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
				Policies: mcptest.HandoffPolicies(),
				GitHub:   &mcptest.GitHub{}, Credentials: &mcptest.Credentials{Developer: "developer-secret"},
				Publisher: publisher, Workflow: &mcptest.Workflow{},
				Publications: &mcptest.ReconciliationPublications{},
			})
			if err != nil {
				t.Fatal(err)
			}
			scope := mcptest.ToolScope(role.Developer)
			scope.PullRequest = nil
			scope.HeadSHA = verified
			scope.BranchExists = true
			scope.RecoveredPublication = true
			firstPublish := mcptest.ReplayMutation("51000000-0000-4000-8000-000000000001", mcp.ToolPublishChanges,
				`{"operation_id":"publish-first","message":"First"}`, "git", "9123:"+scope.Branch, mcptest.HeadSHA,
				`{"head":"`+first+`","branch":"`+scope.Branch+`","changed":true}`)
			if err := mcptest.Direct(t, backend).RestoreMutationReplay(context.Background(), mcptest.ReplayInvocation(mcptest.Bind(scope), firstPublish), firstPublish); err != nil {
				t.Fatal(err)
			}
			if test.replaySecond {
				secondPublish := mcptest.ReplayMutation("51000000-0000-4000-8000-000000000002", mcp.ToolPublishChanges,
					`{"operation_id":"publish-second","message":"Second"}`, "git", "9123:"+scope.Branch, first,
					`{"head":"`+verified+`","branch":"`+scope.Branch+`","changed":true}`)
				if err := mcptest.Direct(t, backend).RestoreMutationReplay(context.Background(), mcptest.ReplayInvocation(mcptest.Bind(scope), secondPublish), secondPublish); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := mcptest.Direct(t, backend).Execute(context.Background(), mcp.Invocation{
				Name: mcp.ToolPublishChanges, Arguments: json.RawMessage(`{"operation_id":"new-publish","message":"Continue"}`),
				Scope: mcptest.Bind(scope), Class: mcp.MutationTool, OperationID: "new-publish",
			}); err != nil || len(publisher.Publications) != 1 || publisher.Publications[0].ExpectedOldHead != verified ||
				publisher.Publications[0].BaseRevision != verified {
				t.Fatalf("publication after replay = %#v, error %v", publisher.Publications, err)
			}
		})
	}
}

func TestRequestReviewRejectsPRHeadChangedAfterTurnBegan(t *testing.T) {
	api := &mcptest.GitHub{CurrentHead: mcptest.AdvancedHeadSHA}
	workflowMutations := &mcptest.Workflow{RequestReviewResult: json.RawMessage(`{"outcome":"REVIEW_REQUESTED"}`)}
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies: mcptest.HandoffPolicies(),
		GitHub:   api, Credentials: &mcptest.Credentials{Developer: "developer-secret"},
		Publisher: &mcptest.Publisher{}, Workflow: workflowMutations,
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = mcptest.Direct(t, backend).Execute(context.Background(), mcp.Invocation{
		Name: mcp.ToolRequestReview, Arguments: json.RawMessage(`{"operation_id":"review-1","summary":"Ready"}`),
		Scope: mcptest.Bind(mcptest.ToolScope(role.Developer)), Class: mcp.MutationTool, OperationID: "review-1", Ports: &mcptest.ReviewHistory{},
	})
	if err == nil || err.Error() != "pull_request_head_mismatch" || workflowMutations.Requested.OperationID != "" {
		t.Fatalf("stale PR review request = %v, mutation %#v", err, workflowMutations.Requested)
	}
}

func TestProductionPublicationAndReconciliationUseExactConfiguredRemoteURL(t *testing.T) {
	const remoteBase = "https://github.enterprise.test/source/"
	const wantRepositoryURL = "https://github.enterprise.test/source/acme/widgets.git"
	publisher := &mcptest.Publisher{Results: []workspace.PublicationResult{{Head: mcptest.AdvancedHeadSHA, Changed: true}}}
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies: mcptest.HandoffPolicies(),
		GitHub:   &mcptest.GitHub{}, Credentials: &mcptest.Credentials{Developer: "developer-secret"},
		Publisher: publisher, Workflow: &mcptest.Workflow{}, GitRemoteBaseURL: remoteBase,
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	scope := mcptest.ToolScope(role.Developer)
	_, err = mcptest.Direct(t, backend).Execute(context.Background(), mcp.Invocation{
		Name: mcp.ToolPublishChanges, Arguments: json.RawMessage(`{"operation_id":"publish-enterprise","message":"Publish"}`),
		Scope: mcptest.Bind(scope), Class: mcp.MutationTool, OperationID: "publish-enterprise",
	})
	if err != nil {
		t.Fatalf("Execute(publish_changes) error = %v", err)
	}

	publications := &mcptest.ReconciliationPublications{Result: workspace.PublicationReconciliationResult{Outcome: workspace.PublicationReconciliationUnknown}}
	reconciler, err := mcptest.NewRecoveryReconciler(mcptest.RecoveryReconcilerConfig{GitHub: &mcptest.ReconciliationGitHub{}, Credentials: &mcptest.Credentials{Developer: "developer-secret"},
		Publications: publications, GitRemoteBaseURL: remoteBase,
	})
	if err != nil {
		t.Fatalf("NewProductionReconciler() error = %v", err)
	}
	reconciliation := mcptest.ReconciliationContext()
	mutation := mcptest.ReconciliationMutation(mcp.ToolPublishChanges, `{"operation_id":"caller-publish","message":"Publish"}`)
	mutation.Metadata.ExternalService = "git"
	mutation.Metadata.ExternalResourceID = "9123:omnigrex/issue-12"
	if _, err := reconciler.Reconcile(context.Background(), reconciliation, mutation); err != nil {
		t.Fatalf("Reconcile(publish_changes) error = %v", err)
	}

	if len(publisher.Publications) != 1 || publisher.Publications[0].RepositoryURL != wantRepositoryURL {
		t.Fatalf("publication repository URL = %#v, want %q", publisher.Publications, wantRepositoryURL)
	}
	if publications.Input.RepositoryURL != publisher.Publications[0].RepositoryURL {
		t.Fatalf("reconciliation URL %q disagrees with publication URL %q", publications.Input.RepositoryURL, publisher.Publications[0].RepositoryURL)
	}
}

func TestProductionMCPConstructorsRejectUnsafeRemoteBaseWithoutCredentialDisclosure(t *testing.T) {
	for _, test := range []struct {
		name       string
		remoteBase string
	}{
		{name: "insecure", remoteBase: "http://github.enterprise.test/source"},
		{name: "credentialed", remoteBase: "https://credential-sentinel@github.enterprise.test/source"},
		{name: "unclean path", remoteBase: "https://github.enterprise.test/source/../repos"},
	} {
		t.Run(test.name, func(t *testing.T) {
			backend, backendErr := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
				Policies: mcptest.HandoffPolicies(),
				GitHub:   &mcptest.GitHub{}, Credentials: &mcptest.Credentials{Developer: "developer-secret"},
				Publisher: &mcptest.Publisher{}, Workflow: &mcptest.Workflow{}, GitRemoteBaseURL: test.remoteBase,
				Publications: &mcptest.ReconciliationPublications{},
			})
			if backend != nil || !errors.Is(backendErr, mcpgithub.ErrInvalidProviderConfiguration) {
				t.Fatalf("NewProvider() = (%#v, %v)", backend, backendErr)
			}
			reconciler, reconcilerErr := mcptest.NewRecoveryReconciler(mcptest.RecoveryReconcilerConfig{GitHub: &mcptest.ReconciliationGitHub{}, Credentials: &mcptest.Credentials{Developer: "developer-secret"},
				Publications: &mcptest.ReconciliationPublications{}, GitRemoteBaseURL: test.remoteBase,
			})
			if reconciler != nil || !errors.Is(reconcilerErr, mcpgithub.ErrInvalidProviderConfiguration) {
				t.Fatalf("NewProductionReconciler() = (%#v, %v)", reconciler, reconcilerErr)
			}
			if strings.Contains(backendErr.Error(), "credential-sentinel") || strings.Contains(reconcilerErr.Error(), "credential-sentinel") {
				t.Fatalf("constructor error disclosed credentials: backend %v, reconciler %v", backendErr, reconcilerErr)
			}
		})
	}
}

func TestProductionBackendReleaseTurnRetiresOnlyExactTurnState(t *testing.T) {
	publisher := &mcptest.Publisher{}
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies: mcptest.HandoffPolicies(),
		GitHub:   &mcptest.GitHub{}, Credentials: &mcptest.Credentials{Developer: "developer-secret"},
		Publisher: publisher, Workflow: &mcptest.Workflow{},
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	releaser, ok := any(backend).(interface{ ReleaseTurn(mcp.ToolScope) })
	if !ok {
		t.Fatal("ProductionBackend does not release turn-scoped state")
	}

	retained := mcptest.ToolScope(role.Developer)
	retained.ExecutionEpoch++
	retained.AgentTurnID = "turn-retained"
	for index, scope := range []mcp.ToolScope{mcptest.Bind(mcptest.ToolScope(role.Developer)), mcptest.Bind(retained)} {
		head := fmt.Sprintf("%040x", index+1)
		publisher.Results = append(publisher.Results, workspace.PublicationResult{Head: head, Changed: true})
		operationID := fmt.Sprintf("publish-%d", index)
		invocation := mcp.Invocation{
			Name: mcp.ToolPublishChanges, Arguments: json.RawMessage(`{"operation_id":"` + operationID + `","message":"Publish"}`),
			Scope: scope, Class: mcp.MutationTool, OperationID: operationID,
		}
		if _, err := mcptest.Direct(t, backend).PlanMutation(context.Background(), invocation); err != nil {
			t.Fatalf("PlanMutation(%d) error = %v", index, err)
		}
		if _, err := mcptest.Direct(t, backend).Execute(context.Background(), invocation); err != nil {
			t.Fatalf("Execute(%d) error = %v", index, err)
		}
	}

	releaser.ReleaseTurn(mcptest.Bind(mcptest.ToolScope(role.Developer)))
	assertProductionBackendStateSizes(t, backend, 1, 1, 1, 0)
	releaser.ReleaseTurn(mcptest.Bind(retained))
	assertProductionBackendStateSizes(t, backend, 0, 0, 0, 0)

	for index := 0; index < 100; index++ {
		scope := mcptest.ToolScope(role.Developer)
		scope.PullRequest = nil
		scope.AgentTurnID = fmt.Sprintf("turn-churn-%d", index)
		scope.ExecutionEpoch = int64(index + 10)
		operationID := fmt.Sprintf("plan-%d", index)
		invocation := mcp.Invocation{
			Name: mcp.ToolOpenPR, Arguments: json.RawMessage(`{"operation_id":"` + operationID + `","title":"Open","body":"Body"}`),
			Scope: mcptest.Bind(scope), Class: mcp.MutationTool, OperationID: operationID,
		}
		if _, err := mcptest.Direct(t, backend).PlanMutation(context.Background(), invocation); err != nil {
			t.Fatalf("PlanMutation churn %d error = %v", index, err)
		}
		releaser.ReleaseTurn(mcptest.Bind(scope))
	}
	assertProductionBackendStateSizes(t, backend, 0, 0, 0, 0)
}

func TestProductionBackendRestoresOrderedPublicationReplayAndContinues(t *testing.T) {
	head1 := "1123456789abcdef0123456789abcdef01234567"
	head2 := "2123456789abcdef0123456789abcdef01234567"
	publisher := &mcptest.Publisher{Results: []workspace.PublicationResult{{Head: head2, Changed: true}}}
	workflowBackend := &mcptest.Workflow{RequestReviewResult: json.RawMessage(`{"outcome":"REVIEW_REQUESTED","pull_request_id":654,"pull_request_number":23,"head_sha":"` + head2 + `"}`)}
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies: mcptest.HandoffPolicies(),
		GitHub:   &mcptest.GitHub{CurrentHead: head2}, Credentials: &mcptest.Credentials{Developer: "developer-secret"},
		Publisher: publisher, Workflow: workflowBackend,
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatal(err)
	}
	scope := mcptest.ToolScope(role.Developer)
	scope.PullRequest = nil

	publish := mcptest.ReplayMutation("51000000-0000-4000-8000-000000000001", mcp.ToolPublishChanges,
		`{"operation_id":"publish-1","message":"First"}`, "git", "9123:"+scope.Branch, mcptest.HeadSHA,
		`{"head":"`+head1+`","branch":"`+scope.Branch+`","changed":true}`)
	open := mcptest.ReplayMutation("51000000-0000-4000-8000-000000000002", mcp.ToolOpenPR,
		`{"operation_id":"open-1","title":"Changes","body":"Ready"}`, "github", "9123:"+scope.Branch+":"+scope.DefaultBranch, head1,
		`{"version":1,"repository_id":9123,"repository_owner":"acme","repository_name":"widgets","base_ref":"main","base_sha":"0123456789abcdef0123456789abcdef01234567","head_ref":"omnigrex/issue-12","status":"OPEN","pull_request_id":654,"node_id":"PR_654","number":23,"html_url":"https://github.com/acme/widgets/pull/23","head_sha":"`+head1+`"}`)
	review := mcptest.ReplayMutation("51000000-0000-4000-8000-000000000003", mcp.ToolRequestReview,
		`{"operation_id":"review-1","summary":"Ready"}`, "omnigrex", "9123:"+scope.Branch, head1,
		`{"outcome":"REVIEW_REQUESTED","pull_request_id":654,"pull_request_number":23,"head_sha":"`+head1+`"}`)
	for _, replay := range []mcpgithub.PublicationRecord{publish, open, review} {
		if err := mcptest.Direct(t, backend).RestoreMutationReplay(context.Background(), mcptest.ReplayInvocation(mcptest.Bind(scope), replay), replay); err != nil {
			t.Fatalf("RestoreMutationReplay(%s) error = %v", replay.ToolName, err)
		}
	}

	_, err = mcptest.Direct(t, backend).Execute(context.Background(), mcp.Invocation{
		Name: mcp.ToolPublishChanges, Arguments: json.RawMessage(`{"operation_id":"publish-2","message":"Second"}`),
		Scope: mcptest.Bind(scope), Class: mcp.MutationTool, OperationID: "publish-2",
	})
	if err != nil {
		t.Fatalf("publish after replay error = %v", err)
	}
	_, err = mcptest.Direct(t, backend).Execute(context.Background(), mcp.Invocation{
		Name: mcp.ToolRequestReview, Arguments: json.RawMessage(`{"operation_id":"review-2","summary":"Updated"}`),
		Scope: mcptest.Bind(scope), Class: mcp.MutationTool, OperationID: "review-2",
	})
	if err != nil {
		t.Fatalf("request_review after replay error = %v", err)
	}
	if len(publisher.Publications) != 1 || publisher.Publications[0].BaseRevision != head1 || publisher.Publications[0].ExpectedOldHead != head1 {
		t.Fatalf("publication after replay = %#v", publisher.Publications)
	}
	if workflowBackend.Requested.HeadSHA != head2 || workflowBackend.Requested.Scope.PullRequest == nil ||
		workflowBackend.Requested.Scope.PullRequest.ID != 654 || workflowBackend.Requested.Scope.PullRequest.Number != 23 {
		t.Fatalf("review after replay = %#v", workflowBackend.Requested)
	}
}

func TestProductionBackendRestoresRequestReviewOnlyAndNoChangePublicationInference(t *testing.T) {
	head1 := "3123456789abcdef0123456789abcdef01234567"
	head2 := "4123456789abcdef0123456789abcdef01234567"
	publisher := &mcptest.Publisher{Results: []workspace.PublicationResult{{Head: head2, Changed: true}}}
	workflowBackend := &mcptest.Workflow{RequestReviewResult: json.RawMessage(`{"outcome":"REVIEW_REQUESTED","pull_request_id":654,"pull_request_number":23,"head_sha":"` + head1 + `"}`)}
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies: mcptest.HandoffPolicies(),
		GitHub:   &mcptest.GitHub{CurrentHead: head1}, Credentials: &mcptest.Credentials{Developer: "developer-secret"}, Publisher: publisher, Workflow: workflowBackend,
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatal(err)
	}
	scope := mcptest.ToolScope(role.Developer)
	scope.PullRequest = nil
	review := mcptest.ReplayMutation("52000000-0000-4000-8000-000000000001", mcp.ToolRequestReview,
		`{"operation_id":"review-only","summary":"Ready"}`, "omnigrex", "9123:"+scope.Branch, head1,
		`{"outcome":"REVIEW_REQUESTED","pull_request_id":654,"pull_request_number":23,"head_sha":"`+head1+`"}`)
	if err := mcptest.Direct(t, backend).RestoreMutationReplay(context.Background(), mcptest.ReplayInvocation(mcptest.Bind(scope), review), review); err != nil {
		t.Fatalf("request_review-only restoration error = %v", err)
	}
	if _, err := mcptest.Direct(t, backend).Execute(context.Background(), mcp.Invocation{
		Name: mcp.ToolRequestReview, Arguments: json.RawMessage(`{"operation_id":"review-again","summary":"Again"}`),
		Scope: mcptest.Bind(scope), Class: mcp.MutationTool, OperationID: "review-again",
	}); err != nil {
		t.Fatalf("request_review after review-only restoration error = %v", err)
	}
	if workflowBackend.Requested.HeadSHA != head1 || workflowBackend.Requested.Scope.PullRequest == nil {
		t.Fatalf("request_review restored state = %#v", workflowBackend.Requested)
	}

	backend.ReleaseTurn(mcptest.Bind(scope))
	assertProductionBackendStateSizes(t, backend, 0, 0, 0, 0)
	noChange := mcptest.ReplayMutation("52000000-0000-4000-8000-000000000002", mcp.ToolPublishChanges,
		`{"operation_id":"publish-no-change","message":"No change"}`, "git", "9123:"+scope.Branch, head1,
		`{"head":"`+head1+`","branch":"`+scope.Branch+`","changed":false}`)
	if err := mcptest.Direct(t, backend).RestoreMutationReplay(context.Background(), mcptest.ReplayInvocation(mcptest.Bind(scope), noChange), noChange); err != nil {
		t.Fatalf("no-change restoration error = %v", err)
	}
	if _, err := mcptest.Direct(t, backend).Execute(context.Background(), mcp.Invocation{
		Name: mcp.ToolPublishChanges, Arguments: json.RawMessage(`{"operation_id":"publish-after-no-change","message":"After"}`),
		Scope: mcptest.Bind(scope), Class: mcp.MutationTool, OperationID: "publish-after-no-change",
	}); err != nil {
		t.Fatalf("publish after no-change restoration error = %v", err)
	}
	if len(publisher.Publications) != 1 || publisher.Publications[0].ExpectedOldHead != head1 {
		t.Fatalf("no-change replay did not establish branch: %#v", publisher.Publications)
	}
}

func TestProductionBackendRejectsMalformedBackwardAndConflictingReplay(t *testing.T) {
	head1 := "5123456789abcdef0123456789abcdef01234567"
	head2 := "6123456789abcdef0123456789abcdef01234567"
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies: mcptest.HandoffPolicies(),
		GitHub:   &mcptest.GitHub{}, Credentials: &mcptest.Credentials{Developer: "developer-secret"}, Publisher: &mcptest.Publisher{}, Workflow: &mcptest.Workflow{},
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatal(err)
	}
	scope := mcptest.ToolScope(role.Developer)
	scope.PullRequest = nil
	first := mcptest.ReplayMutation("53000000-0000-4000-8000-000000000001", mcp.ToolPublishChanges,
		`{"operation_id":"publish-first","message":"First"}`, "git", "9123:"+scope.Branch, mcptest.HeadSHA,
		`{"head":"`+head1+`","branch":"`+scope.Branch+`","changed":true}`)
	second := mcptest.ReplayMutation("53000000-0000-4000-8000-000000000002", mcp.ToolPublishChanges,
		`{"operation_id":"publish-second","message":"Second"}`, "git", "9123:"+scope.Branch, head1,
		`{"head":"`+head2+`","branch":"`+scope.Branch+`","changed":true}`)
	if err := mcptest.Direct(t, backend).RestoreMutationReplay(context.Background(), mcptest.ReplayInvocation(mcptest.Bind(scope), first), first); err != nil {
		t.Fatal(err)
	}
	if err := mcptest.Direct(t, backend).RestoreMutationReplay(context.Background(), mcptest.ReplayInvocation(mcptest.Bind(scope), second), second); err != nil {
		t.Fatal(err)
	}
	alteredDuplicate := second
	alteredDuplicate.Result = mcptest.CanonicalJSON(json.RawMessage(`{"head":"` + head1 + `","branch":"` + scope.Branch + `","changed":false}`))
	if err := mcptest.Direct(t, backend).RestoreMutationReplay(context.Background(), mcptest.ReplayInvocation(mcptest.Bind(scope), alteredDuplicate), alteredDuplicate); !errors.Is(err, mcp.ErrToolPrecondition) {
		t.Fatalf("altered duplicate replay error = %v", err)
	}
	backward := first
	backward.ID = "53000000-0000-4000-8000-000000000003"
	backward.OperationID = "publish-backward"
	backward.Arguments = mcptest.CanonicalJSON(json.RawMessage(`{"operation_id":"publish-backward","message":"Back"}`))
	if err := mcptest.Direct(t, backend).RestoreMutationReplay(context.Background(), mcptest.ReplayInvocation(mcptest.Bind(scope), backward), backward); !errors.Is(err, mcp.ErrToolPrecondition) {
		t.Fatalf("backward replay error = %v", err)
	}
	malformed := second
	malformed.ID = "53000000-0000-4000-8000-000000000004"
	malformed.OperationID = "publish-malformed"
	malformed.Arguments = mcptest.CanonicalJSON(json.RawMessage(`{"operation_id":"publish-malformed","message":"Bad"}`))
	malformed.Metadata.ExpectedSHA = head2
	malformed.Result = mcptest.CanonicalJSON(json.RawMessage(`{"head":"credential-sentinel","branch":"` + scope.Branch + `","changed":true}`))
	if err := mcptest.Direct(t, backend).RestoreMutationReplay(context.Background(), mcptest.ReplayInvocation(mcptest.Bind(scope), malformed), malformed); !errors.Is(err, mcp.ErrToolPrecondition) || strings.Contains(err.Error(), "credential-sentinel") {
		t.Fatalf("malformed replay error = %v", err)
	}
	missingField := malformed
	missingField.ID = "53000000-0000-4000-8000-000000000007"
	missingField.OperationID = "publish-missing-field"
	missingField.Arguments = mcptest.CanonicalJSON(json.RawMessage(`{"operation_id":"publish-missing-field","message":"Missing"}`))
	missingField.Result = mcptest.CanonicalJSON(json.RawMessage(`{"head":"` + head2 + `","branch":"` + scope.Branch + `"}`))
	if err := mcptest.Direct(t, backend).RestoreMutationReplay(context.Background(), mcptest.ReplayInvocation(mcptest.Bind(scope), missingField), missingField); !errors.Is(err, mcp.ErrToolPrecondition) {
		t.Fatalf("missing result field replay error = %v", err)
	}
	wrongRepository := malformed
	wrongRepository.ID = "53000000-0000-4000-8000-000000000006"
	wrongRepository.OperationID = "publish-wrong-repository"
	wrongRepository.Arguments = mcptest.CanonicalJSON(json.RawMessage(`{"operation_id":"publish-wrong-repository","message":"Wrong"}`))
	wrongRepository.Metadata.ExternalResourceID = "999:" + scope.Branch
	wrongRepository.Result = mcptest.CanonicalJSON(json.RawMessage(`{"head":"7123456789abcdef0123456789abcdef01234567","branch":"` + scope.Branch + `","changed":true}`))
	if err := mcptest.Direct(t, backend).RestoreMutationReplay(context.Background(), mcptest.ReplayInvocation(mcptest.Bind(scope), wrongRepository), wrongRepository); !errors.Is(err, mcp.ErrToolPrecondition) {
		t.Fatalf("cross-repository replay error = %v", err)
	}
	conflictingReview := mcptest.ReplayMutation("53000000-0000-4000-8000-000000000005", mcp.ToolRequestReview,
		`{"operation_id":"review-conflict","summary":"Ready"}`, "omnigrex", "9123:"+scope.Branch, head2,
		`{"outcome":"REVIEW_REQUESTED","pull_request_id":999,"pull_request_number":99,"head_sha":"`+head2+`"}`)
	scope.PullRequest = &mcpgithub.PullRequestScope{ID: 654, Number: 23}
	if err := mcptest.Direct(t, backend).RestoreMutationReplay(context.Background(), mcptest.ReplayInvocation(mcptest.Bind(scope), conflictingReview), conflictingReview); !errors.Is(err, mcp.ErrToolPrecondition) {
		t.Fatalf("conflicting Pull Request replay error = %v", err)
	}
}

func assertProductionBackendStateSizes(t *testing.T, backend *mcpgithub.Provider, locks, heads, plans, restored int) {
	t.Helper()
	value := reflect.ValueOf(backend).Elem()
	gotLocks := value.FieldByName("publicationLocks").Len()
	gotHeads := value.FieldByName("publishedHeads").Len()
	gotPlans := value.FieldByName("plannedHeads").Len()
	gotRestored := value.FieldByName("restoredMutations").Len()
	if gotLocks != locks || gotHeads != heads || gotPlans != plans || gotRestored != restored {
		t.Fatalf("backend state sizes = locks %d, heads %d, plans %d, restored %d; want %d, %d, %d, %d", gotLocks, gotHeads, gotPlans, gotRestored, locks, heads, plans, restored)
	}
}

func TestProductionBackendPerformsMarkedGitHubMutationsAndCommitBoundReview(t *testing.T) {
	api := &mcptest.GitHub{}
	credentials := &mcptest.Credentials{Developer: "developer-secret", Reviewer: "reviewer-secret"}
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies: mcptest.HandoffPolicies(),
		GitHub:   api, Credentials: credentials, Publisher: &mcptest.Publisher{}, Workflow: &mcptest.Workflow{},
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	developer := mcptest.ToolScope(role.Developer)
	initial := developer
	initial.PullRequest = nil
	invocations := []mcp.Invocation{
		{Name: mcp.ToolOpenPR, Arguments: json.RawMessage(`{"operation_id":"open-1","title":"Implement it","body":"Description"}`), Scope: mcptest.Bind(initial), Class: mcp.MutationTool, OperationID: "open-1"},
		{Name: mcp.ToolCommentOnIssue, Arguments: json.RawMessage(`{"operation_id":"issue-comment-1","body":"Issue update"}`), Scope: mcptest.Bind(developer), Class: mcp.MutationTool, OperationID: "issue-comment-1"},
		{Name: mcp.ToolCommentOnPullRequest, Arguments: json.RawMessage(`{"operation_id":"pr-comment-1","body":"PR update"}`), Scope: mcptest.Bind(developer), Class: mcp.MutationTool, OperationID: "pr-comment-1"},
	}
	for _, invocation := range invocations {
		result, err := mcptest.Direct(t, backend).Execute(context.Background(), invocation)
		if err != nil || !json.Valid(result) {
			t.Fatalf("Execute(%s) = %s, %v", invocation.Name, result, err)
		}
		if invocation.Name == mcp.ToolOpenPR {
			evidence, err := publication.DecodeOpenResult(result)
			if err != nil || evidence.RepositoryID != initial.Repository.ID || evidence.RepositoryOwner != initial.Repository.Owner || evidence.RepositoryName != initial.Repository.Name || evidence.HeadSHA != initial.HeadSHA || evidence.HeadRef != initial.Branch || evidence.BaseRef != initial.DefaultBranch || evidence.BaseSHA != mcptest.HeadSHA || evidence.Status != "OPEN" {
				t.Fatalf("normal open evidence = %#v, %v", evidence, err)
			}
		}
	}
	reviewer := mcptest.ToolScope(role.Reviewer)
	reviewArguments := json.RawMessage(`{"operation_id":"review-1","event":"REQUEST_CHANGES","body":"Fix this","comments":[{"path":"internal/mcp/backend.go","line":53,"side":"RIGHT","start_line":50,"start_side":"RIGHT","body":"Validate this range"}]}`)
	result, err := mcptest.Direct(t, backend).Execute(context.Background(), mcp.Invocation{
		Name: mcp.ToolSubmitReview, Arguments: reviewArguments, Scope: mcptest.Bind(reviewer), Class: mcp.MutationTool, OperationID: "review-1",
		Ports: &mcptest.ReviewHistory{},
	})
	if err != nil || !json.Valid(result) {
		t.Fatalf("Execute(submit_review) = %s, %v", result, err)
	}

	wantOpenMarker, _ := githubapi.RenderMarker(githubapi.Marker{WorkflowID: "workflow-1", AgentParticipantID: "assignment-1", OperationID: "open-1"})
	if api.OpenCredential != "developer-secret" || api.OpenRequest.Title != "Implement it" || api.OpenRequest.Body != "Description" ||
		api.OpenRequest.Head != initial.Branch || api.OpenRequest.Base != initial.DefaultBranch || api.OpenRequest.IssueNumber != 12 || api.OpenRequest.Marker != wantOpenMarker {
		t.Fatalf("open Pull Request call = credential %q, request %#v", api.OpenCredential, api.OpenRequest)
	}
	wantIssueMarker, _ := githubapi.RenderMarker(githubapi.Marker{WorkflowID: "workflow-1", AgentParticipantID: "assignment-1", OperationID: "issue-comment-1"})
	wantPRMarker, _ := githubapi.RenderMarker(githubapi.Marker{WorkflowID: "workflow-1", AgentParticipantID: "assignment-1", OperationID: "pr-comment-1"})
	if api.IssueCommentNumber != 12 || api.IssueCommentRequest.Marker != wantIssueMarker || api.IssueCommentCredential != "developer-secret" ||
		api.IssueCommentRequest.Body != "Issue update\n\n"+mcptest.Signature(role.Developer) {
		t.Fatalf("Issue comment call = number %d, credential %q, request %#v", api.IssueCommentNumber, api.IssueCommentCredential, api.IssueCommentRequest)
	}
	if api.PullRequestCommentNumber != 23 || api.PullRequestCommentRequest.Marker != wantPRMarker || api.PullRequestCommentCredential != "developer-secret" ||
		api.PullRequestCommentRequest.Body != "PR update\n\n"+mcptest.Signature(role.Developer) {
		t.Fatalf("Pull Request comment call = number %d, credential %q, request %#v", api.PullRequestCommentNumber, api.PullRequestCommentCredential, api.PullRequestCommentRequest)
	}
	wantReviewMarker, _ := githubapi.RenderMarker(githubapi.Marker{WorkflowID: "workflow-1", AgentParticipantID: "assignment-1", OperationID: "review-1"})
	if api.ReviewCredential != "reviewer-secret" || api.ReviewNumber != 23 || api.ReviewRequest.CommitID != mcptest.HeadSHA || api.ReviewRequest.Body != "Fix this\n\n"+mcptest.Signature(role.Reviewer)+"\n\n"+wantReviewMarker ||
		api.ReviewRequest.Event != githubapi.ReviewRequestChanges || len(api.ReviewRequest.Comments) != 1 ||
		api.ReviewRequest.Comments[0] != (githubapi.ReviewCommentRequest{Path: "internal/mcp/backend.go", Body: "Validate this range\n\n" + mcptest.Signature(role.Reviewer), Line: 53, Side: githubapi.ReviewSideRight, StartLine: 50, StartSide: githubapi.ReviewSideRight}) {
		t.Fatalf("review call = number %d, credential %q, request %#v", api.ReviewNumber, api.ReviewCredential, api.ReviewRequest)
	}
	if api.PullRequestFilesCredential != "reviewer-secret" || api.PullRequestFilesNumber != 23 {
		t.Fatalf("Pull Request files call = number %d, credential %q", api.PullRequestFilesNumber, api.PullRequestFilesCredential)
	}
}

func TestProductionBackendSignsBodylessApproval(t *testing.T) {
	api := &mcptest.GitHub{}
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies: mcptest.HandoffPolicies(),
		GitHub:   api, Credentials: &mcptest.Credentials{Reviewer: "reviewer-secret"}, Publisher: &mcptest.Publisher{}, Workflow: &mcptest.Workflow{},
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	result, err := mcptest.Direct(t, backend).Execute(context.Background(), mcp.Invocation{
		Name: mcp.ToolSubmitReview, Arguments: json.RawMessage(`{"operation_id":"approve-1","event":"APPROVE"}`), Ports: &mcptest.ReviewHistory{},
		Scope: mcptest.Bind(mcptest.ToolScope(role.Reviewer)), Class: mcp.MutationTool, OperationID: "approve-1",
	})
	if err != nil || !json.Valid(result) {
		t.Fatalf("Execute(submit_review) = %s, %v", result, err)
	}
	wantMarker, _ := githubapi.RenderMarker(githubapi.Marker{WorkflowID: "workflow-1", AgentParticipantID: "assignment-1", OperationID: "approve-1"})
	if api.ReviewRequest.Body != mcptest.Signature(role.Reviewer)+"\n\n"+wantMarker {
		t.Fatalf("bodyless approval body = %q", api.ReviewRequest.Body)
	}
}

func TestProductionBackendPublishesReservationSignatureVerbatim(t *testing.T) {
	api := &mcptest.GitHub{}
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies: mcptest.HandoffPolicies(),
		GitHub:   api, Credentials: &mcptest.Credentials{Developer: "developer-secret"}, Publisher: &mcptest.Publisher{}, Workflow: &mcptest.Workflow{},
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	// The signature field is server-owned: agents cannot submit it (the
	// public schema rejects it at the gateway) and the gateway overwrites it
	// with the validated identity before reserving. The backend therefore
	// publishes the reservation value verbatim so reused reservations can
	// never diverge from what recovery reconciles.
	arguments, err := json.Marshal(map[string]string{
		"operation_id": "issue-comment-1", "body": "Issue update",
		"signature": "_By Omnigrex: `implementation-specialist` [Developer]_",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mcptest.Direct(t, backend).Execute(context.Background(), mcp.Invocation{
		Name: mcp.ToolCommentOnIssue, Arguments: arguments, Scope: mcptest.Bind(mcptest.ToolScope(role.Developer)), Class: mcp.MutationTool, OperationID: "issue-comment-1",
	}); err != nil {
		t.Fatalf("Execute(comment_on_issue) error = %v", err)
	}
	if api.IssueCommentRequest.Body != "Issue update\n\n"+mcptest.Signature(role.Developer) {
		t.Fatalf("Issue comment body = %q", api.IssueCommentRequest.Body)
	}
}

func TestProductionBackendRejectsMissingParticipantIdentity(t *testing.T) {
	api := &mcptest.GitHub{}
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies: mcptest.HandoffPolicies(),
		GitHub:   api, Credentials: &mcptest.Credentials{Developer: "developer-secret"}, Publisher: &mcptest.Publisher{}, Workflow: &mcptest.Workflow{},
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	scope := mcptest.ToolScope(role.Developer)
	scope.AgentProfileName = ""
	if _, err := mcptest.Direct(t, backend).Execute(context.Background(), mcp.Invocation{
		Name: mcp.ToolCommentOnIssue, Arguments: json.RawMessage(`{"operation_id":"issue-comment-1","body":"Issue update"}`), Scope: mcptest.Bind(scope), Class: mcp.MutationTool, OperationID: "issue-comment-1",
	}); !errors.Is(err, mcp.ErrInvalidInvocation) {
		t.Fatalf("Execute(comment_on_issue) error = %v, want ErrInvalidInvocation", err)
	}
	if api.IssueCommentRequest.Body != "" {
		t.Fatalf("unsigned comment reached GitHub: %#v", api.IssueCommentRequest)
	}
}

func TestProductionBackendRejectsOversizedSignedBody(t *testing.T) {
	api := &mcptest.GitHub{}
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies: mcptest.HandoffPolicies(),
		GitHub:   api, Credentials: &mcptest.Credentials{Developer: "developer-secret"}, Publisher: &mcptest.Publisher{}, Workflow: &mcptest.Workflow{},
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	oversized := strings.Repeat("x", 65536)
	arguments, err := json.Marshal(map[string]string{"operation_id": "too-long", "body": oversized})
	if err != nil {
		t.Fatal(err)
	}
	_, err = mcptest.Direct(t, backend).Execute(context.Background(), mcp.Invocation{
		Name: mcp.ToolCommentOnIssue, Arguments: arguments, Scope: mcptest.Bind(mcptest.ToolScope(role.Developer)), Class: mcp.MutationTool, OperationID: "too-long",
	})
	if !errors.Is(err, mcp.ErrInvalidInvocation) {
		t.Fatalf("Execute(comment_on_issue) error = %v, want ErrInvalidInvocation", err)
	}
	if api.IssueCommentRequest.Body != "" {
		t.Fatalf("oversized comment reached GitHub: body length %d", len(api.IssueCommentRequest.Body))
	}
}

func TestProductionBackendRejectsEveryUntrustedOmnigrexLikeBody(t *testing.T) {
	for _, body := range []string{
		`<!-- omnigrex:v2 workflow=workflow-1 -->`,
		`<!-- omnigrex:v1 workflow=workflow-1`,
		`<!-- omnigrex:v1 workflow=bad/value -->`,
		`<!-- omnigrex:v1 workflow=workflow-1 owner=user -->`,
		`<!-- omnigrex v1 workflow=workflow-1 -->`,
	} {
		t.Run(body, func(t *testing.T) {
			api := &mcptest.GitHub{}
			backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
				Policies: mcptest.HandoffPolicies(),
				GitHub:   api, Credentials: &mcptest.Credentials{Developer: "developer-secret"}, Publisher: &mcptest.Publisher{}, Workflow: &mcptest.Workflow{},
				Publications: &mcptest.ReconciliationPublications{},
			})
			if err != nil {
				t.Fatalf("NewProvider() error = %v", err)
			}
			arguments, err := json.Marshal(map[string]string{"operation_id": "malformed-marker", "body": body})
			if err != nil {
				t.Fatal(err)
			}
			_, err = mcptest.Direct(t, backend).Execute(context.Background(), mcp.Invocation{
				Name: mcp.ToolCommentOnIssue, Arguments: arguments, Scope: mcptest.Bind(mcptest.ToolScope(role.Developer)), Class: mcp.MutationTool, OperationID: "malformed-marker",
			})
			if !errors.Is(err, mcp.ErrInvalidInvocation) {
				t.Errorf("Execute(comment_on_issue) error = %v, want ErrInvalidInvocation", err)
			}
			if api.IssueCommentRequest.Body != "" || api.IssueCommentRequest.Marker != "" {
				t.Errorf("Issue comment request = %#v, want no GitHub mutation", api.IssueCommentRequest)
			}
		})
	}
}

func TestProductionBackendSubmitsReviewCommentsOnlyForLinesInScopedDiffHunks(t *testing.T) {
	patch := "@@ -10,5 +10,5 @@ section\n context\n-removed\n-removed too\n+added\n+another added\n next context\n last context"
	api := &mcptest.GitHub{PullRequestFiles: []githubapi.PullRequestFile{{
		Filename: "review.go", Status: githubapi.PullRequestFileModified, Patch: &patch,
	}}}
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies: mcptest.HandoffPolicies(),
		GitHub:   api, Credentials: &mcptest.Credentials{Reviewer: "reviewer-secret"}, Publisher: &mcptest.Publisher{}, Workflow: &mcptest.Workflow{},
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	arguments := json.RawMessage(`{"operation_id":"review-lines","event":"REQUEST_CHANGES","body":"Findings","comments":[` +
		`{"path":"review.go","line":11,"side":"LEFT","body":"removed"},` +
		`{"path":"review.go","line":12,"side":"RIGHT","body":"added"},` +
		`{"path":"review.go","line":13,"side":"RIGHT","body":"context"},` +
		`{"path":"review.go","start_line":10,"start_side":"RIGHT","line":14,"side":"RIGHT","body":"right range"},` +
		`{"path":"review.go","start_line":11,"start_side":"LEFT","line":12,"side":"LEFT","body":"left range"}]}`)

	result, err := mcptest.Direct(t, backend).Execute(context.Background(), mcp.Invocation{
		Name: mcp.ToolSubmitReview, Arguments: arguments, Scope: mcptest.Bind(mcptest.ToolScope(role.Reviewer)), Class: mcp.MutationTool, OperationID: "review-lines", Ports: &mcptest.ReviewHistory{},
	})
	if err != nil || !json.Valid(result) {
		t.Fatalf("Execute(submit_review) = %s, %v", result, err)
	}
	if len(api.ReviewRequest.Comments) != 5 {
		t.Fatalf("submitted comments = %#v", api.ReviewRequest.Comments)
	}
	if api.PullRequestFilesCredential != "reviewer-secret" || api.ReviewCredential != "reviewer-secret" {
		t.Fatalf("credentials = files %q, review %q", api.PullRequestFilesCredential, api.ReviewCredential)
	}
}

func TestProductionBackendRejectsReviewCommentsOutsideScopedDiffHunksWithoutSubmission(t *testing.T) {
	modifiedPatch := "@@ -10,2 +10,2 @@\n context\n-old\n+new"
	addedPatch := "@@ -0,0 +1,2 @@\n+first\n+second"
	malformedPatch := "@@ -10,3 +10,2 @@\n context\n-old\n+new"
	secondHunkPatch := "@@ -1,2 +1,2 @@\n first\n-old\n+new\n@@ -10,2 +10,2 @@\n tenth\n-old tenth\n+new tenth"
	tests := []struct {
		name    string
		files   []githubapi.PullRequestFile
		comment string
	}{
		{name: "path not in Pull Request", files: []githubapi.PullRequestFile{{Filename: "review.go", Status: githubapi.PullRequestFileModified, Patch: &modifiedPatch}}, comment: `{"path":"other.go","line":10,"side":"RIGHT","body":"finding"}`},
		{name: "side has no line", files: []githubapi.PullRequestFile{{Filename: "added.go", Status: githubapi.PullRequestFileAdded, Patch: &addedPatch}}, comment: `{"path":"added.go","line":1,"side":"LEFT","body":"finding"}`},
		{name: "context on left side", files: []githubapi.PullRequestFile{{Filename: "review.go", Status: githubapi.PullRequestFileModified, Patch: &modifiedPatch}}, comment: `{"path":"review.go","line":10,"side":"LEFT","body":"finding"}`},
		{name: "line outside hunks", files: []githubapi.PullRequestFile{{Filename: "review.go", Status: githubapi.PullRequestFileModified, Patch: &modifiedPatch}}, comment: `{"path":"review.go","line":12,"side":"RIGHT","body":"finding"}`},
		{name: "nil patch", files: []githubapi.PullRequestFile{{Filename: "image.png", Status: githubapi.PullRequestFileAdded}}, comment: `{"path":"image.png","line":1,"side":"RIGHT","body":"finding"}`},
		{name: "malformed patch range", files: []githubapi.PullRequestFile{{Filename: "review.go", Status: githubapi.PullRequestFileModified, Patch: &malformedPatch}}, comment: `{"path":"review.go","line":10,"side":"RIGHT","body":"finding"}`},
		{name: "reversed range", files: []githubapi.PullRequestFile{{Filename: "review.go", Status: githubapi.PullRequestFileModified, Patch: &modifiedPatch}}, comment: `{"path":"review.go","start_line":11,"start_side":"RIGHT","line":10,"side":"RIGHT","body":"finding"}`},
		{name: "range crosses hunks", files: []githubapi.PullRequestFile{{Filename: "review.go", Status: githubapi.PullRequestFileModified, Patch: &secondHunkPatch}}, comment: `{"path":"review.go","start_line":2,"start_side":"RIGHT","line":10,"side":"RIGHT","body":"finding"}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			api := &mcptest.GitHub{PullRequestFiles: test.files}
			backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
				Policies: mcptest.HandoffPolicies(),
				GitHub:   api, Credentials: &mcptest.Credentials{Reviewer: "reviewer-secret"}, Publisher: &mcptest.Publisher{}, Workflow: &mcptest.Workflow{},
				Publications: &mcptest.ReconciliationPublications{},
			})
			if err != nil {
				t.Fatalf("NewProvider() error = %v", err)
			}
			arguments := json.RawMessage(`{"operation_id":"invalid-lines","event":"REQUEST_CHANGES","body":"Findings","comments":[` + test.comment + `]}`)

			_, err = mcptest.Direct(t, backend).Execute(context.Background(), mcp.Invocation{
				Name: mcp.ToolSubmitReview, Arguments: arguments, Scope: mcptest.Bind(mcptest.ToolScope(role.Reviewer)), Class: mcp.MutationTool, OperationID: "invalid-lines", Ports: &mcptest.ReviewHistory{},
			})
			if !errors.Is(err, mcp.ErrToolPrecondition) || mcp.IsOutcomeUnknown(err) {
				t.Fatalf("Execute(submit_review) error = %v", err)
			}
			if api.ReviewCalls != 0 {
				t.Fatalf("SubmitReview calls = %d, want 0", api.ReviewCalls)
			}
		})
	}
}

func TestProductionBackendPerformsInternalWorkflowMutationsWithDurableJSON(t *testing.T) {
	publishedHead := "3123456789abcdef0123456789abcdef01234567"
	publisher := &mcptest.Publisher{Results: []workspace.PublicationResult{{Head: publishedHead, Changed: true}}}
	workflowBackend := &mcptest.Workflow{
		RequestReviewResult: json.RawMessage(" { \"handoff_id\" : \"review-handoff-1\" } "),
	}
	credentials := &mcptest.Credentials{Developer: "developer-secret", Reviewer: "reviewer-secret"}
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies: mcptest.HandoffPolicies(),
		GitHub:   &mcptest.GitHub{CurrentHead: publishedHead}, Credentials: credentials, Publisher: publisher, Workflow: workflowBackend,
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	developer := mcptest.ToolScope(role.Developer)
	_, err = mcptest.Direct(t, backend).Execute(context.Background(), mcp.Invocation{
		Name: mcp.ToolPublishChanges, Arguments: json.RawMessage(`{"operation_id":"publish-before-review","message":"Publish"}`),
		Scope: mcptest.Bind(developer), Class: mcp.MutationTool, OperationID: "publish-before-review",
	})
	if err != nil {
		t.Fatalf("publish before review error = %v", err)
	}
	requestResult, err := mcptest.Direct(t, backend).Execute(context.Background(), mcp.Invocation{
		Name: mcp.ToolRequestReview, Arguments: json.RawMessage(`{"operation_id":"request-review-1","summary":"Ready"}`),
		Scope: mcptest.Bind(developer), Class: mcp.MutationTool, OperationID: "request-review-1",
	})
	if err != nil || string(requestResult) != `{"handoff_id":"review-handoff-1"}` {
		t.Fatalf("request_review = %s, %v", requestResult, err)
	}
	if workflowBackend.Requested.OperationID != "request-review-1" || workflowBackend.Requested.HeadSHA != publishedHead || workflowBackend.Requested.Summary != "Ready" {
		t.Fatalf("RequestReview mutation = %#v", workflowBackend.Requested)
	}
	if credentials.DeveloperCalls != 2 || credentials.ReviewerCalls != 0 {
		t.Fatalf("workflow mutation credential calls = developer %d, reviewer %d", credentials.DeveloperCalls, credentials.ReviewerCalls)
	}
}

func TestProductionBackendScopesSharedCallerOperationIDByTool(t *testing.T) {
	publishedHead := "4123456789abcdef0123456789abcdef01234567"
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies: mcptest.HandoffPolicies(),
		GitHub:   &mcptest.GitHub{}, Credentials: &mcptest.Credentials{Developer: "developer-secret"},
		Publisher:    &mcptest.Publisher{Results: []workspace.PublicationResult{{Head: publishedHead, Changed: true}}},
		Workflow:     &mcptest.Workflow{},
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatal(err)
	}
	scope := mcptest.ToolScope(role.Developer)
	scope.PullRequest = nil
	publish := mcp.Invocation{
		Name: mcp.ToolPublishChanges, Arguments: json.RawMessage(`{"operation_id":"shared","message":"Publish"}`),
		Scope: mcptest.Bind(scope), Class: mcp.MutationTool, OperationID: "shared",
	}
	publishPlan, err := mcptest.Direct(t, backend).PlanMutation(context.Background(), publish)
	if err != nil || publishPlan.ExpectedSHA != scope.HeadSHA {
		t.Fatalf("publish plan = (%#v, %v)", publishPlan, err)
	}
	if _, err := mcptest.Direct(t, backend).Execute(context.Background(), publish); err != nil {
		t.Fatalf("publish error = %v", err)
	}
	open := mcp.Invocation{
		Name: mcp.ToolOpenPR, Arguments: json.RawMessage(`{"operation_id":"shared","title":"Open","body":"Body"}`),
		Scope: mcptest.Bind(scope), Class: mcp.MutationTool, OperationID: "shared",
	}
	openPlan, err := mcptest.Direct(t, backend).PlanMutation(context.Background(), open)
	if err != nil || openPlan.ExpectedSHA != publishedHead {
		t.Fatalf("open Pull Request plan = (%#v, %v), want head %s", openPlan, err, publishedHead)
	}
}

func TestLedgerWorkflowMutationsReturnTurnSettlementIntents(t *testing.T) {
	workflowMutations := mcpgithub.LedgerWorkflowMutations{}
	scope := mcptest.ToolScope(role.Developer)
	scope.PullRequest = &mcpgithub.PullRequestScope{ID: 654, Number: 23}
	result, err := workflowMutations.RequestReview(context.Background(), mcpgithub.RequestReviewMutation{
		Scope: scope, OperationID: "request-review-1", HeadSHA: scope.HeadSHA, Summary: "Ready for review",
	})
	if err != nil || !strings.Contains(string(result), `"outcome":"REVIEW_REQUESTED"`) || !strings.Contains(string(result), `"pull_request_number":23`) {
		t.Fatalf("RequestReview() = %s, %v", result, err)
	}
}

func TestProductionBackendCarriesNewPullRequestIntoSameTurnReviewRequest(t *testing.T) {
	workflowBackend := &mcptest.Workflow{RequestReviewResult: json.RawMessage(`{"handoff_id":"review-handoff-2"}`)}
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies: mcptest.HandoffPolicies(),
		GitHub:   &mcptest.GitHub{}, Credentials: &mcptest.Credentials{Developer: "developer-secret"},
		Publisher: &mcptest.Publisher{}, Workflow: workflowBackend,
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	scope := mcptest.ToolScope(role.Developer)
	scope.PullRequest = nil
	_, err = mcptest.Direct(t, backend).Execute(context.Background(), mcp.Invocation{
		Name: mcp.ToolOpenPR, Arguments: json.RawMessage(`{"operation_id":"open-then-review","title":"Open","body":"Body"}`),
		Scope: mcptest.Bind(scope), Class: mcp.MutationTool, OperationID: "open-then-review",
	})
	if err != nil {
		t.Fatalf("open_pr error = %v", err)
	}
	_, err = mcptest.Direct(t, backend).Execute(context.Background(), mcp.Invocation{
		Name: mcp.ToolRequestReview, Arguments: json.RawMessage(`{"operation_id":"review-after-open","summary":"Ready"}`),
		Scope: mcptest.Bind(scope), Class: mcp.MutationTool, OperationID: "review-after-open",
	})
	if err != nil {
		t.Fatalf("request_review after open_pr error = %v", err)
	}
	if workflowBackend.Requested.Scope.PullRequest == nil || workflowBackend.Requested.Scope.PullRequest.ID != 654 || workflowBackend.Requested.Scope.PullRequest.Number != 23 {
		t.Fatalf("request_review Pull Request scope = %#v", workflowBackend.Requested.Scope.PullRequest)
	}
}

func TestProductionBackendClassifiesSideEffectFailuresWithoutCredentialLeakage(t *testing.T) {
	scope := mcptest.ToolScope(role.Developer)
	comment := mcp.Invocation{
		Name: mcp.ToolCommentOnIssue, Arguments: json.RawMessage(`{"operation_id":"comment-1","body":"Update"}`),
		Scope: mcptest.Bind(scope), Class: mcp.MutationTool, OperationID: "comment-1",
	}
	newBackend := func(api *mcptest.GitHub, publisher *mcptest.Publisher, workflowBackend *mcptest.Workflow) *mcpgithub.Provider {
		backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
			Policies: mcptest.HandoffPolicies(),
			GitHub:   api, Credentials: &mcptest.Credentials{Developer: "credential-super-secret"}, Publisher: publisher, Workflow: workflowBackend,
			Publications: &mcptest.ReconciliationPublications{},
		})
		if err != nil {
			t.Fatalf("NewProvider() error = %v", err)
		}
		return backend
	}

	transport := newBackend(&mcptest.GitHub{MutationErr: &githubapi.TransientError{Cause: errors.New("credential-super-secret transport")}}, &mcptest.Publisher{}, &mcptest.Workflow{})
	if _, err := mcptest.Direct(t, transport).Execute(context.Background(), comment); err == nil || !mcp.IsOutcomeUnknown(err) || strings.Contains(err.Error(), "super-secret") {
		t.Fatalf("transport error = %v, unknown = %t", err, mcp.IsOutcomeUnknown(err))
	}

	known := newBackend(&mcptest.GitHub{MutationErr: &githubapi.APIError{StatusCode: 422, Message: "credential-super-secret validation"}}, &mcptest.Publisher{}, &mcptest.Workflow{})
	if _, err := mcptest.Direct(t, known).Execute(context.Background(), comment); err == nil || mcp.IsOutcomeUnknown(err) || strings.Contains(err.Error(), "super-secret") {
		t.Fatalf("known API error = %v, unknown = %t", err, mcp.IsOutcomeUnknown(err))
	}

	publish := mcp.Invocation{
		Name: mcp.ToolPublishChanges, Arguments: json.RawMessage(`{"operation_id":"publish-failure","message":"Publish"}`),
		Scope: mcptest.Bind(scope), Class: mcp.MutationTool, OperationID: "publish-failure",
	}
	push := newBackend(&mcptest.GitHub{}, &mcptest.Publisher{Err: fmt.Errorf("%w: credential-super-secret", workspace.ErrPushRejected)}, &mcptest.Workflow{})
	if _, err := mcptest.Direct(t, push).Execute(context.Background(), publish); err == nil || !mcp.IsOutcomeUnknown(err) || strings.Contains(err.Error(), "super-secret") {
		t.Fatalf("push error = %v, unknown = %t", err, mcp.IsOutcomeUnknown(err))
	}

	precondition := newBackend(&mcptest.GitHub{}, &mcptest.Publisher{Err: workspace.ErrUnexpectedHead}, &mcptest.Workflow{})
	if _, err := mcptest.Direct(t, precondition).Execute(context.Background(), publish); err == nil || mcp.IsOutcomeUnknown(err) {
		t.Fatalf("precondition error = %v, unknown = %t", err, mcp.IsOutcomeUnknown(err))
	}

	credentialFailure, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies: mcptest.HandoffPolicies(),
		GitHub:   &mcptest.GitHub{}, Credentials: &mcptest.Credentials{Err: errors.New("credential-super-secret resolution")},
		Publisher: &mcptest.Publisher{}, Workflow: &mcptest.Workflow{},
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	read := mcp.Invocation{Name: mcp.ToolGetIssue, Arguments: json.RawMessage(`{}`), Scope: mcptest.Bind(scope), Class: mcp.ReadTool}
	if _, err := mcptest.Direct(t, credentialFailure).Execute(context.Background(), read); err == nil || strings.Contains(err.Error(), "super-secret") || mcp.IsOutcomeUnknown(err) {
		t.Fatalf("credential resolution error = %v", err)
	}

	// An ambiguous Workflow transport failure may have applied the review
	// request, so it must stay unknown for reconciliation and never leak the
	// cause.
	workflowFailure := newBackend(&mcptest.GitHub{}, &mcptest.Publisher{}, &mcptest.Workflow{Err: mcp.OutcomeUnknown(errors.New("credential-super-secret workflow transport"))})
	requestReview := mcp.Invocation{
		Name: mcp.ToolRequestReview, Arguments: json.RawMessage(`{"operation_id":"review-transport","summary":"Ready"}`),
		Scope: mcptest.Bind(scope), Class: mcp.MutationTool, OperationID: "review-transport",
	}
	if _, err := mcptest.Direct(t, workflowFailure).Execute(context.Background(), requestReview); err == nil || !mcp.IsOutcomeUnknown(err) || strings.Contains(err.Error(), "super-secret") {
		t.Fatalf("workflow transport error = %v, unknown = %t", err, mcp.IsOutcomeUnknown(err))
	}
	workflowRejection := newBackend(&mcptest.GitHub{}, &mcptest.Publisher{}, &mcptest.Workflow{Err: errors.New("credential-super-secret workflow rejection")})
	if _, err := mcptest.Direct(t, workflowRejection).Execute(context.Background(), requestReview); err == nil || mcp.IsOutcomeUnknown(err) || strings.Contains(err.Error(), "super-secret") {
		t.Fatalf("definite workflow error = %v, unknown = %t", err, mcp.IsOutcomeUnknown(err))
	}
}

func TestProductionBackendRejectsCrossRoleMutationsBeforeResolvingCredentials(t *testing.T) {
	credentials := &mcptest.Credentials{Developer: "developer-secret", Reviewer: "reviewer-secret"}
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies: mcptest.HandoffPolicies(),
		GitHub:   &mcptest.GitHub{}, Credentials: credentials, Publisher: &mcptest.Publisher{}, Workflow: &mcptest.Workflow{},
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	reviewer := mcptest.ToolScope(role.Reviewer)
	_, err = mcptest.Direct(t, backend).Execute(context.Background(), mcp.Invocation{
		Name: mcp.ToolPublishChanges, Arguments: json.RawMessage(`{"operation_id":"forbidden-publish","message":"No"}`),
		Scope: mcptest.Bind(reviewer), Class: mcp.MutationTool, OperationID: "forbidden-publish",
	})
	if !errors.Is(err, mcp.ErrToolNotAuthorized) || mcp.IsOutcomeUnknown(err) {
		t.Fatalf("Reviewer publish error = %v", err)
	}
	developer := mcptest.ToolScope(role.Developer)
	_, err = mcptest.Direct(t, backend).Execute(context.Background(), mcp.Invocation{
		Name: mcp.ToolSubmitReview, Arguments: json.RawMessage(`{"operation_id":"forbidden-review","event":"APPROVE"}`), Ports: &mcptest.ReviewHistory{},
		Scope: mcptest.Bind(developer), Class: mcp.MutationTool, OperationID: "forbidden-review",
	})
	if !errors.Is(err, mcp.ErrToolNotAuthorized) || mcp.IsOutcomeUnknown(err) {
		t.Fatalf("Developer review error = %v", err)
	}
	if credentials.DeveloperCalls != 0 || credentials.ReviewerCalls != 0 {
		t.Fatalf("credentials resolved for forbidden calls: developer %d, reviewer %d", credentials.DeveloperCalls, credentials.ReviewerCalls)
	}
}

func TestSubmitReviewRefusesToDuplicateSuccessfulAncestorReview(t *testing.T) {
	api := &mcptest.GitHub{}
	reader := &mcptest.ReviewHistory{HasPriorReview: true}
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies: mcptest.HandoffPolicies(),
		GitHub:   api, Credentials: &mcptest.Credentials{Developer: "developer-secret", Reviewer: "reviewer-secret"},
		Publisher: &mcptest.Publisher{}, Workflow: &mcptest.Workflow{},
		Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatal(err)
	}
	invocation := mcp.Invocation{Name: mcp.ToolSubmitReview, Class: mcp.MutationTool, Ports: reader,
		Scope: mcptest.Bind(mcptest.ToolScope(role.Reviewer)), OperationID: "duplicate-review",
		Arguments: json.RawMessage(`{"operation_id":"duplicate-review","event":"APPROVE","body":"Ready","comments":[]}`)}
	if _, err := mcptest.Direct(t, backend).Execute(context.Background(), invocation); !errors.Is(err, mcp.ErrToolPrecondition) || api.ReviewCalls != 0 || reader.ReviewChecks != 1 {
		t.Fatalf("duplicate submit_review = %v, GitHub submissions %d, prior checks %d", err, api.ReviewCalls, reader.ReviewChecks)
	}
	reader.HasPriorReview = false
	reader.HasErr = errors.New("database unavailable")
	if _, err := mcptest.Direct(t, backend).Execute(context.Background(), invocation); !errors.Is(err, mcp.ErrToolDependency) || api.ReviewCalls != 0 {
		t.Fatalf("unavailable prior review check = %v, GitHub submissions %d", err, api.ReviewCalls)
	}
}

func TestPRReadAbsenceIsNotAReadFailure(t *testing.T) {
	api := &mcptest.GitHub{}
	credentials := &mcptest.Credentials{}
	backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{Policies: mcptest.HandoffPolicies(), GitHub: api, Credentials: credentials, Publisher: &mcptest.Publisher{}, Workflow: &mcptest.Workflow{}, Publications: &mcptest.ReconciliationPublications{}})
	if err != nil {
		t.Fatal(err)
	}
	scope := mcptest.ToolScope(role.Developer)
	scope.PullRequest = nil
	for _, name := range []string{mcp.ToolGetPullRequest, mcp.ToolListPullRequestReviews, mcp.ToolListReviewThreads, mcp.ToolGetHandoff} {
		invocation := mcp.Invocation{Name: name, Class: mcp.ReadTool, Scope: mcptest.Bind(scope), Arguments: json.RawMessage(`{}`)}
		result, err := mcptest.Direct(t, backend).Execute(context.Background(), invocation)
		if err != nil || string(result) != `{"status":"no_pr_target"}` {
			t.Fatalf("%s: %s %v", name, result, err)
		}
		invocation.Arguments = json.RawMessage(`{"unexpected":true}`)
		if _, err := mcptest.Direct(t, backend).Execute(context.Background(), invocation); err == nil {
			t.Fatal("invalid arguments became absence")
		}
	}
	if len(api.Calls) != 0 || credentials.DeveloperCalls != 0 {
		t.Fatal("absence performed external lookup")
	}
}

func TestProductionBackendReplaysOnlyDefiniteRequestRejectionAcrossHeads(t *testing.T) {
	const rejected = `{"status":"rejected","publication":"not_applied","reason":"duplicate_question","question_index":2,"next_action":"correct_arguments_new_operation"}`
	for _, tc := range []struct {
		name, result string
		invalidate   func(*mcp.Invocation, *mcpgithub.PublicationRecord)
	}{
		{name: "recognized", result: rejected},
		{name: "genuine waiting", result: `{"outcome":"CLARIFICATION_WAIT","round_id":"R1"}`},
		{name: "mixed waiting evidence", result: `{"status":"rejected","publication":"not_applied","reason":"duplicate_question","question_index":2,"next_action":"correct_arguments_new_operation","outcome":"CLARIFICATION_WAIT"}`},
		{name: "missing position", result: `{"status":"rejected","publication":"not_applied","reason":"duplicate_question","next_action":"correct_arguments_new_operation"}`},
		{name: "changed arguments", result: rejected, invalidate: func(inv *mcp.Invocation, _ *mcpgithub.PublicationRecord) {
			inv.Arguments = mcptest.CanonicalJSON(json.RawMessage(`{"operation_id":"rejected-question","questions":[{"id":"Q1","body":"Changed?"}]}`))
		}},
		{name: "same turn", result: rejected, invalidate: func(inv *mcp.Invocation, source *mcpgithub.PublicationRecord) {
			source.Provenance.AgentTurnID = inv.Scope.AgentTurnID
		}},
		{name: "unsettled mutation", result: rejected, invalidate: func(_ *mcp.Invocation, source *mcpgithub.PublicationRecord) { source.State = mcp.MutationUnknown }},
		{name: "wrong workflow resource", result: rejected, invalidate: func(inv *mcp.Invocation, source *mcpgithub.PublicationRecord) {
			source.Metadata.ExternalResourceID = "other-workflow"
			inv.Mutation.ExternalResourceID = "other-workflow"
		}},
		{name: "altered recorded head", result: rejected, invalidate: func(inv *mcp.Invocation, _ *mcpgithub.PublicationRecord) {
			inv.Mutation.ExpectedSHA = mcpgithub.TurnScopeOf(inv.Scope).HeadSHA
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api, publisher := &mcptest.GitHub{}, &mcptest.Publisher{}
			backend, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{Policies: mcptest.HandoffPolicies(), GitHub: api, Credentials: &mcptest.Credentials{}, Publisher: publisher, Workflow: &mcptest.Workflow{}, Publications: &mcptest.ReconciliationPublications{}})
			if err != nil {
				t.Fatal(err)
			}
			scope := mcptest.ToolScope(role.Developer)
			scope.HeadSHA = strings.Repeat("b", 40)
			source := mcptest.ReplayMutation("54000000-0000-4000-8000-000000000001", mcp.ToolRequestClarification, `{"operation_id":"rejected-question","questions":[{"id":"Q1","body":"One?"},{"id":"Q1","body":"Two?"}]}`, "omnigrex", scope.WorkflowID, mcptest.HeadSHA, tc.result)
			inv := mcptest.ReplayInvocation(mcptest.Bind(scope), source)
			if tc.invalidate != nil {
				tc.invalidate(&inv, &source)
			}
			err = mcptest.ComposedCapability(t, backend, mcp.ToolRequestClarification).(mcp.MutationReplayRestorer).RestoreMutationReplay(t.Context(), inv, source.MutationReservation)
			if (err == nil) != (tc.name == "recognized") {
				t.Fatalf("RestoreMutationReplay error = %v", err)
			}
			assertProductionBackendStateSizes(t, backend, 0, 0, 0, 0)
			if len(api.Calls) != 0 || len(publisher.Publications) != 0 {
				t.Fatal("rejection replay performed external work")
			}
			// No historical publication/head progress is restored: a new operation
			// continues to plan against this checkout, never the ancestor's head.
			plan, err := mcptest.Direct(t, backend).PlanMutation(t.Context(), mcp.Invocation{Name: mcp.ToolPublishChanges, Class: mcp.MutationTool, OperationID: "next", Arguments: json.RawMessage(`{"operation_id":"next"}`), Scope: mcptest.Bind(scope)})
			if err != nil || plan.ExpectedSHA != scope.HeadSHA {
				t.Fatal(plan, err)
			}
		})
	}
}
