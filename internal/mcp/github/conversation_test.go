package github_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

type recordedMessage struct {
	operation, text string
	pullRequest     int64
}

type recordedReview struct {
	operation   string
	review      githubapi.ReviewRequest
	pullRequest int64
}

// conversationPorts keep the messages of posted comments and the submitted
// reviews, or fail with err.
type conversationPorts struct {
	err      error
	messages []recordedMessage
	reviews  []recordedReview
}

func (*conversationPorts) Authority() execution.TurnAuthority { return execution.TurnAuthority{} }

func (ports *conversationPorts) RecordMessage(_ context.Context, operation, text string, pullRequest int64) error {
	ports.messages = append(ports.messages, recordedMessage{operation, text, pullRequest})
	return ports.err
}

func (ports *conversationPorts) RecordNativeReview(_ context.Context, operation string, review githubapi.ReviewRequest, pullRequest int64) error {
	ports.reviews = append(ports.reviews, recordedReview{operation, review, pullRequest})
	return ports.err
}

func (*conversationPorts) HasPriorSuccessfulReview(context.Context) (bool, error) { return false, nil }

// A posted comment is recorded as the agent wrote it, with the number of the
// Pull Request it is on. When the record fails, the comment is on GitHub
// nevertheless, so the outcome of the call is unknown and recovery finds it.
func TestAPostedCommentIsRecordedOrItsOutcomeIsUnknown(t *testing.T) {
	provider, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies: role.BuiltinPolicyCatalog(), GitHub: &mcptest.GitHub{}, Credentials: &mcptest.Credentials{Developer: "developer-secret"},
		Publisher: &mcptest.Publisher{}, Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatal(err)
	}
	for tool, number := range map[string]int64{mcp.ToolPostMessage: 0, mcp.ToolCommentOnPullRequest: 23} {
		for _, failure := range []error{nil, errors.New("the store is unavailable")} {
			ports := &conversationPorts{err: failure}
			_, err := mcptest.Direct(t, provider).Execute(t.Context(), mcp.Invocation{
				Name: tool, Arguments: json.RawMessage(`{"operation_id":"comment-1","body":"Update"}`), Scope: mcptest.Bind(mcptest.ToolScope(role.Developer)),
				Class: mcp.MutationTool, OperationID: "comment-1", Ports: ports,
			})
			if want := []recordedMessage{{"comment-1", "Update", number}}; !slices.Equal(ports.messages, want) {
				t.Errorf("%s: messages = %+v, want %+v", tool, ports.messages, want)
			}
			if failure == nil && err != nil || failure != nil && !mcp.IsOutcomeUnknown(err) {
				t.Errorf("%s: Execute() error = %v after the record failed with %v", tool, err, failure)
			}
		}
	}
}

