package github

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	githubapi "github.com/jozala/omnigrex/internal/github"
)

// humanAuthor reports whether user is a human, a GitHub User, and not an
// App or another bot.
func humanAuthor(user githubapi.User) bool {
	return user.Type == "User"
}

// commandEntry renders the comment input: the text that a person gave the
// triggering action, after the command line of a comment or in Omnigrex,
// frozen and bounded at its request.
func commandEntry(command integration.ActionInput) string {
	none, given, whole := "The command comment of %s has no text after its command line.", "The text that %s wrote after the command line", fmt.Sprintf("the whole comment %d", command.Comment)
	if command.Comment == 0 {
		none, given, whole = "%s ran the action without a text.", "The text that %s gave the action", "the whole entry of the action"
	}
	var text strings.Builder
	if strings.TrimSpace(command.Text) == "" {
		fmt.Fprintf(&text, "- "+none+"\n", command.Author)
		return text.String()
	}
	fmt.Fprintf(&text, "- "+given+": %s\n", command.Author, strconv.Quote(command.Text))
	if command.Truncated {
		fmt.Fprintf(&text, "  The text was truncated to its first %d characters; read %s with list_conversation.\n", integration.MaxActionText, whole)
	}
	return text.String()
}
