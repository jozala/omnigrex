package configurabletarget_test

// Phase-two slice F2e-3b, LL10 (plan section 3.15): a github_checks Stage's
// registration_grace replaces the one-minute default in the evaluation. ci
// selects the required checks of a base branch that requires none, and the
// published head's one check run has already succeeded (requiredNoneRun's
// setup, v4_r1_test.go): with registration_grace 3m, ci still waits at
// T0+2m50s, past the default grace, and passes once three minutes have
// passed since the evaluation of the head started.

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

func TestTheStagesRegistrationGraceReplacesTheDefault(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		required := strings.Replace(v4Workflow, "    checks:\n      - name: ci\n", requiredChecks, 1)
		required = strings.Replace(required, "    deadline: 60m\n", "    deadline: 60m\n    registration_grace: 3m\n", 1)
		if !strings.Contains(required, "registration_grace: 3m") || !strings.Contains(required, requiredChecks) {
			t.Fatalf("the CI gate fixture changed:\n%s", required)
		}
		run, maintainer, issue := v2Run(t, target, v3Files(required))
		scriptProposal(run)
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "CI passed and the greeting is right."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development"}) {
			t.Fatalf("admitted Stages after the binding = %q, want development: the Definition with registration_grace must load", stages)
		}
		run.SetCheckRun(proposalHead(t, run), baseline.CheckName, "completed", "success")
		// Polls at T0+50s, 80s, ..., 170s: past the default grace from
		// T0+80s on, within the Stage's three minutes.
		run.AdvanceClock(20 * time.Second)
		for elapsed := 50 * time.Second; elapsed < 3*time.Minute; elapsed += 30 * time.Second {
			run.AdvanceClock(30 * time.Second)
			run.Step()
			if stages := admittedStages(run); !slices.Equal(stages, []string{"development"}) {
				t.Fatalf("admitted Stages at T0+%s, within the Stage's 3m registration grace = %q, want only development", elapsed, stages)
			}
		}
		// T0+200s: the Stage's grace has passed.
		run.AdvanceClock(30 * time.Second)
		run.Step()
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
			t.Fatalf("admitted Stages after the Stage's 3m registration grace = %q, want review", stages)
		}
	})
}
