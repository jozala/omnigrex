package agentturn_test

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/agentturn"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/turnexecution"
	"github.com/jozala/omnigrex/internal/workflow"
	"github.com/jozala/omnigrex/internal/workspace"
)

const (
	outcomeWorkflowID     = "10000000-0000-4000-8000-000000000001"
	outcomeAssignmentID   = "20000000-0000-4000-8000-000000000001"
	outcomeSessionID      = "30000000-0000-4000-8000-000000000001"
	outcomeTurnID         = "40000000-0000-4000-8000-000000000001"
	outcomeJobID          = "50000000-0000-4000-8000-000000000001"
	outcomeHead           = "1111111111111111111111111111111111111111"
	outcomeNewHead        = "2222222222222222222222222222222222222222"
	outcomeBaseSHA        = "3333333333333333333333333333333333333333"
	outcomeCredential     = "installation-secret"
	outcomeProfileName    = "pi-rpc"
	outcomeProfileVersion = "v2"
)

var outcomeObservedAt = time.Date(2026, time.September, 4, 12, 0, 0, 0, time.UTC)

func TestOutcomeReconcilerConfigFormattingDoesNotExposeProviderCredentials(t *testing.T) {
	config := agentturn.OutcomeReconcilerConfig{ProviderCredentialJSON: []json.RawMessage{json.RawMessage(`{"token":"provider-config-secret"}`)}}
	if rendered := fmt.Sprint(config); rendered != "Agent Turn outcome reconciler config" {
		t.Fatalf("formatted Outcome reconciler config = %q", rendered)
	}
	if rendered := fmt.Sprintf("%#v", config); rendered != "agentturn.OutcomeReconcilerConfig{<credentials redacted>}" {
		t.Fatalf("Go-formatted Outcome reconciler config = %q", rendered)
	}
}

type outcomeInspectionFunc func(context.Context, execution.CaptureRef, workspace.PublicationObservation) (bool, error)

func (inspect outcomeInspectionFunc) CaptureTreesEqual(ctx context.Context, ref execution.CaptureRef, observation workspace.PublicationObservation) (bool, error) {
	return inspect(ctx, ref, observation)
}

func TestOutcomeReconcilerAuthorizesExactPinnedPublicationObservation(t *testing.T) {
	for _, test := range []struct{ name, base, wantURL string }{
		{"default", "", "https://github.com/acme/widgets.git"},
		{"configured", "https://git.example.test:8443/repos/", "https://git.example.test:8443/repos/acme/widgets.git"},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := outcomeRequest(t, workflow.RoleDeveloper, true)
			request.Execution.ChangeProposal.HeadSHA = outcomeNewHead
			called := false
			inspector := outcomeInspectionFunc(func(ctx context.Context, ref execution.CaptureRef, observation workspace.PublicationObservation) (bool, error) {
				called = true
				if observation.RepositoryURL != test.wantURL || observation.Credential != outcomeCredential || observation.Revision != outcomeHead {
					t.Fatal("inspector received a repository, credential, or revision outside the terminal intent scope")
				}
				return (outcomeCaptureInspector{repositoryURL: test.wantURL}).CaptureTreesEqual(ctx, ref, observation)
			})
			reconciler, err := agentturn.NewOutcomeReconciler(agentturn.OutcomeReconcilerConfig{
				Store:  &outcomeStore{mutations: []store.MutationReservation{outcomeRequestReviewMutation(1)}},
				GitHub: &outcomeGitHub{pullRequest: outcomePullRequest(outcomeHead)}, Workspace: inspector, GitRemoteBaseURL: test.base,
				DeveloperCredentials: &outcomeCredentialProvider{credential: outcomeCredential},
				ReviewerCredentials:  &outcomeCredentialProvider{credential: outcomeCredential},
			})
			if err != nil {
				t.Fatal(err)
			}
			observation, err := reconciler.Reconcile(context.Background(), request)
			if err != nil || observation.Outcome != workflow.TurnOutcomeChangeProposalReady || !called {
				t.Fatalf("pinned observation = %#v, %v; called %t", observation, err, called)
			}
		})
	}
}

func TestOutcomeReconcilerRejectsUnsafeGitRemoteBase(t *testing.T) {
	for _, base := range []string{"http://github.com", "file:///fixture", "https://token@github.com", "https://github.com?token=secret", "https://github.com/a/../b"} {
		_, err := agentturn.NewOutcomeReconciler(agentturn.OutcomeReconcilerConfig{
			Store: &outcomeStore{}, GitHub: &outcomeGitHub{}, Workspace: outcomeCaptureInspector{}, GitRemoteBaseURL: base,
			DeveloperCredentials: &outcomeCredentialProvider{credential: outcomeCredential},
			ReviewerCredentials:  &outcomeCredentialProvider{credential: outcomeCredential},
		})
		if !errors.Is(err, agentturn.ErrInvalidOutcomeReconciler) {
			t.Fatalf("unsafe Git remote base error = %v", err)
		}
	}
}

func TestOutcomeReconcilerRequiresBothOperationCredentialProviders(t *testing.T) {
	var typedNil *outcomeCredentialProvider
	for _, test := range []struct {
		name                string
		developer, reviewer agentturn.RepositoryCredentialProvider
	}{
		{"missing Developer", nil, &outcomeCredentialProvider{credential: outcomeCredential}},
		{"missing Reviewer", &outcomeCredentialProvider{credential: outcomeCredential}, nil},
		{"nil Developer", typedNil, &outcomeCredentialProvider{credential: outcomeCredential}},
		{"nil Reviewer", &outcomeCredentialProvider{credential: outcomeCredential}, typedNil},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := agentturn.NewOutcomeReconciler(agentturn.OutcomeReconcilerConfig{
				Store: &outcomeStore{}, GitHub: &outcomeGitHub{}, Workspace: outcomeCaptureInspector{},
				DeveloperCredentials: test.developer, ReviewerCredentials: test.reviewer,
			})
			if !errors.Is(err, agentturn.ErrInvalidOutcomeReconciler) {
				t.Fatalf("missing operation credential provider = %v", err)
			}
		})
	}
}

func TestOutcomeReconcilerKeepsAuthoritativePublicationFailureCredentialSafe(t *testing.T) {
	request := outcomeRequest(t, workflow.RoleDeveloper, true)
	var failure *agentturn.TerminalCorroborationFailure
	request.OnCorroborationFailure = func(observed agentturn.TerminalCorroborationFailure) { failure = &observed }
	reconciler, err := agentturn.NewOutcomeReconciler(agentturn.OutcomeReconcilerConfig{
		Store:                &outcomeStore{mutations: []store.MutationReservation{outcomeRequestReviewMutation(1)}},
		GitHub:               &outcomeGitHub{pullRequest: outcomePullRequest(outcomeHead)},
		DeveloperCredentials: &outcomeCredentialProvider{credential: outcomeCredential},
		ReviewerCredentials:  &outcomeCredentialProvider{credential: outcomeCredential},
		Workspace: outcomeInspectionFunc(func(_ context.Context, _ execution.CaptureRef, observation workspace.PublicationObservation) (bool, error) {
			return false, errors.New("fetch failed with " + observation.Credential + " and provider-secret")
		}),
		ProviderCredentialJSON: []json.RawMessage{json.RawMessage(`{"token":"provider-secret"}`)},
	})
	if err != nil {
		t.Fatal(err)
	}
	observation, err := reconciler.Reconcile(context.Background(), request)
	assertOutcomeInfrastructureFailure(t, observation, err, store.AgentTurnFailed, "workspace observation failed")
	assertNoOutcomeCredential(t, observation, err)
	if failure == nil || failure.Code != "workspace_observation_unavailable" || !failure.Retryable || strings.Contains(observation.Diagnostic, "provider-secret") {
		t.Fatalf("publication failure lost safe classification: %#v, %#v", observation, failure)
	}
}

