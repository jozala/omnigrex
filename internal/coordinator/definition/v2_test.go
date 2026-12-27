package definition_test

// Phase-two slice V2 (plan sections 3.4, 3.6-3.8, 3.11, and 4; Q4, Q5, Q14,
// Q17, Q18, Q19): Stages chained by omnigrex_event actions and triggers, the
// first actions, the on_start hook, an optional Stage status label, the
// change_proposal and event input sources, and the review_approved outcome
// kind with its Role authority and evidence contract. The tests are written
// from the plan before the implementation.
//
// The YAML vocabulary follows the illustrative Definition of plan section 4
// where it is concrete (outcome actions as a list of one-member objects such
// as { omnigrex_event: proposal.published }, and approved: { kind:
// review_approved, ends_attempt: true }), and the constructs V1's tests
// already named for V2 where it is not:
//
//   - An action is a one-member object named after its action kind:
//     omnigrex_event: <event name>, github_label_add: <label>,
//     github_label_remove: <label>, or github_comment: <comment body>. The
//     label and comment actions act on the Work Item's Issue. ignore_failure
//     is V7's (v7_test.go).
//   - An outcome may have actions: a non-empty list of actions, run in order
//     after the outcome's declaration is consumed (Q14).
//   - An agent Stage may have on_start: a non-empty list of actions, run in
//     order when the Stage's activation starts (Q19), and status: {github_label: the}
//     label that shows the Stage while its activation is active (Q19).
//   - The input sources are issue, change_proposal (the Work Item's current
//     Change Proposal at its current head), and event (the triggering
//     omnigrex_event with its payload and provenance) (Q17). A required input
//     that a subscribed trigger cannot provide fails validation: the built-in
//     workflow.started provides no Change Proposal, while an event that only
//     change_proposal_published outcomes emit does.
//   - An event subscribed by a trigger must be emitted by an omnigrex_event
//     action of some Stage (an outcome action or a hook) or be built in
//     (section 3.4).
//
// Expected API of package internal/coordinator/definition, beside V1's:
//
//	// Registries gains the action registry (plan section 6.5).
//	type Registries struct { StageKinds, Triggers, OutcomeKinds, Actions []string }
//
//	// Evidence gains the review evidence of a review declaration, which the
//	// coordinator observes on GitHub, never takes from the agent (Q5).
//	type Evidence interface {
//		ChangeProposal(context.Context) (ChangeProposalEvidence, error)
//		Review(context.Context) (ReviewEvidence, error)
//	}
//	// ReviewEvidence is what the coordinator observed for a review
//	// declaration: whether the Work Item has an associated Change Proposal
//	// (Q20), whether it is open, its current head, and the recorded Reviews
//	// of it by the declaring activation, in their order (UI-Q25).
//	type ReviewEvidence struct {
//		Associated, Open bool
//		Head             string
//		Reviews          []Review
//	}
//	// Review is one recorded Review: its verdict, such as ReviewApproved,
//	// and the commit it judged.
//	type Review struct{ Verdict, Commit string }
//
// The review_approved contract (Q5): the Work Item's associated, open Change
// Proposal, whose latest Review by the declaring activation approves its
// current head (UI-Q25). The verified head is the Declaration's Head. Only a Reviewer
// may declare it (Q18), checked before any evidence is read.

import (
	"errors"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/role"
)

// reviewChain is a development Stage whose published outcome emits
// proposal.published, which activates the review Stage, whose approved
// outcome ends the Attempt. Its Stages use every V2 construct.
const reviewChain = `version: 1
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    status: {github_label: omnigrex:developing}
    on_start:
      - github_label_add: work:started
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - github_label_remove: work:started
          - github_comment: The Change Proposal is ready for review.
          - omnigrex_event: proposal.published
  review:
    profile: reviewer
    instructions: Review the Change Proposal.
    inputs: [work_item, change_proposal, event]
    status: {github_label: omnigrex:reviewing}
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      approved:
        kind: review_approved
        ends_attempt: true
`

