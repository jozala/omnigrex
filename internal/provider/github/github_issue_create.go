package github

import (
	"github.com/jozala/omnigrex/internal/coordinator/definition"
)

// ActionIssueCreate creates a new Issue from the Work Item's Issue (M6-Q10,
// plan section 3.4).
const ActionIssueCreate = "github_issue_create"

// The members of a github_issue_create action besides those of the context
// form: a literal prefix of the new Issue's title, and its labels.
const (
	memberTitlePrefix = "title_prefix"
	memberLabels      = "labels"
)

// MaxTitlePrefixLength bounds the title_prefix of a github_issue_create
// action, in characters.
const MaxTitlePrefixLength = 64

// The github_issue_create action creates an Issue in the Work Item's
// repository through the Developer App: the title of the Work Item's Issue
// after the literal title_prefix, a body of a "Planned in #N" line, the
// action's text, and what of the action context it includes, rendered as
// github_comment renders it, with the Omnigrex marker of its effect, and
// the configured labels. It then comments on the Work Item's Issue with a
// link to the new Issue, so the two link both ways. It starts no Workflow,
// and a retry finds the Issue an earlier try created instead of creating
// another (createIssue). A binding label in its labels fails the
// Definition, as in a label action (validateLabels).
func init() {
	definition.RegisterActionKind(definition.ActionKind{
		Name:      ActionIssueCreate,
		Ignorable: true,
		Context: &definition.ContextForm{
			Description:  "A new Issue created from the Work Item's Issue, linked from it both ways: its body text, or its body text and what of the action context it appends, its title prefix, and its labels (M6-Q10).",
			Object:       "The new Issue's body text, what of the action context it appends, the literal prefix of its title, and its labels.",
			TextOptional: true,
			Members: map[string]func() map[string]any{
				memberTitlePrefix: func() map[string]any {
					return map[string]any{
						"description": "The literal text before the Work Item Issue's title in the new Issue's title.",
						"type":        "string", "minLength": 1, "maxLength": MaxTitlePrefixLength,
					}
				},
				memberLabels: func() map[string]any {
					return map[string]any{
						"description": "The labels of the new Issue. No binding label omnigrex:workflow:<name>: Omnigrex starts no Workflow itself; a human binds the new Issue.",
						"type":        "array", "minItems": 1, "uniqueItems": true,
						"items": definition.LabelSchema("A label of the new Issue."),
					}
				},
			},
		},
		Value: func() map[string]any {
			return map[string]any{
				"description": "The body text of the new Issue.",
				"type":        "string", "minLength": 1, "maxLength": MaxCommentLength,
			}
		},
	})
}
