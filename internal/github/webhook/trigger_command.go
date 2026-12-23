package webhook

import (
	"strings"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
)

// commandWord starts every Omnigrex command line.
const commandWord = "/omnigrex"

// TriggerCommand returns the trigger command of an Issue comment body, which
// asks for the action of its name (definition.ValidActionName): its
// first nonblank line, unindented as code, is exactly the words
// "/omnigrex <name>", however many spaces
// separate them. The rest of the body is free text.
func TriggerCommand(body string) (string, bool) {
	line, found := firstNonblankLine(body)
	if !found || strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t") {
		return "", false
	}
	words := strings.Fields(line)
	if len(words) != 2 || words[0] != commandWord || !definition.ValidActionName(words[1]) {
		return "", false
	}
	return words[1], true
}

func firstNonblankLine(body string) (string, bool) {
	for line := range strings.Lines(body) {
		if strings.TrimSpace(line) != "" {
			return strings.TrimRight(line, "\r\n"), true
		}
	}
	return "", false
}
