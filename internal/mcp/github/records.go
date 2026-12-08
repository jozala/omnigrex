package github

import (
	"encoding/json"
	"time"

	"github.com/jozala/omnigrex/internal/mcp"
)

// PublicationRecord is one durable mutation record with the publication
// evidence that the GitHub tools keep beside the neutral reservation: its
// position in the Turn's invocation order, the proposed Git tip that a
// history publication bound, and whether it publishes history.
type PublicationRecord struct {
	mcp.MutationReservation
	InvocationNumber   int64
	ProposedSHA        string
	HistoryPublication bool
}

// ReviewHandoff is the durable review handoff of one Change Proposal head.
type ReviewHandoff struct {
	ID                   string    `json:"id"`
	HeadSHA              string    `json:"head_sha"`
	Summary              string    `json:"summary"`
	PublicationConfirmed bool      `json:"publication_confirmed"`
	CreatedAt            time.Time `json:"created_at"`
}

// WithoutReservationSignature removes the persisted rendered signature
// footer from comment and review requests before comparing mutation
// identity. The footer depends on the deployment-configured Role display
// name, which may change between turns; ignoring it keeps replay identity
// stable while the source reservation's original signature is retained on
// replay and used for recovery. Agent-supplied bodies are still compared
// exactly. This is the single interpretation of reservation identity shared
// by admission, replay, and backend validation.
func WithoutReservationSignature(toolName string, request json.RawMessage) json.RawMessage {
	switch toolName {
	case mcp.ToolPublishPlanCheckpoint, mcp.ToolRequestClarification, mcp.ToolCommentOnIssue, mcp.ToolCommentOnPullRequest, mcp.ToolSubmitReview, mcp.ToolRequestReview:
	default:
		return request
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(request, &object) != nil {
		return request
	}
	if _, ok := object["signature"]; !ok {
		return request
	}
	delete(object, "signature")
	encoded, err := json.Marshal(object)
	if err != nil {
		return request
	}
	var decoded any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		return request
	}
	normalized, err := json.Marshal(decoded)
	if err != nil {
		return request
	}
	return normalized
}
