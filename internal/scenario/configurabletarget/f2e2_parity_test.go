package configurabletarget_test

// Phase-two slice F2e-2 (F2d r1 correctness finding 1, F2d r2 parity note):
// binding and omnigrex doctor share one repository-configuration
// validation, so a binding is rejected exactly for the repositories that
// doctor fails. The validation holds the workflow.started start of every
// Definition, not only of the Workflow being bound: an invalid Definition
// fails the whole load (Q7), so another Definition without a start Stage,
// such as one of github_checks Stages only, rejects every binding of the
// repository, as doctor fails it.
//
// The doctor side of each fixture is
// internal/doctor/preflight_parity_test.go, with the same Definitions;
// TestReservedLabelsRejectTheBinding, TestTheHumanHandoffLabelRejectsTheBinding,
// and TestAnIndicatorConflictRejectsTheBinding are the binding side of the
// label conflicts, which V12 made Definition validation of the declared
// indicators (Q31).

import (
	"slices"
	"strings"
	"testing"
)

// noStartWorkflow is a Definition whose only Stage a label starts.
const noStartWorkflow = `version: 1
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

// checksOnlyWorkflow is a Definition of github_checks Stages only, which a
// push starts.
const checksOnlyWorkflow = `version: 1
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

// Another Definition of the repository with no Stage on workflow.started
// makes the repository's Definitions invalid: binding the walking skeleton
// is rejected, with a report that names the start event and the invalid
// file, and nothing starts.
func TestAnotherDefinitionWithoutAStartRejectsTheBinding(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ path, content string }{
		"a Definition a label starts":        {".omnigrex/workflows/manual.yaml", noStartWorkflow},
		"a Definition of github_checks only": {".omnigrex/workflows/ci.yaml", checksOnlyWorkflow},
	} {
		t.Run(name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				files := workflowFile(walkingSkeleton)
				files[tc.path] = tc.content
				run, maintainer, issue := v2Run(t, target, files)
				scriptProposal(run)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				if admissions := run.Effects().Admissions; len(admissions) != 0 {
					t.Errorf("admissions = %+v, want none", admissions)
				}
				wantOmnigrexMutations(t, run, removal(bindingLabelX), report)
				if body := developerComment(t, run, "workflow.started"); !strings.Contains(body, tc.path) {
					t.Errorf("rejection report %q does not name %s", body, tc.path)
				}
			})
		})
	}
}

// The reverse direction: the repositories doctor passes bind (the doctor
// side is TestPreflightPassesWhatBindingAccepts).
func TestARepositoryDoctorPassesBinds(t *testing.T) {
	t.Parallel()
	renamed := withStates(strings.Replace(walkingSkeleton, "    profile: developer\n",
		"    profile: developer\n    status: {github_label: done:building}\n    on_start:\n      - github_label_add: work:started\n", 1),
		"states:\n  completed: {github_label: done:shipped}\n  human_handoff: {github_label: work:stuck}\n")
	// The labels that were Omnigrex's defaults before V12 are ordinary
	// labels when no indicator declares them (Q32).
	formerDefaults := withStates(strings.Replace(walkingSkeleton, "    profile: developer\n",
		"    profile: developer\n    on_start:\n      - github_label_add: omnigrex:completed\n      - github_label_remove: omnigrex:human-handoff\n", 1), "")
	notes := walkingSkeleton + `  notes:
    profile: developer
    instructions: Add release notes to the Change Proposal.
    inputs: [work_item]
    triggers:
      - github_label: work:notes
    outcomes:
      finished:
        kind: done
`
	for name, files := range map[string]map[string]string{
		"indicators of the repository's own labels": {
			".omnigrex/workflows/x.yaml": renamed,
		},
		"the former default labels in label actions": {
			".omnigrex/workflows/x.yaml": formerDefaults,
		},
		// V12 fix round 1: Stages may share a status indicator, in any case.
		"two Stages sharing a status": {
			".omnigrex/workflows/x.yaml": strings.NewReplacer(
				"    profile: developer\n    instructions: Implement", "    profile: developer\n    status: {github_label: omnigrex:developing}\n    instructions: Implement",
				"    profile: developer\n    instructions: Add release", "    profile: developer\n    status: {github_label: Omnigrex:Developing}\n    instructions: Add release",
			).Replace(notes),
		},
		"another Definition a label continues": {
			".omnigrex/workflows/x.yaml":     walkingSkeleton,
			".omnigrex/workflows/notes.yaml": notes,
		},
	} {
		t.Run(name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				run, maintainer, issue := v2Run(t, target, files)
				scriptProposal(run)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				settle(run)
				if stages := admittedStages(run); !slices.Equal(stages, []string{"development"}) {
					t.Errorf("admitted Stages = %q, want the binding to start development", stages)
				}
			})
		})
	}
}

// F2e-2 r2 integrity nit 3, after V12: an indicator conflict is Definition
// validation of the declared indicators (Q31), so a binding it rejects is
// reported as the invalid Definition, naming its file and the conflicting
// label, as doctor fails it (TestPreflightFailsWhatBindingRejects).
func TestAnIndicatorConflictRejectsTheBinding(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ definition, label string }{
		"a Stage status that is a state indicator": {
			withStates(strings.Replace(walkingSkeleton, "    profile: developer\n", "    profile: developer\n    status: {github_label: Done:Shipped}\n", 1), "states:\n  completed: {github_label: done:shipped}\n"),
			"Done:Shipped",
		},
		"a state sharing a Stage status": {
			withStates(strings.Replace(walkingSkeleton, "    profile: developer\n", "    profile: developer\n    status: {github_label: WORK:BUSY}\n", 1), "states:\n  waiting_for_input: {github_label: work:busy}\n"),
			"WORK:BUSY",
		},
		"two states sharing an indicator": {
			withStates(walkingSkeleton, "states:\n  completed: {github_label: work:idle}\n  waiting_for_input: {github_label: Work:Idle}\n"),
			"Work:Idle",
		},
		"a binding label as an indicator": {
			withStates(walkingSkeleton, "states:\n  completed: {github_label: omnigrex:workflow:done}\n"),
			"omnigrex:workflow:done",
		},
	} {
		t.Run(name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				run, maintainer, issue := v2Run(t, target, workflowFile(tc.definition))
				scriptProposal(run)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				if admissions := run.Effects().Admissions; len(admissions) != 0 {
					t.Errorf("admissions = %+v, want none", admissions)
				}
				wantOmnigrexMutations(t, run, removal(bindingLabelX), report)
				body := developerComment(t, run, ".omnigrex/workflows/x.yaml")
				if !strings.Contains(body, tc.label) {
					t.Errorf("rejection report %q does not name the label %s", body, tc.label)
				}
			})
		})
	}
}
