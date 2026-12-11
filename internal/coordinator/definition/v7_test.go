package definition_test

// Phase-two slice V7 (plan sections 3.7, 3.8, 3.10, and 3.11; Q5, Q12, Q14,
// Q18, Q19, Q28): the outcome kinds blocked and done, ignore_failure on
// actions, and the Workflow's on_cancel hook. The tests are written from the
// plan before the implementation.
//
// The YAML vocabulary follows the illustrative Definition of plan section 4
// where it is concrete (blocked: { kind: blocked }), the constructs the
// earlier slices' tests already named for V7 (an action
// { github_comment: Done., ignore_failure: true } and an on_cancel hook),
// and these choices where the plan is not concrete:
//
//   - blocked declares that the agent cannot go on and a human must decide
//     (Q5): its declaration moves the Attempt to Human Handoff with cause
//     BLOCKED, the declared summary as the Handoff's reason. It never ends
//     the Attempt, so ends_attempt: true on a blocked outcome is invalid, and
//     an omnigrex_event action on it is invalid, because an Attempt in Human
//     Handoff activates no Stage (as V3 rules for its hooks).
//   - done declares that the Stage finished without a Change Proposal
//     artifact, such as a Stage that found nothing to change or refreshed its
//     context. It may end the Attempt (ends_attempt: true, Q28) and may have
//     every action an outcome may have. It verifies no head, so an event it
//     emits provides no change_proposal input (Q17).
//   - Both kinds may be declared by a Developer and a Reviewer (Q18), checked
//     before any evidence is read. Their evidence contract is the declaration
//     fence every kind has (decisions 0055 and 0062): they read only the
//     clarification evidence, once, and are refused while a delivered human
//     input is unassessed, while human input is pending for the Participant,
//     or while an assessment is uncertain. They never read the Change
//     Proposal or the review.
//   - ignore_failure is an optional boolean member of an action object,
//     beside its one kind member, on every action of a GitHub action kind
//     (github_label_add, github_label_remove, github_comment) in every action
//     list: outcome actions, on_start, on_limit_exhausted, on_handoff, and
//     on_cancel. Its effect's exhaustion is recorded and never escalates to
//     Human Handoff (Q14). An omnigrex_event action commits with the result
//     that emitted it and cannot fail, so ignore_failure on it is invalid.
//     ignore_failure: false is the same action as one without the member.
//   - on_cancel is an optional top-level member of the Definition, beside
//     on_handoff: a non-empty list of actions, run once when the Issue's
//     close cancels an ACTIVE Attempt (Q12, Q19). Like on_handoff it concerns
//     the whole Work Item, so a Stage on_cancel is invalid; it emits no
//     omnigrex_event, because a cancelled Attempt activates no Stage; and its
//     labels follow every label rule of the other hooks.
//
// Expected API of package internal/coordinator/definition, beside V6's:
//
//	// Action gains whether its effect's failure is ignored (Q14).
//	type Action struct {
//		Kind, Value   string
//		IgnoreFailure bool
//	}
//	// OnCancel is the Workflow's on_cancel hook, nil without one.
//	func (Definition) OnCancel() []Action
//
// The outcome kinds register from blocked.go and done.go, as
// TestEveryRegisteredKindHasItsOwnFile checks.

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/provider/github/githubsettings"
	"github.com/jozala/omnigrex/internal/role"
)

// lifecycle uses every V7 construct: the done and blocked kinds on a
// Developer and a Reviewer Stage, ignore_failure in outcome actions and
// hooks, and the on_cancel hook.
const lifecycle = `version: 1
on_handoff:
  - github_comment: A human needs to take over.
    ignore_failure: true
on_cancel:
  - github_label_add: work:cancelled
  - { github_comment: The Issue was closed; Omnigrex stopped its work., ignore_failure: true }
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [issue]
    status_label: omnigrex:developing
    on_start:
      - { github_label_add: work:started, ignore_failure: false }
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - github_label_add: work:published
            ignore_failure: true
          - omnigrex_event: proposal.published
      nothing_to_change:
        kind: done
        ends_attempt: true
      blocked:
        kind: blocked
        actions:
          - github_label_add: work:blocked
  review:
    profile: reviewer
    instructions: Review the Change Proposal.
    inputs: [issue, change_proposal]
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      approved:
        kind: review_approved
        ends_attempt: true
      reviewed:
        kind: done
        actions:
          - github_comment: The review is done.
      blocked:
        kind: blocked
`

