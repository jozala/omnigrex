package agentinstructions_test

// Phase-two V2 (Q5, carry-over 4): the instructions that the configurable
// coordinator composes for a production Reviewer Turn name only tools the
// built-in Role Policy grants the Reviewer, name complete_stage as the way
// the Stage ends, and tell the Reviewer that a review outcome needs its own
// native review, submitted with submit_review on the current head, before it
// is declared. The Developer's instructions (stage_tools_test.go) must not
// name submit_review, which the Developer is not granted, so that guidance is
// composed for the Reviewer alone.

import (
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/agentinstructions"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
)

func TestReviewerStageInstructionsNameOnlyGrantedToolsAndTheReviewEvidence(t *testing.T) {
	policy, found := role.BuiltinPolicyCatalog().Lookup(role.Reviewer)
	if !found {
		t.Fatal("the built-in Role Policy has no Reviewer")
	}
	stage := agentinstructions.Stage{ID: "review", Role: role.Reviewer, Instructions: "Review the Change Proposal and approve it when it is right."}
	text := (agentinstructions.Operator{}).Compose(policy, stage, "")

	var ungranted []string
	for _, name := range toolLike.FindAllString(text, -1) {
		tool := agentevent.KnownMCPToolName(name) || name == "complete_stage"
		if tool && !slices.Contains(policy.MCPTools, name) && !slices.Contains(ungranted, name) {
			ungranted = append(ungranted, name)
		}
	}
	if len(ungranted) != 0 {
		t.Errorf("the Reviewer Stage instructions name tools the built-in Role Policy does not grant: %v", ungranted)
	}

	ends, evidence := false, false
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, "`complete_stage`") && strings.Contains(line, "Stage") {
			ends = true
		}
		if strings.Contains(line, "`submit_review`") && strings.Contains(line, "outcome") && strings.Contains(line, "head") {
			evidence = true
		}
	}
	if !ends {
		t.Error("the Reviewer Stage instructions do not name `complete_stage` as the way the Stage ends")
	}
	if !evidence {
		t.Error("the Reviewer Stage instructions do not say that a review outcome needs the native review submitted with `submit_review` on the current head")
	}
}