func TestParseReadsTheReviewChain(t *testing.T) {
	parsed := mustParse(t, definitionX, reviewChain)
	review, found := parsed.Stage("review")
	if !found {
		t.Fatal("Stage(review) not found")
	}
	if review.Profile() != "reviewer" || !equalNames(review.Inputs(), []string{"work_item", "change_proposal", "event"}) {
		t.Errorf("review Stage = profile %q inputs %q, want the reviewer with work_item, change_proposal, and event", review.Profile(), review.Inputs())
	}
	if outcomes := review.Outcomes(); len(outcomes) != 1 || outcomes[0] != (definition.Outcome{Name: "approved", Kind: "review_approved", EndsAttempt: true}) {
		t.Errorf("review outcomes = %+v, want approved of kind review_approved ending the Attempt", outcomes)
	}
	if activated, found := parsed.Activated("proposal.published"); !found || activated.Name() != "review" {
		t.Errorf("Activated(proposal.published) = %q, %t, want the review Stage", activated.Name(), found)
	}
}

// Each V2 construct parses where the plan places it.
func TestParseAcceptsV2Constructs(t *testing.T) {
	replace := func(content, old, replacement string) string {
		if !strings.Contains(content, old) {
			t.Fatalf("the fixture has no %q", old)
		}
		return strings.Replace(content, old, replacement, 1)
	}
	const outcome = "        kind: change_proposal_published\n        ends_attempt: true\n"
	for name, content := range map[string]string{
		"the review chain": reviewChain,
		"every action kind as outcome actions": replace(walkingSkeleton, outcome, outcome+
			"        actions:\n          - github_label_add: work:done\n          - github_label_remove: work:started\n          - github_comment: The work is done.\n          - omnigrex_event: work.done\n"),
		"every action kind as on_start hook": replace(walkingSkeleton, "    profile: developer\n",
			"    profile: developer\n    on_start:\n      - github_label_add: work:started\n      - github_label_remove: work:done\n      - github_comment: The work started.\n      - omnigrex_event: work.started\n"),
		"a Stage status label": replace(walkingSkeleton, "    profile: developer\n", "    profile: developer\n    status: {github_label: omnigrex:developing}\n"),
		"an event emitted by an on_start hook": replace(replace(reviewChain,
			"    on_start:\n      - github_label_add: work:started\n", "    on_start:\n      - omnigrex_event: development.started\n"),
			"inputs: [work_item, change_proposal, event]\n    status: {github_label: omnigrex:reviewing}\n    triggers:\n      - omnigrex_event: proposal.published",
			"inputs: [work_item, event]\n    status: {github_label: omnigrex:reviewing}\n    triggers:\n      - omnigrex_event: development.started"),
		"a review Stage without inputs": replace(reviewChain, "    inputs: [work_item, change_proposal, event]\n", ""),
		"custom Stage, outcome, and event names": strings.NewReplacer(
			"development:", "build:", "review:", "inspect:", "published:", "built:", "approved:", "accepted:", "proposal.published", "build.done",
		).Replace(reviewChain),
	} {
		if _, err := definition.Parse(definitionX, []byte(content)); err != nil {
			t.Errorf("%s: Parse() error = %v\n%s", name, err, content)
		}
	}
}

