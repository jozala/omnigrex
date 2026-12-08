package definition_test

// Phase-two slice V3 (plan sections 3.7-3.12 and 4; Q5, Q11, Q12, Q14, Q18,
// Q19, Q22): the review_changes_requested outcome kind with its Role
// authority and evidence contract, per-Stage activation budgets, and the
// hooks on_limit_exhausted and on_handoff. The tests are written from the
// plan before the implementation.
//
// The YAML vocabulary follows the illustrative Definition of plan section 4
// where it is concrete (max_activations_per_attempt on a Stage, and
// changes_requested: { kind: review_changes_requested } with an
// omnigrex_event action), and these choices where it is not:
//
//   - max_activations_per_attempt is an optional Stage member, an integer
//     of at least 1. It limits how many activations of the Stage in one
//     Attempt may end in an agent-declared outcome (Q11). A Stage without it
//     has a budget of 1, so an event loop is always bounded (plan section
//     3.4) and V2's once-per-Attempt bound becomes the default budget.
//   - on_limit_exhausted is an optional Stage member: a non-empty list of
//     actions, run once when an activation of the Stage is refused because
//     its budget is exhausted, before the Work Item moves to Human Handoff
//     (Q11, Q19).
//   - on_handoff is an optional top-level member of the Definition, beside
//     version and stages: a non-empty list of actions, run once whenever an
//     Attempt of the Workflow moves to Human Handoff, whatever its cause
//     (Q12, Q19). A Human Handoff always concerns the whole Work Item, so the
//     hook is the Workflow's, not a Stage's.
//   - Neither hook emits an omnigrex_event: an Attempt in Human Handoff
//     activates no Stage, so such an event could only be lost.
//   - Hook labels are labels the Definition names: they follow every label
//     rule of V2 (no label Omnigrex owns, in any case) and are listed by
//     Labels().
//   - The default Human Handoff label omnigrex:human-handoff is a label that
//     Omnigrex owns (githubsettings.Builtin), like omnigrex:completed.
//   - A label action never names a Stage status label, in any case: status
//     labels are projected level-based by the coordinator (Q19), so an action
//     that adds or removes one would fight the projection (V2 r3 nit).
//
// Expected API of package internal/coordinator/definition, beside V2's:
//
//	// MaxActivationsPerAttempt is the Stage's activation budget per
//	// Attempt (Q11): max_activations_per_attempt, or 1 without it.
//	func (Stage) MaxActivationsPerAttempt() int
//	// OnLimitExhausted is the Stage's on_limit_exhausted hook, nil without one.
//	func (Stage) OnLimitExhausted() []Action
//	// OnHandoff is the Workflow's on_handoff hook, nil without one.
//	func (Definition) OnHandoff() []Action
//	// ReviewChangesRequested is the state of a native review that requests
//	// changes.
//	const ReviewChangesRequested = "CHANGES_REQUESTED"
//
// The review_changes_requested contract (Q5) mirrors review_approved: the
// Work Item's associated, open Change Proposal, whose latest native review
// by Reviewer authority requests changes on its current head; the verified
// head is the Declaration's Head. Only a Reviewer may declare it (Q18),
// checked before any evidence is read. For both review kinds the
// coordinator puts into ReviewEvidence.Reviews only the native reviews
// submitted since the declaring activation started (V3 carry-over 5), so an
// earlier review of the same head is no evidence; the scenarios of package
// configurabletarget pin that end to end.

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/githubsettings"
	"github.com/jozala/omnigrex/internal/role"
)

