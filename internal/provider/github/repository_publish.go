package github

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	githubapi "github.com/jozala/omnigrex/internal/github"
)

// StageKindPublish is the Stage kind that publishes an Omnigrex-held plan
// into a Side Pull Request (M7-Q43, Q54).
const StageKindPublish = "repository_publish"

// The placeholders of a repository_publish Stage's path and message
// (M7-Q43, UI-Q32): the references of the Work Item and of its Source Work
// Item, such as w-12 (branchName), and the number of the published plan
// revision.
const (
	placeholderWorkItem       = "work_item"
	placeholderSourceWorkItem = "source_work_item"
	placeholderRevision       = "revision"
)

const (
	// publishWriteDeadline is the deadline of a repository_publish
	// activation without merge, from its start: how long it retries a
	// write that GitHub failed for now before it hands off.
	publishWriteDeadline = 15 * time.Minute
	// maxPublishTemplate bounds a repository_publish Stage's path and
	// message, in characters, as JSON Schema's maxLength counts them.
	maxPublishTemplate = 1024
)

// placeholder is one placeholder of a path or message template, such as
// {work_item}.
var placeholder = regexp.MustCompile(`\{[^{}]*\}`)

// closingReference is a GitHub closing keyword followed by an Issue
// reference, #N, owner/repository#N, or an Issue or Pull Request URL,
// which closes that Issue when a commit with it reaches the default branch,
// as a Side Pull Request's commit does.
var closingReference = regexp.MustCompile(`(?i)\b(close[sd]?|fix(e[sd])?|resolve[sd]?)\b\s*:?\s*(#\d|[\w.-]+/[\w.-]+#\d|https?://\S+/(issues|pull)/\d)`)

// PublishSettings are the settings of a repository_publish Stage (M7-Q43,
// Q54), which its kind configures and a Stage holds: the Omnigrex-held plan
// it publishes, definition.DocumentPlan or definition.DocumentPinnedPlan,
// the path and the commit message templates, and Merge, nil when a human
// merges the Side Pull Request.
type PublishSettings struct {
	Document, Path, Message string
	Merge                   *MergeSettings
}

// Publish is the settings of a repository_publish Stage, the zero value for
// a Stage of another kind.
func Publish(stage definition.Stage) PublishSettings {
	settings, _ := stage.Settings().(PublishSettings)
	return settings
}

// sidePullRequestBranchPrefix starts the branches of Side Pull Requests,
// outside the Work Items' branches (branch): git cannot hold a branch under
// omnigrex/w-<number> beside the Change Proposal branch itself.
const sidePullRequestBranchPrefix = "omnigrex/publish/"

// SidePullRequestBranch is the branch of the Side Pull Requests that the
// repository_publish Stage stage of the Work Item of number opens (M7-Q54,
// amended during S7; UI-Q32). It is never the Work Item's branch (branch)
// nor under it, so no Change Proposal read, push trigger,
// or adoption finds it, and git holds both.
func SidePullRequestBranch(number int64, stage string) string {
	return sidePullRequestBranchPrefix + branchName(number) + "/" + stage
}

// renderPublishTemplate replaces each placeholder of template with its
// value in values, or reports the first placeholder that values lacks.
func renderPublishTemplate(template string, values map[string]string) (string, error) {
	var missing string
	rendered := placeholder.ReplaceAllStringFunc(template, func(found string) string {
		name := strings.Trim(found, "{}")
		value, known := values[name]
		if !known && missing == "" {
			missing = found
		}
		return value
	})
	if missing != "" {
		return "", fmt.Errorf("the placeholder %s has no value here", missing)
	}
	return rendered, nil
}

// validPublishPath reports why path, a rendered path of a repository_publish
// Stage, is no file path in the repository that the Stage may write, or ""
// when it is one.
func validPublishPath(path string) string {
	if !githubapi.ValidRepositoryPath(path) {
		return "it is not a relative file path in the repository"
	}
	for _, segment := range strings.Split(path, "/") {
		if strings.EqualFold(segment, ".git") {
			return "it names a .git directory"
		}
	}
	return ""
}