func TestOutcomeReconcilerUsesPinnedRemoteAfterWorkspaceAndPublicationCacheLoss(t *testing.T) {
	for _, test := range []struct {
		name                                string
		replace, unpublished, advanceRemote bool
	}{
		{name: "deleted caches"}, {name: "replaced caches", replace: true}, {name: "remote head advanced", advanceRemote: true}, {name: "late unpublished commit", replace: true, unpublished: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := outcomeRequest(t, workflow.RoleDeveloper, true)
			if test.unpublished {
				request.Capture = outcomeCaptureWithEdit(t, func(directory string) {
					if err := os.WriteFile(filepath.Join(directory, "tracked.txt"), []byte("unpublished\n"), 0o644); err != nil {
						t.Fatal(err)
					}
					for _, arguments := range [][]string{{"add", "tracked.txt"}, {"commit", "-m", "Late unpublished change"}} {
						command := exec.Command("git", arguments...)
						command.Dir = directory
						if output, err := command.CombinedOutput(); err != nil {
							t.Fatalf("git %v: %v: %s", arguments, err, output)
						}
					}
				})
			}
			value, _ := outcomeCaptureOwners.Load(request.Capture.SHA256)
			owner := value.(*outcomeCaptureOwner)
			if test.advanceRemote {
				checkout := filepath.Join(t.TempDir(), "remote-writer")
				command := exec.Command("git", "clone", owner.repositoryURL, checkout)
				if output, err := command.CombinedOutput(); err != nil {
					t.Fatalf("clone remote writer: %v: %s", err, output)
				}
				if err := os.WriteFile(filepath.Join(checkout, "tracked.txt"), []byte("new remote tip\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				for _, arguments := range [][]string{{"add", "tracked.txt"}, {"-c", "user.name=Fixture", "-c", "user.email=fixture@example.test", "commit", "-m", "Later remote revision"}, {"push", "origin", "HEAD"}} {
					command := exec.Command("git", arguments...)
					command.Dir = checkout
					if output, err := command.CombinedOutput(); err != nil {
						t.Fatalf("advance authoritative fixture: %v: %s", err, output)
					}
				}
			}
			for _, path := range []string{owner.paths.Workspace, owner.paths.Publication} {
				if err := os.RemoveAll(path); err != nil {
					t.Fatal(err)
				}
				if test.replace {
					if err := os.MkdirAll(path, 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(path, "replacement.txt"), []byte("unrelated execution"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
			}
			restored, err := workspace.New(workspace.Options{WorkspaceRoot: filepath.Dir(filepath.Dir(owner.paths.Workspace)),
				PublicationRoot: filepath.Dir(filepath.Dir(owner.paths.Publication)), MiseRoot: filepath.Join(filepath.Dir(owner.captureRoot), "mise"), CaptureRoot: owner.captureRoot})
			if err != nil {
				t.Fatal(err)
			}
			owner.lifecycle = restored
			observation, err := newOutcomeReconciler(t, &outcomeStore{mutations: []store.MutationReservation{outcomeRequestReviewMutation(1)}},
				&outcomeGitHub{pullRequest: outcomePullRequest(outcomeHead)}).Reconcile(context.Background(), request)
			if test.unpublished {
				assertOutcomeInfrastructureFailure(t, observation, err, store.AgentTurnFailed, "unpublished")
			} else if err != nil || observation.Outcome != workflow.TurnOutcomeChangeProposalReady {
				t.Fatalf("restored terminal outcome = %#v, %v", observation, err)
			}
		})
	}
}

func TestOutcomeReconcilerAcceptsDeveloperRequestReviewFromDurableAndFreshEvidence(t *testing.T) {
	request := outcomeRequest(t, workflow.RoleDeveloper, false)
	ledger := []store.MutationReservation{
		outcomeSucceededMutation(1, mcp.ToolOpenPR, "open-1",
			`{"operation_id":"open-1","title":"Change","body":"Ready"}`,
			`{"version":1,"repository_id":41,"repository_owner":"acme","repository_name":"widgets","base_ref":"main","base_sha":"0123456789abcdef0123456789abcdef01234567","head_ref":"feature/work","status":"OPEN","pull_request_id":901,"node_id":"PR_node","number":23,"html_url":"https://github.test/acme/widgets/pull/23","head_sha":"`+outcomeHead+`"}`,
			"github", "41:feature/work:main", outcomeHead),
		outcomeSucceededMutation(2, mcp.ToolRequestReview, "review-1",
			`{"operation_id":"review-1","summary":"Ready"}`,
			`{"outcome":"REVIEW_REQUESTED","pull_request_id":901,"pull_request_number":23,"head_sha":"`+outcomeHead+`"}`,
			"omnigrex", "41:feature/work", outcomeHead),
	}
	storeAPI := &outcomeStore{mutations: ledger}
	github := &outcomeGitHub{pullRequest: outcomePullRequest(outcomeHead)}
	marker, err := githubapi.RenderMarker(githubapi.Marker{
		WorkflowID: outcomeWorkflowID, AgentParticipantID: outcomeAssignmentID, OperationID: ledger[0].ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	github.pullRequest.Title = "Change"
	github.pullRequest.Body = githubapi.JoinBodyParts("Ready", "Closes #61", marker)
	reconciler := newOutcomeReconciler(t, storeAPI, github)

	observation, err := reconciler.Reconcile(context.Background(), request)
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if observation.Outcome != workflow.TurnOutcomeChangeProposalReady || observation.Completion.Status != store.AgentTurnSucceeded {
		t.Fatalf("Reconcile() observation = %#v", observation)
	}
	proposal := observation.ChangeProposal
	if proposal == nil || proposal.PullRequestID != 901 || proposal.PullRequestNumber != 23 || proposal.PullRequestNodeID != "PR_node" ||
		proposal.HeadSHA != outcomeHead || proposal.HeadRef != "feature/work" || proposal.BaseRef != "main" || proposal.RepositoryID != 41 {
		t.Fatalf("Reconcile() Change Proposal = %#v", proposal)
	}
	if github.getCredential != outcomeCredential || github.getOwner != "acme" || github.getRepository != "widgets" || github.getNumber != 23 {
		t.Errorf("GetPullRequest scope = credential %q, %s/%s#%d", github.getCredential, github.getOwner, github.getRepository, github.getNumber)
	}
	github.pullRequest.Body = "Ready without operation marker"
	changed, err := reconciler.Reconcile(context.Background(), request)
	if err != nil || changed.Outcome != workflow.TurnOutcomeBlocked || changed.Completion.Status != store.AgentTurnSucceeded ||
		!strings.Contains(changed.Diagnostic, "publication_conflict") {
		t.Fatalf("edited same-turn PR was accepted: %#v, error %v", changed, err)
	}
}

func TestOutcomeReconcilerAcceptsReviewAfterPublishingAgainOnNewlyOpenedPR(t *testing.T) {
	request := outcomeRequest(t, workflow.RoleDeveloper, false)
	request.Execution.Publication = &store.AgentTurnPublication{
		HeadRef: "feature/work", HeadSHA: outcomeHead, BaseRef: "main",
		SourcePublishMutationID: "10000000-0000-4000-8000-000000000002",
	}
	opened := outcomeSucceededMutation(1, mcp.ToolOpenPR, "open-1",
		`{"operation_id":"open-1","title":"Change","body":"Ready"}`,
		`{"version":1,"repository_id":41,"repository_owner":"acme","repository_name":"widgets","base_ref":"main","base_sha":"0123456789abcdef0123456789abcdef01234567","head_ref":"feature/work","status":"OPEN","pull_request_id":901,"node_id":"PR_node","number":23,"html_url":"https://github.test/acme/widgets/pull/23","head_sha":"`+outcomeHead+`"}`,
		"github", "41:feature/work:main", outcomeHead)
	published := outcomeSucceededMutation(2, mcp.ToolPublishChanges, "publish-2",
		`{"operation_id":"publish-2","message":"Additional edit"}`,
		`{"head":"`+outcomeNewHead+`","branch":"feature/work","changed":true}`,
		"git", "41:feature/work", outcomeHead)
	requested := outcomeSucceededMutation(3, mcp.ToolRequestReview, "review-3",
		`{"operation_id":"review-3","summary":"Ready"}`,
		`{"outcome":"REVIEW_REQUESTED","pull_request_id":901,"pull_request_number":23,"head_sha":"`+outcomeNewHead+`"}`,
		"omnigrex", "41:feature/work", outcomeNewHead)
	marker, err := githubapi.RenderMarker(githubapi.Marker{
		WorkflowID: outcomeWorkflowID, AgentParticipantID: outcomeAssignmentID, OperationID: opened.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	pr := outcomePullRequest(outcomeNewHead)
	pr.Title = "Change"
	pr.Body = githubapi.JoinBodyParts("Ready", "Closes #61", marker)
	observation, err := newOutcomeReconciler(t, &outcomeStore{mutations: []store.MutationReservation{opened, published, requested}},
		&outcomeGitHub{pullRequest: pr}).Reconcile(context.Background(), request)
	if err != nil || observation.Outcome != workflow.TurnOutcomeChangeProposalReady || observation.Completion.Status != store.AgentTurnSucceeded ||
		observation.ChangeProposal == nil || observation.ChangeProposal.HeadSHA != outcomeNewHead {
		t.Fatalf("review after another publication = %#v, error %v", observation, err)
	}
}

func TestOutcomeReconcilerRequiresRecoveredPRMarkerAtReviewHandoff(t *testing.T) {
	const sourceOpenPR = "10000000-0000-4000-8000-000000000003"
	marker, err := githubapi.RenderMarker(githubapi.Marker{
		WorkflowID: outcomeWorkflowID, AgentParticipantID: outcomeAssignmentID, OperationID: sourceOpenPR,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, body string
		title      string
		head       string
		want       workflow.TurnOutcome
	}{
		{name: "unchanged marker", body: githubapi.JoinBodyParts("Ready", "Closes #61", marker), title: "Change", want: workflow.TurnOutcomeChangeProposalReady},
		{name: "removed marker", body: "Ready", title: "Change", want: workflow.TurnOutcomeBlocked},
		{name: "edited body retaining marker", body: githubapi.JoinBodyParts("Human edit", "Closes #61", marker), title: "Change", want: workflow.TurnOutcomeBlocked},
		{name: "edited title retaining marker", body: githubapi.JoinBodyParts("Ready", "Closes #61", marker), title: "Human edit", want: workflow.TurnOutcomeBlocked},
		{name: "new head after review request", body: githubapi.JoinBodyParts("Ready", "Closes #61", marker), title: "Change", head: outcomeNewHead, want: workflow.TurnOutcomeBlocked},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := outcomeRequest(t, workflow.RoleDeveloper, false)
			request.Execution.Publication = &store.AgentTurnPublication{
				HeadRef: "feature/work", HeadSHA: outcomeHead, BaseRef: "main",
				PullRequestID: 901, PullRequestNumber: 23, PullRequestNodeID: "PR_node",
				SourcePublishMutationID: "10000000-0000-4000-8000-000000000002", SourceOpenPRMutationID: sourceOpenPR,
			}
			pr := outcomePullRequest(outcomeHead)
			pr.Body = test.body
			pr.Title = test.title
			if test.head != "" {
				pr.Head.SHA = test.head
			}
			source := outcomeSucceededMutation(1, mcp.ToolOpenPR, "open-prior",
				`{"operation_id":"open-prior","title":"Change","body":"Ready"}`,
				`{"version":1,"repository_id":41,"repository_owner":"acme","repository_name":"widgets","base_ref":"main","base_sha":"0123456789abcdef0123456789abcdef01234567","head_ref":"feature/work","status":"OPEN","pull_request_id":901,"node_id":"PR_node","number":23,"html_url":"https://github.test/acme/widgets/pull/23","head_sha":"`+outcomeHead+`"}`,
				"github", "41:feature/work:main", outcomeHead)
			source.ID = sourceOpenPR
			observation, err := newOutcomeReconciler(t, &outcomeStore{mutations: []store.MutationReservation{outcomeRequestReviewMutation(1)}, prior: []store.MutationReservation{source}},
				&outcomeGitHub{pullRequest: pr}).Reconcile(context.Background(), request)
			if err != nil {
				t.Fatal(err)
			}
			if observation.Outcome != test.want || observation.Completion.Status != store.AgentTurnSucceeded ||
				(test.want == workflow.TurnOutcomeBlocked && !strings.Contains(observation.Diagnostic, "publication_conflict")) {
				t.Fatalf("recovered PR handoff = %#v, want %s", observation, test.want)
			}
		})
	}
}

func TestOutcomeReconcilerBlocksRecoveredPRWhenEarlyHeadCheckFails(t *testing.T) {
	request := outcomeRequest(t, workflow.RoleDeveloper, false)
	request.Execution.Publication = &store.AgentTurnPublication{
		HeadRef: "feature/work", HeadSHA: outcomeHead, BaseRef: "main",
		PullRequestID: 901, PullRequestNumber: 23, PullRequestNodeID: "PR_node",
		SourcePublishMutationID: "10000000-0000-4000-8000-000000000002",
		SourceOpenPRMutationID:  "10000000-0000-4000-8000-000000000003",
	}
	failed := outcomeFailedMutation(1, mcp.ToolRequestReview)
	failed.LastError = "pull_request_head_mismatch"
	observation, err := newOutcomeReconciler(t, &outcomeStore{mutations: []store.MutationReservation{failed}},
		&outcomeGitHub{}).Reconcile(context.Background(), request)
	if err != nil || observation.Outcome != workflow.TurnOutcomeBlocked || observation.Completion.Status != store.AgentTurnSucceeded ||
		!strings.Contains(observation.Diagnostic, "publication_conflict") {
		t.Fatalf("early head conflict = %#v, error %v", observation, err)
	}
}

func TestOutcomeReconcilerBlocksHeadConflictAfterRecoveredBranchOpenedPR(t *testing.T) {
	request := outcomeRequest(t, workflow.RoleDeveloper, false)
	request.Execution.Publication = &store.AgentTurnPublication{
		HeadRef: "feature/work", HeadSHA: outcomeHead, BaseRef: "main",
		SourcePublishMutationID: "10000000-0000-4000-8000-000000000002",
	}
	opened := outcomeSucceededMutation(1, mcp.ToolOpenPR, "open-1",
		`{"operation_id":"open-1","title":"Change","body":"Ready"}`,
		`{"version":1,"repository_id":41,"repository_owner":"acme","repository_name":"widgets","base_ref":"main","base_sha":"0123456789abcdef0123456789abcdef01234567","head_ref":"feature/work","status":"OPEN","pull_request_id":901,"node_id":"PR_node","number":23,"html_url":"https://github.test/acme/widgets/pull/23","head_sha":"`+outcomeHead+`"}`,
		"github", "41:feature/work:main", outcomeHead)
	failed := outcomeFailedMutation(2, mcp.ToolRequestReview)
	failed.LastError = mcpgithub.FailurePullRequestHeadMismatch
	observation, err := newOutcomeReconciler(t, &outcomeStore{mutations: []store.MutationReservation{opened, failed}},
		&outcomeGitHub{}).Reconcile(context.Background(), request)
	if err != nil || observation.Outcome != workflow.TurnOutcomeBlocked || observation.Completion.Status != store.AgentTurnSucceeded ||
		!strings.Contains(observation.Diagnostic, "publication_conflict") {
		t.Fatalf("recovered branch head conflict after open_pr = %#v, error %v", observation, err)
	}
}

func TestOutcomeReconcilerBlocksRecoveredBranchOnDefinitePublishConflict(t *testing.T) {
	request := outcomeRequest(t, workflow.RoleDeveloper, false)
	request.Execution.Publication = &store.AgentTurnPublication{
		HeadRef: "feature/work", HeadSHA: outcomeHead, BaseRef: "main",
		SourcePublishMutationID: "10000000-0000-4000-8000-000000000002",
	}
	failed := outcomeFailedMutation(1, mcp.ToolPublishChanges)
	failed.LastError = "publication_remote_head_mismatch expected_sha=" + outcomeHead + " observed_sha=" + outcomeNewHead
	observation, err := newOutcomeReconciler(t, &outcomeStore{mutations: []store.MutationReservation{failed}},
		&outcomeGitHub{}).Reconcile(context.Background(), request)
	if err != nil || observation.Outcome != workflow.TurnOutcomeBlocked || observation.Completion.Status != store.AgentTurnSucceeded ||
		!strings.Contains(observation.Diagnostic, "publication_conflict") {
		t.Fatalf("recovered branch publish conflict = %#v, error %v", observation, err)
	}
}

func TestOutcomeReconcilerAcceptsPublishedDeveloperHandoffAfterPromptEOF(t *testing.T) {
	request := outcomeRequest(t, workflow.RoleDeveloper, true)
	request.PromptResponse = nil
	request.PromptError = turnexecution.PromptErrorFailure
	request.PromptDiagnostic = "submit agent prompt: EOF"
	request.Execution.ChangeProposal.HeadSHA = outcomeNewHead
	request.Execution.Turn.ExpectedHeadSHA = outcomeNewHead
	request.Lease.ExpectedHeadSHA = outcomeNewHead
	ledger := []store.MutationReservation{
		outcomeSucceededMutation(1, mcp.ToolPublishChanges, "publish-1",
			`{"operation_id":"publish-1","message":"Changes"}`,
			`{"head":"`+outcomeHead+`","branch":"feature/work","changed":true}`,
			"git", "41:feature/work", outcomeNewHead),
		outcomeRequestReviewMutation(2),
	}
	reconciler := newOutcomeReconciler(t, &outcomeStore{mutations: ledger}, &outcomeGitHub{pullRequest: outcomePullRequest(outcomeHead)})

	observation, err := reconciler.Reconcile(context.Background(), request)
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if observation.Outcome != workflow.TurnOutcomeChangeProposalReady || observation.Completion.Status != store.AgentTurnSucceeded ||
		observation.Completion.LastError != "" || len(observation.Completion.Outcome) != 0 ||
		observation.ChangeProposal == nil || observation.ChangeProposal.HeadSHA != outcomeHead ||
		!strings.Contains(observation.Diagnostic, "submit agent prompt: EOF") {
		t.Fatalf("corroborated Developer handoff after EOF = %#v", observation)
	}
}

func TestOutcomeReconcilerAcceptsCorroboratedTerminalIntentsAfterPromptLoss(t *testing.T) {
	tests := []struct {
		name                  string
		role                  workflow.Role
		mutation              store.MutationReservation
		promptError           turnexecution.PromptErrorClassification
		want                  workflow.TurnOutcome
		wantBlockedDiagnostic string
	}{
		{name: "Developer deadline", role: workflow.RoleDeveloper, mutation: outcomeRequestReviewMutation(1), promptError: turnexecution.PromptErrorDeadline, want: workflow.TurnOutcomeChangeProposalReady},
		{name: "Reviewer EOF", role: workflow.RoleReviewer, mutation: outcomeSubmitReviewMutation(1, "APPROVE", "APPROVED", outcomeHead, 701), promptError: turnexecution.PromptErrorFailure, want: workflow.TurnOutcomeApproved},
		{name: "blocker EOF", role: workflow.RoleDeveloper, mutation: outcomeBlockedMutation(1, "cannot proceed", "needs access"), promptError: turnexecution.PromptErrorFailure, want: workflow.TurnOutcomeBlocked, wantBlockedDiagnostic: "cannot proceed: needs access"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := outcomeRequest(t, test.role, true)
			request.PromptResponse = nil
			request.PromptError = test.promptError
			request.PromptDiagnostic = "submit agent prompt: EOF"
			github := &outcomeGitHub{pullRequest: outcomePullRequest(outcomeHead), reviews: []githubapi.Review{outcomeReview(outcomeHead, 701)}}
			observation, err := newOutcomeReconciler(t, &outcomeStore{mutations: []store.MutationReservation{test.mutation}}, github).Reconcile(context.Background(), request)
			if err != nil || observation.Outcome != test.want || observation.Completion.Status != store.AgentTurnSucceeded || observation.Completion.LastError != "" {
				t.Fatalf("terminal intent after prompt loss = (%#v, %v)", observation, err)
			}
			if test.wantBlockedDiagnostic != "" {
				if observation.Diagnostic != test.wantBlockedDiagnostic || github.getCalls != 0 {
					t.Fatalf("blocked handoff = %#v, GitHub gets %d", observation, github.getCalls)
				}
			} else if !strings.Contains(observation.Diagnostic, "submit agent prompt: EOF") {
				t.Fatalf("successful handoff lost transport diagnostic: %#v", observation)
			}
		})
	}
}

func TestOutcomeReconcilerDoesNotAcceptUncorroboratedOrCancelledTerminalIntent(t *testing.T) {
	tests := []struct {
		name        string
		mutations   []store.MutationReservation
		promptError turnexecution.PromptErrorClassification
		response    *agent.Outcome
		head        string
		wantStatus  store.AgentTurnStatus
		wantDetail  string
	}{
		{name: "published without handoff", mutations: []store.MutationReservation{outcomeSucceededMutation(1, mcp.ToolPublishChanges, "publish-1", `{"operation_id":"publish-1"}`, `{"head":"`+outcomeHead+`"}`, "git", "41:feature/work", outcomeNewHead)}, promptError: turnexecution.PromptErrorFailure, wantStatus: store.AgentTurnFailed, wantDetail: "prompt failed"},
		{name: "stale head", mutations: []store.MutationReservation{outcomeRequestReviewMutation(1)}, promptError: turnexecution.PromptErrorFailure, head: outcomeNewHead, wantStatus: store.AgentTurnFailed, wantDetail: "does not match"},
		{name: "deadline and stale head", mutations: []store.MutationReservation{outcomeRequestReviewMutation(1)}, promptError: turnexecution.PromptErrorDeadline, head: outcomeNewHead, wantStatus: store.AgentTurnTimedOut, wantDetail: "does not match"},
		{name: "conflicting intents", mutations: []store.MutationReservation{outcomeRequestReviewMutation(1), outcomeBlockedMutation(2, "blocked", "")}, promptError: turnexecution.PromptErrorFailure, wantStatus: store.AgentTurnFailed, wantDetail: "duplicate or conflicting"},
		{name: "cancelled prompt", mutations: []store.MutationReservation{outcomeRequestReviewMutation(1)}, promptError: turnexecution.PromptErrorCancellation, wantStatus: store.AgentTurnInterrupted, wantDetail: "cancelled"},
		{name: "protocol failure", mutations: []store.MutationReservation{outcomeRequestReviewMutation(1)}, promptError: turnexecution.PromptErrorInvalidResponse, wantStatus: store.AgentTurnFailed, wantDetail: "invalid"},
		{name: "aborted outcome", mutations: []store.MutationReservation{outcomeRequestReviewMutation(1)}, response: &agent.Outcome{Admitted: true, Status: agent.Aborted}, wantStatus: store.AgentTurnInterrupted, wantDetail: "cancelled"},
		{name: "runtime limit", mutations: []store.MutationReservation{outcomeRequestReviewMutation(1)}, response: &agent.Outcome{Admitted: true, Status: agent.Completed, LimitReached: true}, wantStatus: store.AgentTurnFailed, wantDetail: "limit"},
		{name: "completion without admission", mutations: []store.MutationReservation{outcomeRequestReviewMutation(1)}, response: &agent.Outcome{Status: agent.Completed}, wantStatus: store.AgentTurnFailed, wantDetail: "prompt"},
		{name: "abort without admission", mutations: []store.MutationReservation{outcomeRequestReviewMutation(1)}, response: &agent.Outcome{Status: agent.Aborted}, wantStatus: store.AgentTurnFailed, wantDetail: "prompt"},
		{name: "failed outcome", mutations: []store.MutationReservation{outcomeRequestReviewMutation(1)}, response: &agent.Outcome{Admitted: true, Status: agent.Failed}, wantStatus: store.AgentTurnFailed, wantDetail: "prompt"},
		{name: "unknown outcome", mutations: []store.MutationReservation{outcomeRequestReviewMutation(1)}, response: &agent.Outcome{Admitted: true, Status: agent.Unknown}, wantStatus: store.AgentTurnFailed, wantDetail: "prompt"},
		{name: "rejected outcome", mutations: []store.MutationReservation{outcomeRequestReviewMutation(1)}, response: &agent.Outcome{Status: agent.Rejected}, wantStatus: store.AgentTurnFailed, wantDetail: "prompt"},
		{name: "invalid outcome status", mutations: []store.MutationReservation{outcomeRequestReviewMutation(1)}, response: &agent.Outcome{Admitted: true, Status: "unrecognized"}, wantStatus: store.AgentTurnFailed, wantDetail: "prompt"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := outcomeRequest(t, workflow.RoleDeveloper, true)
			request.PromptError = test.promptError
			if test.promptError != "" {
				request.PromptResponse = nil
			} else {
				request.PromptResponse = test.response
			}
			github := &outcomeGitHub{pullRequest: outcomePullRequest(outcomeHead)}
			if test.head != "" {
				github.pullRequest.Head.SHA = test.head
			}
			observation, err := newOutcomeReconciler(t, &outcomeStore{mutations: test.mutations}, github).Reconcile(context.Background(), request)
			assertOutcomeInfrastructureFailure(t, observation, err, test.wantStatus, test.wantDetail)
			if (test.promptError == turnexecution.PromptErrorInvalidResponse || test.response != nil) && github.getCalls != 0 {
				t.Fatalf("inadmissible prompt evidence triggered %d GitHub observations", github.getCalls)
			}
		})
	}
}

func TestOutcomeReconcilerRejectsDirtyDeveloperWorkspaceAfterPromptEOF(t *testing.T) {
	request := outcomeRequest(t, workflow.RoleDeveloper, true)
	request.PromptResponse = nil
	request.PromptError = turnexecution.PromptErrorFailure
	request.Capture = outcomeCapture(t, true)
	observation, err := newOutcomeReconciler(t, &outcomeStore{mutations: []store.MutationReservation{outcomeRequestReviewMutation(1)}},
		&outcomeGitHub{pullRequest: outcomePullRequest(outcomeHead)}).Reconcile(context.Background(), request)
	assertOutcomeInfrastructureFailure(t, observation, err, store.AgentTurnFailed, "unpublished")
}

func TestOutcomeReconcilerRequiresExactIntactTerminalCapture(t *testing.T) {
	for _, name := range []string{"missing", "missing artifact", "corrupt artifact", "stale epoch", "other turn", "other session", "other Participant", "other profile", "other profile version", "publication capture", "other operation", "digest mismatch"} {
		t.Run(name, func(t *testing.T) {
			request := outcomeRequest(t, workflow.RoleDeveloper, true)
			ownerValue, _ := outcomeCaptureOwners.Load(request.Capture.SHA256)
			owner := ownerValue.(*outcomeCaptureOwner)
			artifacts, err := filepath.Glob(filepath.Join(owner.captureRoot, "*", "*", "*", "workspace.tar"))
			if err != nil || len(artifacts) != 1 {
				t.Fatalf("locate sealed fixture artifact = %v, %v; want exactly one", artifacts, err)
			}
			artifact := artifacts[0]
			switch name {
			case "missing":
				request.Capture = execution.CaptureRef{}
			case "missing artifact":
				if err := os.Remove(artifact); err != nil {
					t.Fatal(err)
				}
			case "corrupt artifact":
				if err := os.WriteFile(artifact, []byte("corrupted "+outcomeCredential), 0o600); err != nil {
					t.Fatal(err)
				}
			case "stale epoch":
				request.Capture.Request.Workspace.Key.ExecutionEpoch--
			case "other turn":
				request.Capture.Request.Workspace.Key.AgentTurnID = outcomeJobID
			case "other session":
				request.Capture.Request.Workspace.Key.AgentSessionID = outcomeJobID
			case "other Participant":
				request.Capture.Request.Workspace.Key.AssignmentID = outcomeJobID
			case "other profile":
				request.Capture.Request.Workspace.Key.RuntimeProfileName = "different"
			case "other profile version":
				request.Capture.Request.Workspace.Key.RuntimeProfileVersion = "different"
			case "publication capture":
				request.Capture.Request.Purpose = execution.PublicationCapture
			case "other operation":
				request.Capture.Request.OperationID = outcomeJobID
			case "digest mismatch":
				request.Capture.SHA256 = strings.Repeat("0", 64)
			}
			var failure *agentturn.TerminalCorroborationFailure
			request.OnCorroborationFailure = func(observed agentturn.TerminalCorroborationFailure) { failure = &observed }
			observation, err := newOutcomeReconciler(t, &outcomeStore{mutations: []store.MutationReservation{outcomeRequestReviewMutation(1)}},
				&outcomeGitHub{pullRequest: outcomePullRequest(outcomeHead)}).Reconcile(context.Background(), request)
			assertOutcomeInfrastructureFailure(t, observation, err, store.AgentTurnFailed, "workspace")
			assertNoOutcomeCredential(t, observation, err)
			if failure == nil || failure.Code != "workspace_observation_unavailable" || !failure.Retryable || failure.SourceInvocationID != "mutation-1" {
				t.Fatalf("unavailable capture classification = %#v", failure)
			}
		})
	}
}

func TestOutcomeReconcilerDoesNotRequireCaptureForOtherOutcomes(t *testing.T) {
	for _, test := range []struct {
		name     string
		role     workflow.Role
		mutation store.MutationReservation
		want     workflow.TurnOutcome
	}{
		{"Reviewer", workflow.RoleReviewer, outcomeSubmitReviewMutation(1, "APPROVE", "APPROVED", outcomeHead, 701), workflow.TurnOutcomeApproved},
		{"blocked Developer", workflow.RoleDeveloper, outcomeBlockedMutation(1, "Needs input", ""), workflow.TurnOutcomeBlocked},
		{"missing intent", workflow.RoleDeveloper, outcomeFailedMutation(1, mcp.ToolPublishChanges), workflow.TurnOutcomeInfrastructureFailed},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := outcomeRequest(t, test.role, true)
			request.Capture = execution.CaptureRef{}
			request.OnCorroborationFailure = func(failure agentturn.TerminalCorroborationFailure) {
				t.Fatalf("unnecessary capture failure: %#v", failure)
			}
			observation, err := newOutcomeReconciler(t, &outcomeStore{mutations: []store.MutationReservation{test.mutation}},
				&outcomeGitHub{pullRequest: outcomePullRequest(outcomeHead), reviews: []githubapi.Review{outcomeReview(outcomeHead, 701)}}).Reconcile(context.Background(), request)
			if err != nil || observation.Outcome != test.want {
				t.Fatalf("outcome without capture = %#v, %v", observation, err)
			}
		})
	}
}

func TestOutcomeReconcilerRedactsRecoveredPromptFailureDiagnostic(t *testing.T) {
	request := outcomeRequest(t, workflow.RoleDeveloper, true)
	request.PromptResponse = nil
	request.PromptError = turnexecution.PromptErrorFailure
	request.PromptDiagnostic = "transport exposed " + outcomeCredential + " and provider-secret"
	reconciler := newOutcomeReconcilerWithProviders(t,
		&outcomeStore{mutations: []store.MutationReservation{outcomeRequestReviewMutation(1)}},
		&outcomeGitHub{pullRequest: outcomePullRequest(outcomeHead)}, json.RawMessage(`{"token":"provider-secret"}`))
	observation, err := reconciler.Reconcile(context.Background(), request)
	if err != nil || observation.Outcome != workflow.TurnOutcomeChangeProposalReady ||
		!strings.Contains(observation.Diagnostic, "transport exposed [REDACTED] and [REDACTED]") ||
		strings.Contains(observation.Diagnostic, outcomeCredential) || strings.Contains(observation.Diagnostic, "provider-secret") ||
		observation.Completion.LastError != "" {
		t.Fatalf("credential-safe recovered outcome = (%#v, %v)", observation, err)
	}
}

func TestOutcomeReconcilerRejectsDeveloperPullRequestMismatchAndDirtyTree(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*agentturn.OutcomeReconciliation, *outcomeGitHub)
		want   string
	}{
		{name: "wrong current head", mutate: func(_ *agentturn.OutcomeReconciliation, github *outcomeGitHub) {
			github.pullRequest.Head.SHA = outcomeNewHead
		}, want: "does not match"},
		{name: "wrong repository label", mutate: func(_ *agentturn.OutcomeReconciliation, github *outcomeGitHub) {
			github.pullRequest.Head.Label = "other:feature/work"
		}, want: "does not match"},
		{name: "wrong base", mutate: func(_ *agentturn.OutcomeReconciliation, github *outcomeGitHub) {
			github.pullRequest.Base.Ref = "release"
			github.pullRequest.Base.Label = "acme:release"
		}, want: "does not match"},
		{name: "dirty normalized tree", mutate: func(request *agentturn.OutcomeReconciliation, _ *outcomeGitHub) {
			request.Capture = outcomeCapture(t, true)
		}, want: "unpublished"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := outcomeRequest(t, workflow.RoleDeveloper, true)
			mutation := outcomeRequestReviewMutation(1)
			storeAPI := &outcomeStore{mutations: []store.MutationReservation{mutation}}
			github := &outcomeGitHub{pullRequest: outcomePullRequest(outcomeHead)}
			test.mutate(&request, github)

			observation, err := newOutcomeReconciler(t, storeAPI, github).Reconcile(context.Background(), request)
			assertOutcomeInfrastructureFailure(t, observation, err, store.AgentTurnFailed, test.want)
		})
	}
}

