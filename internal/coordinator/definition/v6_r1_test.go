package definition_test

// Phase-two slice V6 review fix round 1 (C1, C2(a), C2(c)): the fences of
// decisions 0055 and 0062 on the declaration of a non-waiting outcome, and
// needs_human_input as the yield. Written before the implementation.
//
// Expected API of package internal/coordinator/definition, beside V6's:
//
//	type ClarificationEvidence struct {
//		Requests   []ClarificationRequest
//		Unassessed []string
//		// Pending are the references (decision 0062, such as A2) of the
//		// human inputs accepted for the declaring Participant and not yet
//		// delivered to it, in acceptance order (decision 0055: input
//		// accepted after a Turn's preparation fences successful handoff
//		// until another safe Turn boundary).
//		Pending []string
//		// Uncertain are the references of the human inputs delivered to the
//		// declaring Participant whose latest assessment is uncertain
//		// (decision 0062: material uncertainty remains blocking).
//		Uncertain []string
//	}
//	// ErrHumanInputPending refuses a non-waiting outcome while human input
//	// accepted for the declaring Participant is not delivered to it.
//	var ErrHumanInputPending error
//	// ErrHumanInputUncertain refuses a non-waiting outcome while an
//	// assessment of the declaring Participant is uncertain.
//	var ErrHumanInputUncertain error
//
// The coordinator fills Pending and Uncertain from the durable
// collaboration state, as it fills Unassessed (C1: ClarificationRequest's
// Answered is true only when an answer to the round was delivered to the
// Participant). Declare checks them after the unknown-outcome and Role
// checks and the unassessed fence, and before the kind's evidence, only for
// an outcome whose kind does not wait. needs_human_input doubles as the
// yield: its evidence holds with a published request that no delivered
// answer ended, or with pending human input; an uncertain assessment does
// not refuse it.

import (
	"errors"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/role"
)

// nonWaiting are the non-waiting outcomes of the clarifying chain, each with
// evidence that holds.
func nonWaiting() map[string]struct {
	stage, outcome string
	actor          role.ID
	source         evidence
} {
	proposal := definition.ChangeProposalEvidence{Associated: true, Open: true, Head: publishedHead, PublishedHead: publishedHead}
	return map[string]struct {
		stage, outcome string
		actor          role.ID
		source         evidence
	}{
		"change_proposal_published": {"development", "published", role.Developer, evidence{proposal: proposal, clarification: answeredRound()}},
		"review_approved":           {"review", "approved", role.Reviewer, evidence{review: approval(publishedHead), clarification: answeredRound()}},
	}
}

// C2(a): human input accepted for the declaring Participant and not yet
// delivered to it refuses a non-waiting outcome whose evidence otherwise
// holds; the refusal names the pending input. Once it is delivered (and
// assessed), the same declaration is accepted.
func TestDeclareRefusesANonWaitingOutcomeWhileHumanInputIsPending(t *testing.T) {
	for name, tc := range nonWaiting() {
		stage := clarifyingStage(t, clarifyingChain, tc.stage)
		pending := tc.source
		pending.clarification.Pending = []string{"A2"}
		_, err := stage.Declare(t.Context(), tc.actor, tc.outcome, &pending)
		if !errors.Is(err, definition.ErrHumanInputPending) || errors.Is(err, definition.ErrOutcomeEvidence) || errors.Is(err, definition.ErrHumanInputUnassessed) {
			t.Errorf("%s: Declare() with pending A2 error = %v, want ErrHumanInputPending alone", name, err)
		}
		if err != nil && !strings.Contains(err.Error(), "A2") {
			t.Errorf("%s: Declare() error = %v, want it to name the pending input A2", name, err)
		}
		delivered := tc.source
		if _, err := stage.Declare(t.Context(), tc.actor, tc.outcome, &delivered); err != nil {
			t.Errorf("%s: Declare() once delivered error = %v, want it accepted", name, err)
		}
	}
}

