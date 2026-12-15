package definition

import (
	"errors"
	"fmt"
)

// MaxOutputLength bounds the Stage output of a declaration, in bytes of
// UTF-8 (M6-Q5): about 60,000 characters, so that the rendered output with
// a header and a marker fits a provider's body limit, such as GitHub's
// 65,536 bytes. A longer output is rejected, never cut.
const MaxOutputLength = 60_000

// ErrOutputRequired reports a declaration without a Stage output, or with
// only white space, of an outcome kind that requires one (M6-Q5).
var ErrOutputRequired = errors.New("the outcome kind requires a Stage output")

// OutputTooLargeError reports a Stage output that an action of its declared
// outcome could not publish whole (M6-Q24): rendered by the action, with
// the action's own text, it would take Size bytes where its provider allows
// at most Limit. Action is the action's kind, such as github_comment.
type OutputTooLargeError struct {
	Action      string
	Size, Limit int
}

func (failure OutputTooLargeError) Error() string {
	return fmt.Sprintf("the %s action would publish the Stage output in %d bytes, over its limit of %d bytes", failure.Action, failure.Size, failure.Limit)
}
