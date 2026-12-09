package definition

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"time"
)

const (
	// ChecksRequired is the check selection of the checks that the Change
	// Proposal's base branch requires.
	ChecksRequired = "required"
	// CheckSourceRun selects a check run, and CheckSourceStatus a commit
	// status context.
	CheckSourceRun    = "check"
	CheckSourceStatus = "status"
	// MinChecksDeadline and MaxChecksDeadline bound the deadline of a
	// github_checks Stage, the bounds of the legacy CI timeout.
	MinChecksDeadline = time.Second
	MaxChecksDeadline = 2 * time.Hour
	// MaxCheckNameLength bounds the name of a check selector, in characters.
	MaxCheckNameLength = 256
)

var (
	// checkName is a check run name or commit status context without
	// leading or trailing white space and on one line.
	checkName = regexp.MustCompile(`^\S(?:[^\r\n]*\S)?$`)
	// deadlineDuration is a Go duration of hours, minutes, and seconds.
	deadlineDuration = regexp.MustCompile(`^([0-9]+h)?([0-9]+m)?([0-9]+s)?$`)
)

// CheckSelection is the check selection of a github_checks Stage (Q10).
// Required selects the checks the Change Proposal's base branch requires;
// otherwise Checks lists the explicit selectors in Definition order.
type CheckSelection struct {
	Required bool
	Checks   []CheckSelector
}

// CheckSelector selects a check run or commit status context by Name.
// Source is CheckSourceRun, CheckSourceStatus, or "" for either, and AppID
// names the producing GitHub App, or is 0 for any App. A commit status has
// no App identity, so a selector with an AppID selects check runs only and
// never names CheckSourceStatus (legacy reviewpolicy.Validate).
type CheckSelector struct {
	Name, Source string
	AppID        int64
}

// Checks is the check selection of a github_checks Stage, the zero value for
// an agent Stage.
func (stage Stage) Checks() CheckSelection {
	selection := stage.checks
	selection.Checks = append([]CheckSelector(nil), selection.Checks...)
	return selection
}

// Deadline is the deadline of a github_checks Stage, from the start of its
// activation, and 0 for an agent Stage.
func (stage Stage) Deadline() time.Duration { return stage.deadline }

// The github_checks Stage kind gates the Workflow on the checks of the Work
// Item's Change Proposal head (Q10). It runs no Turn and holds no
// Participant (Q15, Q22): the coordinator polls the selected checks and
// decides the outcome passed, failed, or, when the deadline passes,
// timed_out. Without a timed_out outcome a passed deadline hands the
// Attempt off with cause CHECKS_TIMED_OUT (Q12). The outcomes verify the
// head they evaluated, so their events provide the change_proposal and
// event inputs (Q17), and every trigger must provide the Change Proposal
// whose checks the Stage evaluates. The kind has no activation budget: only
// the events of budgeted Stages activate it, so their budgets bound it
// (Q11).
func init() {
	outcome := func(description string) map[string]any {
		schema := closedObject(map[string]any{
			"ends_attempt": map[string]any{"description": "Whether the outcome moves the Attempt to COMPLETED (Q28).", "type": "boolean"},
			"actions":      actionsSchema("The actions run in order after the coordinator decides the outcome (Q14)."),
		})
		schema["description"] = description
		return schema
	}
	registerStageKind(stageKind{
		name: "github_checks",
		properties: func() map[string]any {
			selector := closedObject(map[string]any{
				"name": map[string]any{
					"description": "The check run name or commit status context.",
					"type":        "string", "minLength": 1, "maxLength": MaxCheckNameLength, "pattern": checkName.String(),
				},
				"source": map[string]any{
					"description": "Whether the selector matches only check runs (check) or only commit statuses (status); either without it.",
					"type":        "string", "enum": []any{CheckSourceRun, CheckSourceStatus},
				},
				"app_id": map[string]any{
					"description": "The ID of the GitHub App that produces the check run; any App without it. A selector with it matches check runs only, and its source cannot be status.",
					"type":        "integer", "minimum": 1,
				},
			}, "name")
			selector["description"] = "One selected check."
			return map[string]any{
				"checks": map[string]any{
					"description": "The checks the Stage evaluates: required, the checks the Change Proposal's base branch requires, or a list of selectors.",
					"oneOf": []any{
						map[string]any{"type": "string", "enum": []any{ChecksRequired}},
						map[string]any{"type": "array", "minItems": 1, "uniqueItems": true, "items": selector},
					},
				},
				"deadline": map[string]any{
					"description": "How long after its activation starts the Stage waits for the selected checks, from 1s to 2h in whole seconds, such as 60m.",
					"type":        "string", "minLength": 2, "pattern": deadlineDuration.String(),
				},
			}
		},
		required: []string{"checks", "deadline"},
		outcomes: func() map[string]any {
			schema := closedObject(map[string]any{
				"passed":    outcome("Every selected check succeeded on the Change Proposal head."),
				"failed":    outcome("A selected check failed on the Change Proposal head."),
				"timed_out": outcome("The deadline passed before the selected checks finished; without it the Attempt moves to Human Handoff with cause CHECKS_TIMED_OUT."),
			}, "passed", "failed")
			schema["description"] = "The outcomes the coordinator decides from its own read of the checks (Q5, Q10)."
			return schema
		},
		outcomesVerifyHead: true,
		triggerInputs:      []string{InputChangeProposal},
		configure: func(stage *Stage, members map[string]any) error {
			switch selection := members["checks"].(type) {
			case string:
				stage.checks.Required = true
			case []any:
				for _, value := range selection {
					selector := value.(map[string]any)
					check := CheckSelector{Name: selector["name"].(string)}
					if source, present := selector["source"]; present {
						check.Source = source.(string)
					}
					if app, present := selector["app_id"]; present {
						id, err := strconv.ParseInt(app.(json.Number).String(), 10, 64)
						if err != nil {
							return fmt.Errorf("the App ID %s of check %s is out of range", app, check.Name)
						}
						check.AppID = id
					}
					stage.checks.Checks = append(stage.checks.Checks, check)
				}
			}
			deadline, err := time.ParseDuration(members["deadline"].(string))
			if err != nil {
				return fmt.Errorf("the deadline %q is not a duration: %w", members["deadline"], err)
			}
			stage.deadline = deadline
			return nil
		},
		validate: func(stage Stage) error {
			if stage.deadline < MinChecksDeadline || stage.deadline > MaxChecksDeadline || stage.deadline%time.Second != 0 {
				return fmt.Errorf("Stage %s: the deadline %s is not whole seconds from %s to %s", stage.name, stage.deadline, MinChecksDeadline, MaxChecksDeadline)
			}
			for _, check := range stage.checks.Checks {
				if check.AppID != 0 && check.Source == CheckSourceStatus {
					return fmt.Errorf("Stage %s: check %s selects a commit status of App %d, but a commit status has no App", stage.name, check.Name, check.AppID)
				}
			}
			return nil
		},
		canonical: func(stage Stage) map[string]any {
			members := map[string]any{"checks": ChecksRequired, "deadline": stage.deadline.String()}
			if !stage.checks.Required {
				checks := make([]any, 0, len(stage.checks.Checks))
				for _, check := range stage.checks.Checks {
					encoded := map[string]any{"name": check.Name}
					if check.Source != "" {
						encoded["source"] = check.Source
					}
					if check.AppID != 0 {
						encoded["app_id"] = check.AppID
					}
					checks = append(checks, encoded)
				}
				members["checks"] = checks
			}
			return members
		},
	})
}
