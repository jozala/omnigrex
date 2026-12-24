package integration

import (
	"strings"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// Description is the description of a Work Item that an action writes: its value
// and what of its context it includes, as a comment has them, in plain Markdown,
// with a Human Handoff's cause as explain tells it. A provider neutralizes it
// only where it publishes it.
func (request ActionRequest) Description(explain func(repository.HandoffCause) string) string {
	context := request.Context
	detail, summary, output := context.RedactedHandoffDetail, context.RedactedAgentOutput, context.RedactedOutput
	if request.Unredacted {
		detail, summary, output = context.HandoffDetail, context.AgentOutput, context.Output
	}
	var parts []string
	add := func(texts ...string) {
		for _, text := range texts {
			if text = strings.TrimSpace(text); text != "" {
				parts = append(parts, text)
			}
		}
	}
	quoted := func(text string) string {
		if text = strings.TrimSpace(text); text == "" {
			return ""
		}
		return "> " + strings.ReplaceAll(text, "\n", "\n> ")
	}
	add(request.Value)
	explained := request.IncludeHandoffCause && context.HandoffCause != ""
	if explained {
		add(explain(context.HandoffCause), quoted(detail))
	}
	switch {
	case !request.IncludeAgentOutput:
	case strings.TrimSpace(output) != "":
		add(output)
	// The detail of a blocked declaration already quotes its summary.
	case strings.TrimSpace(summary) != "" && !(explained && strings.Contains(detail, summary)):
		add("The agent reported:", quoted(summary))
	}
	return strings.Join(parts, "\n\n")
}
