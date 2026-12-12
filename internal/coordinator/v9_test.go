package coordinator_test

// Phase-two slice V9 (plan section 3.15 LL2):
// role-guidance-requires-mergeability-check in production. The instructions
// that a Developer Turn of the configurable coordinator materializes, from
// the built-in Role guidance and the repository's Stage, require the fresh
// mergeability check before change_proposal_published, whatever the Stage's
// own instructions say: the walking skeleton's Stage instructions say
// nothing of it. The composition itself is checked in
// internal/agentinstructions/v9_role_guidance_test.go.

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/turnexecution"
)

func TestADeveloperTurnMaterializesTheMergeabilityGuidance(t *testing.T) {
	h := newHarness(t)
	request := h.bind(h.openIssue())
	hooks, err := h.launch(h.claimed(request))
	if err != nil {
		t.Fatalf("launch error = %v", err)
	}
	inputs, err := hooks.Materialize(context.Background(), turnexecution.LaunchMaterialization{Grant: request.Capabilities})
	if err != nil {
		t.Fatalf("Materialize() error = %v", err)
	}
	mergeability := regexp.MustCompile(`(?i)mergeab|merges? cleanly|merge conflicts?`)
	declared, refreshed := false, false
	for _, line := range strings.Split(inputs.Instructions, "\n") {
		if mergeability.MatchString(line) && strings.Contains(line, "change_proposal_published") {
			declared = true
		}
		if strings.Contains(line, "refresh_default_branch") && regexp.MustCompile(`(?i)\b(fresh|current)\b`).MatchString(line) {
			refreshed = true
		}
	}
	if !declared || !refreshed {
		t.Errorf("the Developer Turn's instructions require the mergeability check before change_proposal_published: %t, a fresh default-branch observation: %t; want both:\n%s",
			declared, refreshed, inputs.Instructions)
	}
}