// reviewLoop is the change loop of plan section 4 without the CI Stage: the
// review Stage requests changes, which activates review_fix on the Developer
// Profile, whose published fix activates review again. Its Stages use every
// V3 construct.
const reviewLoop = `version: 1
on_handoff:
  - github_label_add: work:needs-attention
  - github_comment: A human needs to take over.
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [issue]
    status_label: omnigrex:developing
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
  review:
    profile: reviewer
    instructions: Review the Change Proposal; approve it or request changes.
    inputs: [issue, change_proposal]
    status_label: omnigrex:reviewing
    max_activations_per_attempt: 3
    triggers:
      - omnigrex_event: proposal.published
      - omnigrex_event: fix.published
    outcomes:
      approved:
        kind: review_approved
        ends_attempt: true
      changes_requested:
        kind: review_changes_requested
        actions:
          - omnigrex_event: review.changes_requested
  review_fix:
    profile: developer
    instructions: Address the requested changes on the Change Proposal.
    inputs: [issue, change_proposal, event]
    max_activations_per_attempt: 2
    on_limit_exhausted:
      - github_label_add: work:review-limit
      - github_comment: The review loop reached its limit.
    triggers:
      - omnigrex_event: review.changes_requested
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: fix.published
`

func v3Replace(t *testing.T, content, old, replacement string) string {
	t.Helper()
	if !strings.Contains(content, old) {
		t.Fatalf("the fixture has no %q", old)
	}
	return strings.Replace(content, old, replacement, 1)
}

func TestParseReadsTheReviewLoop(t *testing.T) {
	parsed := mustParse(t, definitionX, reviewLoop)
	review, found := parsed.Stage("review")
	if !found {
		t.Fatal("Stage(review) not found")
	}
	fix, found := parsed.Stage("review_fix")
	if !found {
		t.Fatal("Stage(review_fix) not found")
	}
	development, _ := parsed.Stage("development")
	if got := review.MaxActivationsPerAttempt(); got != 3 {
		t.Errorf("review budget = %d, want 3", got)
	}
	if got := fix.MaxActivationsPerAttempt(); got != 2 {
		t.Errorf("review_fix budget = %d, want 2", got)
	}
	if got := development.MaxActivationsPerAttempt(); got != 1 {
		t.Errorf("development budget = %d, want the default 1", got)
	}
	if fix.Profile() != "developer" || !equalNames(fix.Inputs(), []string{"issue", "change_proposal", "event"}) {
		t.Errorf("review_fix = profile %q inputs %q, want the developer with issue, change_proposal, and event", fix.Profile(), fix.Inputs())
	}
	wantOutcomes := []definition.Outcome{
		{Name: "approved", Kind: "review_approved", EndsAttempt: true},
		{Name: "changes_requested", Kind: "review_changes_requested"},
	}
	outcomes := review.Outcomes()
	slices.SortFunc(outcomes, func(left, right definition.Outcome) int { return strings.Compare(left.Name, right.Name) })
	if !slices.Equal(outcomes, wantOutcomes) {
		t.Errorf("review outcomes = %+v, want %+v", outcomes, wantOutcomes)
	}
	if actions := review.OutcomeActions("changes_requested"); len(actions) != 1 || actions[0] != (definition.Action{Kind: definition.ActionEvent, Value: "review.changes_requested"}) {
		t.Errorf("changes_requested actions = %+v, want the review.changes_requested event", actions)
	}
	if activated, found := parsed.Activated("review.changes_requested"); !found || activated.Name() != "review_fix" {
		t.Errorf("Activated(review.changes_requested) = %q, %t, want review_fix", activated.Name(), found)
	}
	if activated, found := parsed.Activated("fix.published"); !found || activated.Name() != "review" {
		t.Errorf("Activated(fix.published) = %q, %t, want review", activated.Name(), found)
	}
	wantExhausted := []definition.Action{
		{Kind: definition.ActionLabelAdd, Value: "work:review-limit"},
		{Kind: definition.ActionComment, Value: "The review loop reached its limit."},
	}
	if got := fix.OnLimitExhausted(); !slices.Equal(got, wantExhausted) {
		t.Errorf("review_fix on_limit_exhausted = %+v, want %+v", got, wantExhausted)
	}
	if got := review.OnLimitExhausted(); got != nil {
		t.Errorf("review on_limit_exhausted = %+v, want none", got)
	}
	wantHandoff := []definition.Action{
		{Kind: definition.ActionLabelAdd, Value: "work:needs-attention"},
		{Kind: definition.ActionComment, Value: "A human needs to take over."},
	}
	if got := parsed.OnHandoff(); !slices.Equal(got, wantHandoff) {
		t.Errorf("on_handoff = %+v, want %+v", got, wantHandoff)
	}
	if got := mustParse(t, definitionX, walkingSkeleton).OnHandoff(); got != nil {
		t.Errorf("the walking skeleton's on_handoff = %+v, want none", got)
	}
	labels := parsed.Labels()
	for _, label := range []string{"work:needs-attention", "work:review-limit"} {
		if !slices.Contains(labels, label) {
			t.Errorf("Labels() = %q, want the hook label %s", labels, label)
		}
	}
}