// A message is posted once Omnigrex recorded it, so it needs neither GitHub nor
// a credential (UI-Q41), and recovery records it again under its operation: an
// interrupted call never has to be looked for.
func TestAMessageIsPostedAndRecoveredWithoutGitHub(t *testing.T) {
	unavailable := errors.New("GitHub is unavailable")
	provider, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies: role.BuiltinPolicyCatalog(), GitHub: &mcptest.GitHub{MutationErr: unavailable}, Credentials: &mcptest.Credentials{Err: unavailable},
		Publisher: &mcptest.Publisher{}, Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatal(err)
	}
	ports := &conversationPorts{}
	result, err := mcptest.Direct(t, provider).Execute(t.Context(), mcp.Invocation{
		Name: mcp.ToolPostMessage, Arguments: json.RawMessage(`{"operation_id":"message-1","body":"Update"}`), Scope: mcptest.Bind(mcptest.ToolScope(role.Reviewer)),
		Class: mcp.MutationTool, OperationID: "message-1", Ports: ports,
	})
	if want := []recordedMessage{{"message-1", "Update", 0}}; err != nil || string(result) != `{"posted":true}` || !slices.Equal(ports.messages, want) {
		t.Errorf("Execute() = %s, %v with messages %+v, want %+v", result, err, ports.messages, want)
	}

	reconciler := mcptest.NewReconciler(t, &mcptest.ReconciliationGitHub{Err: unavailable}, &mcptest.ReconciliationPublications{})
	mutation := mcptest.ReconciliationMutation(mcp.ToolPostMessage, `{"operation_id":"caller-key","body":"Update"}`)
	for name, metadata := range map[string]mcp.MutationMetadata{
		"of the Work Item": {ExternalService: "omnigrex", ExternalResourceID: "workflow-1"},
		"of another one":   {ExternalService: "omnigrex", ExternalResourceID: "workflow-2"},
	} {
		mutation.Metadata = metadata
		ports := &conversationPorts{}
		reconciler.Conversation = ports
		recovered, err := reconciler.Reconcile(t.Context(), mcptest.ReconciliationContext(), mutation)
		if metadata.ExternalResourceID == "workflow-2" {
			if !errors.Is(err, mcp.ErrInvalidMutationReconciliation) || len(ports.messages) != 0 {
				t.Errorf("%s: Reconcile() = %+v, %v with messages %+v, want it refused", name, recovered, err, ports.messages)
			}
			continue
		}
		if want := []recordedMessage{{mcptest.ReconciliationMutationID, "Update", 0}}; err != nil || recovered.Disposition != mcp.ReconciliationFound ||
			string(recovered.Result) != string(result) || !slices.Equal(ports.messages, want) {
			t.Errorf("%s: Reconcile() = %+v, %v with messages %+v, want %+v found", name, recovered, err, ports.messages, want)
		}
	}
}

// Recovery records the message of the comment it finds, on its Pull Request,
// before it settles the call, so a failed record leaves the call to the next
// try.
func TestRecoveryRecordsTheMessageBeforeItSettlesTheCall(t *testing.T) {
	marker := mcptest.ReconciliationMarker(t, mcptest.ReconciliationMutationID)
	reconciler := mcptest.NewReconciler(t, &mcptest.ReconciliationGitHub{IssueComments: []githubapi.IssueComment{{
		ID: 702, NodeID: "IC_702", Body: "Update\n\n" + marker, HTMLURL: "https://github.test/acme/widgets/pull/23#issuecomment-702",
	}}}, &mcptest.ReconciliationPublications{})
	mutation := mcptest.ReconciliationMutation(mcp.ToolCommentOnPullRequest, `{"operation_id":"caller-key","body":"Update"}`)
	mutation.Metadata.ExternalResourceID = "9123:654"
	for _, failure := range []error{errors.New("the store is unavailable"), nil} {
		ports := &conversationPorts{err: failure}
		reconciler.Conversation = ports
		result, err := reconciler.Reconcile(t.Context(), mcptest.ReconciliationContext(), mutation)
		if want := []recordedMessage{{mcptest.ReconciliationMutationID, "Update", 23}}; !slices.Equal(ports.messages, want) {
			t.Errorf("messages = %+v, want %+v", ports.messages, want)
		}
		if found := err == nil && result.Disposition == mcp.ReconciliationFound; found != (failure == nil) {
			t.Errorf("Reconcile() = (%+v, %v) after the record failed with %v", result, err, failure)
		}
	}
}

