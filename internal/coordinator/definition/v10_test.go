package definition_test

// Phase-two slice V10 (plan sections 3.5 and 3.8; Q16, decided 2026-12-10
// for actions; open questions 3 and 4 of the V10 brief as the orchestrator
// accepted them on 2026-12-11): the target of human triggers and of label
// and comment actions, as the Definition expresses it. Written from the
// plan before the implementation.
//
// The Definition vocabulary these tests assume:
//
//   - A github_label trigger, and a github_label_add,
//     github_label_remove, or github_comment action, takes the optional
//     member on, beside its kind as actor and ignore_failure are: issue, the
//     Work Item's Issue, which is the default, or change_proposal, the Work
//     Item's current Change Proposal. No other trigger or action kind takes
//     it, and no other value is a target, as in:
//
//	pr_fix:
//	  triggers:
//	    - github_label: work:fix
//	      on: change_proposal
//	  outcomes:
//	    published:
//	      kind: change_proposal_published
//	      actions:
//	        - github_comment: { text: Fixed., include_agent_output: true }
//	          on: change_proposal
//
//   - The target is part of the occurrence a trigger subscribes to: the
//     same label may activate one Stage on the Issue and another
//     on the Change Proposal, while two Stages on the same target are
//     rejected as before (one occurrence activates at most one Stage). An
//     action has no target: it runs the same Stage wherever a person runs it
//     (M8 slice S4, UI-Q11).
//   - The label rules of V12 apply on both targets.
//   - Parse reads the target into Trigger.OnChangeProposal and
//     Action.OnChangeProposal, false for the Issue, so the Issue's triggers
//     and actions read as before.
//   - The canonical snapshot (Q8) writes the target of every trigger and
//     action of a kind that takes one explicitly: on: issue and no member
//     are one Definition, on: change_proposal another.
//   - The schema: $defs trigger gains the shared property on, as it has
//     actor and reactivates, so a target on a kind that takes none is
//     Parse's semantic rule; each action alternative of a kind that takes a
//     target gains on, so a target on any other action kind is rejected by
//     both. The GitHub provider's schema golden
//     (internal/provider/github/testdata/workflow-schema.json) holds them,
//     and the kinds' descriptions name the Change Proposal target.

import (
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
)

// v10Commit is the source commit of the V10 snapshots.
const v10Commit = "1010101010101010101010101010101010101010"

// v10Targets publishes a Change Proposal whose outcome acts on both targets,
// and subscribes pr_fix to the label work:fix on the Change Proposal and to
// the action fix, and issue_fix to the same label on the Issue and to the
// action rework.
const v10Targets = `version: 1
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
          - github_label_add: work:ready
            on: change_proposal
          - github_comment: { text: The Change Proposal is ready., include_agent_output: true }
            on: change_proposal
          - github_label_remove: work:draft
            on: change_proposal
            ignore_failure: true
          - github_comment: The work is published.
            on: issue
          - github_label_add: work:published
          - omnigrex_event: proposal.published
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
  pr_fix:
    profile: developer
    instructions: Fix what a maintainer asked for on the Change Proposal.
    inputs: [work_item]
    triggers:
      - github_label: work:fix
        on: change_proposal
      - omnigrex_action: fix
        description: Fix the Change Proposal.
        reactivates: true
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
  issue_fix:
    profile: developer
    instructions: Rework the request of the Issue.
    inputs: [work_item]
    triggers:
      - github_label: work:fix
      - omnigrex_action: rework
        description: Rework the request.
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
`

// Lines of v10Targets that the tests replace.
const (
	prFixLabel     = "      - github_label: work:fix\n        on: change_proposal\n"
	reworkAction   = "      - omnigrex_action: rework\n        description: Rework the request.\n"
	issueFixLabel  = "      - github_label: work:fix\n" + reworkAction
	readyAction    = "          - github_label_add: work:ready\n            on: change_proposal\n"
	publishedLabel = "          - github_label_add: work:published\n"
)

// withV10 is v10Targets with old replaced by replacement once.
func withV10(old, replacement string) string {
	if !strings.Contains(v10Targets, old) {
		panic("v10Targets holds no " + old)
	}
	return strings.Replace(v10Targets, old, replacement, 1)
}

