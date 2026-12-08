// Package toolset composes the production MCP tool set: the clarification
// and GitHub capability groups in their stable advertisement order.
package toolset

import (
	"fmt"
	"maps"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/clarification"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
)

// advertisementOrder is the stable tools/list order of the composed tool set.
var advertisementOrder = []string{
	mcp.ToolGetCollaborationRecord, mcp.ToolRequestClarification, mcp.ToolAssessHumanInput, mcp.ToolResolveClarification,
	mcp.ToolRefreshDefaultBranch, mcp.ToolGetIssue, mcp.ToolListIssueComments, mcp.ToolGetPullRequest,
	mcp.ToolListPullRequestReviews, mcp.ToolListReviewThreads, mcp.ToolGetCheckRuns, mcp.ToolGetHandoff,
	mcp.ToolGetCheckRunDiagnostics, mcp.ToolListCIRuns, mcp.ToolGetCIRun, mcp.ToolGetCIJobLogs, mcp.ToolSearchCIJobLogs,
	mcp.ToolPublishChanges, mcp.ToolOpenPR, mcp.ToolRequestReview, mcp.ToolSubmitReview, mcp.ToolCommentOnIssue,
	mcp.ToolCommentOnPullRequest,
}

// Capabilities composes the clarification and GitHub capability groups of
// provider, whose collaboration channel publishes clarification rounds, in
// advertisement order.
func Capabilities(provider *mcpgithub.Provider) ([]mcp.Capability, error) {
	if provider == nil {
		return nil, fmt.Errorf("%w: GitHub provider is nil", mcp.ErrInvalidConfiguration)
	}
	byName, err := clarification.Capabilities(clarification.Config{Channel: provider, BindRequestDefinition: bindQuestionLimit})
	if err != nil {
		return nil, err
	}
	for _, capability := range provider.Capabilities() {
		byName[capability.Definition().Name] = capability
	}
	if len(byName) != len(advertisementOrder) {
		return nil, fmt.Errorf("%w: tool composition", mcp.ErrInvalidConfiguration)
	}
	ordered := make([]mcp.Capability, 0, len(advertisementOrder))
	for _, name := range advertisementOrder {
		capability, ok := byName[name]
		if !ok {
			return nil, fmt.Errorf("%w: tool %q", mcp.ErrInvalidConfiguration, name)
		}
		ordered = append(ordered, capability)
	}
	return ordered, nil
}

// clarificationQuestionLimit is the platform bound of one clarification
// round that the collaboration model and the Store enforce.
const clarificationQuestionLimit = 50

// bindQuestionLimit advertises the clarification question limit in prose
// instead of as a schema bound. Pi validates discovered schemas before
// execute, so a hard count bound would mask the server-owned actionable
// admission rejection of a count mistake. Item validation stays; the limit
// is enforced under the Store fence.
func bindQuestionLimit(definition mcp.ToolDefinition, _ mcp.ToolScope) mcp.ToolDefinition {
	definition.InputSchema = maps.Clone(definition.InputSchema)
	properties := maps.Clone(definition.InputSchema["properties"].(map[string]any))
	questions := maps.Clone(properties["questions"].(map[string]any))
	delete(questions, "maxItems")
	properties["questions"] = questions
	definition.InputSchema["properties"] = properties
	definition.Description += fmt.Sprintf(" This Role may submit at most %d questions; count mistakes return actionable admission rejection.", clarificationQuestionLimit)
	return definition
}