// A submitted review is recorded as the agent wrote it, without the signatures
// that GitHub shows, on the commit that it judged (UI-Q25). When the record
// fails, the review is on GitHub nevertheless, so the outcome of the call is
// unknown.
func TestASubmittedReviewIsRecordedOrItsOutcomeIsUnknown(t *testing.T) {
	provider, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
		Policies: role.BuiltinPolicyCatalog(), GitHub: &mcptest.GitHub{}, Credentials: &mcptest.Credentials{Reviewer: "reviewer-secret"},
		Publisher: &mcptest.Publisher{}, Publications: &mcptest.ReconciliationPublications{},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []recordedReview{{"review-1", githubapi.ReviewRequest{
		Event: githubapi.ReviewRequestChanges, Body: "Fix this", CommitID: mcptest.HeadSHA,
		Comments: []githubapi.ReviewCommentRequest{{
			Path: "internal/mcp/backend.go", Body: "Validate this range", StartLine: 50, StartSide: githubapi.ReviewSideRight, Line: 53, Side: githubapi.ReviewSideRight,
		}},
	}, 23}}
	for _, failure := range []error{nil, errors.New("the store is unavailable")} {
		ports := &conversationPorts{err: failure}
		_, err := mcptest.Direct(t, provider).Execute(t.Context(), mcp.Invocation{
			Name: mcp.ToolSubmitReview, Scope: mcptest.Bind(mcptest.ToolScope(role.Reviewer)), Class: mcp.MutationTool, OperationID: "review-1", Ports: ports,
			Arguments: json.RawMessage(`{"operation_id":"review-1","event":"REQUEST_CHANGES","body":"Fix this","comments":[{"path":"internal/mcp/backend.go","start_line":50,"start_side":"RIGHT","line":53,"side":"RIGHT","body":"Validate this range"}]}`),
		})
		if !reflect.DeepEqual(ports.reviews, want) {
			t.Errorf("reviews = %+v, want %+v", ports.reviews, want)
		}
		if failure == nil && err != nil || failure != nil && !mcp.IsOutcomeUnknown(err) {
			t.Errorf("Execute() error = %v after the record failed with %v", err, failure)
		}
	}
}

// Recovery records the review that it finds, as the agent wrote it, before it
// settles the call.
func TestRecoveryRecordsTheReviewBeforeItSettlesTheCall(t *testing.T) {
	marker := mcptest.ReconciliationMarker(t, mcptest.ReconciliationMutationID)
	signature := mcptest.Signature(role.Reviewer)
	line, review := 12, int64(801)
	reconciliation := mcptest.ReconciliationContext()
	reconciliation.Role = role.Reviewer
	reconciler := mcptest.NewReconciler(t, &mcptest.ReconciliationGitHub{
		Reviews: []githubapi.Review{{
			ID: 801, NodeID: "PRR_801", State: "CHANGES_REQUESTED", Body: "Fix this\n\n" + signature + "\n\n" + marker,
			CommitID: mcptest.HeadSHA, User: githubapi.User{ID: 91, Login: mcptest.ReviewerLogin}, HTMLURL: "https://github.test/acme/widgets/pull/23#pullrequestreview-801",
		}},
		Threads: []githubapi.ReviewThread{{ID: "PRRT_1", Path: "review.go", Comments: []githubapi.ReviewComment{{
			ID: 9001, NodeID: "PRRC_9001", PullRequestReviewID: &review, Body: "Added\n\n" + signature, Path: "review.go", Line: &line, Side: "RIGHT",
		}}}},
	}, &mcptest.ReconciliationPublications{})
	encoded, err := json.Marshal(map[string]any{
		"operation_id": "caller-review", "event": "REQUEST_CHANGES", "body": "Fix this", "signature": signature,
		"comments": []map[string]any{{"path": "review.go", "line": 12, "side": "RIGHT", "body": "Added"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	mutation := mcptest.ReconciliationMutation(mcp.ToolSubmitReview, string(encoded))
	mutation.Metadata.ExternalResourceID = "9123:654"
	want := []recordedReview{{mcptest.ReconciliationMutationID, githubapi.ReviewRequest{
		Event: githubapi.ReviewRequestChanges, Body: "Fix this", CommitID: mcptest.HeadSHA,
		Comments: []githubapi.ReviewCommentRequest{{Path: "review.go", Line: 12, Side: githubapi.ReviewSideRight, Body: "Added"}},
	}, 23}}
	for _, failure := range []error{errors.New("the store is unavailable"), nil} {
		ports := &conversationPorts{err: failure}
		reconciler.Conversation = ports
		result, err := reconciler.Reconcile(t.Context(), reconciliation, mutation)
		if !reflect.DeepEqual(ports.reviews, want) {
			t.Errorf("reviews = %+v, want %+v", ports.reviews, want)
		}
		if found := err == nil && result.Disposition == mcp.ReconciliationFound; found != (failure == nil) {
			t.Errorf("Reconcile() = (%+v, %v) after the record failed with %v", result, err, failure)
		}
	}
}