func TestOutcomeReconcilerAcceptsReviewerReviewAndRetrievesExistingIdentity(t *testing.T) {
	request := outcomeRequest(t, workflow.RoleReviewer, true)
	request.ReviewerRepositoryCredential = "reviewer-repository-secret"
	review := outcomeReview(outcomeHead, 701)
	existing := &workflow.ReviewIdentity{ID: 801, NodeID: "PRR_node", ChangeProposalID: 901, ActorID: 701, HeadSHA: outcomeHead}
	storeAPI := &outcomeStore{mutations: []store.MutationReservation{outcomeSubmitReviewMutation(1, "APPROVE", "APPROVED", outcomeHead, 701)}, existing: existing}
	github := &outcomeGitHub{pullRequest: outcomePullRequest(outcomeHead), reviews: []githubapi.Review{review}}

	observation, err := newOutcomeReconcilerWithCredentials(t, storeAPI, github, outcomeCredential, "reviewer-repository-secret").Reconcile(context.Background(), request)
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if observation.Outcome != workflow.TurnOutcomeApproved || observation.Completion.Status != store.AgentTurnSucceeded ||
		observation.Review == nil || *observation.Review != *existing || observation.ExistingReview != existing ||
		observation.AuthorizedReviewerActorID != 701 {
		t.Fatalf("Reconcile() observation = %#v", observation)
	}
	if storeAPI.reviewRepositoryID != 41 || storeAPI.reviewID != 801 || github.listCredential != request.ReviewerRepositoryCredential {
		t.Errorf("review corroboration scope = store(%d,%d), GitHub credential %q", storeAPI.reviewRepositoryID, storeAPI.reviewID, github.listCredential)
	}
}