// C2(c): an uncertain assessment of the declaring Participant refuses a
// non-waiting outcome whose evidence otherwise holds; the refusal names the
// uncertain input.
func TestDeclareRefusesANonWaitingOutcomeWhileAnAssessmentIsUncertain(t *testing.T) {
	for name, tc := range nonWaiting() {
		stage := clarifyingStage(t, clarifyingChain, tc.stage)
		uncertain := tc.source
		uncertain.clarification.Uncertain = []string{"A1"}
		_, err := stage.Declare(t.Context(), tc.actor, tc.outcome, &uncertain)
		if !errors.Is(err, definition.ErrHumanInputUncertain) || errors.Is(err, definition.ErrOutcomeEvidence) || errors.Is(err, definition.ErrHumanInputPending) {
			t.Errorf("%s: Declare() with uncertain A1 error = %v, want ErrHumanInputUncertain alone", name, err)
		}
		if err != nil && !strings.Contains(err.Error(), "A1") {
			t.Errorf("%s: Declare() error = %v, want it to name the uncertain input A1", name, err)
		}
	}
}

// The fences come before the kind's own evidence, as the unassessed fence
// does: the agent learns first what it must do with the human input.
func TestDeclareFencesHumanInputBeforeTheKindsEvidence(t *testing.T) {
	for name, tc := range map[string]struct {
		clarification definition.ClarificationEvidence
		want          error
	}{
		"pending":   {definition.ClarificationEvidence{Pending: []string{"A2"}}, definition.ErrHumanInputPending},
		"uncertain": {definition.ClarificationEvidence{Uncertain: []string{"A1"}}, definition.ErrHumanInputUncertain},
	} {
		source := &evidence{clarification: tc.clarification}
		_, err := clarifyingStage(t, clarifyingChain, "development").Declare(t.Context(), role.Developer, "published", source)
		if !errors.Is(err, tc.want) || errors.Is(err, definition.ErrOutcomeEvidence) {
			t.Errorf("%s: Declare(published) without a Change Proposal error = %v, want %v before the kind's evidence", name, err, tc.want)
		}
	}
}

// Role authority still comes first: a Role that may not declare the outcome
// is refused before any evidence is read, pending input or not.
func TestDeclareChecksRoleAuthorityBeforePendingHumanInput(t *testing.T) {
	source := &evidence{clarification: definition.ClarificationEvidence{Pending: []string{"A2"}, Uncertain: []string{"A1"}}}
	_, err := clarifyingStage(t, clarifyingChain, "development").Declare(t.Context(), role.Reviewer, "published", source)
	if !errors.Is(err, definition.ErrOutcomeNotAuthorized) || source.reads != 0 {
		t.Errorf("Declare(Reviewer, published) = %v after %d evidence reads, want ErrOutcomeNotAuthorized before any read", err, source.reads)
	}
}

// C2(a): needs_human_input doubles as the yield. With human input pending
// for the Participant, it is accepted without any open request, also after
// the activation's only round was answered, and it waits.
func TestNeedsHumanInputYieldsToPendingHumanInput(t *testing.T) {
	for name, clarification := range map[string]definition.ClarificationEvidence{
		"no request":         {Pending: []string{"A1"}},
		"an answered round":  {Requests: []definition.ClarificationRequest{{Reference: "R1", Published: true, Answered: true}}, Pending: []string{"A2"}},
		"an unpublished one": {Requests: []definition.ClarificationRequest{{Reference: "R1"}}, Pending: []string{"A1"}},
	} {
		for _, stageName := range []string{"development", "review"} {
			actor := role.Developer
			if stageName == "review" {
				actor = role.Reviewer
			}
			source := &evidence{clarification: clarification}
			declaration, err := clarifyingStage(t, clarifyingChain, stageName).Declare(t.Context(), actor, "needs_input", source)
			if err != nil {
				t.Errorf("%s, %s: Declare(needs_input) with pending input error = %v, want the yield accepted", name, stageName, err)
				continue
			}
			if !declaration.Waits() || declaration.EndsAttempt || declaration.Head != "" {
				t.Errorf("%s, %s: Declare(needs_input) = %+v, want a waiting declaration without a head", name, stageName, declaration)
			}
		}
	}
}

// C2(c): an uncertain assessment does not refuse needs_human_input: asking
// the humans is how the agent resolves its uncertainty.
func TestNeedsHumanInputIsNotFencedByAnUncertainAssessment(t *testing.T) {
	clarification := openRequest()
	clarification.Uncertain = []string{"A1"}
	source := &evidence{clarification: clarification}
	if _, err := clarifyingStage(t, clarifyingChain, "development").Declare(t.Context(), role.Developer, "needs_input", source); err != nil {
		t.Errorf("Declare(needs_input) with an uncertain assessment and an open request error = %v, want it accepted", err)
	}
}
