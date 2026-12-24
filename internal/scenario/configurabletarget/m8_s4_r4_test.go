package configurabletarget_test

// M8 slice S4, nits of its last review: a declared action with the name of a
// built-in one, and a text of exactly the bound.

import (
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// declaredResumeWorkflow is resumableWorkflow with an action of its own that is
// named resume and continues a Human Handoff in another Stage.
const declaredResumeWorkflow = resumableWorkflow + `  again:
    profile: developer
    instructions: Look at the Work Item again.
    inputs: []
    triggers:
      - omnigrex_action: resume
        description: Look at the Work Item again.
        reactivates: [human_handoff]
    outcomes:
      blocked:
        kind: blocked
`

// declared-resume-beside-the-built-in-one (UI-Q12): a Workflow declares an
// action named resume. The key of one action used for the other never returns
// the first one's result: each acts for its own person and starts its own
// Stage.
func TestADeclaredResumeIsAnotherActionThanTheBuiltInOne(t *testing.T) {
	t.Parallel()
	declared := func(by configurabletarget.Person, key string) configurabletarget.HumanAction {
		return configurabletarget.HumanAction{Kind: configurabletarget.ActionDeclared, Name: "resume", By: by, Key: key}
	}
	builtIn := func(by configurabletarget.Person, key string) configurabletarget.HumanAction {
		return configurabletarget.HumanAction{Kind: configurabletarget.ActionResume, By: by, Key: key}
	}
	for name, order := range map[string]struct {
		first, second func(by configurabletarget.Person, key string) configurabletarget.HumanAction
		stages        [2]string
	}{
		"declared-first": {declared, builtIn, [2]string{"again", "again"}},
		"built-in-first": {builtIn, declared, [2]string{"development", "again"}},
	} {
		actionScenario(t, "declared-resume-beside-the-built-in-one/"+name, workflowFile(declaredResumeWorkflow), func(t *testing.T, run *actionRun) {
			blocked := func() {
				run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "The file name needs a decision."))
			}
			run.begin(scriptedagent.Finish(baseline.OutcomeBlocked, "The file name needs a decision."))
			run.inState(1, repository.AttemptHumanHandoff)
			key := run.seen("resume").Key
			blocked()
			run.starts("the first resume", func() { run.accepted(order.first(ala, key), ala) }, order.stages[0])
			run.inState(2, repository.AttemptHumanHandoff)
			blocked()
			run.starts("the other resume with the same key", func() { run.accepted(order.second(jan, key), jan) }, order.stages[1])
			run.inState(3, repository.AttemptHumanHandoff)
			run.starts("both again", func() {
				run.accepted(order.first(jan, key), ala)
				run.accepted(order.second(ala, key), jan)
			})
		})
	}
}

// text-of-exactly-the-bound: the agent gets a text of as many characters as an
// action's text may have whole, without a word that it was cut, and one with a
// character more cut to the bound, and is told so.
func TestATextOfExactlyTheBoundIsNotCut(t *testing.T) {
	t.Parallel()
	workflow := strings.Replace(actionsWorkflow, "    instructions: Polish the greeting.\n    inputs: [work_item]\n", "    instructions: Polish the greeting.\n    inputs: [{comment: {optional: true}}]\n", 1)
	actionScenario(t, "text-of-exactly-the-bound", workflowFile(workflow), func(t *testing.T, run *actionRun) {
		run.begin(scriptedagent.Finish("looked", "Looked at the greeting."))
		whole := strings.Repeat("ż", integration.MaxActionText)
		for text, cut := range map[string]bool{whole: false, whole + "x": true} {
			run.looks()
			run.starts("polish with a text", func() { run.accepted(clicked("polish", ala, run.seen("polish").Key, text), ala) }, "polish")
			prompt := run.latestPrompt()
			if line := `- The text that Ala Nowak gave the action: "` + whole + "\"\n"; !strings.Contains(prompt, line) {
				t.Errorf("the prompt lacks the first %d characters of the text of %d", integration.MaxActionText, len([]rune(text)))
			}
			if told := strings.Contains(prompt, "The text was truncated"); told != cut {
				t.Errorf("the prompt says that a text of %d characters was truncated: %t, want %t", len([]rune(text)), told, cut)
			}
		}
	})
}
