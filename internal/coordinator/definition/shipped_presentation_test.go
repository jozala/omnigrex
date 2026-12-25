package definition_test

import (
	"maps"
	"strings"
	"testing"
)

// What the shipped Workflows show on a Linked Issue: the label of each state
// and of each Stage while it is active, and the comments of the outcomes. A
// lost label or comment breaks no run, so only this test notices it.
func TestShippedWorkflowsShowTheirProgressOnALinkedIssue(t *testing.T) {
	// A comment is named by its Stage and outcome, with a part of its text and,
	// when it appends the agent's output, the ending "+ output".
	for workflow, want := range map[string]struct{ labels, comments map[string]string }{
		"development": {
			labels: map[string]string{
				"completed": "omnigrex:pr-ready", "human_handoff": "omnigrex:needs-human", "waiting_for_input": "omnigrex:waiting-for-input",
				"stage development": "omnigrex:developing", "stage ci": "omnigrex:waiting-for-ci", "stage ci_fix": "omnigrex:developing",
				"stage review": "omnigrex:reviewing", "stage review_fix": "omnigrex:developing",
			},
		},
		"planned-development": {
			labels: map[string]string{
				"idle": "omnigrex:plan-ready", "completed": "omnigrex:pr-ready", "human_handoff": "omnigrex:needs-human", "waiting_for_input": "omnigrex:waiting-for-input",
				"stage planning": "omnigrex:planning", "stage development": "omnigrex:developing", "stage ci": "omnigrex:waiting-for-ci",
				"stage ci_fix": "omnigrex:developing", "stage review": "omnigrex:reviewing", "stage review_fix": "omnigrex:developing",
			},
			comments: map[string]string{"planning planned": "run the action implement in Omnigrex or, on the Issue, comment /omnigrex implement to start it"},
		},
		"planning": {
			labels:   map[string]string{"human_handoff": "omnigrex:needs-human", "waiting_for_input": "omnigrex:waiting-for-input", "stage planning": "omnigrex:planning"},
			comments: map[string]string{"planning planned": "start the Workflow development on the new Work Item in Omnigrex, or add the label omnigrex:workflow:development to the new Issue"},
		},
		"milestone": {
			labels: map[string]string{
				"human_handoff": "omnigrex:needs-human", "waiting_for_input": "omnigrex:waiting-for-input",
				"stage design": "omnigrex:planning", "stage publish_plan": "omnigrex:publishing", "stage dispatch": "omnigrex:dispatching",
				"stage main_checks": "omnigrex:waiting-for-ci", "stage acceptance": "omnigrex:planning", "stage publish_final": "omnigrex:publishing",
			},
			comments: map[string]string{
				"design designed":       "run the action dispatch in Omnigrex, with any guidance for the Dispatcher as its text, or, on the Issue, comment /omnigrex dispatch",
				"dispatch dispatched":   "The Dispatcher's update on the slices of this milestone. + output",
				"dispatch all_resolved": "Every slice of this milestone is resolved.",
			},
		},
		"slice": {
			labels: map[string]string{
				"human_handoff": "omnigrex:needs-human", "waiting_for_input": "omnigrex:waiting-for-input",
				"stage planning": "omnigrex:planning", "stage atdd": "omnigrex:developing", "stage development": "omnigrex:developing",
				"stage ci": "omnigrex:waiting-for-ci", "stage ci_fix": "omnigrex:developing", "stage integrity_review": "omnigrex:reviewing",
				"stage correctness_review": "omnigrex:reviewing", "stage review_fix": "omnigrex:developing", "stage merge": "omnigrex:merging",
				"stage resolve_conflict": "omnigrex:developing",
			},
			comments: map[string]string{
				"planning planned": "The slice plan. + output",
				"atdd published":   "The integrity review compares the slice's tests with this ATDD commit. + output",
			},
		},
	} {
		t.Run(workflow, func(t *testing.T) {
			parsed := s9Template(t, ".omnigrex/workflows/"+workflow+".yaml")
			labels, comments := map[string]string{}, map[string]string{}
			for _, state := range []string{"idle", "completed", "human_handoff", "waiting_for_input"} {
				if indicator, declared := parsed.StateIndicator(state); declared {
					labels[state] = indicator.Value
				}
			}
			for _, name := range parsed.StageNames() {
				stage, _ := parsed.Stage(name)
				if indicator, declared := stage.Status(); declared {
					labels["stage "+name] = indicator.Value
				}
				for _, outcome := range stage.Outcomes() {
					for _, action := range stage.OutcomeActions(outcome.Name) {
						if action.Kind != "github_comment" {
							continue
						}
						text := action.Value
						if action.IncludeAgentOutput {
							text += " + output"
						}
						comments[name+" "+outcome.Name] += text
					}
				}
			}
			if !maps.Equal(labels, want.labels) {
				t.Errorf("labels = %q, want %q", labels, want.labels)
			}
			if len(comments) != len(want.comments) {
				t.Errorf("comments = %q, want those of %q", comments, want.comments)
			}
			for place, part := range want.comments {
				if !strings.Contains(comments[place], part) {
					t.Errorf("the comment of %s = %q, want it to hold %q", place, comments[place], part)
				}
			}
		})
	}
}