// Validation flags an event that a trigger subscribes to but no Stage or
// built-in emits (section 3.4), and an input that a subscribed trigger cannot
// provide (Q17).
func TestParseRejectsUnmetSubscriptionsAndInputs(t *testing.T) {
	for name, content := range map[string]string{
		"the review event is never emitted": strings.Replace(reviewChain, "          - omnigrex_event: proposal.published\n", "          - omnigrex_event: proposal.ready\n", 1),
		"the review event is emitted by no action at all": strings.Replace(reviewChain,
			"          - github_comment: The Change Proposal is ready for review.\n          - omnigrex_event: proposal.published\n", "          - github_comment: The Change Proposal is ready for review.\n", 1),
		"a Change Proposal input of workflow.started": strings.Replace(reviewChain, "    inputs: [work_item]\n", "    inputs: [work_item, change_proposal]\n", 1),
		"a Change Proposal input of an event an on_start hook emits": strings.Replace(strings.Replace(reviewChain,
			"    on_start:\n      - github_label_add: work:started\n", "    on_start:\n      - omnigrex_event: development.started\n", 1),
			"      - omnigrex_event: proposal.published\n    outcomes", "      - omnigrex_event: development.started\n    outcomes", 1),
	} {
		_, err := definition.Parse(definitionX, []byte(content))
		wantInvalid(t, name, err)
	}
}

// A snapshot keeps every V2 construct (Q8): a Definition that differs only
// in an action, a hook, or a status indicator has another content hash, and a
// restored snapshot snapshots to the same content.
func TestSnapshotKeepsActionsHooksAndStatusLabels(t *testing.T) {
	original := snapshotOf(t, reviewChain, commitA)
	for name, changed := range map[string]string{
		"another outcome action":   strings.Replace(reviewChain, "github_label_remove: work:started", "github_label_remove: work:begun", 1),
		"actions in another order": strings.Replace(reviewChain, "          - github_label_remove: work:started\n          - github_comment: The Change Proposal is ready for review.\n", "          - github_comment: The Change Proposal is ready for review.\n          - github_label_remove: work:started\n", 1),
		"another on_start action":  strings.Replace(reviewChain, "github_label_add: work:started", "github_label_add: work:begun", 1),
		"another status indicator": strings.Replace(reviewChain, "status: {github_label: omnigrex:reviewing}", "status: {github_label: omnigrex:in-review}", 1),
		"another emitted event":    strings.ReplaceAll(reviewChain, "proposal.published", "proposal.ready"),
	} {
		if snapshotOf(t, changed, commitA).Hash == original.Hash {
			t.Errorf("%s: the snapshot hash did not change", name)
		}
	}
	restored, err := definition.Restore(original.Hash, original.Canonical)
	if err != nil {
		t.Fatalf("Restore() error = %v", err)
	}
	again, err := restored.Snapshot(commitA)
	if err != nil {
		t.Fatal(err)
	}
	if again.Hash != original.Hash || string(again.Canonical) != string(original.Canonical) {
		t.Errorf("the restored snapshot is\n%s\nwant\n%s", again.Canonical, original.Canonical)
	}
}

func reviewStage(t *testing.T) definition.Stage {
	t.Helper()
	stage, found := mustParse(t, definitionX, reviewChain).Stage("review")
	if !found {
		t.Fatal("Stage(review) not found")
	}
	return stage
}

func approval(head string) definition.ReviewEvidence {
	return definition.ReviewEvidence{Associated: true, Open: true, Head: head, Reviews: []definition.Review{{Verdict: definition.ReviewApproved, Commit: head}}}
}

// review_approved needs the Reviewer's approval of the current head
// (Q5); the verified head is recorded with the declaration.
func TestDeclareApprovedWithTheReviewersApprovalOfTheCurrentHead(t *testing.T) {
	for name, review := range map[string]definition.ReviewEvidence{
		"one approval": approval(publishedHead),
		"an approval after a change request of an earlier head": {Associated: true, Open: true, Head: publishedHead, Reviews: []definition.Review{
			{Verdict: definition.ReviewChangesRequested, Commit: otherHead}, {Verdict: definition.ReviewApproved, Commit: publishedHead},
		}},
	} {
		source := &evidence{review: review}
		declaration, err := reviewStage(t).Declare(t.Context(), role.Reviewer, "approved", source)
		if err != nil {
			t.Fatalf("%s: Declare() error = %v", name, err)
		}
		if want := (definition.Declaration{Outcome: "approved", Kind: "review_approved", Head: publishedHead, EndsAttempt: true}); declaration != want {
			t.Errorf("%s: Declare() = %+v, want %+v", name, declaration, want)
		}
		if source.reads == 0 {
			t.Errorf("%s: Declare() accepted review_approved without reading its evidence", name)
		}
	}
}

