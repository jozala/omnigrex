package github

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
)

// truncationNotice ends a comment that its appended text would have taken
// past GitHub's limit (Q18).
const truncationNotice = "_Omnigrex truncated this comment to fit GitHub's comment limit; the full text stays in its records._"

// causeExplanations explain each built-in Human Handoff cause to the humans
// of the Issue (Q14), without its code.
var causeExplanations = map[repository.HandoffCause]string{
	repository.HandoffLimitExhausted:        "A Stage used up the activations it may run in this Attempt.",
	repository.HandoffEffectFailed:          "An action of the Workflow failed after Omnigrex exhausted its retries.",
	repository.HandoffNoOutcome:             "The agent's Turn ended without declaring an outcome of its Stage.",
	repository.HandoffStepBudgetExhausted:   "The agent used up its step budget before it declared an outcome.",
	repository.HandoffPromptFailed:          "The agent's model request failed or reached its output limit.",
	repository.HandoffTurnFailed:            "The agent's Turn failed for an infrastructure cause after Omnigrex exhausted its retries.",
	repository.HandoffMutationsUnreconciled: "Omnigrex could not establish whether the changes the agent's Turn made on GitHub took effect.",
	repository.HandoffBlocked:               "The agent declared that it is blocked and needs a human decision.",
	repository.HandoffChecksTimedOut:        "The selected checks of the Change Proposal did not finish before the Stage's deadline.",
	repository.HandoffChangeProposalChanged: "The Change Proposal was closed, merged, or replaced, or its head moved since the Reviewer approved it, while Omnigrex worked on it.",
	repository.HandoffChecksUnreadable:      "Omnigrex could not read the checks of the Change Proposal.",
	repository.HandoffMergeRefused:          "Omnigrex could not merge the Change Proposal.",
	repository.HandoffMergeTimedOut:         "GitHub did not report whether the Change Proposal can merge before the Stage's deadline.",
	repository.HandoffPublishRefused:        "Omnigrex could not publish the plan through a Side Pull Request.",
	repository.HandoffPublishTimedOut:       "Omnigrex could not publish the plan through a Side Pull Request before the Stage's deadline.",
}

// ExplainCause implements integration.Provider.
func (*Integration) ExplainCause(cause repository.HandoffCause) string { return explainCause(cause) }

// htmlOpening is a < that begins a tag, a comment, or another HTML construct,
// with the character after it.
var htmlOpening = regexp.MustCompile(`<([A-Za-z/!?])`)

// Quotable implements integration.Provider. Its HTML stays as text, as in a
// quote of a github_comment (quoted), and none of it opens: a rendering that
// left a comment out could put a mention together, and one that is never closed
// could leave out what follows the quote.
func (*Integration) Quotable(text string) string {
	return breakMentions(htmlOpening.ReplaceAllString(withoutControlCharacters(text), "<"+zeroWidthSpace+"$1"), nil)
}

// ShowsOutput implements integration.Provider.
func (*Integration) ShowsOutput(output string) bool { return markdown(output, nil) != "" }

// explainCause explains cause, also one that causeExplanations does not know.
func explainCause(cause repository.HandoffCause) string {
	if explanation, known := causeExplanations[cause]; known {
		return explanation
	}
	return "Omnigrex stopped for a cause it could not resolve on its own."
}

// renderComment renders the body of a github_comment action (Q14): its text
// and, as its options include them, the explanation of the Human Handoff's
// cause with its detail, as quoted text, and the agent's output: the
// declaration's Stage output as Markdown when it has one, mentioning only
// the logins of live (M6-Q19, Q20, decision 0093), and otherwise its
// summary as quoted text, which mentions nobody. The action takes the redacted agent
// text that the core computed unless it sets redact: false (LL3). A body
// with a Stage output is published whole or not at all: it fails with a
// definition.OutputTooLargeError when it would not fit GitHub's limit
// beside the marker (M6-Q24). Any other body fits the limit, truncated with
// a visible notice when it would not (Q18).
func renderComment(request integration.ActionRequest, marker string, live mentionable) (string, error) {
	context := request.Context
	parts := []string{request.Value}
	detail, summary, output := context.RedactedHandoffDetail, context.RedactedAgentOutput, context.RedactedOutput
	if request.Unredacted {
		detail, summary, output = context.HandoffDetail, context.AgentOutput, context.Output
	}
	if request.IncludeHandoffCause && context.HandoffCause != "" {
		parts = append(parts, explainCause(context.HandoffCause))
		if strings.TrimSpace(detail) != "" {
			parts = append(parts, quoted(detail))
		}
	}
	// An output that renders empty, such as one made only of an HTML
	// comment, falls back to the summary (M6-Q20).
	if rendered := markdown(output, live); request.IncludeAgentOutput && rendered != "" {
		body := githubapi.JoinBodyParts(append(parts, rendered)...)
		if size := len(githubapi.JoinBodyParts(body, marker)); size > githubapi.MaxPostedBodyLength {
			return "", definition.OutputTooLargeError{Action: request.Kind, Size: size, Limit: githubapi.MaxPostedBodyLength}
		}
		return body, nil
	}
	// The detail of a blocked declaration already quotes its summary.
	appended := request.IncludeHandoffCause && context.HandoffCause != "" && strings.Contains(detail, summary)
	if request.IncludeAgentOutput && strings.TrimSpace(summary) != "" && !appended {
		parts = append(parts, "The agent reported:", quoted(summary))
	}
	return boundedComment(githubapi.JoinBodyParts(parts...), marker), nil
}

