package definition

// Input sources are the fixed, code-defined set of references a Stage may
// render into its Turn's prompt (Q17). Anything larger or more dynamic is
// retrieved by the agent through MCP tools. Every trigger of a Stage must
// provide each of its inputs, which the Definition's validation checks.
const (
	// InputIssue is the Work Item's Issue, which every activation has.
	InputIssue = "issue"
	// InputChangeProposal is the Work Item's Change Proposal at the head
	// that the triggering event carries: only an event whose every emitter
	// is an outcome that verified a Change Proposal head provides it.
	InputChangeProposal = "change_proposal"
	// InputEvent is the triggering event with its payload and provenance:
	// only an event that a Stage emits provides it.
	InputEvent = "event"
)

// inputSourceNames returns the input source names, sorted.
func inputSourceNames() []string { return []string{InputChangeProposal, InputEvent, InputIssue} }
