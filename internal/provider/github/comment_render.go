package github

import (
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
	repository.HandoffChangeProposalChanged: "The Change Proposal was closed, merged, or replaced while Omnigrex worked on it.",
	repository.HandoffChecksUnreadable:      "Omnigrex could not read the checks of the Change Proposal.",
}

// fallbackExplanation explains a cause that causeExplanations does not know.
const fallbackExplanation = "Omnigrex stopped for a cause it could not resolve on its own."

// renderComment renders the body of a github_comment action (Q14): its text
// and, as its options include them, the explanation of the Human Handoff's
// cause with its detail, as quoted text, and the agent's output: the
// declaration's Stage output as Markdown when it has one (M6-Q19, Q20), and
// otherwise its summary as quoted text. The action takes the redacted agent
// text that the core computed unless it sets redact: false (LL3). A body
// with a Stage output is published whole or not at all: it fails with a
// definition.OutputTooLargeError when it would not fit GitHub's limit
// beside the marker (M6-Q24). Any other body fits the limit, truncated with
// a visible notice when it would not (Q18).
func renderComment(request integration.ActionRequest, marker string) (string, error) {
	context := request.Context
	parts := []string{request.Value}
	detail, summary, output := context.RedactedHandoffDetail, context.RedactedAgentOutput, context.RedactedOutput
	if request.Unredacted {
		detail, summary, output = context.HandoffDetail, context.AgentOutput, context.Output
	}
	if request.IncludeHandoffCause && context.HandoffCause != "" {
		explanation, known := causeExplanations[context.HandoffCause]
		if !known {
			explanation = fallbackExplanation
		}
		parts = append(parts, explanation)
		if strings.TrimSpace(detail) != "" {
			parts = append(parts, quoted(detail))
		}
	}
	if request.IncludeAgentOutput && strings.TrimSpace(output) != "" {
		body := githubapi.JoinBodyParts(append(parts, markdown(output))...)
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

// FitOutput implements integration.Provider (M6-Q24): a github_comment
// that appends a Stage output must publish it whole in one comment, with
// its own text and its marker, within GitHub's body limit. No other action
// of the provider publishes agent text.
func (*Integration) FitOutput(requests []integration.ActionRequest) error {
	for _, request := range requests {
		if request.Kind != ActionComment {
			continue
		}
		marker, err := longestMarker(request.WorkItem.ID)
		if err != nil {
			return err
		}
		if _, err := renderComment(request, marker); err != nil {
			return err
		}
	}
	return nil
}

// markdown renders a Stage output as Markdown, not quoted (M6-Q19), so a
// plan reads as a document and code keeps its text: it mentions nobody,
// since a mention breaks with a zero-width space after its @; no line forms
// an /omnigrex command, since such a line escapes its slash; and it holds no
// HTML comment, terminated or not, so it can forge no Omnigrex marker.
// Control characters but line feeds and tabs are left out.
func markdown(text string) string {
	text = withoutHTMLComments(withoutControlCharacters(text))
	lines := strings.Split(strings.TrimSpace(text), "\n")
	for index, line := range lines {
		lines[index] = escapeCommand(neutralizeMentions(line))
	}
	return strings.Join(lines, "\n")
}

// withoutHTMLComments returns text without its HTML comments: each <!--
// up to the first --> after it, or to the end of the text when none
// follows. Removing one may join text into a new opener, so it repeats
// until none is left.
func withoutHTMLComments(text string) string {
	for {
		start := strings.Index(text, "<!--")
		if start < 0 {
			return text
		}
		end := strings.Index(text[start+len("<!--"):], "-->")
		if end < 0 {
			text = text[:start]
			continue
		}
		text = text[:start] + text[start+len("<!--")+end+len("-->"):]
	}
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
// /omnigrex command.
func escapeCommand(line string) string {
	if trimmed := strings.TrimLeft(line, " \t"); strings.HasPrefix(strings.ToLower(trimmed), "/omnigrex") {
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
		lines[index] = strings.TrimRight("> "+escapeCommand(neutralizeMentions(line)), " ")
	}
	return strings.Join(lines, "\n")
}

// neutralizeMentions breaks every GitHub mention of line, an @ before a
// letter or digit, with a zero-width space after the @.
func neutralizeMentions(line string) string {
	var neutral strings.Builder
	for index, character := range line {
		neutral.WriteRune(character)
		if character != '@' {
			continue
		}
		if next, _ := utf8.DecodeRuneInString(line[index+1:]); unicode.IsLetter(next) || unicode.IsDigit(next) {
			neutral.WriteRune('​')
		}
	}
	return neutral.String()
}