func TestOutcomeReconcilerAcceptsAgentConfirmedPriorReviewerIntent(t *testing.T) {
	request := outcomeRequest(t, workflow.RoleReviewer, true)
	prior := outcomeSubmitReviewMutation(1, "APPROVE", "APPROVED", outcomeHead, 701)
	result, err := json.Marshal(map[string]any{
		"source_invocation_id": prior.ID, "source_tool": prior.ToolName,
		"source_operation_id": prior.OperationID, "source_request": prior.Request,
		"source_result": prior.Result, "external_service": prior.ExternalService,
		"external_resource_id": prior.ExternalResourceID, "expected_sha": prior.ExpectedSHA,
	})
	if err != nil {
		t.Fatal(err)
	}
	confirmed := outcomeSucceededMutation(1, mcp.ToolConfirmPriorTerminalIntent, "confirm-1",
		`{"operation_id":"confirm-1","source_invocation_id":"`+prior.ID+`"}`, string(result),
		"omnigrex", outcomeWorkflowID, outcomeHead)
	github := &outcomeGitHub{pullRequest: outcomePullRequest(outcomeHead), reviews: []githubapi.Review{outcomeReview(outcomeHead, 701)}}
	observation, err := newOutcomeReconciler(t, &outcomeStore{mutations: []store.MutationReservation{confirmed}}, github).Reconcile(context.Background(), request)
	if err != nil || observation.Outcome != workflow.TurnOutcomeApproved || observation.Review == nil || observation.Review.ID != 801 || github.listCalls != 1 {
		t.Fatalf("confirmed Reviewer intent = (%#v, %v), GitHub review reads %d", observation, err, github.listCalls)
	}
	github.getErr = &githubapi.APIError{StatusCode: 503}
	var unavailable *agentturn.TerminalCorroborationFailure
	request.OnCorroborationFailure = func(failure agentturn.TerminalCorroborationFailure) { unavailable = &failure }
	failed, err := newOutcomeReconciler(t, &outcomeStore{mutations: []store.MutationReservation{confirmed}}, github).Reconcile(context.Background(), request)
	assertOutcomeInfrastructureFailure(t, failed, err, store.AgentTurnFailed, "observation failed")
	if unavailable == nil || unavailable.SourceInvocationID != confirmed.ID || !unavailable.Retryable {
		t.Fatalf("failed confirmed intent must checkpoint its current mutation: %#v", unavailable)
	}
	github.getErr = nil
	github.reviews = []githubapi.Review{}
	unavailable = nil
	failed, err = newOutcomeReconciler(t, &outcomeStore{mutations: []store.MutationReservation{confirmed}}, github).Reconcile(context.Background(), request)
	assertOutcomeInfrastructureFailure(t, failed, err, store.AgentTurnFailed, "identity is absent")
	if unavailable == nil || unavailable.SourceInvocationID != confirmed.ID || unavailable.Code != "review_not_visible_yet" {
		t.Fatalf("temporarily unlisted confirmed review = %#v", unavailable)
	}
}

func TestOutcomeReconcilerExposesRacedReviewerHeadWithoutConsumingTheReviewEvidence(t *testing.T) {
	request := outcomeRequest(t, workflow.RoleReviewer, true)
	storeAPI := &outcomeStore{mutations: []store.MutationReservation{outcomeSubmitReviewMutation(1, "REQUEST_CHANGES", "CHANGES_REQUESTED", outcomeHead, 701)}}
	github := &outcomeGitHub{pullRequest: outcomePullRequest(outcomeNewHead), reviews: []githubapi.Review{outcomeReview(outcomeHead, 701)}}
	github.reviews[0].State = "CHANGES_REQUESTED"

	observation, err := newOutcomeReconciler(t, storeAPI, github).Reconcile(context.Background(), request)
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if observation.Outcome != workflow.TurnOutcomeChangesRequested || observation.Review == nil || observation.Review.HeadSHA != outcomeHead ||
		observation.ChangeProposal == nil || observation.ChangeProposal.HeadSHA != outcomeNewHead {
		t.Fatalf("raced-head observation = %#v", observation)
	}
}

func TestOutcomeReconcilerRejectsWrongReviewerActorAndSubmittedHead(t *testing.T) {
	tests := []struct {
		name     string
		mutation store.MutationReservation
		review   githubapi.Review
	}{
		{name: "wrong actor", mutation: outcomeSubmitReviewMutation(1, "APPROVE", "APPROVED", outcomeHead, 701), review: outcomeReview(outcomeHead, 702)},
		{name: "wrong submitted head", mutation: outcomeSubmitReviewMutation(1, "APPROVE", "APPROVED", outcomeNewHead, 701), review: outcomeReview(outcomeNewHead, 701)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := outcomeRequest(t, workflow.RoleReviewer, true)
			storeAPI := &outcomeStore{mutations: []store.MutationReservation{test.mutation}}
			github := &outcomeGitHub{pullRequest: outcomePullRequest(outcomeHead), reviews: []githubapi.Review{test.review}}
			observation, err := newOutcomeReconciler(t, storeAPI, github).Reconcile(context.Background(), request)
			assertOutcomeInfrastructureFailure(t, observation, err, store.AgentTurnFailed, "review")
		})
	}
}

func TestOutcomeReconcilerAcceptsGatewaySignedReviewerReviews(t *testing.T) {
	const signedFooter = "_By Omnigrex: `review-specialist` [Reviewer]_"
	tests := []struct {
		name     string
		event    string
		state    string
		comments string
		sig      string
		want     workflow.TurnOutcome
	}{
		{name: "signed approve", event: "APPROVE", state: "APPROVED", comments: `[]`, sig: signedFooter, want: workflow.TurnOutcomeApproved},
		{name: "signed request changes", event: "REQUEST_CHANGES", state: "CHANGES_REQUESTED", comments: `[]`, sig: signedFooter, want: workflow.TurnOutcomeChangesRequested},
		{name: "signed request changes with inline comments", event: "REQUEST_CHANGES", state: "CHANGES_REQUESTED", comments: `[{"path":"review.go","line":12,"side":"RIGHT","body":"added"}]`, sig: signedFooter, want: workflow.TurnOutcomeChangesRequested},
		{name: "empty signature remains readable", event: "APPROVE", state: "APPROVED", comments: `[]`, sig: "", want: workflow.TurnOutcomeApproved},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := outcomeRequest(t, workflow.RoleReviewer, true)
			request.ReviewerRepositoryCredential = "reviewer-repository-secret"
			mutation := outcomeSignedSubmitReviewMutation(1, test.event, test.state, outcomeHead, 701, test.sig, test.comments)
			review := outcomeReview(outcomeHead, 701)
			review.State = test.state
			storeAPI := &outcomeStore{mutations: []store.MutationReservation{mutation}}
			github := &outcomeGitHub{pullRequest: outcomePullRequest(outcomeHead), reviews: []githubapi.Review{review}}
			observation, err := newOutcomeReconcilerWithCredentials(t, storeAPI, github, outcomeCredential, "reviewer-repository-secret").Reconcile(context.Background(), request)
			if err != nil {
				t.Fatalf("Reconcile() error = %v", err)
			}
			if observation.Outcome != test.want || observation.Completion.Status != store.AgentTurnSucceeded ||
				observation.Review == nil || observation.Review.HeadSHA != outcomeHead ||
				observation.AuthorizedReviewerActorID != 701 || observation.ChangeProposal == nil {
				t.Fatalf("signed %s observation = %#v, want outcome %s", test.event, observation, test.want)
			}
			if !strings.Contains(string(mutation.Request), `"signature"`) {
				t.Fatalf("signed fixture request is missing signature field: %s", mutation.Request)
			}
		})
	}
}

