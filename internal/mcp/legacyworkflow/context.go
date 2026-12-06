package legacyworkflow

import (
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/clarification"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/role"
)

// Context is the capability context that the legacy binding registers for one
// Turn: its validated GitHub Scope, which also carries the legacy Workflow
// correlation that the clarification group reads.
type Context struct {
	GitHub mcpgithub.Scope
}

// CloneCapabilityContext implements mcp.CapabilityContext.
func (context Context) CloneCapabilityContext() mcp.CapabilityContext {
	return Context{GitHub: context.GitHub.Clone()}
}

// GitHubScope implements mcpgithub.ScopeSource.
func (context Context) GitHubScope() mcpgithub.Scope { return context.GitHub.Clone() }

// ClarificationScope implements clarification.ScopeSource.
func (context Context) ClarificationScope() clarification.Scope {
	return clarification.Scope{WorkflowID: context.GitHub.WorkflowID, HeadSHA: context.GitHub.HeadSHA}
}

// Correlation is the diagnostic correlation of one legacy Turn: its Workflow
// owns the Turn, and its Role and Stage label tool telemetry.
func Correlation(workflowID string, roleID role.ID, stage string) mcp.Correlation {
	return mcp.Correlation{
		Owner:  mcp.Label{Key: "workflow_id", Value: workflowID},
		Labels: []mcp.Label{{Key: "role", Value: string(roleID)}, {Key: "stage", Value: stage}},
	}
}
