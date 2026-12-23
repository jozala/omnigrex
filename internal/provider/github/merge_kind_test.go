package github_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
)

// mergeStageDefinition merges the approved Change Proposal with a
// github_merge Stage whose members are members (M7 plan section 3.7).
func mergeStageDefinition(members string) string {
	return `version: 1
stages:
  review:
    profile: reviewer
    instructions: Review the Change Proposal and approve it.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      approved:
        kind: review_approved
        actions:
          - omnigrex_event: review.approved
  merge:
    kind: github_merge
` + members + `    triggers:
      - omnigrex_event: review.approved
    outcomes:
      merged:
        ends_attempt: true
      conflicted:
        ends_attempt: true
`
}

// A github_merge Stage requires its merge method, merge, squash, or rebase,
// and a deadline of whole seconds from 1s to 2h, which its activation's
// evaluation runs within (M7-Q26); it runs no Turn, so it takes no Agent
// Profile, and its outcomes are merged and conflicted.
func TestAGitHubMergeStageRequiresItsMethodAndDeadline(t *testing.T) {
	parsed, err := definition.Parse(".omnigrex/workflows/x.yaml", []byte(mergeStageDefinition("    method: squash\n    deadline: 2h\n")))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	merge, _ := parsed.Stage("merge")
	if settings := githubprovider.Merge(merge); !merge.Evaluated() || merge.Deadline() != 2*time.Hour || settings.Method != "squash" {
		t.Errorf("merge Stage = evaluated %t, deadline %s, settings %+v, want an evaluated squash merge within 2h", merge.Evaluated(), merge.Deadline(), settings)
	}
	var outcomes []string
	for _, outcome := range merge.Outcomes() {
		outcomes = append(outcomes, outcome.Name)
	}
	if strings.Join(outcomes, ",") != "conflicted,merged" && strings.Join(outcomes, ",") != "merged,conflicted" {
		t.Errorf("merge outcomes = %q, want merged and conflicted", outcomes)
	}

	for name, members := range map[string]string{
		"no method":            "    deadline: 2h\n",
		"an unknown method":    "    method: fast-forward\n    deadline: 2h\n",
		"no deadline":          "    method: merge\n",
		"a deadline over 2h":   "    method: merge\n    deadline: 2h0m1s\n",
		"a zero deadline":      "    method: merge\n    deadline: 0s\n",
		"a fractional second":  "    method: merge\n    deadline: 1500ms\n",
		"an Agent Profile":     "    method: merge\n    deadline: 2h\n    profile: developer\n",
		"an activation budget": "    method: merge\n    deadline: 2h\n    max_activations_per_attempt: 2\n",
	} {
		if _, err := definition.Parse(".omnigrex/workflows/x.yaml", []byte(mergeStageDefinition(members))); !errors.Is(err, definition.ErrInvalidDefinition) {
			t.Errorf("%s: Parse() error = %v, want ErrInvalidDefinition", name, err)
		}
	}
	unknownOutcome := strings.Replace(mergeStageDefinition("    method: rebase\n    deadline: 1h\n"), "      conflicted:\n", "      failed:\n", 1)
	if _, err := definition.Parse(".omnigrex/workflows/x.yaml", []byte(unknownOutcome)); !errors.Is(err, definition.ErrInvalidDefinition) {
		t.Errorf("a merge Stage without conflicted: Parse() error = %v, want ErrInvalidDefinition", err)
	}
}