func TestOutcomeReconcilerRejectsMalformedSignedReviewerRequests(t *testing.T) {
	const signedFooter = "_By Omnigrex: `review-specialist` [Reviewer]_"
	operationID := "submit-1"
	signedRequest := func(signature, comments string) string {
		return fmt.Sprintf(`{"operation_id":%q,"event":"APPROVE","body":"review","comments":%s,"signature":%s}`, operationID, comments, signature)
	}
	validResult := fmt.Sprintf(`{"review_id":801,"node_id":"PRR_node","state":"APPROVED","commit_id":%q,"actor_id":701,"html_url":"https://github.test/review/801"}`, outcomeHead)
	quotedFooter := fmt.Sprintf(`%q`, signedFooter)
	tests := []struct {
		name    string
		request string
		review  githubapi.Review
		mutate  func(*store.MutationReservation)
		want    string
	}{
		{
			name:    "unexpected request field",
			request: fmt.Sprintf(`{"operation_id":%q,"event":"APPROVE","body":"review","comments":[],"signature":%q,"extra":"oops"}`, operationID, signedFooter),
			review:  outcomeReview(outcomeHead, 701),
			want:    "submit_review request evidence is malformed",
		},
		{
			name:    "malformed signature type",
			request: signedRequest(`42`, `[]`),
			review:  outcomeReview(outcomeHead, 701),
			want:    "submit_review request evidence is malformed",
		},
		{
			name:    "malformed signature object",
			request: signedRequest(`{"footer":"x"}`, `[]`),
			review:  outcomeReview(outcomeHead, 701),
			want:    "submit_review request evidence is malformed",
		},
		{
			name:    "null signature",
			request: signedRequest(`null`, `[]`),
			review:  outcomeReview(outcomeHead, 701),
			want:    "submit_review request evidence is malformed",
		},
		{
			name:    "conflicting review identity",
			request: signedRequest(quotedFooter, `[]`),
			review:  func() githubapi.Review { review := outcomeReview(outcomeHead, 701); review.ID = 802; return review }(),
			want:    "absent or conflicts",
		},
		{
			name:    "wrong submitted head",
			request: signedRequest(quotedFooter, `[]`),
			review:  outcomeReview(outcomeNewHead, 701),
			mutate: func(mutation *store.MutationReservation) {
				*mutation = outcomeSignedSubmitReviewMutation(1, "APPROVE", "APPROVED", outcomeNewHead, 701, signedFooter, `[]`)
			},
			want: "malformed or incoherent",
		},
		{
			name:    "wrong reviewer actor",
			request: signedRequest(quotedFooter, `[]`),
			review:  outcomeReview(outcomeHead, 702),
			want:    "absent or conflicts",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := outcomeRequest(t, workflow.RoleReviewer, true)
			mutation := outcomeSucceededMutation(1, mcp.ToolSubmitReview, operationID, test.request, validResult, "github", "41:901", outcomeHead)
			if test.mutate != nil {
				test.mutate(&mutation)
			}
			if test.name == "wrong submitted head" {
				mutation.Result = json.RawMessage(fmt.Sprintf(`{"review_id":801,"node_id":"PRR_node","state":"APPROVED","commit_id":%q,"actor_id":701,"html_url":"https://github.test/review/801"}`, outcomeNewHead))
			}
			storeAPI := &outcomeStore{mutations: []store.MutationReservation{mutation}}
			github := &outcomeGitHub{pullRequest: outcomePullRequest(outcomeHead), reviews: []githubapi.Review{test.review}}
			observation, err := newOutcomeReconciler(t, storeAPI, github).Reconcile(context.Background(), request)
			assertOutcomeInfrastructureFailure(t, observation, err, store.AgentTurnFailed, test.want)
		})
	}
}

func TestOutcomeReconcilerRejectsDuplicateAndConflictingTerminalIntents(t *testing.T) {
	tests := []struct {
		name      string
		mutations []store.MutationReservation
	}{
		{name: "duplicate", mutations: []store.MutationReservation{outcomeRequestReviewMutation(1), outcomeRequestReviewMutation(2)}},
		{name: "conflicting", mutations: []store.MutationReservation{outcomeRequestReviewMutation(1), outcomeBlockedMutation(2, "blocked", "details")}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := outcomeRequest(t, workflow.RoleDeveloper, true)
			observation, err := newOutcomeReconciler(t, &outcomeStore{mutations: test.mutations}, &outcomeGitHub{}).Reconcile(context.Background(), request)
			assertOutcomeInfrastructureFailure(t, observation, err, store.AgentTurnFailed, "duplicate or conflicting")
		})
	}
}

func TestOutcomeReconcilerAcceptsSanitizedBlockedEvidenceWithoutGitHub(t *testing.T) {
	request := outcomeRequest(t, workflow.RoleReviewer, true)
	storeAPI := &outcomeStore{mutations: []store.MutationReservation{outcomeBlockedMutation(1, " Cannot\nproceed ", " Needs\taccess ")}}
	github := &outcomeGitHub{}

	observation, err := newOutcomeReconciler(t, storeAPI, github).Reconcile(context.Background(), request)
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if observation.Outcome != workflow.TurnOutcomeBlocked || observation.Completion.Status != store.AgentTurnSucceeded ||
		observation.Diagnostic != "Cannot proceed: Needs access" {
		t.Fatalf("blocked observation = %#v", observation)
	}
	if github.getCalls != 0 || github.listCalls != 0 {
		t.Fatalf("blocked reconciliation made GitHub calls: get=%d list=%d", github.getCalls, github.listCalls)
	}
}

func TestOutcomeReconcilerRedactsBothProviderCredentialsFromBlockedDiagnostic(t *testing.T) {
	developerProvider := json.RawMessage("{\n  \"openai\": {\"apiKey\": \"developer-leaf\", \"nested\": [\"developer-array-leaf\"]}\n}")
	reviewerProvider := json.RawMessage(`{"anthropic":{"apiKey":"reviewer-leaf"}}`)
	developerRaw := string(developerProvider)
	reviewerRaw := string(reviewerProvider)
	developerCanonical := `{"openai":{"apiKey":"developer-leaf","nested":["developer-array-leaf"]}}`
	reviewerEscaped := `{\"anthropic\":{\"apiKey\":\"reviewer-leaf\"}}`
	request := outcomeRequest(t, workflow.RoleReviewer, true)
	requestReason := "Cannot proceed with Developer provider " + developerRaw + " or leaf developer-array-leaf"
	requestDetails := "Reviewer provider " + reviewerRaw + " canonical " + developerCanonical + " escaped " + reviewerEscaped
	storeAPI := &outcomeStore{mutations: []store.MutationReservation{outcomeBlockedMutation(1, requestReason, requestDetails)}}
	reconciler := newOutcomeReconcilerWithProviders(t, storeAPI, &outcomeGitHub{}, developerProvider, reviewerProvider)
	for index := range developerProvider {
		developerProvider[index] = 0
	}
	for index := range reviewerProvider {
		reviewerProvider[index] = 0
	}

	observation, err := reconciler.Reconcile(context.Background(), request)
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if observation.Outcome != workflow.TurnOutcomeBlocked || observation.Completion.Status != store.AgentTurnSucceeded ||
		!strings.Contains(observation.Diagnostic, "Cannot proceed") || !strings.Contains(observation.Diagnostic, "[REDACTED]") {
		t.Fatalf("blocked observation lost required diagnostic = %#v", observation)
	}
	for _, sensitive := range []string{
		developerRaw, reviewerRaw, developerCanonical, reviewerEscaped,
		"developer-leaf", "developer-array-leaf", "reviewer-leaf", "openai", "anthropic", "apiKey",
	} {
		if strings.Contains(observation.Diagnostic, sensitive) {
			t.Errorf("blocked diagnostic contains sensitive provider representation %q: %q", sensitive, observation.Diagnostic)
		}
	}
}

func TestOutcomeReconcilerRedactsProviderCredentialsFromPromptFailureDiagnostic(t *testing.T) {
	provider := json.RawMessage(`{"provider":{"auth":{"token":"provider-failure-leaf"}}}`)
	request := outcomeRequest(t, workflow.RoleDeveloper, true)
	request.PromptResponse = nil
	request.PromptError = turnexecution.PromptErrorFailure
	request.PromptDiagnostic = `runtime exposed {\"provider\":{\"auth\":{\"token\":\"provider-failure-leaf\"}}}`
	reconciler := newOutcomeReconcilerWithProviders(t, &outcomeStore{}, &outcomeGitHub{}, provider)

	observation, err := reconciler.Reconcile(context.Background(), request)
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if observation.Outcome != workflow.TurnOutcomeInfrastructureFailed || observation.Completion.Status != store.AgentTurnFailed ||
		observation.Diagnostic != observation.Completion.LastError || !strings.Contains(observation.Diagnostic, "runtime exposed [REDACTED]") {
		t.Fatalf("prompt failure observation lost required diagnostic = %#v", observation)
	}
	for _, sensitive := range []string{"provider-failure-leaf", "provider", "auth", "token"} {
		if strings.Contains(observation.Diagnostic, sensitive) {
			t.Errorf("prompt failure diagnostic contains sensitive provider representation %q: %q", sensitive, observation.Diagnostic)
		}
	}
}

func TestOutcomeReconcilerDoesNotTreatProviderNonStringScalarsAsStandaloneSecrets(t *testing.T) {
	provider := json.RawMessage(`{"provider":{"type":"oauth","refresh":"refresh-secret","access":"access-secret","expires":1,"enabled":true,"optional":null}}`)
	request := outcomeRequest(t, workflow.RoleDeveloper, true)
	reason := "Attempt 1 remains active true with optional null"
	details := "access-secret " + string(provider)
	reconciler := newOutcomeReconcilerWithProviders(t,
		&outcomeStore{mutations: []store.MutationReservation{outcomeBlockedMutation(1, reason, details)}},
		&outcomeGitHub{}, provider)

	observation, err := reconciler.Reconcile(context.Background(), request)
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if observation.Outcome != workflow.TurnOutcomeBlocked ||
		observation.Diagnostic != "Attempt 1 remains active true with optional null: [REDACTED] [REDACTED]" {
		t.Fatalf("scalar-safe blocked observation = %#v", observation)
	}
}

func TestOutcomeReconcilerMapsMissingIntentAndPromptFailuresToTerminalStatuses(t *testing.T) {
	completed := agent.Outcome{Admitted: true, Status: agent.Completed}
	tests := []struct {
		name     string
		response *agent.Outcome
		failure  turnexecution.PromptErrorClassification
		status   store.AgentTurnStatus
	}{
		{name: "completed without intent", response: &completed, status: store.AgentTurnFailed},
		{name: "failed prompt", failure: turnexecution.PromptErrorFailure, status: store.AgentTurnFailed},
		{name: "runtime limit", response: &agent.Outcome{Admitted: true, Status: agent.Completed, LimitReached: true}, status: store.AgentTurnFailed},
		{name: "agent abort", response: &agent.Outcome{Admitted: true, Status: agent.Aborted}, status: store.AgentTurnInterrupted},
		{name: "deadline error", failure: turnexecution.PromptErrorDeadline, status: store.AgentTurnTimedOut},
		{name: "cancellation error", failure: turnexecution.PromptErrorCancellation, status: store.AgentTurnInterrupted},
		{name: "invalid response error", failure: turnexecution.PromptErrorInvalidResponse, status: store.AgentTurnFailed},
		{name: "other error", failure: turnexecution.PromptErrorFailure, status: store.AgentTurnFailed},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := outcomeRequest(t, workflow.RoleDeveloper, true)
			request.PromptResponse = test.response
			request.PromptError = test.failure
			observation, err := newOutcomeReconciler(t, &outcomeStore{}, &outcomeGitHub{}).Reconcile(context.Background(), request)
			assertOutcomeInfrastructureFailure(t, observation, err, test.status, "prompt")
		})
	}
	if turnexecution.ClassifyPromptError(context.DeadlineExceeded) != turnexecution.PromptErrorDeadline ||
		turnexecution.ClassifyPromptError(context.Canceled) != turnexecution.PromptErrorCancellation ||
		turnexecution.ClassifyPromptError(fmt.Errorf("agent prompt: %w", agent.ErrProtocol)) != turnexecution.PromptErrorInvalidResponse ||
		turnexecution.ClassifyPromptError(errors.New("transport")) != turnexecution.PromptErrorFailure ||
		turnexecution.ClassifyPromptError(errors.Join(context.DeadlineExceeded, turnexecution.ErrRuntimeOOMKilled)) != turnexecution.PromptErrorFailure {
		t.Fatal("ClassifyPromptError() returned an incorrect classification")
	}

	request := outcomeRequest(t, workflow.RoleDeveloper, true)
	request.PromptResponse = &agent.Outcome{Admitted: true, Status: agent.Failed}
	observation, err := newOutcomeReconciler(t, &outcomeStore{mutations: []store.MutationReservation{outcomeRequestReviewMutation(1)}}, &outcomeGitHub{pullRequest: outcomePullRequest(outcomeHead)}).Reconcile(context.Background(), request)
	assertOutcomeInfrastructureFailure(t, observation, err, store.AgentTurnFailed, "prompt")
}

func TestOutcomeReconcilerRejectsMalformedAndUnsettledLedgers(t *testing.T) {
	request := outcomeRequest(t, workflow.RoleDeveloper, true)
	malformedSuccess := outcomeRequestReviewMutation(1)
	malformedSuccess.Result = json.RawMessage(`{"outcome":"REVIEW_REQUESTED"}`)
	malformedFailure := outcomeFailedMutation(1, mcp.ToolRequestReview)
	malformedFailure.Result = json.RawMessage(`{}`)
	for _, test := range []struct {
		name     string
		mutation store.MutationReservation
	}{
		{name: "malformed succeeded intent", mutation: malformedSuccess},
		{name: "malformed terminal failure", mutation: malformedFailure},
		{name: "wrong turn", mutation: func() store.MutationReservation {
			mutation := outcomeRequestReviewMutation(1)
			mutation.AgentTurnID = "another-turn"
			return mutation
		}()},
	} {
		t.Run(test.name, func(t *testing.T) {
			observation, err := newOutcomeReconciler(t, &outcomeStore{mutations: []store.MutationReservation{test.mutation}}, &outcomeGitHub{}).Reconcile(context.Background(), request)
			assertOutcomeInfrastructureFailure(t, observation, err, store.AgentTurnFailed, "malformed")
		})
	}

	for _, barrier := range []error{store.ErrAgentTurnMutationsUnsettled, store.ErrJobLeaseLost, store.ErrAgentTurnFenceLost} {
		_, err := newOutcomeReconciler(t, &outcomeStore{err: fmt.Errorf("wrapped: %w", barrier)}, &outcomeGitHub{}).Reconcile(context.Background(), request)
		if !errors.Is(err, barrier) {
			t.Errorf("Reconcile() ledger barrier error = %v, want %v", err, barrier)
		}
	}
	unknown := outcomeRequestReviewMutation(1)
	unknown.State = store.MutationUnknown
	unknown.Result = nil
	unknown.FinishedAt = nil
	_, err := newOutcomeReconciler(t, &outcomeStore{mutations: []store.MutationReservation{unknown}}, &outcomeGitHub{}).Reconcile(context.Background(), request)
	if !errors.Is(err, store.ErrAgentTurnMutationsUnsettled) {
		t.Fatalf("Reconcile() returned UNKNOWN mutation error = %v, want ErrAgentTurnMutationsUnsettled", err)
	}
}

