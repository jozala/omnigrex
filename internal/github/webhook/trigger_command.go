package webhook

import (
	"regexp"
	"slices"
	"strings"
)

// MaxTriggerCommandLength is the longest trigger command name.
const MaxTriggerCommandLength = 32

// TriggerCommandPattern is the pattern of a trigger command name: a
// lowercase word of letters, digits, and inner hyphens.
const TriggerCommandPattern = `^[a-z]([a-z0-9-]*[a-z0-9])?$`

var triggerCommandName = regexp.MustCompile(TriggerCommandPattern)

// collaborationCommands are the clarification commands of decision 0062,
// which the collaboration handler keeps, so no trigger command takes their
// names.
var collaborationCommands = []string{"amend", "answer", "steer"}

// commandWord starts every Omnigrex command line.
const commandWord = "/omnigrex"

// CollaborationCommand reports whether name is a clarification command of
// decision 0062.
func CollaborationCommand(name string) bool { return slices.Contains(collaborationCommands, name) }

// ValidTriggerCommand reports whether name is a trigger command name: a
// lowercase word of letters, digits, and inner hyphens, at most
// MaxTriggerCommandLength characters, that is no clarification command.
func ValidTriggerCommand(name string) bool {
	return len(name) <= MaxTriggerCommandLength && triggerCommandName.MatchString(name) && !CollaborationCommand(name)
}

// TriggerCommand returns the trigger command of an Issue comment body: its
// first nonblank line, unindented as code, is exactly the words
// "/omnigrex <name>" with a trigger command name, however many spaces
// separate them. The rest of the body is free text.
func TriggerCommand(body string) (string, bool) {
	line, found := firstNonblankLine(body)
	if !found || strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t") {
		return "", false
	}
	words := strings.Fields(line)
	if len(words) != 2 || words[0] != commandWord || !ValidTriggerCommand(words[1]) {
		return "", false
	}
	return words[1], true
}

// CommandComment reports whether an Issue or Pull Request comment body is
// an Omnigrex command, a trigger command or a clarification command: its
// first nonblank line, unindented as code, starts with the word
// "/omnigrex". A command reaches a Turn only as what it is, such as the
// comment input of the Stage it triggers or a delivered answer, never as a
// comment the prompt inlines.
func CommandComment(body string) bool {
	line, found := firstNonblankLine(body)
	if !found || strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t") {
		return false
	}
	words := strings.Fields(line)
	return len(words) != 0 && words[0] == commandWord
}

func firstNonblankLine(body string) (string, bool) {
	for line := range strings.Lines(body) {
		if strings.TrimSpace(line) != "" {
			return strings.TrimRight(line, "\r\n"), true
		}
	}
	return "", false
}