// Decided 2026-12-10 (plan section 3.8): every place that runs label and
// comment actions takes them on the Change Proposal: an outcome's actions,
// a waiting outcome's, on_start, on_limit_exhausted, on_handoff, on_cancel,
// and a github_checks Stage's outcomes.
func TestEveryActionPlaceTakesTheChangeProposalTarget(t *testing.T) {
	onProposal := "- github_label_add: work:seen\n  on: change_proposal\n- github_comment: Seen.\n  on: change_proposal\n- github_label_remove: work:new\n  on: change_proposal\n"
	for name, content := range map[string]string{
		"an outcome's actions":     withPublishedActions(outcomeActions(onProposal)),
		"a waiting outcome's":      withWaitingActions(outcomeActions(onProposal)),
		"on_start":                 withOnStart(hookActions("      ", onProposal)),
		"on_limit_exhausted":       withOnLimitExhausted(hookActions("      ", onProposal)),
		"on_handoff":               withOnHandoff(hookActions("  ", onProposal, "- github_comment: { text: A human needs to take over., include_handoff_cause: true }\n  on: change_proposal\n")),
		"on_cancel":                withOnCancel(hookActions("  ", onProposal)),
		"a github_checks outcome":  withChecksPassedActions(hookActions("          ", onProposal)),
		"the Issue target, stated": withPublishedActions(outcomeActions("- github_label_add: work:seen\n  on: issue\n")),
	} {
		wantAccepted(t, name, content)
	}
}

// Only github_label triggers and the three label and
// comment actions take a target; a target is issue or change_proposal.
func TestATargetIsTakenOnlyByLabelAndCommentKinds(t *testing.T) {
	for name, tc := range map[string]struct {
		content string
		names   []string
	}{
		"an event trigger": {strings.Replace(v10Targets, "      - omnigrex_event: workflow.started\n",
			"      - omnigrex_event: workflow.started\n        on: change_proposal\n", 1), []string{"on", "omnigrex_event"}},
		"a review trigger": {withV10(prFixLabel, prFixLabel+"      - github_pull_request_review: changes_requested\n        on: change_proposal\n"),
			[]string{"on", "github_pull_request_review"}},
		"a push trigger": {withV10(prFixLabel, prFixLabel+"      - github_push: change_proposal\n        on: issue\n"),
			[]string{"on", "github_push"}},
		"an action trigger": {withV10(reworkAction, reworkAction+"        on: issue\n"), []string{"on", "rework"}},
		"an event action": {withV10("          - omnigrex_event: proposal.published\n",
			"          - omnigrex_event: proposal.published\n            on: change_proposal\n"), []string{"on"}},
		"an unknown trigger target": {withV10(prFixLabel, "      - github_label: work:fix\n        on: pull_request\n"), []string{"on"}},
		"an unknown action target":  {withV10(readyAction, "          - github_label_add: work:ready\n            on: pull_request\n"), []string{"on"}},
		"a target in another case":  {withV10(readyAction, "          - github_label_add: work:ready\n            on: Change_Proposal\n"), []string{"on"}},
		"an empty target":           {withV10(prFixLabel, "      - github_label: work:fix\n        on: \"\"\n"), []string{"on"}},
		"a boolean target":          {withV10(prFixLabel, "      - github_label: work:fix\n        on: true\n"), []string{"on"}},
		"a list of targets":         {withV10(prFixLabel, "      - github_label: work:fix\n        on: [issue, change_proposal]\n"), []string{"on"}},
		"a target inside a comment's object form": {withV10("          - github_comment: { text: The Change Proposal is ready., include_agent_output: true }\n            on: change_proposal\n",
			"          - github_comment: { text: The Change Proposal is ready., include_agent_output: true, on: change_proposal }\n"), []string{"on"}},
	} {
		wantRejected(t, name, tc.content, tc.names...)
	}
}

// Open question 4 of the V10 brief: the target is part of the occurrence.
// One label may activate a Stage on the Issue and another on the
// Change Proposal; on one target, at most one Stage subscribes it, in any
// case of the label, and on: issue is the target of a trigger without one.
func TestTheTargetIsPartOfTheOccurrence(t *testing.T) {
	wantAccepted(t, "the same label on the Issue and on the Change Proposal", v10Targets)
	for name, tc := range map[string]struct {
		content string
		names   []string
	}{
		"one label on the Change Proposal twice": {withV10(issueFixLabel, "      - github_label: work:fix\n        on: change_proposal\n"+reworkAction),
			[]string{"pr_fix", "issue_fix", "work:fix"}},
		"one label in two cases on the Change Proposal": {withV10(issueFixLabel, "      - github_label: Work:Fix\n        on: change_proposal\n"+reworkAction),
			[]string{"pr_fix", "issue_fix"}},
		"one action twice": {withV10(reworkAction, "      - omnigrex_action: fix\n        description: Rework the request.\n"),
			[]string{"pr_fix", "issue_fix", "fix"}},
		"one label on the Issue, stated and implicit": {withV10(prFixLabel, "      - github_label: work:fix\n        on: issue\n"),
			[]string{"pr_fix", "issue_fix", "work:fix"}},
	} {
		wantRejected(t, name, tc.content, tc.names...)
	}
}

