package configurabletarget_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// GitHub lists a head's check runs at most 100 at a time and links the next
// page by the repository's ID. The ci Stage reads every page, so a selected
// or required check reported after 100 others still decides it, instead of
// the Stage waiting for it until its deadline.

// reportNoise reports 100 passing check runs that ci does not select on the
// Change Proposal head, so the checks reported after them are on the
// second page.
func reportNoise(t *testing.T, run *scenario.Run) {
	t.Helper()
	head := proposalHead(t, run)
	for i := range 100 {
		run.SetCheckRun(head, fmt.Sprintf("lint-%03d", i), "completed", "success")
	}
}

func TestASelectedCheckAfter100OthersPassesTheGate(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, v3Files(v4Workflow))
		scriptProposal(run)
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "CI passed and the greeting is right."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		reportNoise(t, run)
		reportCheck(t, run, baseline.CheckName, "completed", "success")
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
			t.Fatalf("admitted Stages after the selected check passed as the 101st check run = %q, want review", stages)
		}
	})
}

func TestRequiredChecksAfter100OthersPassTheGate(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run := requiredRun(t, target)
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "CI passed and the greeting is right."))
		reportNoise(t, run)
		run.SetCheckRun(proposalHead(t, run), baseline.CheckName, "completed", "success")
		reportCheck(t, run, "e2e", "completed", "success")
		if stages := admittedStages(run); !slices.Equal(stages, []string{"development", "review"}) {
			t.Fatalf("admitted Stages after the required checks passed as the 101st and 102nd check runs = %q, want review", stages)
		}
	})
}
