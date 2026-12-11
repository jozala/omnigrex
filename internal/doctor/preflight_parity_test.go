package doctor

// Phase-two slice F2e-2 (F2d r1 correctness finding 1, F2d r2 parity note):
// binding and omnigrex doctor share one repository-configuration
// validation, so doctor's agent-profiles check passes exactly the
// repositories whose Issues bind. The validation holds the core's checks,
// the workflow.started start of every Definition (Q7, Q11: an invalid
// Definition fails the whole load), and the GitHub provider's rules:
// .omnigrex/github.yaml parses (Q19), and no Definition names the
// repository's COMPLETED or Human Handoff label.
//
// The binding side of each fixture is
// internal/scenario/configurabletarget/f2e2_parity_test.go, with the same
// Definitions and settings; the existing binding tests
// TestReservedLabelsRejectTheBinding and
// TestTheHumanHandoffLabelRejectsTheBinding cover the label conflicts.

import (
	"context"
	"strings"
	"testing"
)

const preflightSettings = ".omnigrex/github.yaml"

// parityStage changes the development Stage of twoReviewerDefinition.
func parityStage(old, replacement string) string {
	changed := strings.Replace(twoReviewerDefinition, old, replacement, 1)
	if changed == twoReviewerDefinition {
		panic("parity fixture changes nothing: " + old)
	}
	return changed
}

// noStart is a Definition whose only Stage a label starts: no Stage is on
// workflow.started, so no Issue can bind to it.
const noStart = `version: 1
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [issue]
    triggers:
      - github_label: work:go
    outcomes:
      published:
        kind: change_proposal_published
`

// checksOnly is a Definition of github_checks Stages only, which a push
// starts: a checks Stage can never be on workflow.started.
const checksOnly = `version: 1
stages:
  ci:
    kind: github_checks
    checks: required
    deadline: 60m
    triggers:
      - github_push: change_proposal
    outcomes:
      passed:
        ends_attempt: true
      failed:
        ends_attempt: true
`

// Each repository here makes binding reject its Issue, so doctor fails it,
// naming what binding's rejection names.
func TestPreflightFailsWhatBindingRejects(t *testing.T) {
	for name, tc := range map[string]struct {
		files map[string]string
		// names is what the failure names.
		names []string
	}{
		"a Definition naming the configured COMPLETED label": {
			files: map[string]string{
				preflightSettings: "version: 1\nlabels:\n  completed: done:shipped\n",
				preflightWorkflow: parityStage("    profile: developer\n", "    profile: developer\n    on_start:\n      - github_label_add: done:shipped\n"),
			},
			names: []string{"done:shipped", preflightSettings},
		},
		"a Definition naming the default COMPLETED label": {
			files: map[string]string{preflightWorkflow: parityStage("    profile: developer\n", "    profile: developer\n    status_label: Omnigrex:Completed\n")},
			names: []string{"Omnigrex:Completed"},
		},
		"a Definition naming the configured Human Handoff label": {
			files: map[string]string{
				preflightSettings: "version: 1\nlabels:\n  human_handoff: work:stuck\n",
				preflightWorkflow: strings.Replace(twoReviewerDefinition, "version: 1\n", "version: 1\non_handoff:\n  - github_label_remove: Work:Stuck\n", 1),
			},
			names: []string{"Work:Stuck", preflightSettings},
		},
		"a Definition naming the default Human Handoff label": {
			files: map[string]string{preflightWorkflow: parityStage("    profile: developer\n", "    profile: developer\n    status_label: omnigrex:human-handoff\n")},
			names: []string{"omnigrex:human-handoff"},
		},
		"a settings file that is not YAML": {
			files: map[string]string{preflightSettings: "version: [1\n"},
			names: []string{preflightSettings},
		},
		"a settings file with an unknown key": {
			files: map[string]string{preflightSettings: "version: 1\nlabels:\n  complete: done:shipped\n"},
			names: []string{preflightSettings},
		},
		"a settings file of an unknown version": {
			files: map[string]string{preflightSettings: "version: 2\n"},
			names: []string{preflightSettings},
		},
		"a Definition with no Stage on workflow.started": {
			files: map[string]string{preflightWorkflow: parityStage("      - omnigrex_event: workflow.started\n", "      - github_label: work:go\n")},
			names: []string{"workflow.started", preflightWorkflow},
		},
		"another Definition with no Stage on workflow.started": {
			files: map[string]string{".omnigrex/workflows/manual.yaml": noStart},
			names: []string{"workflow.started", ".omnigrex/workflows/manual.yaml"},
		},
		"another Definition of github_checks Stages only": {
			files: map[string]string{".omnigrex/workflows/ci.yaml": checksOnly},
			names: []string{"workflow.started", ".omnigrex/workflows/ci.yaml"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			files := severalReviewerFiles()
			for path, content := range tc.files {
				files[path] = content
			}
			state, _, _ := repositoryPreflight(t, files)
			err := state.checkAgentProfiles(context.Background())
			if err == nil {
				t.Fatal("agent-profiles check error = nil, want the failure binding rejects the repository for")
			}
			for _, named := range tc.names {
				if !strings.Contains(err.Error(), named) {
					t.Errorf("agent-profiles check error %q does not name %s", err, named)
				}
			}
		})
	}
}

// F2d r2 parity note: a repository of github_checks Stages only and no
// .omnigrex/team fails doctor, and binding rejects it too; both fail it for
// its Definition, which has no Stage on workflow.started, before the
// missing team.
func TestPreflightFailsAChecksOnlyRepositoryForItsDefinition(t *testing.T) {
	state, _, _ := repositoryPreflight(t, map[string]string{preflightWorkflow: checksOnly})
	err := state.checkAgentProfiles(context.Background())
	if err == nil || !strings.Contains(err.Error(), "workflow.started") {
		t.Fatalf("agent-profiles check of a checks-only repository without a team: error = %v, want its Definition's missing workflow.started Stage", err)
	}
}

// The reverse direction: each repository here binds, so doctor passes it.
func TestPreflightPassesWhatBindingAccepts(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"no settings file": {},
		"a settings file renaming both labels": {
			preflightSettings: "version: 1\nlabels:\n  completed: done:shipped\n  human_handoff: work:stuck\n",
			preflightWorkflow: parityStage("    profile: developer\n", "    profile: developer\n    status_label: done:building\n    on_start:\n      - github_label_add: work:started\n"),
		},
		"another Definition a label continues": {
			".omnigrex/workflows/notes.yaml": `version: 1
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [issue]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
  notes:
    profile: developer
    instructions: Add release notes to the Change Proposal.
    inputs: [issue]
    triggers:
      - github_label: work:notes
    outcomes:
      finished:
        kind: done
`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			repository := severalReviewerFiles()
			for path, content := range files {
				repository[path] = content
			}
			state, _, _ := repositoryPreflight(t, repository)
			if err := state.checkAgentProfiles(context.Background()); err != nil {
				t.Fatalf("agent-profiles check of a repository that binds: error = %v, want nil", err)
			}
		})
	}
}