// lifecycleKinds is lifecycle with neither on_cancel nor ignore_failure,
// so the Declare tests depend only on the outcome kinds.
var lifecycleKinds = strings.NewReplacer(
	"on_cancel:\n  - github_label_add: work:cancelled\n  - { github_comment: The Issue was closed; Omnigrex stopped its work., ignore_failure: true }\n", "",
	"    ignore_failure: true\n", "",
	"            ignore_failure: true\n", "",
	"{ github_label_add: work:started, ignore_failure: false }", "{ github_label_add: work:started }",
).Replace(lifecycle)

func v7Stage(t *testing.T, content, name string) definition.Stage {
	t.Helper()
	stage, found := mustParse(t, definitionX, content).Stage(name)
	if !found {
		t.Fatalf("Stage(%s) not found", name)
	}
	return stage
}

// V7 registers blocked and done (plan section 6.5).
func TestRegistriesHoldWhatV7Implements(t *testing.T) {
	kinds := definition.Registered().OutcomeKinds
	for _, kind := range []string{"blocked", "done"} {
		if !slices.Contains(kinds, kind) {
			t.Errorf("registered outcome kinds = %q, want %s", kinds, kind)
		}
	}
}

// Both kinds are declared by a Developer and by a Reviewer, read only the
// clarification evidence, once, and verify no head; done ends the Attempt
// only where its outcome says so (Q28), blocked never.
func TestDeclareBlockedAndDoneByTheDeveloperAndTheReviewer(t *testing.T) {
	for _, tc := range []struct {
		stage, outcome string
		actor          role.ID
		ends           bool
	}{
		{"development", "nothing_to_change", role.Developer, true},
		{"development", "blocked", role.Developer, false},
		{"review", "reviewed", role.Reviewer, false},
		{"review", "blocked", role.Reviewer, false},
	} {
		source := &evidence{}
		declaration, err := v7Stage(t, lifecycleKinds, tc.stage).Declare(t.Context(), tc.actor, tc.outcome, source)
		if err != nil {
			t.Errorf("%s %s by %s: Declare() error = %v", tc.stage, tc.outcome, tc.actor, err)
			continue
		}
		if declaration.Outcome != tc.outcome || declaration.Head != "" || declaration.EndsAttempt != tc.ends || declaration.Waits() {
			t.Errorf("%s %s: Declaration = %+v, want no head, EndsAttempt %t, and no wait", tc.stage, tc.outcome, declaration, tc.ends)
		}
		if source.reads != 1 || source.clarificationReads != 1 {
			t.Errorf("%s %s: %d evidence reads, %d of clarification, want exactly one clarification read", tc.stage, tc.outcome, source.reads, source.clarificationReads)
		}
	}
}

// Q18: no other Role may declare blocked or done, checked before any
// evidence is read.
func TestDeclareRefusesBlockedAndDoneToEveryOtherRole(t *testing.T) {
	for _, outcome := range []string{"blocked", "nothing_to_change"} {
		for _, actor := range []role.ID{role.Planner, role.ID("")} {
			source := &evidence{}
			_, err := v7Stage(t, lifecycleKinds, "development").Declare(t.Context(), actor, outcome, source)
			if !errors.Is(err, definition.ErrOutcomeNotAuthorized) {
				t.Errorf("Declare(%q, %s) error = %v, want ErrOutcomeNotAuthorized", actor, outcome, err)
			}
			if source.reads != 0 {
				t.Errorf("Declare(%q, %s) read evidence before checking Role authority", actor, outcome)
			}
		}
	}
}

