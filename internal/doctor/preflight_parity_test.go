package doctor

// Phase-two slice F2e-2 (F2d r1 correctness finding 1, F2d r2 parity note):
// binding and omnigrex doctor share one repository-configuration
// validation, so doctor's agent-profiles check passes exactly the
// repositories whose Issues bind. The validation holds the core's checks,
// the workflow.started start of every Definition (Q7, Q11: an invalid
// Definition fails the whole load), and the GitHub provider's rules.
//
// V12 (plan section 3.11, Q31, Q32): the GitHub settings file is removed,
// and its projected-label rules are Definition validation of the declared
// indicators: no indicator is a label Omnigrex owns or used by two states
// or Stages, and no label action or trigger names one. A repository that
// still holds .omnigrex/github.yaml is not invalid: the file is ignored, and
// doctor says so as a Notice.
//
// The binding side of each fixture is
// internal/scenario/configurabletarget/f2e2_parity_test.go, with the same
// Definitions.

import (
	"context"
	"strings"
	"testing"
)

// preflightSettings is the removed GitHub settings file.
const preflightSettings = ".omnigrex/github.yaml"

// withStates declares states on twoReviewerDefinition, whose development
// Stage gains the members development, if any.
func withStates(states, development string) string {
	content := twoReviewerDefinition
	if development != "" {
		content = parityStage("    profile: developer\n", "    profile: developer\n"+development)
	}
	return strings.Replace(content, "version: 1\n", "version: 1\nstates:\n"+states, 1)
}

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
    inputs: [work_item]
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
		"a Stage status that is a state indicator": {
			files: map[string]string{preflightWorkflow: withStates("  completed: {github_label: done:shipped}\n", "    status: {github_label: Done:Shipped}\n")},
			names: []string{"Done:Shipped", preflightWorkflow},
		},
		"a label action naming the Human Handoff indicator": {
			files: map[string]string{preflightWorkflow: withStates("  human_handoff: {github_label: work:stuck}\n", "    on_start:\n      - github_label_remove: Work:Stuck\n")},
			names: []string{"Work:Stuck", preflightWorkflow},
		},
		"two states sharing an indicator": {
			files: map[string]string{preflightWorkflow: withStates("  completed: {github_label: work:idle}\n  waiting_for_input: {github_label: Work:Idle}\n", "")},
			names: []string{"Work:Idle", preflightWorkflow},
		},
		"a state sharing the Stage status": {
			files: map[string]string{preflightWorkflow: withStates("  waiting_for_input: {github_label: work:busy}\n", "    status: {github_label: WORK:BUSY}\n")},
			names: []string{"WORK:BUSY", preflightWorkflow},
		},
		"a binding label as an indicator": {
			files: map[string]string{preflightWorkflow: withStates("  completed: {github_label: omnigrex:workflow:done}\n", "")},
			names: []string{"omnigrex:workflow:done", preflightWorkflow},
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
		"no indicators": {},
		"indicators of the repository's own labels": {
			preflightWorkflow: withStates("  completed: {github_label: done:shipped}\n  human_handoff: {github_label: work:stuck}\n",
				"    status: {github_label: done:building}\n    on_start:\n      - github_label_add: work:started\n"),
		},
		// V12 fix round 1: Stages may share a status indicator, in any case.
		"two Stages sharing a status": {
			preflightWorkflow: strings.NewReplacer(
				"    profile: quick-reviewer\n", "    profile: quick-reviewer\n    status: {github_label: work:reviewing}\n",
				"    profile: thorough-reviewer\n", "    profile: thorough-reviewer\n    status: {github_label: Work:Reviewing}\n",
			).Replace(twoReviewerDefinition),
		},
		// The labels that were Omnigrex's defaults before V12 are ordinary
		// labels when no indicator declares them (Q32).
		"the former default labels in label actions": {
			preflightWorkflow: parityStage("    profile: developer\n", "    profile: developer\n    on_start:\n      - github_label_add: omnigrex:completed\n      - github_label_remove: omnigrex:human-handoff\n"),
		},
		"another Definition a label continues": {
			".omnigrex/workflows/notes.yaml": `version: 1
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
  notes:
    profile: developer
    instructions: Add release notes to the Change Proposal.
    inputs: [work_item]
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

// V12: a repository that still holds the removed GitHub settings file, valid
// or not, passes: the file is ignored, and the agent-profiles check says so
// as a Notice naming it, after it loaded and qualified the repository's
// Definitions and Agent Profiles as for any repository.
func TestPreflightIgnoresTheRemovedSettingsFileWithANotice(t *testing.T) {
	for name, settings := range map[string]string{
		"a settings file renaming the labels": "version: 1\nlabels:\n  completed: done:shipped\n  human_handoff: work:stuck\n",
		"a settings file that is not YAML":    "version: [1\n",
	} {
		t.Run(name, func(t *testing.T) {
			files := severalReviewerFiles()
			files[preflightSettings] = settings
			state, _, qualified := repositoryPreflight(t, files)
			err := state.checkAgentProfiles(context.Background())
			notice, isNotice := err.(Notice)
			if !isNotice {
				t.Fatalf("agent-profiles check of a repository with %s: error = %v, want a passing Notice", preflightSettings, err)
			}
			if text := string(notice); !strings.Contains(text, preflightSettings) || !strings.Contains(strings.ToLower(text), "ignored") {
				t.Errorf("notice %q does not say that %s is ignored", notice, preflightSettings)
			}
			if len(*qualified) == 0 {
				t.Error("agent-profiles check qualified no repository environment for the repository's Profiles")
			}
		})
	}
	state, _, _ := repositoryPreflight(t, severalReviewerFiles())
	if err := state.checkAgentProfiles(context.Background()); err != nil {
		t.Errorf("agent-profiles check of the same repository without %s: error = %v, want nil and no Notice", preflightSettings, err)
	}
}
