package github

import (
	"errors"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/collaboration"
)

func TestConversationPresentationUsesShortTargetsAndCompleteExpandablePair(t *testing.T) {
	round := collaboration.Round{ID: "internal-round-uuid", Reference: "R3", Supersedes: "internal-prior-uuid", SupersedesReference: "R2", ParticipantID: "internal-participant-uuid", Introduction: "Both earlier choices are settled. Let us decide how to start.", Questions: []collaboration.Question{{ID: "internal-question-one", Body: "Start locally? I recommend a local checklist first."}, {ID: "internal-question-two", Body: "Keep updates structured? I recommend facts and links."}}}
	body := clarificationBody(round)
	for _, want := range []string{"R3", "Replaces R2", "1. Start locally?", "2. Keep updates structured?", round.Introduction, "/omnigrex answer R3", "answer just part"} {
		if !strings.Contains(body, want) {
			t.Fatal("missing human-facing content", want)
		}
	}
	if strings.Contains(body, "internal-") || strings.Contains(body, "omnigrex:run") || strings.Contains(body, "Repository write permission") {
		t.Fatal("bookkeeping/procedural boilerplate exposed", body)
	}
}

// Nothing outside Omnigrex holds a round, so publishing it always succeeds and
// recovery always finds it, under the round's own ID.
func TestARoundIsPublishedInOmnigrex(t *testing.T) {
	publisher := ClarificationPublisher{Marker: Marker{WorkflowID: "workflow", OperationID: "operation"}}
	message := collaboration.PublicationMessage{WorkflowID: "workflow", Round: collaboration.Round{ID: "round-1", Reference: "R1", Questions: []collaboration.Question{{Body: "Question?"}}}}
	want := collaboration.Source{Channel: "omnigrex", ID: "round-1"}
	if source, err := publisher.Publish(t.Context(), message); err != nil || source != want {
		t.Errorf("Publish() = %+v, %v, want %+v", source, err, want)
	}
	if source, found, err := publisher.Reconcile(t.Context(), message); err != nil || !found || source != want {
		t.Errorf("Reconcile() = %+v, %t, %v, want %+v", source, found, err, want)
	}
	message.WorkflowID = "another"
	if err := publisher.Validate(message); !errors.Is(err, collaboration.ErrInvalid) {
		t.Errorf("Validate() of another Work Item's round = %v, want it refused", err)
	}
}

func TestCompletePayloadLimitIncludesUnicodeSignatureAndMarker(t *testing.T) {
	p := ClarificationPublisher{Marker: Marker{WorkflowID: "workflow", OperationID: "operation"}}
	round := collaboration.Round{Reference: "R2", Questions: []collaboration.Question{{ID: "question", Body: "界"}}}
	m := collaboration.PublicationMessage{Round: round, Signature: "Developer signature"}
	marker, err := RenderMarker(p.Marker)
	if err != nil {
		t.Fatal(err)
	}
	overhead := len(JoinBodyParts(RenderClarification(round, m.Signature), marker)) - len(round.Questions[0].Body)
	round.Questions[0].Body = strings.Repeat("x", MaxPostedBodyLength-overhead-3) + "界"
	m.Round = round
	if err := p.Validate(m); err != nil {
		t.Fatal("exact Unicode payload boundary rejected", err)
	}
	round.Questions[0].Body += "x"
	m.Round = round
	if err := p.Validate(m); !errors.Is(err, collaboration.ErrPublicationTooLarge) {
		t.Fatal("complete payload overflow not actionable", err)
	}
}
