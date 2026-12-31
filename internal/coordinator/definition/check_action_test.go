package definition_test

import "testing"

func TestDevelopmentTemplatesDeclareCheckAtTheCIGate(t *testing.T) {
	for _, path := range []string{templatePath, plannedTemplatePath, sliceTemplatePath} {
		t.Run(path, func(t *testing.T) {
			parsed := s9Template(t, path)
			ci := s9Stage(t, parsed, "ci", "github_checks", "")
			check := s9Trigger(t, ci, "omnigrex_action", "check")
			if check.Input != "none" || !check.Reactivates.Completed || !check.Reactivates.HumanHandoff {
				t.Errorf("check = %+v, want no input and reactivation from completed and Human Handoff", check)
			}
		})
	}
}
