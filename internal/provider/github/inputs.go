package github

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/github/webhook"
)

// MaxCommandText bounds, in characters, the text after a command's line, which
// the trigger input freezes and a Turn's prompt inlines (Q17). A longer text is
// cut from its end, and the prompt names the MCP tool that reads the rest.
const MaxCommandText = 4000

// TriggerInput is the GitHub provider's record of what a trigger
// occurrence supplies to the inputs of the Stage it activates
// (integration.Trigger.Input), frozen with the activation's request: the
// command of a github_command trigger, with the text after its line.
type TriggerInput struct {
	Command *CommandInput `json:"command,omitempty"`
}

// CommandInput is a trigger command's comment: its ID, its author's login,
// and the text after its command line, bounded to MaxCommandText
// characters, with Truncated set when it was cut.
type CommandInput struct {
	Comment   int64  `json:"comment"`
	Author    string `json:"author"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated,omitempty"`
}

// DecodeTriggerInput decodes the provider's trigger input, or the zero
// TriggerInput for none.
func DecodeTriggerInput(raw json.RawMessage) (TriggerInput, error) {
	var input TriggerInput
	if len(raw) == 0 {
		return input, nil
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return TriggerInput{}, fmt.Errorf("decode the GitHub trigger input: %w", err)
	}
	return input, nil
}

// commandInput is the trigger input of a trigger command: the text after
// its command line, bounded (Q17), and its author.
func commandInput(command webhook.Command, author string) (json.RawMessage, error) {
	text, truncated := truncate(command.Text, MaxCommandText)
	return json.Marshal(TriggerInput{Command: &CommandInput{Comment: command.Comment, Author: author, Text: text, Truncated: truncated}})
}

// truncate cuts text to its first limit characters and reports whether it
// cut any.
func truncate(text string, limit int) (string, bool) {
	runes := []rune(text)
	if len(runes) <= limit {
		return text, false
	}
	return string(runes[:limit]), true
}

// humanAuthor reports whether user is a human, a GitHub User, and not an
// App or another bot.
func humanAuthor(user githubapi.User) bool {
	return user.Type == "User"
}

// commandEntry renders the comment input: the text after the triggering
// command's line, frozen and bounded at its request.
func commandEntry(command CommandInput) string {
	var text strings.Builder
	if strings.TrimSpace(command.Text) == "" {
		fmt.Fprintf(&text, "- The command comment of %s has no text after its command line.\n", command.Author)
		return text.String()
	}
	fmt.Fprintf(&text, "- The text that %s wrote after the command line: %s\n", command.Author, strconv.Quote(command.Text))
	if command.Truncated {
		fmt.Fprintf(&text, "  The text was truncated to its first %d characters; read the whole comment %d with list_conversation.\n", MaxCommandText, command.Comment)
	}
	return text.String()
}
