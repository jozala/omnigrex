package definition_test

// Phase-two slice V6, decision 0062: a declaration of any outcome waits for
// the assessment of every human input delivered to the declaring
// Participant. Written before the implementation.

import (
	"errors"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/role"
)

// withUnassessed is clarification with the delivered, unassessed human
// inputs references.
func withUnassessed(clarification definition.ClarificationEvidence, references ...string) definition.ClarificationEvidence {
	clarification.Unassessed = references
	return clarification
}

// answeredRound is the clarification evidence of an activation whose round
// R1 an accepted answer ended.
func answeredRound() definition.ClarificationEvidence {
	return definition.ClarificationEvidence{Requests: []definition.ClarificationRequest{{Reference: "R1", Published: true, Answered: true}}}
}

// Decision 0062: every delivered human input requires an operation-bound
// assessment before proposal or successful completion in any Role. A
// declaration of any outcome, of any kind, is refused with
// ErrHumanInputUnassessed while a human input delivered to the declaring
// Participant is unassessed; the coordinator reads the unassessed inputs from
// the durable clarification state with the clarification evidence, never
// from the agent. Once the input is assessed the same declaration with the
// same evidence otherwise is accepted.
//
// Expected API beside the V6 API above:
//
//	type ClarificationEvidence struct {
//		Requests []ClarificationRequest
//		// Unassessed are the references (decision 0062, such as A1) of
//		// the accepted human inputs delivered to the declaring
//		// Participant that it has not assessed, in delivery order.
//		Unassessed []string
//	}
//	// ErrHumanInputUnassessed refuses a declaration while a delivered
//	// human input is unassessed (decision 0062).
//	var ErrHumanInputUnassessed error
func TestDeclareRefusesEveryOutcomeWhileADeliveredHumanInputIsUnassessed(t *testing.T) {
	proposal := definition.ChangeProposalEvidence{Associated: true, Open: true, Head: publishedHead, PublishedHead: publishedHead}
	for name, tc := range map[string]struct {
		stage, outcome string
		actor          role.ID
		source         evidence
	}{
		"change_proposal_published": {"development", "published", role.Developer, evidence{proposal: proposal, clarification: answeredRound()}},
		"needs_human_input": {"development", "needs_input", role.Developer, evidence{clarification: definition.ClarificationEvidence{Requests: []definition.ClarificationRequest{
			{Reference: "R1", Published: true, Answered: true}, {Reference: "R2", Published: true},
		}}}},
		"review_approved": {"review", "approved", role.Reviewer, evidence{review: approval(publishedHead), clarification: answeredRound()}},
		"review needs_human_input": {"review", "needs_input", role.Reviewer, evidence{clarification: definition.ClarificationEvidence{Requests: []definition.ClarificationRequest{
			{Reference: "R1", Published: true, Answered: true}, {Reference: "R2", Published: true},
		}}}},
	} {
		stage := clarifyingStage(t, clarifyingChain, tc.stage)

		unassessed := tc.source
		unassessed.clarification = withUnassessed(tc.source.clarification, "A1")
		_, err := stage.Declare(t.Context(), tc.actor, tc.outcome, &unassessed)
		if !errors.Is(err, definition.ErrHumanInputUnassessed) || errors.Is(err, definition.ErrOutcomeEvidence) {
			t.Errorf("%s: Declare(%s) with unassessed A1 error = %v, want ErrHumanInputUnassessed and not missing outcome evidence", name, tc.outcome, err)
		}
		if err != nil && !strings.Contains(err.Error(), "A1") {
			t.Errorf("%s: Declare(%s) error = %v, want it to name the unassessed input A1", name, tc.outcome, err)
		}
		if unassessed.clarificationReads == 0 {
			t.Errorf("%s: Declare(%s) never read the clarification evidence, which holds the unassessed inputs", name, tc.outcome)
		}

		assessed := tc.source
		if _, err := stage.Declare(t.Context(), tc.actor, tc.outcome, &assessed); err != nil {
			t.Errorf("%s: Declare(%s) after the input was assessed error = %v, want the declaration accepted", name, tc.outcome, err)
		}
	}
}

// The assessment precondition never weakens Role authority: a Role that may
// not declare the outcome is refused before any evidence is read, unassessed
// input or not.
func TestDeclareChecksRoleAuthorityBeforeUnassessedHumanInput(t *testing.T) {
	source := &evidence{clarification: withUnassessed(answeredRound(), "A1")}
	_, err := developmentStage(t).Declare(t.Context(), role.Reviewer, "published", source)
	if !errors.Is(err, definition.ErrOutcomeNotAuthorized) {
		t.Errorf("Declare(Reviewer, published) error = %v, want ErrOutcomeNotAuthorized", err)
	}
	if source.reads != 0 {
		t.Errorf("Declare(Reviewer, published) read evidence %d times before checking Role authority", source.reads)
	}
}