// The repository_publish Stage kind writes an Omnigrex-held plan, the Work
// Item's own latest plan revision or its nearest Pinned plan, verbatim to
// path with message, on its own branch with the Developer App, and opens or
// updates a Side Pull Request with its own marker, which is never the Work
// Item's Change Proposal (M7-Q43, Q54). The provider evaluates it, as it
// does github_merge, so it runs no Turn and holds no Participant. With
// merge, it waits for the base branch's required checks and mergeability,
// merges only the head it pushed, and deletes the branch; without it, it
// ends once the Side Pull Request is open. Its one outcome is published,
// whose revision of the Work Item's own plan becomes its current plan
// (M7-Q68). Like github_merge, it has no activation budget: only the events
// of budgeted Stages, or human triggers, activate it.
func init() {
	definition.RegisterStageKind(definition.StageKind{
		Name: StageKindPublish,
		Properties: func() map[string]any {
			return map[string]any{
				"document": map[string]any{
					"description": "The Omnigrex-held plan to publish: plan, the Work Item's own latest plan revision, or pinned_plan, its nearest Pinned plan.",
					"type":        "string", "enum": []any{definition.DocumentPlan, definition.DocumentPinnedPlan},
				},
				"path": map[string]any{
					"description": "The repository file the plan is written to, such as docs/plans/milestone-{work_item}.md, with the placeholders {work_item}, {source_work_item}, and {revision}.",
					"type":        "string", "minLength": 1, "maxLength": maxPublishTemplate,
				},
				"message": map[string]any{
					"description": "The commit message and Side Pull Request title, with the placeholders {work_item}, {source_work_item}, and {revision}.",
					"type":        "string", "minLength": 1, "maxLength": maxPublishTemplate,
				},
				"merge": definition.ClosedObject(map[string]any{
					"method": map[string]any{
						"description": "How the Side Pull Request merges into the default branch: merge, squash, or rebase.",
						"type":        "string", "enum": []any{githubapi.MergeMethodMerge, githubapi.MergeMethodSquash, githubapi.MergeMethodRebase},
					},
					"deadline": map[string]any{
						"description": "How long after its activation starts the Stage waits for the required checks and the mergeability of the Side Pull Request, " +
							"from 1s to 2h in whole seconds, such as 2h.",
						"type": "string", "minLength": 2, "pattern": deadlineDuration.String(),
					},
				}, "method", "deadline"),
			}
		},
		Required: []string{"document", "path", "message"},
		Outcomes: func() map[string]any {
			outcome := definition.ClosedObject(map[string]any{
				"ends_attempt": map[string]any{"description": "Whether the outcome moves the Attempt to COMPLETED (Q28).", "type": "boolean"},
				"actions":      definition.ActionsSchema("The actions run in order after the coordinator decides the outcome (Q14)."),
			})
			outcome["description"] = "The plan was published: the Side Pull Request was merged with merge, and opened or updated without it."
			schema := definition.ClosedObject(map[string]any{"published": outcome}, "published")
			schema["description"] = "The outcome the coordinator decides from its own writes and reads of the Side Pull Request (M7-Q54)."
			return schema
		},
		Evaluated: true,
		Publishes: func(stage definition.Stage) string { return Publish(stage).Document },
		Deadline: func(stage definition.Stage) time.Duration {
			if merge := Publish(stage).Merge; merge != nil {
				return merge.Deadline
			}
			return publishWriteDeadline
		},
		Configure: func(members map[string]any) (any, error) {
			settings := PublishSettings{Document: members["document"].(string), Path: members["path"].(string), Message: members["message"].(string)}
			if merge, found := members["merge"].(map[string]any); found {
				deadline, err := time.ParseDuration(merge["deadline"].(string))
				if err != nil {
					return nil, fmt.Errorf("the deadline %q is not a duration: %w", merge["deadline"], err)
				}
				settings.Merge = &MergeSettings{Method: merge["method"].(string), Deadline: deadline}
			}
			return settings, nil
		},
		Validate: func(stage definition.Stage) error {
			settings := Publish(stage)
			sample := map[string]string{placeholderWorkItem: branchName(1), placeholderSourceWorkItem: branchName(1), placeholderRevision: "1"}
			path, err := renderPublishTemplate(settings.Path, sample)
			if err != nil {
				return fmt.Errorf("Stage %s: the path %q uses an unknown placeholder; use {work_item}, {source_work_item}, or {revision}", stage.Name(), settings.Path)
			}
			if reason := validPublishPath(path); reason != "" {
				return fmt.Errorf("Stage %s: the path %q is invalid: %s", stage.Name(), settings.Path, reason)
			}
			message, err := renderPublishTemplate(settings.Message, sample)
			if err != nil {
				return fmt.Errorf("Stage %s: the message %q uses an unknown placeholder; use {work_item}, {source_work_item}, or {revision}", stage.Name(), settings.Message)
			}
			if strings.TrimSpace(message) == "" {
				return fmt.Errorf("Stage %s: the message is blank", stage.Name())
			}
			if reference := closingReference.FindString(message); reference != "" {
				return fmt.Errorf("Stage %s: the message %q holds the closing reference %q, which would close that Issue when the plan reaches the default branch; reword it, such as \"Add the plan for {work_item}\"",
					stage.Name(), settings.Message, reference)
			}
			if merge := settings.Merge; merge != nil && (merge.Deadline < MinChecksDeadline || merge.Deadline > MaxChecksDeadline || merge.Deadline%time.Second != 0) {
				return fmt.Errorf("Stage %s: the merge deadline %s is not whole seconds from %s to %s", stage.Name(), merge.Deadline, MinChecksDeadline, MaxChecksDeadline)
			}
			return nil
		},
		Canonical: func(stage definition.Stage) map[string]any {
			settings := Publish(stage)
			canonical := map[string]any{"document": settings.Document, "path": settings.Path, "message": settings.Message}
			if merge := settings.Merge; merge != nil {
				canonical["merge"] = map[string]any{"method": merge.Method, "deadline": merge.Deadline.String()}
			}
			return canonical
		},
	})
}
