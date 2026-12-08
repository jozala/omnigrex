package definition

// Input sources are the fixed, code-defined set of references a Stage may
// render into its Turn's prompt (Q17). Anything larger or more dynamic is
// retrieved by the agent through MCP tools. V1 offers only the Issue, which
// every activation has; an input source that only some triggers provide,
// such as a Change Proposal revision, arrives with the first trigger that
// provides it, together with the rule that every trigger of a Stage
// provides each of its inputs.
const (
	// InputIssue is the Work Item's Issue, which every activation has.
	InputIssue = "issue"
)

// inputSourceNames returns the input source names, sorted.
func inputSourceNames() []string { return []string{InputIssue} }