// The declaration fence of every outcome kind applies to blocked and done
// (decisions 0055 and 0062): a human input that arrived or that the agent
// has not settled refuses them, so neither hands off nor completes past it.
func TestDeclareFencesBlockedAndDoneOnHumanInput(t *testing.T) {
	for name, tc := range map[string]struct {
		clarification definition.ClarificationEvidence
		want          error
	}{
		"an unassessed input": {definition.ClarificationEvidence{Unassessed: []string{"A1"}}, definition.ErrHumanInputUnassessed},
		"a pending input":     {definition.ClarificationEvidence{Pending: []string{"A1"}}, definition.ErrHumanInputPending},
		"an uncertain input":  {definition.ClarificationEvidence{Uncertain: []string{"A1"}}, definition.ErrHumanInputUncertain},
	} {
		for _, outcome := range []string{"blocked", "nothing_to_change"} {
			_, err := v7Stage(t, lifecycleKinds, "development").Declare(t.Context(), role.Developer, outcome, &evidence{clarification: tc.clarification})
			if !errors.Is(err, tc.want) {
				t.Errorf("%s: Declare(%s) error = %v, want %v", name, outcome, err, tc.want)
			}
		}
	}
}

func TestDeclareBlockedAndDonePropagateEvidenceReadFailures(t *testing.T) {
	unavailable := errors.New("clarification state unavailable")
	for _, outcome := range []string{"blocked", "nothing_to_change"} {
		_, err := v7Stage(t, lifecycleKinds, "development").Declare(t.Context(), role.Developer, outcome, &evidence{err: unavailable})
		if !errors.Is(err, unavailable) || errors.Is(err, definition.ErrOutcomeEvidence) {
			t.Errorf("Declare(%s) error = %v, want the read failure, not missing evidence", outcome, err)
		}
	}
}

func v7Replace(t *testing.T, content, old, replacement string) string {
	t.Helper()
	if !strings.Contains(content, old) {
		t.Fatalf("the fixture has no %q", old)
	}
	return strings.Replace(content, old, replacement, 1)
}

func TestParseRejectsInvalidV7Constructs(t *testing.T) {
	const blocked = "      blocked:\n        kind: blocked\n        actions:\n          - github_label_add: work:blocked\n"
	for name, content := range map[string]string{
		"a blocked outcome ending the Attempt": v7Replace(t, lifecycle, blocked, "      blocked:\n        kind: blocked\n        ends_attempt: true\n"),
		// An event that no Stage listens to, so only the rule that an
		// Attempt in Human Handoff activates no Stage rejects it.
		"a blocked outcome emitting an event": v7Replace(t, lifecycle, blocked,
			"      blocked:\n        kind: blocked\n        actions:\n          - omnigrex_event: work.blocked\n"),
		"ignore_failure on an omnigrex_event action": v7Replace(t, lifecycle, "          - omnigrex_event: proposal.published\n",
			"          - omnigrex_event: proposal.published\n            ignore_failure: true\n"),
		"a non-boolean ignore_failure":          v7Replace(t, lifecycle, "            ignore_failure: true\n", "            ignore_failure: \"true\"\n"),
		"ignore_failure without an action kind": v7Replace(t, lifecycle, "  - github_label_add: work:cancelled\n", "  - ignore_failure: true\n"),
		"two action kinds with ignore_failure": v7Replace(t, lifecycle, "  - github_label_add: work:cancelled\n",
			"  - { github_label_add: work:cancelled, github_comment: Closed., ignore_failure: true }\n"),
		"an unknown action member": v7Replace(t, lifecycle, "  - github_label_add: work:cancelled\n", "  - { github_label_add: work:cancelled, retries: 3 }\n"),
		"an empty on_cancel":       v7Replace(t, walkingSkeleton, "version: 1\n", "version: 1\non_cancel: []\n"),
		"a Stage on_cancel": v7Replace(t, walkingSkeleton, "    profile: developer\n",
			"    profile: developer\n    on_cancel:\n      - github_comment: Cancelled.\n"),
		"an on_cancel event":                  v7Replace(t, lifecycle, "  - github_label_add: work:cancelled\n", "  - omnigrex_event: work.cancelled\n"),
		"an on_cancel status label removal":   v7Replace(t, lifecycle, "  - github_label_add: work:cancelled\n", "  - github_label_remove: omnigrex:developing\n"),
		"an on_cancel status label in a case": v7Replace(t, lifecycle, "  - github_label_add: work:cancelled\n", "  - github_label_remove: Omnigrex:Developing\n"),
		"an unregistered on_cancel action":    v7Replace(t, lifecycle, "  - github_label_add: work:cancelled\n", "  - github_close: true\n"),
	} {
		_, err := definition.Parse(definitionX, []byte(content))
		wantInvalid(t, name, err)
	}
}