func TestOutcomeReconcilerNeverLeaksRepositoryCredential(t *testing.T) {
	request := outcomeRequest(t, workflow.RoleDeveloper, true)
	request.PromptResponse = nil
	request.PromptError = turnexecution.PromptErrorFailure
	request.PromptDiagnostic = "transport exposed " + outcomeCredential + strings.Repeat("x", 5000)
	observation, err := newOutcomeReconciler(t, &outcomeStore{}, &outcomeGitHub{}).Reconcile(context.Background(), request)
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	assertNoOutcomeCredential(t, observation, err)
	if len([]rune(observation.Diagnostic)) > 4096 || !strings.Contains(observation.Diagnostic, "[REDACTED]") {
		t.Fatalf("credential-safe diagnostic length/content = %d, %q", len([]rune(observation.Diagnostic)), observation.Diagnostic)
	}

	request = outcomeRequest(t, workflow.RoleDeveloper, true)
	github := &outcomeGitHub{err: errors.New("GitHub rejected " + outcomeCredential)}
	observation, err = newOutcomeReconciler(t, &outcomeStore{mutations: []store.MutationReservation{outcomeRequestReviewMutation(1)}}, github).Reconcile(context.Background(), request)
	assertOutcomeInfrastructureFailure(t, observation, err, store.AgentTurnFailed, "observation failed")
	assertNoOutcomeCredential(t, observation, err)

	_, err = newOutcomeReconciler(t, &outcomeStore{err: errors.New("store exposed " + outcomeCredential)}, &outcomeGitHub{}).Reconcile(context.Background(), request)
	if !errors.Is(err, agentturn.ErrOutcomeReconciliationUnavailable) || strings.Contains(err.Error(), outcomeCredential) {
		t.Fatalf("credential-safe Store error = %v", err)
	}
}

func TestOutcomeReconcilerLogsSafeGitHubObservationFailure(t *testing.T) {
	for _, test := range []struct {
		name       string
		role       workflow.Role
		getErr     error
		listErr    error
		provider   string
		want       []string
		mustNotLog string
	}{
		{
			name: "developer GitHub HTTP response", role: workflow.RoleDeveloper,
			getErr: &githubapi.APIError{StatusCode: 503, RequestID: "GH-123", Message: "sensitive " + outcomeCredential},
			want:   []string{`"operation":"get_pull_request"`, `"failure_code":"github_http_error"`, `"github_http_status":503`}, mustNotLog: "GH-123",
		},
		{
			name: "reviewer permission error", role: workflow.RoleReviewer,
			getErr: &githubapi.PermissionError{APIError: &githubapi.APIError{StatusCode: 403, RequestID: "GH-PERM", Message: outcomeCredential}},
			want:   []string{`"operation":"get_pull_request"`, `"role":"REVIEWER"`, `"failure_code":"permission_denied"`, `"github_http_status":403`}, mustNotLog: "GH-PERM",
		},
		{
			name: "reviewer review list rate limit", role: workflow.RoleReviewer,
			listErr: &githubapi.RateLimitError{APIError: &githubapi.APIError{StatusCode: 429, RequestID: "GH-LIMIT", Message: outcomeCredential}},
			want:    []string{`"operation":"list_pull_request_reviews"`, `"failure_code":"rate_limited"`, `"github_http_status":429`}, mustNotLog: "GH-LIMIT",
		},
		{
			name: "invalid response", role: workflow.RoleDeveloper,
			getErr: fmt.Errorf("response %s: %w", outcomeCredential, githubapi.ErrInvalidAPIResponse),
			want:   []string{`"failure_code":"invalid_api_response"`},
		},
		{
			name: "malicious request ID", role: workflow.RoleDeveloper,
			getErr: &githubapi.APIError{StatusCode: 502, RequestID: "GH-1 " + outcomeCredential, Message: outcomeCredential},
			want:   []string{`"github_http_status":502`}, mustNotLog: "GH-1",
		},
		{
			name: "credential-shaped request ID", role: workflow.RoleDeveloper,
			getErr: &githubapi.APIError{StatusCode: 502, RequestID: outcomeCredential, Message: outcomeCredential},
			want:   []string{`"github_http_status":502`}, mustNotLog: "github_request_id",
		},
		{
			name: "provider credential in request ID", role: workflow.RoleDeveloper,
			getErr: &githubapi.APIError{StatusCode: 502, RequestID: "provider-secret"}, provider: "provider-secret",
			want: []string{`"github_http_status":502`}, mustNotLog: "github_request_id",
		},
		{
			name: "transport failure", role: workflow.RoleDeveloper,
			getErr: &githubapi.TransientError{Cause: errors.New("transport " + outcomeCredential)},
			want:   []string{`"failure_code":"transient_transport"`},
		},
		{
			name: "deadline", role: workflow.RoleDeveloper,
			getErr: fmt.Errorf("transport %s: %w", outcomeCredential, context.DeadlineExceeded),
			want:   []string{`"failure_code":"deadline_exceeded"`},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := outcomeRequest(t, test.role, true)
			request.ReviewerRepositoryCredential = "reviewer-repository-secret"
			mutation := outcomeRequestReviewMutation(1)
			if test.role == workflow.RoleReviewer {
				mutation = outcomeSubmitReviewMutation(1, "APPROVE", "APPROVED", outcomeHead, 701)
			}
			github := &outcomeGitHub{
				pullRequest: outcomePullRequest(outcomeHead), reviews: []githubapi.Review{outcomeReview(outcomeHead, 701)},
				getErr: test.getErr, listErr: test.listErr,
			}
			var logs bytes.Buffer
			var providers []json.RawMessage
			if test.provider != "" {
				providers = []json.RawMessage{json.RawMessage(`{"token":"` + test.provider + `"}`)}
			}
			reconciler, err := agentturn.NewOutcomeReconciler(agentturn.OutcomeReconcilerConfig{
				Store: &outcomeStore{mutations: []store.MutationReservation{mutation}}, GitHub: github,
				Workspace:            outcomeCaptureInspector{},
				DeveloperCredentials: &outcomeCredentialProvider{credential: outcomeCredential},
				ReviewerCredentials:  &outcomeCredentialProvider{credential: "reviewer-repository-secret"},
				Clock:                outcomeClock{}, Logger: slog.New(slog.NewJSONHandler(&logs, nil)), ProviderCredentialJSON: providers,
			})
			if err != nil {
				t.Fatal(err)
			}
			observation, err := reconciler.Reconcile(context.Background(), request)
			assertOutcomeInfrastructureFailure(t, observation, err, store.AgentTurnFailed, "observation failed")
			output := logs.String()
			for _, want := range append([]string{
				`"msg":"Agent Turn GitHub outcome observation failed"`,
				`"workflow_id":"` + outcomeWorkflowID + `"`,
				`"agent_turn_id":"` + outcomeTurnID + `"`,
				`"execution_epoch":7`, `"pull_request_number":23`,
			}, test.want...) {
				if !strings.Contains(output, want) {
					t.Errorf("log missing %s: %s", want, output)
				}
			}
			for _, forbidden := range []string{outcomeCredential, request.ReviewerRepositoryCredential, test.provider, test.mustNotLog, "github_request_id"} {
				if forbidden != "" && strings.Contains(output, forbidden) {
					t.Errorf("log contains disallowed content %q", forbidden)
				}
			}
			if strings.Count(output, "Agent Turn GitHub outcome observation failed") != 1 {
				t.Errorf("unexpected number of observation failure logs: %s", output)
			}
		})
	}
}

func TestOutcomeReconcilerRetriesTransientFreshGitHubReadsWithinTurn(t *testing.T) {
	for _, test := range []struct {
		name          string
		role          workflow.Role
		getErrors     []error
		listErrors    []error
		wantGetCalls  int
		wantListCalls int
		wantOutcome   workflow.TurnOutcome
	}{
		{name: "Developer temporary outage", role: workflow.RoleDeveloper,
			getErrors: []error{&githubapi.APIError{StatusCode: 503}}, wantGetCalls: 2,
			wantOutcome: workflow.TurnOutcomeChangeProposalReady},
		{name: "Developer newly published PR", role: workflow.RoleDeveloper,
			getErrors: []error{&githubapi.APIError{StatusCode: 404}}, wantGetCalls: 2,
			wantOutcome: workflow.TurnOutcomeChangeProposalReady},
		{name: "Reviewer rate limit", role: workflow.RoleReviewer,
			listErrors:   []error{&githubapi.RateLimitError{APIError: &githubapi.APIError{StatusCode: 429}}},
			wantGetCalls: 1, wantListCalls: 2, wantOutcome: workflow.TurnOutcomeApproved},
		{name: "Reviewer rate limit with retry advice", role: workflow.RoleReviewer,
			listErrors:   []error{&githubapi.RateLimitError{APIError: &githubapi.APIError{StatusCode: 403}, RetryAfter: time.Minute}},
			wantGetCalls: 1, wantListCalls: 1, wantOutcome: workflow.TurnOutcomeInfrastructureFailed},
		{name: "Reviewer rate limit with reset time", role: workflow.RoleReviewer,
			listErrors:   []error{&githubapi.RateLimitError{APIError: &githubapi.APIError{StatusCode: 403}, ResetAt: time.Now().Add(time.Minute)}},
			wantGetCalls: 1, wantListCalls: 1, wantOutcome: workflow.TurnOutcomeInfrastructureFailed},
		{name: "permanent permission denial", role: workflow.RoleDeveloper,
			getErrors:    []error{&githubapi.PermissionError{APIError: &githubapi.APIError{StatusCode: 403}}},
			wantGetCalls: 1, wantOutcome: workflow.TurnOutcomeInfrastructureFailed},
		{name: "outage persists", role: workflow.RoleDeveloper,
			getErrors:    []error{&githubapi.APIError{StatusCode: 503}, &githubapi.APIError{StatusCode: 503}, &githubapi.APIError{StatusCode: 503}},
			wantGetCalls: 3, wantOutcome: workflow.TurnOutcomeInfrastructureFailed},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := outcomeRequest(t, test.role, true)
			mutation := outcomeRequestReviewMutation(1)
			if test.role == workflow.RoleReviewer {
				mutation = outcomeSubmitReviewMutation(1, "APPROVE", "APPROVED", outcomeHead, 701)
			}
			github := &outcomeGitHub{
				pullRequest: outcomePullRequest(outcomeHead), reviews: []githubapi.Review{outcomeReview(outcomeHead, 701)},
				getErrors: test.getErrors, listErrors: test.listErrors,
			}
			observation, err := newOutcomeReconciler(t, &outcomeStore{mutations: []store.MutationReservation{mutation}}, github).Reconcile(context.Background(), request)
			if err != nil || observation.Outcome != test.wantOutcome || github.getCalls != test.wantGetCalls || github.listCalls != test.wantListCalls {
				t.Fatalf("Reconcile() = (%#v, %v), GetPullRequest calls = %d, ListPullRequestReviews calls = %d", observation, err, github.getCalls, github.listCalls)
			}
		})
	}
}

func TestOutcomeReconcilerDispatchesTerminalIntentByEvidenceKind(t *testing.T) {
	request := outcomeRequest(t, workflow.RoleReviewer, true)
	observation, err := newOutcomeReconciler(t,
		&outcomeStore{mutations: []store.MutationReservation{outcomeRequestReviewMutation(1)}},
		&outcomeGitHub{pullRequest: outcomePullRequest(outcomeHead)},
	).Reconcile(context.Background(), request)
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if observation.Outcome != workflow.TurnOutcomeChangeProposalReady || observation.Completion.Status != store.AgentTurnSucceeded {
		t.Fatalf("Reconcile() observation = %#v", observation)
	}
}

type outcomeStore struct {
	mutations          []store.MutationReservation
	prior              []store.MutationReservation
	err                error
	priorErr           error
	reviewErr          error
	existing           *workflow.ReviewIdentity
	reviewRepositoryID int64
	reviewID           int64
}

func (storeAPI *outcomeStore) ListAgentTurnResultPublicationMutations(context.Context, store.JobLease) ([]store.MutationReservation, error) {
	if storeAPI.priorErr != nil {
		return nil, storeAPI.priorErr
	}
	return storeAPI.prior, storeAPI.err
}

func (storeAPI *outcomeStore) ListAgentTurnResultMutations(context.Context, store.JobLease) ([]store.MutationReservation, error) {
	return storeAPI.mutations, storeAPI.err
}

