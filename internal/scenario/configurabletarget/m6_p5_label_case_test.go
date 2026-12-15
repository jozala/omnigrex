package configurabletarget_test

import (
	"regexp"
	"strings"
	"testing"
)

// binding-label-in-label-action-rejected in another case (M6-Q10, section
// 3.4): GitHub compares label names without regard to case, so a binding
// label spelt in another case in github_label_add or github_label_remove,
// in an outcome or in on_handoff, fails the Definition and is reported with
// the label as the Definition writes it.
func TestBindingLabelInAnotherCaseInLabelActionRejected(t *testing.T) {
	t.Parallel()
	const binding = "OMNIGREX:Workflow:Development"
	withOutcomeAction := func(action string) string {
		return strings.Replace(planWorkflow, "      needs_input:\n", outcomeIndent8+action+"\n      needs_input:\n", 1)
	}
	for name, invalid := range map[string]string{
		"github_label_add in an outcome":    withOutcomeAction("- github_label_add: " + binding),
		"github_label_remove in an outcome": withOutcomeAction("- github_label_remove: " + binding),
		"github_label_remove in on_handoff": strings.Replace(planWorkflow, "version: 1\n", "version: 1\non_handoff:\n  - github_label_remove: "+binding+"\n", 1),
	} {
		t.Run(name, func(t *testing.T) {
			onReadableTargets(t, func(t *testing.T, target readableTarget) {
				reportedInvalid(t, target, invalid, regexp.MustCompile(regexp.QuoteMeta(binding)))
			})
		})
	}
}
