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
// internal/doctor/preflight_parity_test.go, with the same Definitions and
// settings; TestReservedLabelsRejectTheBinding and
// TestTheHumanHandoffLabelRejectsTheBinding are the binding side of the
// label conflicts.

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
    inputs: [issue]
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
	renamed := strings.Replace(walkingSkeleton, "    profile: developer\n",
		"    profile: developer\n    status_label: done:building\n    on_start:\n      - github_label_add: work:started\n", 1)
	notes := walkingSkeleton + `  notes:
    profile: developer
    instructions: Add release notes to the Change Proposal.
    inputs: [issue]
    triggers:
      - github_label: work:notes
    outcomes:
      finished:
        kind: done
`
	for name, files := range map[string]map[string]string{
		"a settings file renaming both labels": {
			".omnigrex/workflows/x.yaml": renamed,
			settingsFile:                 "version: 1\nlabels:\n  completed: done:shipped\n  human_handoff: work:stuck\n",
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

// F2e-2 r2 integrity nit 3: a binding that the GitHub settings file or a
// label conflict rejects is reported as that, naming the settings file and
// the label, not as Workflow Definitions that do not load: the Definitions
// are fine.
func TestARepositoryConfigurationFailureIsReportedAsSuch(t *testing.T) {
	conflicting := strings.Replace(walkingSkeleton, "    profile: developer\n", "    profile: developer\n    status_label: done:shipped\n", 1)
	for name, tc := range map[string]struct {
		definition, settings string
		names                []string
	}{
		"a settings file that is not YAML":        {walkingSkeleton, "version: [1\n", []string{settingsFile}},
		"a Definition naming the COMPLETED label": {conflicting, "version: 1\nlabels:\n  completed: done:shipped\n", []string{settingsFile, "done:shipped"}},
	} {
		t.Run(name, func(t *testing.T) {
			onTargets(t, func(t *testing.T, target newTarget) {
				files := workflowFile(tc.definition)
				files[settingsFile] = tc.settings
				run, maintainer, issue := v2Run(t, target, files)
				scriptProposal(run)
				run.AddLabel(maintainer, issue, bindingLabelX)
				run.Step()
				wantOmnigrexMutations(t, run, removal(bindingLabelX), report)
				body := developerComment(t, run, settingsFile)
				for _, named := range tc.names {
					if !strings.Contains(body, named) {
						t.Errorf("rejection report %q does not name %s", body, named)
					}
				}
				if strings.Contains(body, "Workflow Definitions") {
					t.Errorf("rejection report %q blames the Workflow Definitions, want the repository configuration named as the cause", body)
				}
			})
		})
	}
}