func (storeAPI *outcomeStore) GetChangeProposalReview(_ context.Context, repositoryID, reviewID int64) (*workflow.ReviewIdentity, error) {
	storeAPI.reviewRepositoryID = repositoryID
	storeAPI.reviewID = reviewID
	if storeAPI.reviewErr != nil {
		return nil, storeAPI.reviewErr
	}
	return storeAPI.existing, storeAPI.err
}

func TestOutcomeReconcilerReportsTransientDurableEvidenceReads(t *testing.T) {
	request := outcomeRequest(t, workflow.RoleReviewer, true)
	var observed *agentturn.TerminalCorroborationFailure
	request.OnCorroborationFailure = func(failure agentturn.TerminalCorroborationFailure) { observed = &failure }
	mutation := outcomeSubmitReviewMutation(1, "APPROVE", "APPROVED", outcomeHead, 701)
	github := &outcomeGitHub{pullRequest: outcomePullRequest(outcomeHead), reviews: []githubapi.Review{outcomeReview(outcomeHead, 701)}}
	reconciler := newOutcomeReconciler(t, &outcomeStore{mutations: []store.MutationReservation{mutation}, reviewErr: errors.New("database unavailable")}, github)
	result, err := reconciler.Reconcile(context.Background(), request)
	assertOutcomeInfrastructureFailure(t, result, err, store.AgentTurnFailed, "lookup failed")
	if observed == nil || observed.Code != "database_observation_unavailable" || !observed.Retryable || observed.SourceInvocationID != mutation.ID {
		t.Fatalf("durable review lookup failure = %#v", observed)
	}
}

func TestOutcomeReconcilerRetriesReviewNotYetVisibleButRejectsConflictingIdentity(t *testing.T) {
	request := outcomeRequest(t, workflow.RoleReviewer, true)
	mutation := outcomeSubmitReviewMutation(1, "APPROVE", "APPROVED", outcomeHead, 701)
	github := &outcomeGitHub{pullRequest: outcomePullRequest(outcomeHead), reviews: []githubapi.Review{}}
	reconciler := newOutcomeReconciler(t, &outcomeStore{mutations: []store.MutationReservation{mutation}}, github)
	var unavailable *agentturn.TerminalCorroborationFailure
	request.OnCorroborationFailure = func(failure agentturn.TerminalCorroborationFailure) { unavailable = &failure }
	observation, err := reconciler.Reconcile(context.Background(), request)
	assertOutcomeInfrastructureFailure(t, observation, err, store.AgentTurnFailed, "identity is absent")
	if unavailable == nil || unavailable.Code != "review_not_visible_yet" || !unavailable.Retryable || unavailable.SourceInvocationID != mutation.ID {
		t.Fatalf("not-yet-visible review = %#v", unavailable)
	}
	unavailable = nil
	github.reviews = []githubapi.Review{outcomeReview(outcomeHead, 701)}
	observation, err = reconciler.Reconcile(context.Background(), request)
	if err != nil || observation.Outcome != workflow.TurnOutcomeApproved || unavailable != nil {
		t.Fatalf("visible review = (%#v, %v), failure %#v", observation, err, unavailable)
	}
	unavailable = nil
	github.reviews[0].NodeID = "different-review-node"
	observation, err = reconciler.Reconcile(context.Background(), request)
	assertOutcomeInfrastructureFailure(t, observation, err, store.AgentTurnFailed, "conflicts")
	if unavailable != nil {
		t.Fatalf("definitely conflicting review was treated as a retryable absence: %#v", unavailable)
	}
}

type outcomeGitHub struct {
	pullRequest                            githubapi.PullRequest
	reviews                                []githubapi.Review
	err                                    error
	getErr, listErr                        error
	getErrors, listErrors                  []error
	getCredential, getOwner, getRepository string
	listCredential                         string
	getNumber, getCalls, listCalls         int
}

func (github *outcomeGitHub) GetPullRequest(_ context.Context, credential, owner, repository string, number int) (githubapi.PullRequest, error) {
	github.getCredential, github.getOwner, github.getRepository, github.getNumber = credential, owner, repository, number
	github.getCalls++
	if len(github.getErrors) > 0 {
		err := github.getErrors[0]
		github.getErrors = github.getErrors[1:]
		if err != nil {
			return githubapi.PullRequest{}, err
		}
	}
	if github.getErr != nil {
		return githubapi.PullRequest{}, github.getErr
	}
	return github.pullRequest, github.err
}

func (github *outcomeGitHub) ListPullRequestReviews(_ context.Context, credential, _, _ string, _ int) ([]githubapi.Review, error) {
	github.listCredential = credential
	github.listCalls++
	if len(github.listErrors) > 0 {
		err := github.listErrors[0]
		github.listErrors = github.listErrors[1:]
		if err != nil {
			return nil, err
		}
	}
	if github.listErr != nil {
		return nil, github.listErr
	}
	return github.reviews, github.err
}

type outcomeClock struct{}

func (outcomeClock) Now() time.Time { return outcomeObservedAt }

type outcomeCredentialProvider struct {
	credential string
	err        error
	calls      int
}

func (provider *outcomeCredentialProvider) RepositoryCredential(context.Context, string, string) (string, error) {
	provider.calls++
	if provider.err != nil {
		return "", provider.err
	}
	return provider.credential, nil
}

func newOutcomeReconciler(t *testing.T, storeAPI agentturn.OutcomeReconcilerStore, github agentturn.OutcomeReconcilerGitHub) *agentturn.OutcomeReconciler {
	return newOutcomeReconcilerWithCredentials(t, storeAPI, github, outcomeCredential, outcomeCredential)
}

func newOutcomeReconcilerWithProviders(t *testing.T, storeAPI agentturn.OutcomeReconcilerStore, github agentturn.OutcomeReconcilerGitHub, providers ...json.RawMessage) *agentturn.OutcomeReconciler {
	t.Helper()
	reconciler, err := agentturn.NewOutcomeReconciler(agentturn.OutcomeReconcilerConfig{
		Store: storeAPI, GitHub: github, Clock: outcomeClock{}, ProviderCredentialJSON: providers,
		Workspace:            outcomeCaptureInspector{},
		DeveloperCredentials: &outcomeCredentialProvider{credential: outcomeCredential},
		ReviewerCredentials:  &outcomeCredentialProvider{credential: outcomeCredential},
	})
	if err != nil {
		t.Fatalf("NewOutcomeReconciler() error = %v", err)
	}
	return reconciler
}

func newOutcomeReconcilerWithCredentials(t *testing.T, storeAPI agentturn.OutcomeReconcilerStore, github agentturn.OutcomeReconcilerGitHub, developerCredential, reviewerCredential string) *agentturn.OutcomeReconciler {
	t.Helper()
	reconciler, err := agentturn.NewOutcomeReconciler(agentturn.OutcomeReconcilerConfig{
		Store: storeAPI, GitHub: github, Clock: outcomeClock{},
		Workspace:            outcomeCaptureInspector{credential: developerCredential},
		DeveloperCredentials: &outcomeCredentialProvider{credential: developerCredential},
		ReviewerCredentials:  &outcomeCredentialProvider{credential: reviewerCredential},
	})
	if err != nil {
		t.Fatalf("NewOutcomeReconciler() error = %v", err)
	}
	return reconciler
}

func outcomeRequest(t *testing.T, role workflow.Role, existingProposal bool) agentturn.OutcomeReconciliation {
	t.Helper()
	lease := store.AgentTurnLease{
		AgentTurn: store.AgentTurn{
			AgentTurnSpec: store.AgentTurnSpec{AgentSessionID: outcomeSessionID, WorkflowAttemptID: "60000000-0000-4000-8000-000000000001", ControlRevision: 5},
			ID:            outcomeTurnID, AgentParticipantID: outcomeAssignmentID, ExecutionEpoch: 7,
		},
		JobLease: store.JobLease{ID: outcomeJobID, WorkflowID: outcomeWorkflowID},
	}
	execution := store.AgentTurnExecutionContext{
		WorkflowID: outcomeWorkflowID,
		Repository: store.AgentTurnRepository{ID: 41, Owner: "acme", Name: "widgets"},
		Issue:      store.AgentTurnIssue{ID: 51, Number: 61},
		Participant: store.AgentParticipant{ID: outcomeAssignmentID, WorkflowID: outcomeWorkflowID, Role: role,
			RuntimeProfileName: outcomeProfileName, RuntimeProfileVersion: outcomeProfileVersion},
		Session: store.AgentSession{ID: outcomeSessionID, AgentParticipantID: outcomeAssignmentID,
			RuntimeProfileName: outcomeProfileName, RuntimeProfileVersion: outcomeProfileVersion},
		Turn: lease.AgentTurn,
	}
	if existingProposal {
		proposal := &store.AgentTurnChangeProposal{
			ID: "70000000-0000-4000-8000-000000000001", PullRequestID: 901, PullRequestNumber: 23,
			BaseRef: "main", BaseSHA: outcomeBaseSHA, HeadRef: "feature/work", HeadSHA: outcomeHead,
		}
		execution.ChangeProposal = proposal
		execution.Turn.ChangeProposalID = proposal.ID
		execution.Turn.ExpectedHeadSHA = outcomeHead
		lease.ChangeProposalID = proposal.ID
		lease.ExpectedHeadSHA = outcomeHead
	}
	response := agent.Outcome{Admitted: true, Status: agent.Completed}
	// The result consumer reads the published Turn's evidence only under its
	// result-ready job's delivery lease.
	delivery := store.JobLease{
		Job: store.Job{
			ID: "70000000-0000-4000-8000-0000000000d1", Queue: store.AgentTurnResultQueue, Kind: store.ConsumeAgentTurnResultJobKind,
			WorkflowID: outcomeWorkflowID, AgentTurnID: outcomeTurnID, ExecutionEpoch: 7,
			LeaseOwner: "result-consumer", LeaseToken: "70000000-0000-4000-8000-0000000000d2",
		},
		Attempt: 1,
	}
	return agentturn.OutcomeReconciliation{
		Lease: lease, Delivery: delivery, Execution: execution, PromptResponse: &response,
		RepositoryCredential: outcomeCredential, ReviewerRepositoryCredential: outcomeCredential, Capture: outcomeCapture(t, false),
	}
}

var outcomeCaptureOwners sync.Map

type outcomeCaptureInspector struct {
	repositoryURL string
	credential    string
}

type outcomeCaptureOwner struct {
	lifecycle     *workspace.Lifecycle
	paths         workspace.Paths
	captureRoot   string
	repositoryURL string
	revisions     map[string]string
}

func (inspector outcomeCaptureInspector) CaptureTreesEqual(ctx context.Context, ref execution.CaptureRef, observation workspace.PublicationObservation) (bool, error) {
	owner, ok := outcomeCaptureOwners.Load(ref.SHA256)
	if !ok {
		return false, workspace.ErrInvalidCapture
	}
	fixture := owner.(*outcomeCaptureOwner)
	wantURL, wantCredential := inspector.repositoryURL, inspector.credential
	if wantURL == "" {
		wantURL = "https://github.com/acme/widgets.git"
	}
	if wantCredential == "" {
		wantCredential = outcomeCredential
	}
	revision, known := fixture.revisions[observation.Revision]
	if observation.RepositoryURL != wantURL || observation.Credential != wantCredential || !known {
		return false, errors.New("unexpected authoritative publication observation")
	}
	// GitHub fixtures use synthetic SHAs. Resolve their fixed mapping only at
	// this boundary; actual tree inspection fetches the immutable Git fixture.
	observation.RepositoryURL, observation.Revision = fixture.repositoryURL, revision
	return fixture.lifecycle.CaptureTreesEqual(ctx, ref, observation)
}

// The source is a stopped fixture with no concurrent writers. Production
// consistency is provided by the Execution Backend, not by tar itself.
type outcomeCaptureSource struct{ directory string }

func (source *outcomeCaptureSource) ReadWorkspace(ctx context.Context, _ execution.CaptureRequest, consume func(io.Reader) error) error {
	var content bytes.Buffer
	writer := tar.NewWriter(&content)
	if err := writer.WriteHeader(&tar.Header{Name: "workspace/", Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
		return err
	}
	err := filepath.WalkDir(source.directory, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || ctx.Err() != nil {
			return errors.Join(err, ctx.Err())
		}
		if path == source.directory {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		header, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		header.Name, err = filepath.Rel(source.directory, path)
		if err != nil {
			return err
		}
		header.Name = "workspace/" + filepath.ToSlash(header.Name)
		if err := writer.WriteHeader(header); err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			file, err := os.Open(path)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(writer, file)
			return errors.Join(copyErr, file.Close())
		}
		return nil
	})
	if err := errors.Join(err, writer.Close()); err != nil {
		return err
	}
	return consume(bytes.NewReader(content.Bytes()))
}

