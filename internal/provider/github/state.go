package github

import (
	"encoding/json"
	"fmt"
)

// ChecksState is the provider's state of a github_checks evaluation, which
// the core stores opaquely (repository.ChecksEvaluation.State): the base and
// test merge commits of the head's last verified mapping, "" before one,
// and the checks the evaluated branch required, which the evaluation froze
// at its first fully available read of them (RequiredFrozen) and never
// changes once frozen. Branch is the default branch whose head an evaluation
// on the default branch read with that head (M7-Q66), "" for any other.
type ChecksState struct {
	// WaitingDiagnostic is the last safe mapping blocker, empty after recovery,
	// retained only to avoid logging an unchanged blocker on every poll.
	WaitingDiagnostic string          `json:"waiting_diagnostic,omitempty"`
	BaseSHA           string          `json:"base_sha,omitempty"`
	TestMerge         string          `json:"test_merge,omitempty"`
	RequiredFrozen    bool            `json:"required_frozen,omitempty"`
	Required          []RequiredCheck `json:"required,omitempty"`
	Branch            string          `json:"branch,omitempty"`
}

// RequiredCheck is one check that the Change Proposal's base branch required
// when a checks evaluation froze them: the check run name or commit status
// context, the GitHub App that must produce it, or 0 for any, the rule that
// requires it, branch protection or a ruleset with its ID, and the source,
// check run or commit status, the rule restricts it to, if any.
type RequiredCheck struct {
	Context    string `json:"context"`
	Source     string `json:"source,omitempty"`
	SourceType string `json:"source_type,omitempty"`
	AppID      int64  `json:"app_id,omitempty"`
	RulesetID  int64  `json:"ruleset_id,omitempty"`
}

// DecodeChecksState decodes an evaluation's state; no state is the zero
// ChecksState.
func DecodeChecksState(state json.RawMessage) (ChecksState, error) {
	var decoded ChecksState
	if len(state) == 0 {
		return decoded, nil
	}
	if err := json.Unmarshal(state, &decoded); err != nil {
		return ChecksState{}, fmt.Errorf("the checks state %s is not the GitHub provider's: %w", state, err)
	}
	return decoded, nil
}