func TestParseAcceptsV3Constructs(t *testing.T) {
	for name, content := range map[string]string{
		"the review loop": reviewLoop,
		"a budget on the walking skeleton": v3Replace(t, walkingSkeleton, "    profile: developer\n",
			"    profile: developer\n    max_activations_per_attempt: 1\n"),
		"a large budget": v3Replace(t, reviewLoop, "max_activations_per_attempt: 3", "max_activations_per_attempt: 50"),
		"on_handoff alone": v3Replace(t, walkingSkeleton, "version: 1\n",
			"version: 1\non_handoff:\n  - github_label_remove: work:started\n"),
		"on_limit_exhausted alone": v3Replace(t, walkingSkeleton, "    profile: developer\n",
			"    profile: developer\n    on_limit_exhausted:\n      - github_comment: Done twice.\n"),
		"no hooks": v3Replace(t, v3Replace(t, reviewLoop,
			"on_handoff:\n  - github_label_add: work:needs-attention\n  - github_comment: A human needs to take over.\n", ""),
			"    on_limit_exhausted:\n      - github_label_add: work:review-limit\n      - github_comment: The review loop reached its limit.\n", ""),
		"changes requested ending the Attempt": v3Replace(t, reviewLoop,
			"        kind: review_changes_requested\n        actions:\n          - omnigrex_event: review.changes_requested\n",
			"        kind: review_changes_requested\n        ends_attempt: true\n        actions:\n          - omnigrex_event: review.changes_requested\n"),
	} {
		if _, err := definition.Parse(definitionX, []byte(content)); err != nil {
			t.Errorf("%s: Parse() error = %v\n%s", name, err, content)
		}
	}
}

func TestParseRejectsInvalidV3Constructs(t *testing.T) {
	for name, content := range map[string]string{
		"a zero budget":       v3Replace(t, reviewLoop, "max_activations_per_attempt: 3", "max_activations_per_attempt: 0"),
		"a negative budget":   v3Replace(t, reviewLoop, "max_activations_per_attempt: 3", "max_activations_per_attempt: -1"),
		"a fractional budget": v3Replace(t, reviewLoop, "max_activations_per_attempt: 3", "max_activations_per_attempt: 1.5"),
		"a string budget":     v3Replace(t, reviewLoop, "max_activations_per_attempt: 3", "max_activations_per_attempt: \"3\""),
		"an empty on_handoff": v3Replace(t, walkingSkeleton, "version: 1\n", "version: 1\non_handoff: []\n"),
		"an empty on_limit_exhausted": v3Replace(t, walkingSkeleton, "    profile: developer\n",
			"    profile: developer\n    on_limit_exhausted: []\n"),
		"a Stage on_handoff": v3Replace(t, walkingSkeleton, "    profile: developer\n",
			"    profile: developer\n    on_handoff:\n      - github_comment: Handed off.\n"),
		"a top-level on_limit_exhausted": v3Replace(t, walkingSkeleton, "version: 1\n",
			"version: 1\non_limit_exhausted:\n  - github_comment: Limit reached.\n"),
		"an unregistered hook action": v3Replace(t, walkingSkeleton, "version: 1\n",
			"version: 1\non_handoff:\n  - github_close: true\n"),
		"an on_handoff event": v3Replace(t, reviewLoop, "  - github_comment: A human needs to take over.\n",
			"  - omnigrex_event: work.handed-off\n"),
		"an on_limit_exhausted event": v3Replace(t, reviewLoop, "      - github_comment: The review loop reached its limit.\n",
			"      - omnigrex_event: review.limited\n"),
		"an ignore_failure hook action (V7)": v3Replace(t, reviewLoop, "  - github_comment: A human needs to take over.\n",
			"  - { github_comment: A human needs to take over., ignore_failure: true }\n"),
	} {
		_, err := definition.Parse(definitionX, []byte(content))
		wantInvalid(t, name, err)
	}
}

