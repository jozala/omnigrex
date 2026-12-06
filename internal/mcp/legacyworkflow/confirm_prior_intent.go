package legacyworkflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/store"
)

// PriorTerminalIntentPorts resolves a confirmable terminal intent of an interrupted prior Turn.
type PriorTerminalIntentPorts interface {
	GetConfirmablePriorTerminalIntent(context.Context, string) (store.MutationReservation, error)
}

// confirmPriorIntentTool is the legacy Workflow's confirmation of a
// Role-specific terminal intent from an interrupted prior Turn. The legacy
// rules select which durable source intent is confirmable; the GitHub
// provider validates the invocation and observes the current Pull Request.
type confirmPriorIntentTool struct {
	github *mcpgithub.Provider
}

func (confirmPriorIntentTool) Definition() mcp.ToolDefinition {
	return mcp.ToolDefinition{Name: mcp.ToolConfirmPriorTerminalIntent, Description: "Explicitly confirm a successful terminal intent from an interrupted prior Turn without repeating its GitHub effect.", InputSchema: mcp.ObjectSchema(map[string]any{
		"operation_id": mcp.OperationIDSchema(), "source_invocation_id": mcp.StringSchema(36, 36),
	}, "operation_id", "source_invocation_id"), Class: mcp.MutationTool}
}

func confirmationMetadata(scope mcp.ToolScope) mcp.MutationMetadata {
	return mcp.MutationMetadata{ExternalService: "omnigrex", ExternalResourceID: scope.WorkflowID, ExpectedSHA: scope.HeadSHA}
}

func (tool confirmPriorIntentTool) PlanMutation(_ context.Context, invocation mcp.Invocation) (mcp.MutationMetadata, error) {
	if err := tool.github.ValidateInvocation(invocation, tool.Definition()); err != nil {
		return mcp.MutationMetadata{}, err
	}
	return confirmationMetadata(invocation.Scope), nil
}

// RestoreMutationReplay validates the ancestor confirmation; a confirmation
// restores no publication state.
func (tool confirmPriorIntentTool) RestoreMutationReplay(_ context.Context, invocation mcp.Invocation, source mcp.MutationReservation) error {
	if err := tool.github.ValidateInvocation(invocation, tool.Definition()); err != nil {
		return err
	}
	return mcp.ValidateReplaySource(invocation, source, confirmationMetadata(invocation.Scope), false)
}

func (tool confirmPriorIntentTool) FailureRecordMessage(record string) (string, bool) {
	return tool.github.FailureRecordMessage(record)
}