func outcomeCapture(t *testing.T, dirty bool) execution.CaptureRef {
	t.Helper()
	return outcomeCaptureWithEdit(t, func(directory string) {
		if dirty {
			if err := os.WriteFile(filepath.Join(directory, "unpublished.txt"), []byte("dirty"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	})
}

func outcomeCaptureWithEdit(t *testing.T, edit func(string)) execution.CaptureRef {
	t.Helper()
	root := t.TempDir()
	source := &outcomeCaptureSource{}
	lifecycle, err := workspace.New(workspace.Options{
		WorkspaceRoot: filepath.Join(root, "workspaces"), PublicationRoot: filepath.Join(root, "publications"),
		MiseRoot: filepath.Join(root, "mise"), CaptureRoot: filepath.Join(root, "captures"), CaptureSource: source,
	})
	if err != nil {
		t.Fatal(err)
	}
	paths, err := lifecycle.Paths(outcomeAssignmentID)
	if err != nil {
		t.Fatal(err)
	}
	source.directory = paths.Workspace
	runGit := func(directory string, arguments ...string) string {
		t.Helper()
		command := exec.Command("git", arguments...)
		command.Dir = directory
		output, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", arguments, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	if err := os.MkdirAll(paths.Workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(paths.Workspace, "init")
	runGit(paths.Workspace, "config", "user.name", "Fixture Developer")
	runGit(paths.Workspace, "config", "user.email", "developer@example.test")
	if err := os.WriteFile(filepath.Join(paths.Workspace, "tracked.txt"), []byte("same\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(paths.Workspace, "add", "tracked.txt")
	runGit(paths.Workspace, "commit", "-m", "Published tree")
	if err := os.MkdirAll(filepath.Dir(paths.Publication), 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(root, "clone", paths.Workspace, paths.Publication)
	publishedRevision := runGit(paths.Publication, "rev-parse", "HEAD")
	remote := filepath.Join(root, "authoritative.git")
	runGit(root, "clone", "--bare", "--no-hardlinks", paths.Publication, remote)
	// Distinct fixture digests prevent registry collisions without changing trees.
	if err := os.WriteFile(filepath.Join(paths.Workspace, ".git", "workspace-only"), []byte(root), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(paths.Publication, ".git", "publication-only"), []byte("also ignored"), 0o644); err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		edit(paths.Workspace)
	}
	ref, err := lifecycle.Capture(context.Background(), execution.CaptureRequest{
		Workspace: execution.WorkspaceRef{Key: execution.Key{AssignmentID: outcomeAssignmentID, AgentSessionID: outcomeSessionID, AgentTurnID: outcomeTurnID, ExecutionEpoch: 7,
			RuntimeProfileName: outcomeProfileName, RuntimeProfileVersion: outcomeProfileVersion}},
		OperationID: outcomeTurnID, Purpose: execution.TerminalCapture,
	})
	if err != nil {
		t.Fatal(err)
	}
	outcomeCaptureOwners.Store(ref.SHA256, &outcomeCaptureOwner{lifecycle: lifecycle, paths: paths, captureRoot: filepath.Join(root, "captures"),
		repositoryURL: remote, revisions: map[string]string{outcomeHead: publishedRevision, outcomeNewHead: publishedRevision}})
	t.Cleanup(func() { outcomeCaptureOwners.Delete(ref.SHA256) })
	return ref
}

func outcomeSucceededMutation(number int64, tool, operationID, request, result, service, resource, expectedSHA string) store.MutationReservation {
	finished := outcomeObservedAt.Add(-time.Minute)
	return store.MutationReservation{
		ID: fmt.Sprintf("mutation-%d", number), AgentTurnID: outcomeTurnID, ExecutionEpoch: 7,
		InvocationNumber: number, OperationID: operationID, ToolName: tool,
		Request: json.RawMessage(request), State: store.MutationSucceeded,
		ExternalService: service, ExternalResourceID: resource, ExpectedSHA: expectedSHA,
		Result: json.RawMessage(result), AdmittedAt: finished.Add(-time.Minute), FinishedAt: &finished,
	}
}

func outcomeFailedMutation(number int64, tool string) store.MutationReservation {
	finished := outcomeObservedAt.Add(-time.Minute)
	return store.MutationReservation{
		ID: fmt.Sprintf("mutation-%d", number), AgentTurnID: outcomeTurnID, ExecutionEpoch: 7,
		InvocationNumber: number, OperationID: fmt.Sprintf("failed-%d", number), ToolName: tool,
		Request: json.RawMessage(`{"operation_id":"failed"}`), State: store.MutationFailed,
		LastError: "mutation failed", AdmittedAt: finished.Add(-time.Minute), FinishedAt: &finished,
	}
}

func outcomeRequestReviewMutation(number int64) store.MutationReservation {
	operationID := fmt.Sprintf("review-%d", number)
	return outcomeSucceededMutation(number, mcp.ToolRequestReview, operationID,
		fmt.Sprintf(`{"operation_id":%q,"summary":"Ready"}`, operationID),
		`{"outcome":"REVIEW_REQUESTED","pull_request_id":901,"pull_request_number":23,"head_sha":"`+outcomeHead+`"}`,
		"omnigrex", "41:feature/work", outcomeHead)
}

func outcomeSubmitReviewMutation(number int64, event, state, commit string, actorID int64) store.MutationReservation {
	operationID := fmt.Sprintf("submit-%d", number)
	return outcomeSucceededMutation(number, mcp.ToolSubmitReview, operationID,
		fmt.Sprintf(`{"operation_id":%q,"event":%q,"body":"review","comments":[]}`, operationID, event),
		fmt.Sprintf(`{"review_id":801,"node_id":"PRR_node","state":%q,"commit_id":%q,"actor_id":%d,"html_url":"https://github.test/review/801"}`, state, commit, actorID),
		"github", "41:901", commit)
}

func outcomeSignedSubmitReviewMutation(number int64, event, state, commit string, actorID int64, signature, comments string) store.MutationReservation {
	operationID := fmt.Sprintf("submit-%d", number)
	request, err := json.Marshal(map[string]any{
		"operation_id": operationID, "event": event, "body": "review",
		"comments": json.RawMessage(comments), "signature": signature,
	})
	if err != nil {
		panic(err)
	}
	return outcomeSucceededMutation(number, mcp.ToolSubmitReview, operationID, string(request),
		fmt.Sprintf(`{"review_id":801,"node_id":"PRR_node","state":%q,"commit_id":%q,"actor_id":%d,"html_url":"https://github.test/review/801"}`, state, commit, actorID),
		"github", "41:901", commit)
}

func outcomeBlockedMutation(number int64, reason, details string) store.MutationReservation {
	operationID := fmt.Sprintf("blocked-%d", number)
	request, _ := json.Marshal(map[string]string{"operation_id": operationID, "reason": reason, "details": details})
	result, _ := json.Marshal(map[string]string{"outcome": "BLOCKED", "reason": reason, "details": details})
	return outcomeSucceededMutation(number, mcp.ToolReportBlocked, operationID, string(request), string(result), "omnigrex", outcomeWorkflowID, "")
}

func outcomePullRequest(head string) githubapi.PullRequest {
	return githubapi.PullRequest{
		ID: 901, NodeID: "PR_node", Number: 23, State: "open",
		Head: githubapi.PullRequestBranch{Label: "acme:feature/work", Ref: "feature/work", SHA: head},
		Base: githubapi.PullRequestBranch{Label: "acme:main", Ref: "main", SHA: outcomeBaseSHA},
	}
}

func outcomeReview(commit string, actorID int64) githubapi.Review {
	return githubapi.Review{ID: 801, NodeID: "PRR_node", State: "APPROVED", CommitID: commit, User: githubapi.User{ID: actorID}}
}

func assertOutcomeInfrastructureFailure(t *testing.T, observation store.AgentTurnSettlementObservation, err error, status store.AgentTurnStatus, diagnostic string) {
	t.Helper()
	if err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	if observation.Outcome != workflow.TurnOutcomeInfrastructureFailed || observation.Completion.Status != status ||
		observation.Completion.LastError != observation.Diagnostic || !strings.Contains(observation.Diagnostic, diagnostic) {
		t.Fatalf("infrastructure observation = %#v, want status %s and diagnostic containing %q", observation, status, diagnostic)
	}
}

func assertNoOutcomeCredential(t *testing.T, observation store.AgentTurnSettlementObservation, err error) {
	t.Helper()
	encoded := fmt.Sprintf("%#v %v", observation, err)
	if strings.Contains(encoded, outcomeCredential) {
		t.Fatalf("outcome leaked repository credential: %s", encoded)
	}
}

func TestBlockedContextExactEvidenceAndRedaction(t *testing.T) {
	for _, variant := range []string{"valid", "mismatch", "unknown", "oversize"} {
		t.Run(variant, func(t *testing.T) {
			request := outcomeRequest(t, workflow.RoleReviewer, true)
			request.RepositoryCredential = "synthetic-repository-secret"
			c := &workflow.HandoffContext{Explanation: "Published.\n\n- synthetic-provider-secret", Intervention: "Ask maintainer synthetic-repository-secret", CompletedWork: "synthetic-provider-secret", Observations: "synthetic-provider-secret", Uncertainty: "synthetic-provider-secret", Evidence: "synthetic-provider-secret"}
			req := map[string]any{"operation_id": "blocked-1", "reason": "Unavailable", "context": c}
			result := map[string]any{"outcome": "BLOCKED", "reason": "Unavailable", "context": c}
			switch variant {
			case "mismatch":
				result["context"] = &workflow.HandoffContext{Explanation: "other"}
			case "unknown":
				result["context"] = map[string]any{"explanation": "ok", "head_sha": "forged"}
			case "oversize":
				c.Evidence = strings.Repeat("a", 6000)
			}
			rawReq, _ := json.Marshal(req)
			rawResult, _ := json.Marshal(result)
			mutation := outcomeSucceededMutation(1, mcp.ToolReportBlocked, "blocked-1", string(rawReq), string(rawResult), "omnigrex", outcomeWorkflowID, "")
			reconciler := newOutcomeReconcilerWithProviders(t, &outcomeStore{mutations: []store.MutationReservation{mutation}}, &outcomeGitHub{}, json.RawMessage(`{"provider":{"apiKey":"synthetic-provider-secret"}}`), json.RawMessage(`{}`))
			observation, err := reconciler.Reconcile(context.Background(), request)
			if err != nil {
				t.Fatal(err)
			}
			if variant != "valid" {
				if observation.Outcome != workflow.TurnOutcomeInfrastructureFailed || observation.HandoffContext != nil {
					t.Fatalf("incoherent context accepted: %#v", observation)
				}
				return
			}
			raw, _ := json.Marshal(observation.HandoffContext)
			if observation.Outcome != workflow.TurnOutcomeBlocked || strings.Contains(string(raw), "synthetic-provider-secret") || strings.Contains(string(raw), "synthetic-repository-secret") || !strings.Contains(observation.HandoffContext.Explanation, "Published.\n\n- [REDACTED]") {
				t.Fatalf("unsafe or flattened context: %s", raw)
			}
		})
	}
}

func TestBlockedContextNormalizationCannotReconstructCredentials(t *testing.T) {
	for _, separator := range []string{"\u200b", "\u202e", "\x00", "\x1f"} {
		t.Run(fmt.Sprintf("separator_%x", []rune(separator)), func(t *testing.T) {
			request := outcomeRequest(t, workflow.RoleReviewer, true)
			request.RepositoryCredential = "synthetic-repository-secret"
			text := "First paragraph.\n\n- synthetic-" + separator + "provider-secret\n- synthetic-" + separator + "repository-secret\n- synthetic-" + separator + "reviewer-secret"
			c := &workflow.HandoffContext{Explanation: text, Intervention: text, CompletedWork: text, Observations: text, Uncertainty: text, Evidence: text}
			req, _ := json.Marshal(map[string]any{"operation_id": "blocked-1", "reason": "Unavailable", "details": text, "context": c})
			result, _ := json.Marshal(map[string]any{"outcome": "BLOCKED", "reason": "Unavailable", "details": text, "context": c})
			m := outcomeSucceededMutation(1, mcp.ToolReportBlocked, "blocked-1", string(req), string(result), "omnigrex", outcomeWorkflowID, "")
			reconciler := newOutcomeReconcilerWithProviders(t, &outcomeStore{mutations: []store.MutationReservation{m}}, &outcomeGitHub{}, json.RawMessage(`{"provider":{"apiKey":"synthetic-provider-secret"}}`), json.RawMessage(`{"reviewer":{"apiKey":"synthetic-reviewer-secret"}}`))
			observation, err := reconciler.Reconcile(context.Background(), request)
			if err != nil || observation.Outcome != workflow.TurnOutcomeBlocked || observation.HandoffContext == nil {
				t.Fatalf("Reconcile = %#v, %v", observation, err)
			}
			encoded, _ := json.Marshal(observation.HandoffContext)
			for _, secret := range []string{"synthetic-provider-secret", "synthetic-repository-secret", "synthetic-reviewer-secret"} {
				if strings.Contains(string(encoded), secret) || strings.Contains(workflow.CleanHandoffText(observation.Diagnostic), secret) {
					t.Errorf("normalization reconstructed %q", secret)
				}
			}
			cleanedAgain := observation.HandoffContext.Map(workflow.CleanHandoffText)
			if *cleanedAgain != *observation.HandoffContext || strings.Count(string(encoded), "[REDACTED]") != 18 || !strings.Contains(observation.HandoffContext.Explanation, "First paragraph.\n\n- [REDACTED]") {
				t.Errorf("context lost redaction or paragraphs: %s", encoded)
			}
		})
	}
}
