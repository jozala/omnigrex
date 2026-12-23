package definition_test

// Phase-two slice V6 (plan sections 3.7 and 3.10; Q13, Q18): the
// needs_human_input outcome kind, its Role authority, and its evidence
// contract. The tests are written from the plan and decision 0055 before the
// implementation.
//
// The YAML follows the illustrative Definition of plan section 4:
//
//	outcomes:
//	  needs_input: { kind: needs_human_input }
//
// An agent that declares needs_human_input waits for a human answer in the
// same Stage: waiting is a successful Turn settlement that keeps the
// activation (decision 0055), so the outcome never ends the Attempt and
// emits nothing while the activation waits.
//
// Expected API of package internal/coordinator/definition, beside V2's:
//
//	// Evidence gains the clarification evidence of a needs_human_input
//	// declaration, which the coordinator reads from the durable
//	// clarification state, never from the agent (Q18).
//	type Evidence interface {
//		ChangeProposal(context.Context) (ChangeProposalEvidence, error)
//		Review(context.Context) (ReviewEvidence, error)
//		Clarification(context.Context) (ClarificationEvidence, error)
//	}
//	// ClarificationEvidence is the clarification requests that the
//	// declaring activation made through the clarification group (Q18), in
//	// request order.
//	type ClarificationEvidence struct{ Requests []ClarificationRequest }
//	// ClarificationRequest is one durable request: its short reference
//	// (R1, decision 0062), whether its publication on the Issue was
//	// verified (decision 0055: only a verified publication supports
//	// waiting), and whether an accepted answer already ended its wait.
//	type ClarificationRequest struct {
//		Reference           string
//		Published, Answered bool
//	}
//
// The needs_human_input contract (Q13, Q18): at least one request of this
// activation is published and not yet answered. Only a Developer or a
// Reviewer may declare it, the Roles whose Role Policy grants the
// clarification tools, checked before any evidence is read. Its
// Declaration verifies no head.

import (
	"errors"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/role"
)

// clarifyingSkeleton is the walking skeleton whose development Stage may
// also wait for a human answer.
const clarifyingSkeleton = walkingSkeleton + `      needs_input:
        kind: needs_human_input
`

// clarifyingChain is the V2 review chain whose development and review
// Stages may each wait for a human answer.
const clarifyingChain = `version: 1
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
      needs_input:
        kind: needs_human_input
  review:
    profile: reviewer
    instructions: Review the Change Proposal.
    inputs: [work_item, change_proposal]
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      approved:
        kind: review_approved
        ends_attempt: true
      needs_input:
        kind: needs_human_input
`

func openRequest() definition.ClarificationEvidence {
	return definition.ClarificationEvidence{Requests: []definition.ClarificationRequest{{Reference: "R1", Published: true}}}
}

func clarifyingStage(t *testing.T, content, name string) definition.Stage {
	t.Helper()
	stage, found := mustParse(t, definitionX, content).Stage(name)
	if !found {
		t.Fatalf("Stage(%s) not found", name)
	}
	return stage
}

func TestParseReadsNeedsHumanInputOutcomes(t *testing.T) {
	for _, name := range []string{"development", "review"} {
		stage := clarifyingStage(t, clarifyingChain, name)
		found := false
		for _, outcome := range stage.Outcomes() {
			if outcome.Name == "needs_input" {
				found = true
				if outcome != (definition.Outcome{Name: "needs_input", Kind: "needs_human_input"}) {
					t.Errorf("%s needs_input = %+v, want kind needs_human_input not ending the Attempt", name, outcome)
				}
			}
		}
		if !found {
			t.Errorf("%s outcomes = %+v, want needs_input", name, stage.Outcomes())
		}
	}
	mustParse(t, definitionX, clarifyingSkeleton)
}

