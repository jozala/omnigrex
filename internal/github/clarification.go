package github

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jozala/omnigrex/internal/collaboration"
)

// ClarificationPublisher publishes question rounds in the conversation of
// their Work Item, which holds them itself: a round is published once it is
// confirmed there, and the coordinator then mirrors it to the Linked Issue
// (RenderClarification). It only checks that a comment can hold the round,
// signed and with a marker as long as Marker.
type ClarificationPublisher struct {
	Marker Marker
}

func clarificationBody(round collaboration.Round) string {
	var body strings.Builder

	fmt.Fprintf(&body, "## Questions · %s\n\n", round.Reference)
	if round.Introduction != "" {
		fmt.Fprintf(&body, "%s\n\n", round.Introduction)
	}
	if round.SupersedesReference != "" {
		fmt.Fprintf(&body, "Replaces %s.\n\n", round.SupersedesReference)
	}
	for i, question := range round.Questions {
		fmt.Fprintf(&body, "%d. %s\n\n", i+1, question.Body)
		if len(question.Options) != 0 {
			// The paragraph ends a list at the end of the question's body,
			// which would take in the options otherwise.
			body.WriteString("Options:\n\n")
		}
		for _, option := range question.Options {
			fmt.Fprintf(&body, "- %s", CodeSpan(strings.TrimSpace(option.Label)))
			if option.ID == question.Recommended {
				body.WriteString(" **(recommended)**")
			}
			body.WriteString("\n")
		}
		if len(question.Options) != 0 {
			body.WriteString("\n")
		}
	}
	fmt.Fprintf(&body, "Reply with `/omnigrex answer %s`, followed by your answer. You can agree with the recommendations, answer just part, or tell me what you would change.\n", round.Reference)

	return body.String()
}

// CodeSpan shows text, one line, exactly as it is: in a code span GitHub
// renders no markup, reference, or mention.
func CodeSpan(text string) string {
	fence := "`"
	for strings.Contains(text, fence) {
		fence += "`"
	}
	if strings.HasPrefix(text, "`") || strings.HasSuffix(text, "`") {
		text = " " + text + " "
	}
	return fence + text + fence
}

// RenderClarification is the text of the comment that asks the questions of
// round on an Issue, without its marker.
func RenderClarification(round collaboration.Round, signature string) string {
	return AppendSignature(clarificationBody(round), signature)
}

func (p ClarificationPublisher) Validate(message collaboration.PublicationMessage) error {
	if message.WorkflowID != "" && message.WorkflowID != p.Marker.WorkflowID {
		return collaboration.ErrInvalid
	}
	body := RenderClarification(message.Round, message.Signature)
	if inspection := InspectMarkers(body); inspection.Untrusted || len(inspection.Markers) > 0 {
		return fmt.Errorf("%w: %w", collaboration.ErrInvalid, ErrUntrustedMarkerText)
	}
	marker, err := RenderMarker(p.Marker)
	if err != nil {
		return fmt.Errorf("%w: %w", collaboration.ErrInvalid, err)
	}
	if err := CheckPostedBodyLength(body, marker); errors.Is(err, ErrPostedBodyTooLong) {
		return fmt.Errorf("%w: %w: %w", collaboration.ErrInvalid, collaboration.ErrPublicationTooLarge, err)
	} else if err != nil {
		return fmt.Errorf("%w: %w", collaboration.ErrInvalid, err)
	}
	return nil
}

// Publish publishes the reserved round, which the conversation holds.
func (ClarificationPublisher) Publish(_ context.Context, message collaboration.PublicationMessage) (collaboration.Source, error) {
	return collaboration.Source{Channel: "omnigrex", ID: message.Round.ID}, nil
}

// Reconcile finds every reserved round, since nothing outside Omnigrex holds
// it.
func (p ClarificationPublisher) Reconcile(ctx context.Context, message collaboration.PublicationMessage) (collaboration.Source, bool, error) {
	source, err := p.Publish(ctx, message)
	return source, err == nil, err
}
