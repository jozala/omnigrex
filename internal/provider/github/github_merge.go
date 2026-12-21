package github

import (
	"fmt"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	githubapi "github.com/jozala/omnigrex/internal/github"
)

// StageKindMerge is the Stage kind that merges the Work Item's Change
// Proposal (M7-Q25).
const StageKindMerge = "github_merge"

// MergeSettings are the settings of a github_merge Stage (M7-Q26), which
// its kind configures and a Stage holds (definition.Stage.Settings): the
// merge method, merge, squash, or rebase, and the deadline from the start
// of its activation.
type MergeSettings struct {
	Method   string
	Deadline time.Duration
}

// Merge is the settings of a github_merge Stage, the zero value for a Stage
// of another kind.
func Merge(stage definition.Stage) MergeSettings {
	settings, _ := stage.Settings().(MergeSettings)
	return settings
}

// The github_merge Stage kind merges the Work Item's Change Proposal with
// the Developer App (M7-Q25, Q26). The provider evaluates it, as it does
// github_checks, so it runs no Turn and holds no Participant: the
// coordinator polls its evaluation, and the provider merges only the head
// that the Work Item's latest review_approved declaration verified, passing
// that head to GitHub as the expected head, once GitHub has computed the
// Pull Request's mergeability, and deletes the head branch after the merge.
// It decides merged, or conflicted for a Pull Request that conflicts or
// that the comparison of its base branch with the approved head finds
// behind a base branch that requires up-to-date branches; any other
// failure, such as a branch policy that can never be read, hands the
// Attempt off with its cause (M7-Q25). The outcomes verify the
// head they decided on, so their events provide the change_proposal and
// event inputs. Like github_checks, it has no activation budget: only the
// events of budgeted Stages, or human triggers, activate it. Its settings
// are MergeSettings.
func init() {
	outcome := func(description string) map[string]any {
		schema := definition.ClosedObject(map[string]any{
			"ends_attempt": map[string]any{"description": "Whether the outcome moves the Attempt to COMPLETED (Q28).", "type": "boolean"},
			"actions":      definition.ActionsSchema("The actions run in order after the coordinator decides the outcome (Q14)."),
		})
		schema["description"] = description
		return schema
	}
	definition.RegisterStageKind(definition.StageKind{
		Name: StageKindMerge,
		Properties: func() map[string]any {
			return map[string]any{
				"method": map[string]any{
					"description": "How the Change Proposal merges into its base branch: merge, squash, or rebase.",
					"type":        "string", "enum": []any{githubapi.MergeMethodMerge, githubapi.MergeMethodSquash, githubapi.MergeMethodRebase},
				},
				"deadline": map[string]any{
					"description": "How long after its activation starts the Stage waits for GitHub to compute whether the Change Proposal can merge, " +
						"from 1s to 2h in whole seconds, such as 2h.",
					"type": "string", "minLength": 2, "pattern": deadlineDuration.String(),
				},
			}
		},
		Required: []string{"method", "deadline"},
		Outcomes: func() map[string]any {
			schema := definition.ClosedObject(map[string]any{
				"merged":     outcome("The Developer App merged the approved head of the Change Proposal and deleted its head branch."),
				"conflicted": outcome("The Change Proposal conflicts with its base branch, or the comparison of its base branch with the approved head finds it behind a base branch that requires up-to-date branches."),
			}, "merged", "conflicted")
			schema["description"] = "The outcomes the coordinator decides from its own read of the Change Proposal and its merge (M7-Q25)."
			return schema
		},
		OutcomesVerifyHead: func(definition.Stage) bool { return true },
		Evaluated:          true,
		// The merge of a Change Proposal into the default branch closes the
		// Issue that its body references, which must not cancel the Attempt
		// whose merged outcome is still running its actions (M7-Q25).
		ClosingOutcomes:  []string{mergeOutcomeMerged},
		UsesApprovedHead: true,
		Deadline:         func(stage definition.Stage) time.Duration { return Merge(stage).Deadline },
		Configure: func(members map[string]any) (any, error) {
			deadline, err := time.ParseDuration(members["deadline"].(string))
			if err != nil {
				return nil, fmt.Errorf("the deadline %q is not a duration: %w", members["deadline"], err)
			}
			return MergeSettings{Method: members["method"].(string), Deadline: deadline}, nil
		},
		Validate: func(stage definition.Stage) error {
			// A github_merge deadline has the bounds of a github_checks one.
			deadline := Merge(stage).Deadline
			if deadline < MinChecksDeadline || deadline > MaxChecksDeadline || deadline%time.Second != 0 {
				return fmt.Errorf("Stage %s: the deadline %s is not whole seconds from %s to %s", stage.Name(), deadline, MinChecksDeadline, MaxChecksDeadline)
			}
			return nil
		},
		Canonical: func(stage definition.Stage) map[string]any {
			settings := Merge(stage)
			return map[string]any{"method": settings.Method, "deadline": settings.Deadline.String()}
		},
	})
}
