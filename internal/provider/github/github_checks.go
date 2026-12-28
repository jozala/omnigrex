package github

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
)

// CheckSourceRun selects a check run, and CheckSourceStatus a commit status
// context.
const (
	CheckSourceRun    = "check"
	CheckSourceStatus = "status"
)

// CheckSelection is the check selection of a github_checks Stage (Q10).
// Required selects the checks the evaluated branch requires, the Change
// Proposal's base branch or the default branch; All, only on the default
// branch, selects every check run and commit status of the head and waits
// for every check suite on it (M7-Q75); otherwise Checks lists the explicit
// selectors in Definition order.
type CheckSelection struct {
	Required bool
	All      bool
	Checks   []CheckSelector
}

// CheckSelector selects a check run or commit status context by Name.
// Source is CheckSourceRun, CheckSourceStatus, or "" for either, and AppID
// names the producing GitHub App, or is 0 for any App. A commit status has
// no App identity, so a selector with an AppID selects check runs only and
// never names CheckSourceStatus.
type CheckSelector struct {
	Name, Source string
	AppID        int64
}

// StageKindChecks is the Stage kind that gates the Workflow on the checks
// of the Work Item's Change Proposal head (Q10), or of the default branch's
// head (M7-Q66).
const StageKindChecks = "github_checks"

// ChecksSettings are the settings of a github_checks Stage (Q10), which its
// kind configures and a Stage holds (definition.Stage.Settings): the check
// selection, the deadline from the start of its activation, the
// registration grace it sets, or nil when it sets none (LL10), and whether
// it evaluates the default branch's head instead of the Change Proposal's
// (on: default_branch, M7-Q66).
type ChecksSettings struct {
	Selection       CheckSelection
	Deadline        time.Duration
	Grace           *time.Duration
	OnDefaultBranch bool
}

// Checks is the check selection of a github_checks Stage, the zero value for
// a Stage of another kind.
func Checks(stage definition.Stage) CheckSelection {
	settings, _ := stage.Settings().(ChecksSettings)
	selection := settings.Selection
	selection.Checks = append([]CheckSelector(nil), selection.Checks...)
	return selection
}

// Deadline is the deadline of a github_checks Stage, from the start of its
// activation (definition.Stage.Deadline), and 0 for a Stage of another kind.
func Deadline(stage definition.Stage) time.Duration {
	settings, _ := stage.Settings().(ChecksSettings)
	return settings.Deadline
}

// OnDefaultBranch reports a github_checks Stage that evaluates the checks of
// the default branch's head, read when its activation starts, instead of the
// Change Proposal's (on: default_branch, M7-Q66).
func OnDefaultBranch(stage definition.Stage) bool {
	settings, _ := stage.Settings().(ChecksSettings)
	return settings.OnDefaultBranch
}

// Grace is the registration grace of a github_checks Stage (LL10): its
// registration_grace, or RegistrationGrace when it sets none, and 0 for a
// Stage of another kind.
func Grace(stage definition.Stage) time.Duration {
	settings, checks := stage.Settings().(ChecksSettings)
	switch {
	case !checks:
		return 0
	case settings.Grace == nil:
		return RegistrationGrace
	}
	return *settings.Grace
}