// Without the Reviewer's approval of the current head, review_approved
// is refused (Q5): no review, another verdict, an approval of a stale head,
// an approval that a later change request of the same head replaced, or no
// open Change Proposal.
func TestDeclareRefusesApprovedWithoutTheReviewersApprovalOfTheCurrentHead(t *testing.T) {
	for name, review := range map[string]definition.ReviewEvidence{
		"no associated Change Proposal": {Reviews: []definition.Review{{Verdict: definition.ReviewApproved, Commit: publishedHead}}},
		"closed Change Proposal":        {Associated: true, Head: publishedHead, Reviews: []definition.Review{{Verdict: definition.ReviewApproved, Commit: publishedHead}}},
		"no review":                     {Associated: true, Open: true, Head: publishedHead},
		"changes requested":             {Associated: true, Open: true, Head: publishedHead, Reviews: []definition.Review{{Verdict: definition.ReviewChangesRequested, Commit: publishedHead}}},
		"commented":                     {Associated: true, Open: true, Head: publishedHead, Reviews: []definition.Review{{Verdict: definition.ReviewCommented, Commit: publishedHead}}},
		"approval of a stale head":      {Associated: true, Open: true, Head: otherHead, Reviews: []definition.Review{{Verdict: definition.ReviewApproved, Commit: publishedHead}}},
		"approval replaced by a change request": {Associated: true, Open: true, Head: publishedHead, Reviews: []definition.Review{
			{Verdict: definition.ReviewApproved, Commit: publishedHead}, {Verdict: definition.ReviewChangesRequested, Commit: publishedHead},
		}},
		"unobserved head": {Associated: true, Open: true, Reviews: []definition.Review{{Verdict: definition.ReviewApproved}}},
	} {
		_, err := reviewStage(t).Declare(t.Context(), role.Reviewer, "approved", &evidence{review: review})
		if !errors.Is(err, definition.ErrOutcomeEvidence) {
			t.Errorf("%s: Declare() error = %v, want ErrOutcomeEvidence", name, err)
		}
	}
}

// A Developer cannot declare a review outcome (Q18), whatever the evidence,
// and the Role is checked before any evidence is read.
func TestDeclareRefusesReviewApprovedToEveryOtherRole(t *testing.T) {
	for _, actor := range []role.ID{role.Developer, role.Planner, role.ID("")} {
		source := &evidence{review: approval(publishedHead), proposal: definition.ChangeProposalEvidence{Associated: true, Open: true, Head: publishedHead, PublishedHead: publishedHead}}
		_, err := reviewStage(t).Declare(t.Context(), actor, "approved", source)
		if !errors.Is(err, definition.ErrOutcomeNotAuthorized) {
			t.Errorf("Declare(%q) error = %v, want ErrOutcomeNotAuthorized", actor, err)
		}
		if source.reads != 0 {
			t.Errorf("Declare(%q) read evidence before checking Role authority", actor)
		}
	}
}

func TestDeclarePropagatesReviewEvidenceReadFailures(t *testing.T) {
	unavailable := errors.New("GitHub is unavailable")
	_, err := reviewStage(t).Declare(t.Context(), role.Reviewer, "approved", &evidence{err: unavailable})
	if !errors.Is(err, unavailable) || errors.Is(err, definition.ErrOutcomeEvidence) {
		t.Fatalf("Declare() error = %v, want the evidence read failure, not missing evidence", err)
	}
}

// The fake evidence of definition_test.go serves both evidence kinds.
var _ definition.Evidence = (*evidence)(nil)