// on_cancel names labels like the other hooks: never a label that Omnigrex
// owns, in any case (Q19).
func TestParseRejectsBuiltinLabelsInOnCancel(t *testing.T) {
	for _, label := range append(slices.Clone(builtinLabels), githubsettings.DefaultHumanHandoffLabel, "Omnigrex:Human-Handoff") {
		for name, content := range map[string]string{
			"an on_cancel label addition": v7Replace(t, lifecycle, "  - github_label_add: work:cancelled\n", "  - github_label_add: "+label+"\n"),
			"an on_cancel label removal":  v7Replace(t, lifecycle, "  - github_label_add: work:cancelled\n", "  - github_label_remove: "+label+"\n"),
		} {
			_, err := definition.Parse(definitionX, []byte(content))
			wantInvalid(t, name+" of "+label, err)
		}
	}
}

// ignore_failure is accepted on every GitHub action kind in every action
// list, and ignore_failure: false is the action without the member.
func TestParseAcceptsIgnoreFailureOnEveryGitHubAction(t *testing.T) {
	for name, content := range map[string]string{
		"a label addition":   v7Replace(t, walkingSkeleton, "        ends_attempt: true\n", "        ends_attempt: true\n        actions:\n          - { github_label_add: work:done, ignore_failure: true }\n"),
		"a label removal":    v7Replace(t, walkingSkeleton, "        ends_attempt: true\n", "        ends_attempt: true\n        actions:\n          - { github_label_remove: work:started, ignore_failure: true }\n"),
		"a comment":          v7Replace(t, walkingSkeleton, "        ends_attempt: true\n", "        ends_attempt: true\n        actions:\n          - { github_comment: Done., ignore_failure: true }\n"),
		"an on_start action": v7Replace(t, walkingSkeleton, "    profile: developer\n", "    profile: developer\n    on_start: [{ github_label_add: work:started, ignore_failure: true }]\n"),
		"an on_limit_exhausted action": v7Replace(t, walkingSkeleton, "    profile: developer\n",
			"    profile: developer\n    on_limit_exhausted: [{ github_comment: Limit reached., ignore_failure: true }]\n"),
		"an on_handoff action": v7Replace(t, walkingSkeleton, "version: 1\n", "version: 1\non_handoff: [{ github_comment: Handed off., ignore_failure: true }]\n"),
		"an on_cancel action":  v7Replace(t, walkingSkeleton, "version: 1\n", "version: 1\non_cancel: [{ github_label_add: work:cancelled, ignore_failure: true }]\n"),
		"ignore_failure false": v7Replace(t, walkingSkeleton, "        ends_attempt: true\n", "        ends_attempt: true\n        actions:\n          - { github_comment: Done., ignore_failure: false }\n"),
	} {
		if _, err := definition.Parse(definitionX, []byte(content)); err != nil {
			t.Errorf("%s: Parse() error = %v", name, err)
		}
	}
}

// done verifies no head (Q17): an event that only a done outcome emits
// provides no change_proposal input, so a Stage that requires one and is
// triggered only by that event fails validation, while the event input is
// provided.
func TestAnEventOfADoneOutcomeProvidesNoChangeProposal(t *testing.T) {
	refresh := `version: 1
stages:
  development:
    profile: developer
    inputs: [issue]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      refreshed:
        kind: done
        actions:
          - omnigrex_event: context.refreshed
  follow_up:
    profile: developer
    inputs: [issue, event]
    triggers:
      - omnigrex_event: context.refreshed
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
`
	parsed := mustParse(t, definitionX, refresh)
	if activated, found := parsed.Activated("context.refreshed"); !found || activated.Name() != "follow_up" {
		t.Errorf("Activated(context.refreshed) = %q, %t, want follow_up", activated.Name(), found)
	}
	_, err := definition.Parse(definitionX, []byte(v7Replace(t, refresh, "inputs: [issue, event]", "inputs: [issue, change_proposal]")))
	wantInvalid(t, "a change_proposal input from a done outcome's event", err)
}
