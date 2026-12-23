package configurabletarget_test

// M6 slice P5, a scenario added when P4 merged.
//
// A Planned Issue is opened by the Developer App, and its body carries the
// marker of the source Work Item's github_issue_create action, not of a
// description that github_issue_description_update wrote for the Work Item
// that reads it. The work_item input of a Workflow bound to it later therefore
// attributes the Issue, and so its body, to its opener, which it names as
// Omnigrex, and does not claim that Omnigrex last rewrote a description.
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
		if want := "opened by " + developerBot + " (Omnigrex)"; !strings.Contains(prompt, want) {
			t.Errorf("the Developer's prompt lacks %q for the Planned Issue:\n%s", want, prompt)
		}
		if strings.Contains(prompt, omnigrexDescription) {
			t.Errorf("the Developer's prompt says that Omnigrex rewrote the Planned Issue's description:\n%s", prompt)
		}
	})
}