// V12's label rules apply on both targets: a trigger label on the Change
// Proposal is no label that Omnigrex owns and no indicator, and a label
// action on the Change Proposal names neither.
func TestTheLabelRulesApplyOnTheChangeProposal(t *testing.T) {
	indicated := strings.Replace(v10Targets, "version: 1\n", "version: 1\nstates:\n  human_handoff: {github_label: work:stuck}\n", 1)
	for name, tc := range map[string]struct {
		content string
		names   []string
	}{
		"omnigrex:run as a trigger label": {withV10(prFixLabel, "      - github_label: omnigrex:run\n        on: change_proposal\n"), []string{"omnigrex:run"}},
		"a binding label as a trigger label": {withV10(prFixLabel, "      - github_label: omnigrex:workflow:y\n        on: change_proposal\n"),
			[]string{"omnigrex:workflow:y"}},
		"an indicator as a trigger label": {strings.Replace(indicated, prFixLabel, "      - github_label: work:stuck\n        on: change_proposal\n", 1),
			[]string{"work:stuck"}},
		"an indicator in a label action": {strings.Replace(indicated, readyAction, "          - github_label_add: work:stuck\n            on: change_proposal\n", 1),
			[]string{"work:stuck"}},
		"an owned label in a label action": {withV10(readyAction, "          - github_label_remove: omnigrex:run\n            on: change_proposal\n"),
			[]string{"omnigrex:run"}},
	} {
		wantRejected(t, name, tc.content, tc.names...)
	}
}

// Q8: the snapshot holds the target of every trigger and action of a kind
// that takes one, written explicitly, so on: issue is the Definition
// without a target and on: change_proposal another; a restored snapshot
// is the Definition it was taken of.
func TestTheSnapshotWritesTheTargetExplicitly(t *testing.T) {
	hash := func(content string) string {
		t.Helper()
		return snapshotOf(t, content, v10Commit).Hash
	}
	for name, pair := range map[string][2]string{
		"a trigger on the Issue, stated": {v10Targets, withV10(issueFixLabel, "      - github_label: work:fix\n        on: issue\n"+reworkAction)},
		"an action on the Issue, stated": {v10Targets, withV10(publishedLabel, "          - github_label_add: work:published\n            on: issue\n")},
	} {
		if hash(pair[0]) != hash(pair[1]) {
			t.Errorf("%s: the snapshots differ, want on: issue to be the default", name)
		}
	}
	for name, pair := range map[string][2]string{
		"a trigger's target": {v10Targets, strings.Replace(withV10(prFixLabel, "      - github_label: work:fix\n"), issueFixLabel, "      - github_label: work:fix\n        on: change_proposal\n"+reworkAction, 1)},
		"an action's target": {v10Targets, withV10(publishedLabel, "          - github_label_add: work:published\n            on: change_proposal\n")},
	} {
		if hash(pair[0]) == hash(pair[1]) {
			t.Errorf("%s: the snapshots are equal, want the target in the snapshot", name)
		}
	}

	snapshot := snapshotOf(t, v10Targets, v10Commit)
	for _, member := range []string{`"on":"issue"`, `"on":"change_proposal"`} {
		if !strings.Contains(string(snapshot.Canonical), member) {
			t.Errorf("the snapshot %s holds no %s", snapshot.Canonical, member)
		}
	}
	// The label trigger of issue_fix and the label action work:published,
	// written without a target, are written with the Issue's.
	if count := strings.Count(string(snapshot.Canonical), `"on":"issue"`); count != 3 {
		t.Errorf("the snapshot %s writes on: issue %d times, want it for the Issue trigger and the two Issue actions", snapshot.Canonical, count)
	}
	if plain := snapshotOf(t, walkingSkeleton, v10Commit); strings.Contains(string(plain.Canonical), `"on"`) {
		t.Errorf("the walking skeleton's snapshot %s holds a target, want one only for a kind that takes it", plain.Canonical)
	}

	restored, err := definition.Restore(snapshot.Hash, snapshot.Canonical)
	if err != nil {
		t.Fatalf("Restore() error = %v", err)
	}
	again, err := restored.Snapshot(v10Commit)
	if err != nil {
		t.Fatalf("Snapshot() of the restored Definition error = %v", err)
	}
	if again.Hash != snapshot.Hash {
		t.Errorf("the restored Definition's snapshot %s, want the snapshot it was restored from:\n%s", again.Canonical, snapshot.Canonical)
	}
	parsed := mustParse(t, definitionX, v10Targets)
	for _, stage := range []string{"pr_fix", "issue_fix"} {
		if got, want := triggersOf(t, restored, stage), triggersOf(t, parsed, stage); !slices.Equal(got, want) {
			t.Errorf("restored Stage %s Triggers() = %+v, want %+v", stage, got, want)
		}
	}
}