// Waiting keeps the activation in its Stage (decision 0055), so a
// needs_human_input outcome cannot end the Attempt, and it cannot emit an
// event that would activate another Stage while the activation waits (Q15).
func TestParseRejectsNeedsHumanInputThatLeavesTheStage(t *testing.T) {
	for name, content := range map[string]string{
		"ends_attempt": clarifyingSkeleton + "        ends_attempt: true\n",
		"omnigrex_event action": strings.Replace(clarifyingChain, "        kind: needs_human_input\n  review:",
			"        kind: needs_human_input\n        actions:\n          - omnigrex_event: proposal.published\n  review:", 1),
	} {
		_, err := definition.Parse(definitionX, []byte(content))
		wantInvalid(t, name, err)
	}
}

func TestDeclareNeedsHumanInputWithAnOpenPublishedRequestWaits(t *testing.T) {
	for name, actor := range map[string]role.ID{"development": role.Developer, "review": role.Reviewer} {
		source := &evidence{clarification: openRequest()}
		declaration, err := clarifyingStage(t, clarifyingChain, name).Declare(t.Context(), actor, "needs_input", source)
		if err != nil {
			t.Fatalf("%s Declare(needs_input) error = %v", name, err)
		}
		want := definition.Declaration{Outcome: "needs_input", Kind: "needs_human_input"}
		if declaration != want {
			t.Errorf("%s Declare(needs_input) = %+v, want %+v: no head and the Attempt continues", name, declaration, want)
		}
		if source.reads != 1 {
			t.Errorf("%s Declare(needs_input) read evidence %d times, want once", name, source.reads)
		}
	}
}

// A later request of the activation may be the open one: an earlier round
// that an accepted answer already ended does not prevent a new question.
func TestDeclareNeedsHumanInputAcceptsALaterOpenRound(t *testing.T) {
	source := &evidence{clarification: definition.ClarificationEvidence{Requests: []definition.ClarificationRequest{
		{Reference: "R1", Published: true, Answered: true},
		{Reference: "R2", Published: true},
	}}}
	if _, err := clarifyingStage(t, clarifyingSkeleton, "development").Declare(t.Context(), role.Developer, "needs_input", source); err != nil {
		t.Fatalf("Declare(needs_input) with open R2 error = %v", err)
	}
}

// Q18: needs_human_input requires a durable clarification request made
// through the clarification group during this activation; decision 0055:
// only a verified publication supports waiting.
func TestDeclareRefusesNeedsHumanInputWithoutAnOpenPublishedRequest(t *testing.T) {
	for name, clarification := range map[string]definition.ClarificationEvidence{
		"no request":         {},
		"unpublished":        {Requests: []definition.ClarificationRequest{{Reference: "R1"}}},
		"already answered":   {Requests: []definition.ClarificationRequest{{Reference: "R1", Published: true, Answered: true}}},
		"answered and draft": {Requests: []definition.ClarificationRequest{{Reference: "R1", Published: true, Answered: true}, {Reference: "R2"}}},
	} {
		source := &evidence{clarification: clarification}
		_, err := clarifyingStage(t, clarifyingSkeleton, "development").Declare(t.Context(), role.Developer, "needs_input", source)
		if !errors.Is(err, definition.ErrOutcomeEvidence) {
			t.Errorf("%s: Declare(needs_input) error = %v, want ErrOutcomeEvidence", name, err)
		}
	}
}

// Q18: only the Roles whose Role Policy grants the clarification tools may
// declare needs_human_input, checked before any evidence is read. M6-Q7
// grants them to the Planner, which declares needs_human_input (M6 plan
// section 3.2), so no built-in Role is refused.
func TestDeclareRefusesNeedsHumanInputByARoleWithoutClarification(t *testing.T) {
	for _, actor := range []role.ID{role.ID("")} {
		source := &evidence{clarification: openRequest()}
		_, err := clarifyingStage(t, clarifyingSkeleton, "development").Declare(t.Context(), actor, "needs_input", source)
		if !errors.Is(err, definition.ErrOutcomeNotAuthorized) {
			t.Errorf("Declare(%q, needs_input) error = %v, want ErrOutcomeNotAuthorized", actor, err)
		}
		if source.reads != 0 {
			t.Errorf("Declare(%q, needs_input) read evidence before checking Role authority", actor)
		}
	}
}

