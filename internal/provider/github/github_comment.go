package github

import "github.com/jozala/omnigrex/internal/coordinator/definition"

// ActionComment comments on the Work Item's Issue (Q14).
const ActionComment = "github_comment"

// MaxCommentLength bounds the text of a github_comment action, in
// characters.
const MaxCommentLength = 4096

// The github_comment action posts its text as a comment on the Work Item's
// Issue through the Developer App, with the Omnigrex marker, once. Its
// object form appends what of the action context it includes (Q14): the
// agent's output and the explained Human Handoff cause, rendered as quoted
// text that the provider neutralizes and bounds (renderComment).
func init() {
	definition.RegisterActionKind(definition.ActionKind{
		Name:      ActionComment,
		Ignorable: true,
		Context: &definition.ContextForm{
			Description: "The comment on the Work Item's Issue: its text, or its text with what of the action context it appends (Q14).",
			Object:      "The text of the comment and what of the action context it appends.",
		},
		Value: func() map[string]any {
			return map[string]any{
				"description": "The text of the comment on the Work Item's Issue.",
				"type":        "string", "minLength": 1, "maxLength": MaxCommentLength,
			}
		},
	})
}