// longestMarker is the Omnigrex marker of a comment of the Work Item of
// workItem under the longest key a marker carries, so a body that fits
// beside it fits beside the marker of any action's key.
func longestMarker(workItem string) (string, error) {
	return githubapi.RenderMarker(githubapi.Marker{WorkflowID: workItem, OperationID: strings.Repeat("k", githubapi.MaxMarkerTokenLength)})
}

// FitOutput implements integration.Provider (M6-Q24): a github_comment that
// appends a Stage output must publish it whole in one body, and so must the
// Linked Issue whose description a core action writes with it, beside what
// Omnigrex adds there, within GitHub's body limit, also when the Work Item has
// no Issue yet. It sizes the output with every mention broken, its largest
// rendering, so an output that fits here fits whatever mentions it keeps live
// when it is published. No other action publishes agent text.
func (provider *Integration) FitOutput(requests []integration.ActionRequest) error {
	for _, request := range requests {
		marker, err := longestMarker(request.WorkItem.ID)
		if err != nil {
			return err
		}
		switch request.Kind {
		case ActionComment:
			if _, err := renderComment(request, marker, nil); err != nil {
				return err
			}
		case definition.ActionWorkItemCreate, definition.ActionWorkItemDescriptionUpdate:
			if size := describedSize(request.Description(provider), marker); size > githubapi.MaxPostedBodyLength {
				return definition.OutputTooLargeError{Action: request.Kind, Size: size, Limit: githubapi.MaxPostedBodyLength}
			}
		}
	}
	return nil
}

// describedSize is the size of the body of an Issue with description, which an
// agent wrote, at its largest: with every mention broken, and with room for what
// Omnigrex adds.
func describedSize(description, marker string) int {
	return len(githubapi.JoinBodyParts(markdown(description, nil), roomForAdded(marker)))
}

// withoutControlCharacters returns text without its control characters
// but line feeds and tabs.
func withoutControlCharacters(text string) string {
	return strings.Map(func(character rune) rune {
		if unicode.IsControl(character) && character != '\n' && character != '\t' {
			return -1
		}
		return character
	}, text)
}

// escapeCommand escapes the slash of a line that would read as an
// /omnigrex command after any leading whitespace, Unicode spaces included,
// as the command parser and a trimmed body read it.
func escapeCommand(line string) string {
	if trimmed := strings.TrimLeftFunc(line, unicode.IsSpace); strings.HasPrefix(strings.ToLower(trimmed), "/omnigrex") {
		return line[:len(line)-len(trimmed)] + `\` + trimmed
	}
	return line
}

// boundedComment returns body, truncated with a visible notice when it and the
// marker would exceed GitHub's limit.
func boundedComment(body, marker string) string {
	if len(githubapi.JoinBodyParts(body, marker)) <= githubapi.MaxPostedBodyLength {
		return body
	}
	limit := githubapi.MaxPostedBodyLength - len(marker) - len(truncationNotice) - 2*len("\n\n")
	cut := body[:max(0, limit)]
	for !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return githubapi.JoinBodyParts(cut, truncationNotice)
}

// quoted renders text as quoted Markdown that mentions nobody, forms no
// command, and holds no markup (Q14, Q18): every line is quoted, so a line
// of agent text never becomes a line of the comment; a mention breaks with a
// zero-width space after its @; a line that would read as an /omnigrex
// command escapes its slash; and & and < are escaped, so the text forms no
// HTML, such as a forged Omnigrex marker. Control characters but tabs are
// left out.
func quoted(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	for index, line := range lines {
		line = withoutControlCharacters(line)
		line = strings.NewReplacer("&", "&amp;", "<", "&lt;").Replace(line)
		lines[index] = strings.TrimRight("> "+escapeCommand(breakMentions(line, nil)), " ")
	}
	return strings.Join(lines, "\n")
}

// zeroWidthSpace breaks a mention after its @.
const zeroWidthSpace = "\u200b"

func asciiAlphanumeric(character byte) bool {
	return 'a' <= character && character <= 'z' || 'A' <= character && character <= 'Z' || '0' <= character && character <= '9'
}