const (
	// ChecksRequired is the check selection of the checks that the
	// evaluated branch requires.
	ChecksRequired = "required"
	// ChecksAll is the check selection of every check of the default
	// branch's head (M7-Q75).
	ChecksAll = "all"
	// ChecksOnDefaultBranch is the value of on of a github_checks Stage that
	// evaluates the default branch's head (M7-Q66).
	ChecksOnDefaultBranch = "default_branch"
	// MinChecksDeadline and MaxChecksDeadline bound the deadline of a
	// github_checks Stage, the bounds of the legacy CI timeout;
	// MaxDefaultBranchChecksDeadline bounds it with on: default_branch,
	// whose checks include deployments that run only there (M7-Q76).
	MinChecksDeadline              = time.Second
	MaxChecksDeadline              = 2 * time.Hour
	MaxDefaultBranchChecksDeadline = 6 * time.Hour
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

// The github_checks Stage kind gates the Workflow on the checks of the Work
// Item's Change Proposal head (Q10). The provider evaluates it, so it runs
// no Turn and holds no Participant (Q15, Q22): the coordinator polls its
// evaluation, and the provider reads the selected checks and decides the
// outcome passed, failed, or, when the deadline passes, timed_out. Without a timed_out outcome a passed deadline hands the
// Attempt off with cause CHECKS_TIMED_OUT (Q12). The outcomes verify the
// head they evaluated, so their events provide the change_proposal and
// event inputs (Q17), and every trigger must provide the Change Proposal
// whose checks the Stage evaluates. The kind has no activation budget: only
// the events of budgeted Stages activate it, so their budgets bound it
// (Q11). A required selection passes on a base branch that requires no
// check only once its registration grace has passed (LL10). Its settings are
// ChecksSettings.
//
// With on: default_branch, a Stage evaluates the default branch's head,
// read when its activation starts, instead of the Change Proposal's, so a
// Work Item without a Change Proposal may run it: its triggers need provide
// no Change Proposal, though only the events of budgeted Stages may still
// activate it (definition.StageKind.AgentEventsOnly, plan section 3.14),
// and its outcomes verify no Change Proposal head, so their events provide
// the event input only. Such a Stage may select
// checks: all, and its deadline may reach 6h (M7-Q66, Q75, Q76).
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
		Name: StageKindChecks,
		Properties: func() map[string]any {
			selector := definition.ClosedObject(map[string]any{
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
				"on": map[string]any{
					"description": "default_branch evaluates the checks of the default branch's head, read when the activation starts, instead of the Change Proposal's.",
					"type":        "string", "enum": []any{ChecksOnDefaultBranch},
				},
				"checks": map[string]any{
					"description": "The checks the Stage evaluates: required, the checks the evaluated branch requires; all, with on: default_branch, " +
						"every check run and commit status of the head once every check suite on it has completed; or a list of selectors.",
					"oneOf": []any{
						map[string]any{"type": "string", "enum": []any{ChecksRequired, ChecksAll}},
						map[string]any{"type": "array", "minItems": 1, "uniqueItems": true, "items": selector},
					},
				},
				"deadline": map[string]any{
					"description": "How long after its activation starts the Stage waits for the selected checks, from 1s to 2h, or to 6h with on: default_branch, in whole seconds, such as 60m.",
					"type":        "string", "minLength": 2, "pattern": deadlineDuration.String(),
				},
				"registration_grace": map[string]any{
					"description": "With checks: required, how long after the evaluation of a head starts the Stage waits for the branch's required checks to appear " +
						"before it passes a branch that requires none, and with checks: all, how long it waits for a check to appear before it passes a head without any, " +
						"shorter than the deadline in whole seconds, such as 3m; 1m without it.",
					"type": "string", "minLength": 2, "pattern": deadlineDuration.String(),
				},
			}
		},
		Required: []string{"checks", "deadline"},
		Outcomes: func() map[string]any {
			schema := definition.ClosedObject(map[string]any{
				"passed":    outcome("Every selected check succeeded on the evaluated head."),
				"failed":    outcome("A selected check failed on the evaluated head."),
				"timed_out": outcome("The deadline passed before the selected checks finished; without it the Attempt moves to Human Handoff with cause CHECKS_TIMED_OUT."),
			}, "passed", "failed")
			schema["description"] = "The outcomes the coordinator decides from its own read of the checks (Q5, Q10)."
			return schema
		},
		OutcomesVerifyHead: func(stage definition.Stage) bool { return !OnDefaultBranch(stage) },
		TriggerInputs: func(stage definition.Stage) []string {
			if OnDefaultBranch(stage) {
				return nil
			}
			return []string{definition.InputChangeProposal}
		},
		AgentEventsOnly: OnDefaultBranch,
		Evaluated:       true,
		WaitsForChecks:  func(definition.Stage) bool { return true },
		Deadline:        Deadline,
		Configure: func(members map[string]any) (any, error) {
			settings := ChecksSettings{OnDefaultBranch: members["on"] == ChecksOnDefaultBranch}
			switch selection := members["checks"].(type) {
			case string:
				settings.Selection.Required = selection == ChecksRequired
				settings.Selection.All = selection == ChecksAll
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
							return nil, fmt.Errorf("the App ID %s of check %s is out of range", app, check.Name)
						}
						check.AppID = id
					}
					settings.Selection.Checks = append(settings.Selection.Checks, check)
				}
			}
			deadline, err := time.ParseDuration(members["deadline"].(string))
			if err != nil {
				return nil, fmt.Errorf("the deadline %q is not a duration: %w", members["deadline"], err)
			}
			settings.Deadline = deadline
			if grace, present := members["registration_grace"]; present {
				parsed, err := time.ParseDuration(grace.(string))
				if err != nil {
					return nil, fmt.Errorf("the registration grace %q is not a duration: %w", grace, err)
				}
				settings.Grace = &parsed
			}
			return settings, nil
		},
		Validate: func(stage definition.Stage) error {
			settings, _ := stage.Settings().(ChecksSettings)
			deadline, longest := Deadline(stage), MaxChecksDeadline
			if settings.OnDefaultBranch {
				longest = MaxDefaultBranchChecksDeadline
			}
			if deadline < MinChecksDeadline || deadline > longest || deadline%time.Second != 0 {
				on := ""
				if settings.OnDefaultBranch {
					on = " on the default branch"
				}
				return fmt.Errorf("Stage %s: the deadline %s is not whole seconds from %s to %s%s", stage.Name(), deadline, MinChecksDeadline, longest, on)
			}
			if settings.Selection.All && !settings.OnDefaultBranch {
				return fmt.Errorf("Stage %s: checks: %s selects every check of the default branch's head, so it needs on: %s", stage.Name(), ChecksAll, ChecksOnDefaultBranch)
			}
			if settings.Grace != nil {
				switch grace := *settings.Grace; {
				case grace <= 0:
					return fmt.Errorf("Stage %s: the registration grace %s is not positive", stage.Name(), grace)
				case !settings.Selection.Required && !settings.Selection.All:
					return fmt.Errorf("Stage %s: a registration grace applies only to the required checks or to all checks, not to a list of selectors", stage.Name())
				case grace >= deadline:
					return fmt.Errorf("Stage %s: the registration grace %s is not shorter than the deadline %s", stage.Name(), grace, deadline)
				}
			}
			for _, check := range Checks(stage).Checks {
				if check.AppID != 0 && check.Source == CheckSourceStatus {
					return fmt.Errorf("Stage %s: check %s selects a commit status of App %d, but a commit status has no App", stage.Name(), check.Name, check.AppID)
				}
			}
			return nil
		},
		Canonical: func(stage definition.Stage) map[string]any {
			selection := Checks(stage)
			members := map[string]any{"checks": ChecksRequired, "deadline": Deadline(stage).String()}
			if OnDefaultBranch(stage) {
				members["on"] = ChecksOnDefaultBranch
			}
			switch {
			case selection.Required:
			case selection.All:
				members["checks"] = ChecksAll
			default:
				checks := make([]any, 0, len(selection.Checks))
				for _, check := range selection.Checks {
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
			if settings, _ := stage.Settings().(ChecksSettings); settings.Grace != nil {
				members["registration_grace"] = settings.Grace.String()
			}
			return members
		},
	})
}
