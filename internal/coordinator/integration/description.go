package integration

import (
	"strings"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// DescriptionWords are what a Provider contributes to a description.
type DescriptionWords interface {
	ExplainCause(cause repository.HandoffCause) string
	Quotable(text string) string
	ShowsOutput(output string) bool
}

// Description is the description of a Work Item that an action writes: its value
// and what of its context it includes, as a comment has them, in plain Markdown.
// What it quotes, a summary or a Human Handoff's detail, is made safe already
// here, since a provider that publishes the description cannot tell it from an
// output, which may mention an Issue's participants (decision 0093). The
// provider neutralizes everything else where it publishes it.
func (request ActionRequest) Description(words DescriptionWords) string {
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
		return "> " + strings.ReplaceAll(words.Quotable(text), "\n", "\n> ")
	}
	add(request.Value)
	explained := request.IncludeHandoffCause && context.HandoffCause != ""
	if explained {
		add(words.ExplainCause(context.HandoffCause), quoted(detail))
	}
	switch {
	case !request.IncludeAgentOutput:
	case words.ShowsOutput(output):
		add(output)
	// The detail of a blocked declaration already quotes its summary.
	case strings.TrimSpace(summary) != "" && !(explained && strings.Contains(detail, summary)):
		add("The agent reported:", quoted(summary))
	}
	return strings.Join(parts, "\n\n")
}
