package definition

// ActionComment comments on the Work Item's Issue (Q14).
const ActionComment = "github_comment"

// MaxCommentLength bounds the text of a github_comment action, in
// characters.
const MaxCommentLength = 4096

// The github_comment action posts its text as a comment on the Work Item's
// Issue through the Developer App, with the Omnigrex marker, once.
func init() {
	registerActionKind(actionKind{
		name:      ActionComment,
		ignorable: true,
		value: func() map[string]any {
			return map[string]any{
				"description": "The text of the comment on the Work Item's Issue.",
				"type":        "string", "minLength": 1, "maxLength": MaxCommentLength,
			}
		},
	})
}
