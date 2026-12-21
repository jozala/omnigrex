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
	BaseSHA        string          `json:"base_sha,omitempty"`
	TestMerge      string          `json:"test_merge,omitempty"`
	RequiredFrozen bool            `json:"required_frozen,omitempty"`
	Required       []RequiredCheck `json:"required,omitempty"`
	Branch         string          `json:"branch,omitempty"`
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

// ReviewWatermark is the provider's evidence state of an activation, which
// the core stores opaquely with the activation's Turn grant
// (repository.Activation.EvidenceState): the ID of the Pull Request that
// was the Work Item's associated Change Proposal when the activation's
// first Turn request was first submitted, and the greatest ID of a native
// review of it visible then, or 0. Only a review of that Pull Request with
// a greater ID is evidence of the activation's declaration (Q5); without a
// watermark of the associated Change Proposal, no review is.
//
// GitHub assigns a review its ID when the review is created, not when it is
// submitted, and a pending review is visible only to its author. The
// watermark is still sound because only the Reviewer App's reviews are
// evidence, and submit_review creates and submits each of them in one
// request: none is ever pending, so a review counts exactly when it was
// created, and so submitted, after the watermark was captured.
type ReviewWatermark struct {
	ChangeProposal int64 `json:"change_proposal"`
	Review         int64 `json:"review"`
}

// DecodeReviewWatermark decodes an activation's evidence state; no state is
// the zero ReviewWatermark.
func DecodeReviewWatermark(state json.RawMessage) (ReviewWatermark, error) {
	var decoded ReviewWatermark
	if len(state) == 0 {
		return decoded, nil
	}
	if err := json.Unmarshal(state, &decoded); err != nil {
		return ReviewWatermark{}, fmt.Errorf("the evidence state %s is not the GitHub provider's review watermark: %w", state, err)
	}
	return decoded, nil
}
