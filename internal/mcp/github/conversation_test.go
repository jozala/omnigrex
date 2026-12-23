package github_test

import (
	"context"
	"encoding/json"
	"errors"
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

// conversationPorts keep the messages of posted comments, or fail with err.
type conversationPorts struct {
	err      error
	messages []recordedMessage
}

func (*conversationPorts) Authority() execution.TurnAuthority { return execution.TurnAuthority{} }

func (ports *conversationPorts) RecordMessage(_ context.Context, operation, text string, pullRequest int64) error {
	ports.messages = append(ports.messages, recordedMessage{operation, text, pullRequest})
	return ports.err
}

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
