package coordinator

import (
	"github.com/jozala/omnigrex/internal/coordinator/completestage"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/clarification"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
)

// Capabilities is the MCP tool set that the gateway of the configurable
// coordinator's Turns serves: the GitHub group of github and the
// coordinator's own Tools. The built-in Role Policy grants no tool outside
// it.
func Capabilities(github *mcpgithub.Provider) ([]mcp.Capability, error) {
	own, err := Tools(github)
	if err != nil {
		return nil, err
	}
	return append(github.Capabilities(), own...), nil
}

// Tools are the coordinator's own MCP tools beside the GitHub group of
// github: complete_stage, through which every Turn declares its Stage
// outcome (Q5), and the clarification group, through which a Stage asks a
// human on the Work Item's Issue, reads what was asked and answered,
// assesses the delivered answers, and resolves its rounds (decision 0055).
// The clarification group publishes on GitHub through github, and its
// Turn ports are the coordinator's (turnPorts).
func Tools(github *mcpgithub.Provider) ([]mcp.Capability, error) {
	stage, err := completestage.New(github)
	if err != nil {
		return nil, err
	}
	group, err := clarification.Capabilities(clarification.Config{Channel: github, BindRequestDefinition: clarification.BindQuestionLimit})
	if err != nil {
		return nil, err
	}
	tools := []mcp.Capability{stage}
	for _, name := range []string{mcp.ToolRequestClarification, mcp.ToolGetCollaborationRecord, mcp.ToolAssessHumanInput, mcp.ToolResolveClarification} {
		tools = append(tools, group[name])
	}
	return tools, nil
}
