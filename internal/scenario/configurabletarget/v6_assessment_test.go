package configurabletarget_test

import (
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// declaration-waits-for-assessment (decision 0062): the maintainer's answer
// is delivered to the continued Turn, which opens the Change Proposal and
// declares published without assessing the answer (scriptedagent.Declare,
// which the configurable target binds to complete_stage alone). complete_stage refuses
// the declaration with a tool error and records nothing, so the activation
// keeps working: the Stage status label stays and nothing completes. The
// Turn then assesses the answer with assess_human_input, resolves the
// question, and declares the same outcome again, which is accepted. The
// refusal publishes nothing on GitHub, so the transcript is exactly the
// round trip's.
func TestDeclarationWaitsForTheAssessmentOfTheDeliveredAnswer(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		run, maintainer, issue := v2Run(t, target, workflowFile(clarifyingWorkflow))
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeNeedsInput, baseline.Question))
		run.Script(baseline.Developer,
			scriptedagent.OpenChangeProposal("Add a greeting", "Adds the English greeting requested in the Issue."),
			scriptedagent.Declare(baseline.OutcomePublished, "Added the English greeting."),
			scriptedagent.AssessInput("The maintainer chose English."),
			scriptedagent.Finish(baseline.OutcomePublished, "Added the English greeting."))
		run.AddLabel(maintainer, issue, bindingLabelX)
		run.Step()
		run.Comment(maintainer, issue, baseline.Answer)
		run.Step()

		calls := append(askCalls(baseline.Developer),
			scriptedagent.Call{Profile: baseline.Developer, Tool: "publish_changes", Status: scriptedagent.Succeeded},
			scriptedagent.Call{Profile: baseline.Developer, Tool: "open_pr", Status: scriptedagent.Succeeded},
			scriptedagent.Call{Profile: baseline.Developer, Tool: "complete_stage", Status: scriptedagent.ToolError})
		calls = append(calls, assessCalls(baseline.Developer)...)
		calls = append(calls, scriptedagent.Call{Profile: baseline.Developer, Tool: "complete_stage", Status: scriptedagent.Succeeded})
		wantCalls(t, run, calls...)
		if got, want := v6Scoped(t, "V6 replay", run.Transcript(), nil), v6Scoped(t, "V6 transcript", []byte(v6ClarificationRoundTrip), nil); string(got) != string(want) {
			t.Errorf("transcript with a refused unassessed declaration:\n%s\nwant the round trip's:\n%s", got, want)
		}
		if labels := projectedIssue(t, run.Effects()).Labels; !slices.Equal(labels, []string{completedLabel, bindingLabelX}) {
			t.Errorf("Issue labels = %q, want %s and the binding after the accepted declaration", labels, completedLabel)
		}
		if admissions := run.Effects().Admissions; len(admissions) != 2 {
			t.Errorf("admissions = %+v, want the asking Turn and the one continued Turn: a refused declaration starts no Turn", admissions)
		}
	})
}
