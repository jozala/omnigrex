package configurabletarget_test

// M6 slice P5, a scenario added when P4 merged.
//
// Omnigrex creates the planned Work Item. The work_item input of a Workflow that
// a person starts on it later therefore names Omnigrex as its opener, whose
// description it is, and does not claim that Omnigrex rewrote one.
// The template's development instructions, which name the description as
// the requirement also when Omnigrex wrote it (M6-Q16), then apply.

import (
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

func TestPlannedIssueInputSaysOmnigrexOpenedIt(t *testing.T) {
	t.Parallel()
	onReadableTargets(t, func(t *testing.T, target readableTarget) {
		run, maintainer, issue, _ := readableRun(t, target, map[string]string{
			planningTemplate:              readTemplate(t, planningTemplate),
			templateWorkflow:              readTemplate(t, templateWorkflow),
			".omnigrex/team/planner.md":   plannerProfile,
			".omnigrex/team/developer.md": developerProfile,
		})
		run.Script(planner, scriptedagent.FinishWithOutput("planned", planSummary, plan))
		run.AddLabel(maintainer, issue, planningBindingLabel)
		run.Step()
		settle(run)
		created := wantOneIssueCreatedAndLinked(t, run)

		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "Stopping to confirm the plan."))
		run.AddLabel(maintainer, created.Number, templateBindingLabel)
		run.Step()
		settle(run)

		prompt := onlyPrompt(t, profilePrompts(run, baseline.Developer), 0, "Developer")
		if want := "opened by Omnigrex, with the description"; !strings.Contains(prompt, want) {
			t.Errorf("the Developer's prompt lacks %q for the Planned Issue:\n%s", want, prompt)
		}
		if strings.Contains(prompt, omnigrexDescription) {
			t.Errorf("the Developer's prompt says that Omnigrex rewrote the Planned Issue's description:\n%s", prompt)
		}
	})
}