func TestDeclareNeedsHumanInputPropagatesEvidenceReadFailures(t *testing.T) {
	failure := errors.New("clarification state unavailable")
	source := &evidence{clarification: openRequest(), err: failure}
	_, err := clarifyingStage(t, clarifyingSkeleton, "development").Declare(t.Context(), role.Developer, "needs_input", source)
	if !errors.Is(err, failure) || errors.Is(err, definition.ErrOutcomeEvidence) {
		t.Fatalf("Declare(needs_input) error = %v, want the read failure, not missing evidence", err)
	}
}

// The needs_human_input kind reads only clarification evidence: declaring it
// never reads the Change Proposal or the review.
func TestDeclareNeedsHumanInputReadsOnlyClarificationEvidence(t *testing.T) {
	source := &evidence{clarification: openRequest()}
	if _, err := clarifyingStage(t, clarifyingSkeleton, "development").Declare(t.Context(), role.Developer, "needs_input", source); err != nil {
		t.Fatal(err)
	}
	if source.clarificationReads != 1 || source.reads != 1 {
		t.Fatalf("Declare(needs_input) read clarification %d of %d evidence reads, want exactly one clarification read", source.clarificationReads, source.reads)
	}
}

// withNeedsInputActions is clarifyingChain with action on the needs_input
// outcome of the nth (from 0) Stage that defines one.
func withNeedsInputActions(nth int, action string) string {
	const kind = "        kind: needs_human_input\n"
	parts := strings.SplitAfter(clarifyingChain, kind)
	parts[nth] += "        actions:\n          - " + action + "\n"
	return strings.Join(parts, "")
}

// V8 (Q13, Q14) defines when the actions of a needs_human_input outcome run,
// which V6 decision 3 left to a later slice: once the activation starts
// waiting. Waiting is a Turn settlement inside the activation, not an end of
// the Stage, so an action that would activate another Stage stays invalid
// there, and the error names the outcome and the action; every other
// registered action kind is valid, in any Stage. A newly registered action
// kind must decide which it is.
func TestParseDecidesEveryActionOnANeedsHumanInputOutcome(t *testing.T) {
	mustParse(t, definitionX, clarifyingChain)
	samples := map[string]struct {
		action string
		valid  bool
	}{
		"github_label_add":    {"github_label_add: omnigrex:asked", true},
		"github_label_remove": {"github_label_remove: omnigrex:developing", true},
		"github_comment":      {"github_comment: Waiting for an answer.", true},
		// M6 plan section 3.4: wherever github_comment may stand.
		"github_issue_description_update": {"github_issue_description_update: Waiting for an answer.", true},
		// M6-Q26: no placement limit beyond github_comment's.
		"github_issue_create": {"github_issue_create: A follow-up of the question.", true},
		"omnigrex_event":      {"omnigrex_event: input.requested", false},
	}
	for _, kind := range definition.Registered().Actions {
		sample, found := samples[kind]
		if !found {
			t.Errorf("registered action kind %s has no sample: decide whether it may run on a needs_human_input outcome", kind)
			continue
		}
		for nth, stage := range []string{"development", "review"} {
			_, err := definition.Parse(definitionX, []byte(withNeedsInputActions(nth, sample.action)))
			if sample.valid {
				if err != nil {
					t.Errorf("%s on the %s needs_input outcome: Parse() error = %v, want it to run once the activation waits", kind, stage, err)
				}
				continue
			}
			wantInvalid(t, kind+" on the "+stage+" needs_input outcome", err)
			if err != nil && (!strings.Contains(err.Error(), "needs_input") || !strings.Contains(err.Error(), kind)) {
				t.Errorf("%s on the %s needs_input outcome: error = %v, want it to name the outcome needs_input and the action %s", kind, stage, err, kind)
			}
		}
	}
}