// Q7: the generated schema and Parse agree on the target: the schema
// describes the member and its values for the kinds that take it; which
// trigger kind takes it, and one Stage per occurrence and target, are
// Parse's alone, as for actor.
func TestSchemaAndValidatorAgreeOnTheTarget(t *testing.T) {
	schema := generatedSchema(t)
	for name, tc := range map[string]schemaCase{
		"targets of triggers and actions": {content: v10Targets, valid: true},
		"the Issue target, stated":        {content: withV10(publishedLabel, "          - github_label_add: work:published\n            on: issue\n"), valid: true},
		"an unknown trigger target":       {content: withV10(prFixLabel, "      - github_label: work:fix\n        on: pull_request\n")},
		"an unknown action target":        {content: withV10(readyAction, "          - github_label_add: work:ready\n            on: pull_request\n")},
		"a boolean target":                {content: withV10(prFixLabel, "      - github_label: work:fix\n        on: true\n")},
		"a target on an event action": {content: withV10("          - omnigrex_event: proposal.published\n",
			"          - omnigrex_event: proposal.published\n            on: change_proposal\n")},
		"a target on a push trigger": {content: withV10(prFixLabel, prFixLabel+"      - github_push: change_proposal\n        on: change_proposal\n"), semantic: true},
		"a target on an event trigger": {content: strings.Replace(v10Targets, "      - omnigrex_event: workflow.started\n",
			"      - omnigrex_event: workflow.started\n        on: issue\n", 1), semantic: true},
		"one label on the Change Proposal twice": {content: withV10(issueFixLabel, "      - github_label: work:fix\n        on: change_proposal\n"+reworkAction), semantic: true},
	} {
		schemaErr := validateDocument(t, schema, tc.content)
		_, parseErr := definition.Parse(definitionX, []byte(tc.content))
		if !tc.semantic && (schemaErr == nil) != tc.valid {
			t.Errorf("%s: schema verdict %v, want valid %t", name, schemaErr, tc.valid)
		}
		if tc.semantic && schemaErr != nil {
			t.Errorf("%s: schema verdict %v, want the schema to accept what only Parse rejects", name, schemaErr)
		}
		if (parseErr == nil) != tc.valid {
			t.Errorf("%s: Parse() error = %v, want valid %t", name, parseErr, tc.valid)
		}
	}
}

// Orchestrator decision of 2026-12-12 on the V10 test author's question 2:
// a trigger with on: change_proposal fires only on the Work Item's current
// Change Proposal, so it provides the change_proposal input, and a Stage
// may require it when every trigger that subscribes it targets the Change
// Proposal. A trigger on the Issue keeps V9's rule: a Stage that one of
// them subscribes may not require the input.
func TestAChangeProposalTriggerProvidesTheChangeProposalInput(t *testing.T) {
	const (
		prFixInputs   = "    instructions: Fix what a maintainer asked for on the Change Proposal.\n    inputs: [work_item]\n"
		withProposal  = "    instructions: Fix what a maintainer asked for on the Change Proposal.\n    inputs: [work_item, change_proposal]\n"
		issueFixInput = "    instructions: Rework the request of the Issue.\n    inputs: [work_item]\n"
	)
	wantAccepted(t, "a Stage whose every trigger targets the Change Proposal", withV10(prFixInputs, withProposal))
	mixed := strings.Replace(withV10(prFixInputs, withProposal), prFixLabel, prFixLabel+"      - github_label: work:mixed\n", 1)
	wantRejected(t, "a Stage that a trigger on the Issue also subscribes", mixed, "pr_fix", "work:mixed", "change_proposal")
	wantRejected(t, "a Stage whose triggers target the Issue",
		withV10(issueFixInput, "    instructions: Rework the request of the Issue.\n    inputs: [work_item, change_proposal]\n"), "issue_fix", "change_proposal")
	optional := strings.Replace(mixed, withProposal, "    instructions: Fix what a maintainer asked for on the Change Proposal.\n    inputs: [work_item, {change_proposal: {optional: true}}]\n", 1)
	wantAccepted(t, "a mixed Stage whose change_proposal input is optional", optional)
}
