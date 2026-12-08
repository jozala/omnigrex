package definition

import (
	"maps"
	"slices"
)

// Input sources are the fixed, code-defined set of references a Stage may
// render into its Turn's prompt (Q17). Anything larger or more dynamic is
// retrieved by the agent through MCP tools.
const (
	// InputIssue is the Work Item's Issue, which every activation has.
	InputIssue = "issue"
	// InputChangeProposal is the current Change Proposal at the revision the
	// activating trigger names.
	InputChangeProposal = "change_proposal"
)

type inputSource struct {
	// providedBy reports whether every one of a Stage's triggers provides the
	// input, so that no activation of the Stage lacks it (Q17).
	providedBy func(triggers []stageTrigger) bool
}

var inputSources = map[string]inputSource{
	InputIssue: {providedBy: func([]stageTrigger) bool { return true }},
	InputChangeProposal: {providedBy: func(triggers []stageTrigger) bool {
		return !slices.ContainsFunc(triggers, func(trigger stageTrigger) bool { return !trigger.changeProposal })
	}},
}

func inputSourceNames() []string { return slices.Sorted(maps.Keys(inputSources)) }