// The hooks name labels too: they never name a label that Omnigrex owns, in
// any case, now including the default Human Handoff label (Q12, Q19).
func TestParseRejectsBuiltinLabelsInHooks(t *testing.T) {
	for _, label := range append(slices.Clone(builtinLabels), githubsettings.DefaultHumanHandoffLabel, "Omnigrex:Human-Handoff") {
		for name, content := range map[string]string{
			"an on_handoff label addition": v3Replace(t, reviewLoop, "  - github_label_add: work:needs-attention\n", "  - github_label_add: "+label+"\n"),
			"an on_handoff label removal":  v3Replace(t, reviewLoop, "  - github_label_add: work:needs-attention\n", "  - github_label_remove: "+label+"\n"),
			"an on_limit_exhausted label addition": v3Replace(t, reviewLoop, "      - github_label_add: work:review-limit\n",
				"      - github_label_add: "+label+"\n"),
		} {
			_, err := definition.Parse(definitionX, []byte(content))
			wantInvalid(t, name+" "+label, err)
		}
	}
}

// The default Human Handoff label is one that Omnigrex owns, so no Stage
// status label or label action may name it, in any case (Q12, Q19).
func TestParseRejectsTheHumanHandoffLabel(t *testing.T) {
	if !githubsettings.Builtin(githubsettings.DefaultHumanHandoffLabel) || !githubsettings.Builtin("OMNIGREX:HUMAN-HANDOFF") {
		t.Errorf("Builtin(%s) = false, want the default Human Handoff label reserved like COMPLETED", githubsettings.DefaultHumanHandoffLabel)
	}
	for _, label := range []string{githubsettings.DefaultHumanHandoffLabel, "Omnigrex:Human-Handoff"} {
		for name, content := range map[string]string{
			"a Stage status label": withLabel(t, "status_label: omnigrex:reviewing", "status_label: "+label),
			"an outcome label addition": withLabel(t, "          - github_label_remove: work:started\n",
				"          - github_label_add: "+label+"\n"),
			"an on_start label removal": withLabel(t, "      - github_label_add: work:started\n",
				"      - github_label_remove: "+label+"\n"),
		} {
			_, err := definition.Parse(definitionX, []byte(content))
			wantInvalid(t, name+" "+label, err)
		}
	}
}

// A label action never names a Stage status label, in any case, since the
// coordinator projects status labels level-based (Q19; V2 r3 nit).
func TestParseRejectsALabelActionNamingAStatusLabel(t *testing.T) {
	for _, label := range []string{"omnigrex:reviewing", "Omnigrex:Reviewing", "omnigrex:developing", "OMNIGREX:DEVELOPING"} {
		for name, content := range map[string]string{
			"an outcome label addition": withLabel(t, "          - github_label_remove: work:started\n",
				"          - github_label_add: "+label+"\n"),
			"an on_start label removal": withLabel(t, "      - github_label_add: work:started\n",
				"      - github_label_remove: "+label+"\n"),
		} {
			_, err := definition.Parse(definitionX, []byte(content))
			wantInvalid(t, name+" "+label, err)
		}
		content := v3Replace(t, reviewLoop, "  - github_label_add: work:needs-attention\n", "  - github_label_remove: "+label+"\n")
		_, err := definition.Parse(definitionX, []byte(content))
		wantInvalid(t, "an on_handoff label removal "+label, err)
	}
}