// Execute records the agent's fresh decision while using only the old, fenced
// MCP result. It never submits a second GitHub review.
func (tool confirmPriorIntentTool) Execute(ctx context.Context, invocation mcp.Invocation) (json.RawMessage, error) {
	if err := tool.github.ValidateInvocation(invocation, tool.Definition()); err != nil {
		return nil, err
	}
	intents, ok := invocation.Ports.(PriorTerminalIntentPorts)
	if !ok {
		return nil, mcp.ErrToolDependency
	}
	var arguments struct {
		OperationID        string `json:"operation_id"`
		SourceInvocationID string `json:"source_invocation_id"`
	}
	if json.Unmarshal(invocation.Arguments, &arguments) != nil ||
		arguments.OperationID == "" || arguments.SourceInvocationID == "" {
		return nil, mcp.ErrInvalidInvocation
	}
	source, err := intents.GetConfirmablePriorTerminalIntent(ctx, arguments.SourceInvocationID)
	if err != nil {
		if errors.Is(err, store.ErrMutationOperationConflict) || errors.Is(err, store.ErrAgentTurnFenceLost) {
			return nil, mcp.ErrToolPrecondition
		}
		return nil, mcp.ErrToolDependency
	}
	if source.ID != arguments.SourceInvocationID || source.ExpectedSHA == "" ||
		source.ExpectedSHA != tool.github.PublishedHead(invocation.Scope) {
		return nil, mcp.ErrToolPrecondition
	}
	observation, err := tool.github.Observe(ctx, invocation)
	if err != nil {
		return nil, err
	}
	var number int64
	var expectedPullRequestID int64
	var reviewID int64
	var reviewNode, reviewState, reviewCommit string
	var reviewActor int64
	switch invocation.Scope.Role {
	case role.Developer:
		if source.ToolName != mcp.ToolRequestReview || (source.ExternalService != "omnigrex" && source.ExternalService != "github") ||
			source.ExternalResourceID != fmt.Sprintf("%d:%s", invocation.Scope.Repository.ID, invocation.Scope.Branch) {
			return nil, mcp.ErrToolPrecondition
		}
		var result struct {
			Outcome           string `json:"outcome"`
			PullRequestID     int64  `json:"pull_request_id"`
			PullRequestNumber int64  `json:"pull_request_number"`
			HeadSHA           string `json:"head_sha"`
		}
		if !decodeExactResult(source.Result, &result) || result.Outcome != "REVIEW_REQUESTED" ||
			result.PullRequestID <= 0 || result.PullRequestNumber <= 0 || result.HeadSHA != source.ExpectedSHA {
			return nil, mcp.ErrToolPrecondition
		}
		number, expectedPullRequestID = result.PullRequestNumber, result.PullRequestID
		knownPR := tool.github.PublishedPullRequest(invocation.Scope)
		if knownPR != nil && (knownPR.ID != result.PullRequestID || knownPR.Number != number) {
			return nil, mcp.ErrToolPrecondition
		}
	case role.Reviewer:
		if source.ToolName != mcp.ToolSubmitReview || source.ExternalService != "github" || invocation.Scope.PullRequest == nil ||
			source.ExternalResourceID != fmt.Sprintf("%d:%d", invocation.Scope.Repository.ID, invocation.Scope.PullRequest.ID) {
			return nil, mcp.ErrToolPrecondition
		}
		var result struct {
			ReviewID int64  `json:"review_id"`
			NodeID   string `json:"node_id"`
			State    string `json:"state"`
			CommitID string `json:"commit_id"`
			ActorID  int64  `json:"actor_id"`
			HTMLURL  string `json:"html_url"`
		}
		if !decodeExactResult(source.Result, &result) || result.ReviewID <= 0 || result.NodeID == "" ||
			result.ActorID <= 0 || result.CommitID != source.ExpectedSHA ||
			(result.State != "APPROVED" && result.State != "CHANGES_REQUESTED") {
			return nil, mcp.ErrToolPrecondition
		}
		reviewID, reviewNode, reviewState, reviewCommit, reviewActor = result.ReviewID, result.NodeID, result.State, result.CommitID, result.ActorID
		number = invocation.Scope.PullRequest.Number
		expectedPullRequestID = invocation.Scope.PullRequest.ID
	default:
		return nil, mcp.ErrToolNotAuthorized
	}
	current, err := observation.PullRequest(ctx, number)
	if err != nil {
		return nil, err
	}
	if current.State != "open" || current.Merged || current.ID != expectedPullRequestID || current.Number != int(number) ||
		current.Head.Ref != invocation.Scope.Branch || current.Head.SHA != source.ExpectedSHA ||
		current.Base.Ref != invocation.Scope.DefaultBranch ||
		invocation.Scope.PullRequest != nil && current.ID != invocation.Scope.PullRequest.ID {
		return nil, mcp.ErrToolPrecondition
	}
	if invocation.Scope.Role == role.Reviewer {
		reviews, err := observation.PullRequestReviews(ctx, number)
		if err != nil {
			return nil, err
		}
		matched, seenID := 0, false
		for _, review := range reviews {
			if review.ID == reviewID {
				seenID = true
			}
			if review.ID == reviewID && review.NodeID == reviewNode && review.State == reviewState &&
				review.CommitID == reviewCommit && review.User.ID == reviewActor {
				matched++
			}
		}
		// GitHub may not list an already-submitted review immediately. Record
		// the agent's confirmation of its durable source intent; terminal
		// reconciliation will still require the review to become visible.
		if seenID && matched != 1 {
			return nil, mcp.ErrToolPrecondition
		}
	}
	return json.Marshal(struct {
		SourceInvocationID string          `json:"source_invocation_id"`
		SourceTool         string          `json:"source_tool"`
		SourceOperationID  string          `json:"source_operation_id"`
		SourceRequest      json.RawMessage `json:"source_request"`
		SourceResult       json.RawMessage `json:"source_result"`
		ExternalService    string          `json:"external_service"`
		ExternalResourceID string          `json:"external_resource_id"`
		ExpectedSHA        string          `json:"expected_sha"`
	}{source.ID, source.ToolName, source.OperationID, source.Request, source.Result,
		source.ExternalService, source.ExternalResourceID, source.ExpectedSHA})
}

// decodeExactResult decodes one durable result object with exactly the known fields.
func decodeExactResult(raw json.RawMessage, destination any) bool {
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	return decoder.Decode(destination) == nil && decoder.Decode(&struct{}{}) == io.EOF
}