// A snapshot keeps every V3 construct (Q8).
func TestSnapshotKeepsBudgetsAndHandoffHooks(t *testing.T) {
	original := snapshotOf(t, reviewLoop, commitA)
	for name, changed := range map[string]string{
		"another budget":                  strings.Replace(reviewLoop, "max_activations_per_attempt: 2", "max_activations_per_attempt: 4", 1),
		"a budget removed":                strings.Replace(reviewLoop, "    max_activations_per_attempt: 2\n", "", 1),
		"another on_handoff action":       strings.Replace(reviewLoop, "github_label_add: work:needs-attention", "github_label_add: work:attention", 1),
		"another on_limit_exhausted text": strings.Replace(reviewLoop, "The review loop reached its limit.", "The review limit is reached.", 1),
	} {
		if changed == reviewLoop {
			t.Fatalf("%s: the fixture changes nothing", name)
		}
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
	fix, _ := restored.Stage("review_fix")
	if fix.MaxActivationsPerAttempt() != 2 || len(fix.OnLimitExhausted()) != 2 || len(restored.OnHandoff()) != 2 {
		t.Errorf("the restored review_fix budget %d, on_limit_exhausted %+v, and on_handoff %+v, want the snapshot's", fix.MaxActivationsPerAttempt(), fix.OnLimitExhausted(), restored.OnHandoff())
	}
}

func loopReviewStage(t *testing.T) definition.Stage {
	t.Helper()
	stage, found := mustParse(t, definitionX, reviewLoop).Stage("review")
	if !found {
		t.Fatal("Stage(review) not found")
	}
	return stage
}

func changesRequested(head string) definition.ReviewEvidence {
	return definition.ReviewEvidence{Associated: true, Open: true, Head: head, Reviews: []definition.NativeReview{{State: definition.ReviewChangesRequested, Commit: head}}}
}

// review_changes_requested needs the Reviewer's native change request on
// the current head (Q5); the verified head is recorded with the
// declaration, and the outcome does not end the Attempt.
func TestDeclareChangesRequestedWithTheReviewersChangeRequestOfTheCurrentHead(t *testing.T) {
	if definition.ReviewChangesRequested != "CHANGES_REQUESTED" {
		t.Errorf("ReviewChangesRequested = %q, want GitHub's CHANGES_REQUESTED", definition.ReviewChangesRequested)
	}
	for name, review := range map[string]definition.ReviewEvidence{
		"one change request": changesRequested(publishedHead),
		"a change request after an approval of an earlier head": {Associated: true, Open: true, Head: publishedHead, Reviews: []definition.NativeReview{
			{State: "APPROVED", Commit: otherHead}, {State: "CHANGES_REQUESTED", Commit: publishedHead},
		}},
		"a change request that replaced an approval of the head": {Associated: true, Open: true, Head: publishedHead, Reviews: []definition.NativeReview{
			{State: "APPROVED", Commit: publishedHead}, {State: "CHANGES_REQUESTED", Commit: publishedHead},
		}},
	} {
		source := &evidence{review: review}
		declaration, err := loopReviewStage(t).Declare(t.Context(), role.Reviewer, "changes_requested", source)
		if err != nil {
			t.Fatalf("%s: Declare() error = %v", name, err)
		}
		if want := (definition.Declaration{Outcome: "changes_requested", Kind: "review_changes_requested", Head: publishedHead}); declaration != want {
			t.Errorf("%s: Declare() = %+v, want %+v", name, declaration, want)
		}
		if source.reads == 0 {
			t.Errorf("%s: Declare() accepted review_changes_requested without reading its evidence", name)
		}
	}
}

// Without the Reviewer's native change request on the current head,
// review_changes_requested is refused (Q5).
func TestDeclareRefusesChangesRequestedWithoutTheReviewersChangeRequestOfTheCurrentHead(t *testing.T) {
	for name, review := range map[string]definition.ReviewEvidence{
		"no associated Change Proposal": {Reviews: []definition.NativeReview{{State: "CHANGES_REQUESTED", Commit: publishedHead}}},
		"closed Change Proposal":        {Associated: true, Head: publishedHead, Reviews: []definition.NativeReview{{State: "CHANGES_REQUESTED", Commit: publishedHead}}},
		"no native review":              {Associated: true, Open: true, Head: publishedHead},
		"an approval":                   {Associated: true, Open: true, Head: publishedHead, Reviews: []definition.NativeReview{{State: "APPROVED", Commit: publishedHead}}},
		"commented":                     {Associated: true, Open: true, Head: publishedHead, Reviews: []definition.NativeReview{{State: "COMMENTED", Commit: publishedHead}}},
		"change request of a stale head": {Associated: true, Open: true, Head: otherHead, Reviews: []definition.NativeReview{
			{State: "CHANGES_REQUESTED", Commit: publishedHead},
		}},
		"change request replaced by an approval": {Associated: true, Open: true, Head: publishedHead, Reviews: []definition.NativeReview{
			{State: "CHANGES_REQUESTED", Commit: publishedHead}, {State: "APPROVED", Commit: publishedHead},
		}},
		"unobserved head": {Associated: true, Open: true, Reviews: []definition.NativeReview{{State: "CHANGES_REQUESTED"}}},
	} {
		_, err := loopReviewStage(t).Declare(t.Context(), role.Reviewer, "changes_requested", &evidence{review: review})
		if !errors.Is(err, definition.ErrOutcomeEvidence) {
			t.Errorf("%s: Declare() error = %v, want ErrOutcomeEvidence", name, err)
		}
	}
}

// Only a Reviewer may request changes (Q18), whatever the evidence, and the
// Role is checked before any evidence is read.
func TestDeclareRefusesChangesRequestedToEveryOtherRole(t *testing.T) {
	for _, actor := range []role.ID{role.Developer, role.Planner, role.ID("")} {
		source := &evidence{review: changesRequested(publishedHead), proposal: definition.ChangeProposalEvidence{Associated: true, Open: true, Head: publishedHead, PublishedHead: publishedHead}}
		_, err := loopReviewStage(t).Declare(t.Context(), actor, "changes_requested", source)
		if !errors.Is(err, definition.ErrOutcomeNotAuthorized) {
			t.Errorf("Declare(%q) error = %v, want ErrOutcomeNotAuthorized", actor, err)
		}
		if source.reads != 0 {
			t.Errorf("Declare(%q) read evidence before checking Role authority", actor)
		}
	}
}

func TestDeclarePropagatesChangeRequestEvidenceReadFailures(t *testing.T) {
	unavailable := errors.New("GitHub is unavailable")
	_, err := loopReviewStage(t).Declare(t.Context(), role.Reviewer, "changes_requested", &evidence{err: unavailable})
	if !errors.Is(err, unavailable) || errors.Is(err, definition.ErrOutcomeEvidence) {
		t.Fatalf("Declare() error = %v, want the evidence read failure, not missing evidence", err)
	}
}

// V3 registers review_changes_requested (plan section 6.5), in a file of its
// own, as TestEveryRegisteredKindHasItsOwnFile checks.
func TestRegistriesHoldWhatV3Implements(t *testing.T) {
	if kinds := definition.Registered().OutcomeKinds; !slices.Contains(kinds, "review_changes_requested") {
		t.Errorf("registered outcome kinds = %q, want review_changes_requested", kinds)
	}
}
