package definition_test

// Phase-two slice V4 (plan sections 3.3, 3.9, 4, and 6.5; Q10, Q11, Q15,
// Q17, Q18): the single non-agent Stage kind github_checks, which gates
// review on the Change Proposal's checks. The tests are written from the
// plan before the implementation, and use only Parse, Registered, and
// Schema, so they fail for the missing behavior; v4_api_test.go pins the
// accessors of the new Stage members.
//
// The YAML vocabulary follows the illustrative Definition of plan section 4
// where it is concrete (kind: github_checks, checks: required, deadline:
// 60m, and the outcomes passed and failed with omnigrex_event actions), and
// these choices where it is not:
//
//   - kind is the Stage kind (section 6.5). Without it a Stage is an agent
//     Stage, as since V1. github_checks is the only other registered kind
//     (Q10), defined in a file of its own, github_checks.go.
//   - checks selects the checks (Q10): either the string required, the
//     checks the Change Proposal's base branch requires (legacy selection
//     github_required), or a non-empty list of unique selectors, each an
//     object with a non-empty name (a check run name or a commit status
//     context), an optional source (check or status), and an optional
//     app_id (an integer of at least 1) that names the producing App
//     (legacy selection explicit). Nothing else is a selection.
//   - deadline is required: a duration string of whole seconds from 1s to
//     2h, the bounds of the legacy CI timeout (reviewpolicy.MaximumTimeout).
//     The deadline is absolute from the activation's start (legacy
//     behavior), so a head change while polling does not extend it.
//   - outcomes names only passed, failed, and timed_out, without kind: the
//     coordinator decides them from its own read of the checks, never an
//     agent (Q5, Q10). passed and failed are required; timed_out is
//     optional, and without it a deadline that passes hands the Work Item
//     off with cause CHECKS_TIMED_OUT (Q12). Each outcome may have actions
//     and ends_attempt.
//   - A github_checks Stage has no profile, instructions, inputs,
//     max_activations_per_attempt, or on_limit_exhausted: it runs no Turn
//     and holds no Participant (Q15, Q22), and it has no budget (Q11),
//     because its outcomes are not agent-declared. It may have
//     status (V12 replaced status_label) and on_start (Q19).
//   - Every trigger of a github_checks Stage must provide a Change
//     Proposal, as the change_proposal input source requires since V2: an
//     event that workflow.started or a hook emits cannot trigger it.
//   - The outcomes of github_checks verify the head they evaluated, so their
//     events provide the change_proposal and event inputs to the Stages
//     they trigger (Q17): the review Stage gets the CI result, and ci_fix
//     the failing checks, through the triggering event.
//   - An event of a github_checks outcome never triggers a github_checks
//     Stage. Without a budget of its own, a github_checks Stage is
//     re-activated only through an agent Stage, whose budget bounds the
//     loop: a github_checks Stage runs at most once plus once per
//     activation that the budgets of the agent Stages re-triggering it
//     admit, each activation bounded by its deadline (Q11).

import (
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
)

// ciGate is the change loop of plan section 4 with its CI Stage: the
// published Change Proposal activates ci, whose passed outcome starts
// review and whose failed outcome starts ci_fix on the Developer Profile;
// both fixes re-trigger ci.
const ciGate = `version: 1
on_handoff:
  - github_comment: A human needs to take over.
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    status: {github_label: omnigrex:developing}
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
  ci:
    kind: github_checks
    status: {github_label: omnigrex:waiting-for-ci}
    checks: required
    deadline: 60m
    triggers:
      - omnigrex_event: proposal.published
      - omnigrex_event: fix.published
    outcomes:
      passed:
        actions:
          - omnigrex_event: ci.passed
      failed:
        actions:
          - omnigrex_event: ci.failed
  ci_fix:
    profile: developer
    instructions: Make the failing checks pass on the Change Proposal.
    inputs: [work_item, change_proposal, event]
    max_activations_per_attempt: 3
    on_limit_exhausted:
      - github_comment: The CI repair loop reached its limit.
    triggers:
      - omnigrex_event: ci.failed
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: fix.published
  review:
    profile: reviewer
    instructions: Review the Change Proposal; approve it or request changes.
    inputs: [work_item, change_proposal, event]
    status: {github_label: omnigrex:reviewing}
    max_activations_per_attempt: 3
    triggers:
      - omnigrex_event: ci.passed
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
    inputs: [work_item, change_proposal, event]
    max_activations_per_attempt: 2
    triggers:
      - omnigrex_event: review.changes_requested
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: fix.published
`

// ciFixStage is the ci_fix Stage of ciGate as it is written there.
const ciFixStage = `  ci_fix:
    profile: developer
    instructions: Make the failing checks pass on the Change Proposal.
    inputs: [work_item, change_proposal, event]
    max_activations_per_attempt: 3
    on_limit_exhausted:
      - github_comment: The CI repair loop reached its limit.
    triggers:
      - omnigrex_event: ci.failed
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: fix.published
`

// ciStage is the ci Stage of ciGate as it is written there, for
// replacements within it.
const ciStage = `  ci:
    kind: github_checks
    status: {github_label: omnigrex:waiting-for-ci}
    checks: required
    deadline: 60m
`

// ciOutcomes are the outcomes of ciGate's ci Stage as they are written there.
const ciOutcomes = `      passed:
        actions:
          - omnigrex_event: ci.passed
      failed:
        actions:
          - omnigrex_event: ci.failed
`

func withSelection(t *testing.T, selection string) string {
	t.Helper()
	return v3Replace(t, ciGate, "    checks: required\n", selection)
}

func withDeadline(t *testing.T, deadline string) string {
	t.Helper()
	return v3Replace(t, ciGate, "    deadline: 60m\n", deadline)
}

func TestParseReadsTheCIGate(t *testing.T) {
	parsed := mustParse(t, definitionX, ciGate)
	if activated, found := parsed.Activated("proposal.published"); !found || activated.Name() != "ci" {
		t.Errorf("Activated(proposal.published) = %q, %t, want ci", activated.Name(), found)
	}
	if activated, found := parsed.Activated("fix.published"); !found || activated.Name() != "ci" {
		t.Errorf("Activated(fix.published) = %q, %t, want ci", activated.Name(), found)
	}
	if activated, found := parsed.Activated("ci.passed"); !found || activated.Name() != "review" {
		t.Errorf("Activated(ci.passed) = %q, %t, want review", activated.Name(), found)
	}
	if activated, found := parsed.Activated("ci.failed"); !found || activated.Name() != "ci_fix" {
		t.Errorf("Activated(ci.failed) = %q, %t, want ci_fix", activated.Name(), found)
	}
	ci, found := parsed.Stage("ci")
	if !found {
		t.Fatal("Stage(ci) not found")
	}
	if ci.Profile() != "" || ci.Instructions() != "" || len(ci.Inputs()) != 0 {
		t.Errorf("ci = profile %q instructions %q inputs %q, want none: a github_checks Stage runs no Turn", ci.Profile(), ci.Instructions(), ci.Inputs())
	}
	if status, declared := ci.Status(); !declared || status != (definition.Indicator{Kind: "github_label", Value: "omnigrex:waiting-for-ci"}) {
		t.Errorf("ci status = %+v, %t, want the github_label indicator omnigrex:waiting-for-ci", status, declared)
	}
	names := map[string]bool{}
	for _, outcome := range ci.Outcomes() {
		names[outcome.Name] = true
		if outcome.EndsAttempt {
			t.Errorf("ci outcome %+v ends the Attempt, want no outcome of ciGate's ci to", outcome)
		}
	}
	if len(names) != 2 || !names["passed"] || !names["failed"] {
		t.Errorf("ci outcomes = %+v, want passed and failed", ci.Outcomes())
	}
	if actions := ci.OutcomeActions("failed"); len(actions) != 1 || actions[0] != (definition.Action{Kind: definition.ActionEvent, Value: "ci.failed"}) {
		t.Errorf("failed actions = %+v, want the ci.failed event", actions)
	}
	var labels []string
	for _, name := range parsed.StageNames() {
		stage, _ := parsed.Stage(name)
		if status, declared := stage.Status(); declared {
			labels = append(labels, status.Value)
		}
	}
	if !equalNames(sortedCopy(labels), []string{"omnigrex:developing", "omnigrex:reviewing", "omnigrex:waiting-for-ci"}) {
		t.Errorf("Stage status indicators = %q, want ci's status indicator among them", labels)
	}
}

func sortedCopy(names []string) []string {
	sorted := append([]string(nil), names...)
	for i := range sorted {
		for j := i + 1; j < len(sorted); j++ {
			if sorted[j] < sorted[i] {
				sorted[i], sorted[j] = sorted[j], sorted[i]
			}
		}
	}
	return sorted
}

func TestParseAcceptsV4Constructs(t *testing.T) {
	for name, content := range map[string]string{
		"the CI gate":             ciGate,
		"an explicit check":       withSelection(t, "    checks:\n      - name: ci\n"),
		"explicit checks":         withSelection(t, "    checks:\n      - name: build\n      - name: lint\n"),
		"a check run selector":    withSelection(t, "    checks:\n      - { name: build, source: check }\n"),
		"a status selector":       withSelection(t, "    checks:\n      - { name: ci/build, source: status }\n"),
		"an App selector":         withSelection(t, "    checks:\n      - { name: build, source: check, app_id: 15368 }\n"),
		"one name of two sources": withSelection(t, "    checks:\n      - { name: build, source: check }\n      - { name: build, source: status }\n"),
		"one name of two Apps":    withSelection(t, "    checks:\n      - { name: build, app_id: 1 }\n      - { name: build, app_id: 2 }\n"),
		"the shortest deadline":   withDeadline(t, "    deadline: 1s\n"),
		"the longest deadline":    withDeadline(t, "    deadline: 2h\n"),
		"a compound deadline":     withDeadline(t, "    deadline: 1h30m\n"),
		"a timed_out outcome": v3Replace(t, ciGate, ciOutcomes,
			ciOutcomes+"      timed_out:\n        actions:\n          - github_comment: CI did not finish in time.\n          - omnigrex_event: ci.failed\n"),
		// A checks outcome need not emit an Omnigrex event. ci_fix, which
		// subscribes to ci.failed, goes too: a trigger on an event that
		// nothing emits is rejected (plan 3.4), and review_fix still emits
		// ci's fix.published.
		"an outcome without an event": v3Replace(t,
			v3Replace(t, ciGate, "      failed:\n        actions:\n          - omnigrex_event: ci.failed\n",
				"      failed:\n        actions:\n          - github_comment: CI failed.\n"),
			ciFixStage, ""),
		"no status label": v3Replace(t, ciGate, "    status: {github_label: omnigrex:waiting-for-ci}\n", ""),
		"an on_start hook": v3Replace(t, ciGate, "    status: {github_label: omnigrex:waiting-for-ci}\n",
			"    status: {github_label: omnigrex:waiting-for-ci}\n    on_start:\n      - github_comment: Waiting for CI.\n"),
		"an explicit agent kind": v3Replace(t, ciGate, "  development:\n    profile: developer\n",
			"  development:\n    kind: agent\n    profile: developer\n"),
	} {
		if _, err := definition.Parse(definitionX, []byte(content)); err != nil {
			t.Errorf("%s: Parse() error = %v\n%s", name, err, content)
		}
	}
}

func TestParseRejectsInvalidCheckSelections(t *testing.T) {
	for name, content := range map[string]string{
		"no selection":               withSelection(t, ""),
		"an unknown selection":       withSelection(t, "    checks: all\n"),
		"an empty selection":         withSelection(t, "    checks: []\n"),
		"a bare check name":          withSelection(t, "    checks: [ci]\n"),
		"a selector without a name":  withSelection(t, "    checks:\n      - { source: check }\n"),
		"an empty name":              withSelection(t, "    checks:\n      - name: \"\"\n"),
		"a blank name":               withSelection(t, "    checks:\n      - name: \"  \"\n"),
		"an unknown source":          withSelection(t, "    checks:\n      - { name: ci, source: deployment }\n"),
		"a zero App":                 withSelection(t, "    checks:\n      - { name: ci, app_id: 0 }\n"),
		"a negative App":             withSelection(t, "    checks:\n      - { name: ci, app_id: -1 }\n"),
		"a string App":               withSelection(t, "    checks:\n      - { name: ci, app_id: \"7\" }\n"),
		"an unknown selector member": withSelection(t, "    checks:\n      - { name: ci, required: true }\n"),
		"a duplicate selector":       withSelection(t, "    checks:\n      - name: ci\n      - name: ci\n"),
		"a duplicate full selector":  withSelection(t, "    checks:\n      - { name: ci, source: check, app_id: 3 }\n      - { name: ci, source: check, app_id: 3 }\n"),
		"a selection object":         withSelection(t, "    checks: { name: ci }\n"),
		// V4 round 1, I2: a commit status has no App identity, so a status
		// selector cannot name the App that produces it (legacy
		// reviewpolicy.Validate).
		"a status of an App": withSelection(t, "    checks:\n      - { name: ci, source: status, app_id: 7 }\n"),
	} {
		_, err := definition.Parse(definitionX, []byte(content))
		wantInvalid(t, name, err)
	}
}

func TestParseRejectsInvalidDeadlines(t *testing.T) {
	for name, content := range map[string]string{
		"no deadline":            withDeadline(t, ""),
		"a zero deadline":        withDeadline(t, "    deadline: 0s\n"),
		"a negative deadline":    withDeadline(t, "    deadline: -1m\n"),
		"a deadline over 2h":     withDeadline(t, "    deadline: 2h0m1s\n"),
		"a day":                  withDeadline(t, "    deadline: 24h\n"),
		"a fractional second":    withDeadline(t, "    deadline: 1500ms\n"),
		"a deadline under 1s":    withDeadline(t, "    deadline: 999ms\n"),
		"a number":               withDeadline(t, "    deadline: 60\n"),
		"no unit":                withDeadline(t, "    deadline: \"60\"\n"),
		"an unparsable string":   withDeadline(t, "    deadline: an hour\n"),
		"a list":                 withDeadline(t, "    deadline: [60m]\n"),
		"a deadline on an agent": v3Replace(t, ciGate, "    profile: reviewer\n", "    profile: reviewer\n    deadline: 60m\n"),
	} {
		_, err := definition.Parse(definitionX, []byte(content))
		wantInvalid(t, name, err)
	}
}

// checksOnly is a Workflow whose only Stage evaluates checks when the
// Workflow starts.
const checksOnly = `version: 1
stages:
  ci:
    kind: github_checks
    checks: required
    deadline: 60m
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      passed:
        ends_attempt: true
      failed:
        ends_attempt: true
`

// secondChecksStage is a github_checks Stage that ci.rerun triggers.
const secondChecksStage = `  ci_again:
    kind: github_checks
    checks: required
    deadline: 10m
    triggers:
      - omnigrex_event: ci.rerun
    outcomes:
      passed:
        actions:
          - github_comment: Passed again.
      failed:
        actions:
          - github_comment: Failed again.
`

func TestParseRejectsInvalidGithubChecksStages(t *testing.T) {
	for name, content := range map[string]string{
		"a profile":    v3Replace(t, ciGate, ciStage, ciStage+"    profile: developer\n"),
		"instructions": v3Replace(t, ciGate, ciStage, ciStage+"    instructions: Check the build.\n"),
		"inputs":       v3Replace(t, ciGate, ciStage, ciStage+"    inputs: [change_proposal]\n"),
		"a budget":     v3Replace(t, ciGate, ciStage, ciStage+"    max_activations_per_attempt: 3\n"),
		"an on_limit_exhausted hook": v3Replace(t, ciGate, ciStage,
			ciStage+"    on_limit_exhausted:\n      - github_comment: CI ran too often.\n"),
		"an outcome kind": v3Replace(t, ciGate, "      passed:\n        actions:\n",
			"      passed:\n        kind: change_proposal_published\n        actions:\n"),
		"an outcome kind of its own name": v3Replace(t, ciGate, "      passed:\n        actions:\n",
			"      passed:\n        kind: passed\n        actions:\n"),
		"an unknown outcome": v3Replace(t, ciGate, ciOutcomes,
			ciOutcomes+"      cancelled:\n        actions:\n          - omnigrex_event: ci.failed\n"),
		"no passed outcome": v3Replace(t, ciGate, "      passed:\n        actions:\n          - omnigrex_event: ci.passed\n", ""),
		"no failed outcome": v3Replace(t, ciGate, "      failed:\n        actions:\n          - omnigrex_event: ci.failed\n", ""),
		"checks on an agent Stage": v3Replace(t, ciGate, "    profile: reviewer\n",
			"    profile: reviewer\n    checks: required\n"),
		"an unregistered Stage kind": v3Replace(t, ciGate, "    kind: github_checks\n", "    kind: github_deployment\n"),
		"a non-string Stage kind":    v3Replace(t, ciGate, "    kind: github_checks\n", "    kind: [github_checks]\n"),
		"an unknown member":          v3Replace(t, ciGate, ciStage, ciStage+"    poll_interval: 15s\n"),
		// workflow.started provides no Change Proposal, so a Stage that
		// evaluates the Change Proposal's checks cannot start the Workflow.
		"a workflow.started trigger": checksOnly,
		// Without a budget of its own, a github_checks Stage may be
		// re-activated only through an agent Stage, whose budget bounds the
		// loop (Q11).
		"a checks outcome re-triggering its own Stage": v3Replace(t, ciGate,
			"      failed:\n        actions:\n          - omnigrex_event: ci.failed\n",
			"      failed:\n        actions:\n          - omnigrex_event: fix.published\n"),
		"a checks outcome triggering another checks Stage": v3Replace(t, v3Replace(t, ciGate, "  ci_fix:\n", secondChecksStage+"  ci_fix:\n"),
			"          - omnigrex_event: ci.passed\n", "          - omnigrex_event: ci.passed\n          - omnigrex_event: ci.rerun\n"),
		// An ending outcome starts no Stage of its own Work Item, so its
		// event that the review Stage subscribes to is refused (M7-Q38).
		"passed ends the Attempt with a subscribed event": v3Replace(t, ciGate, "      passed:\n        actions:\n",
			"      passed:\n        ends_attempt: true\n        actions:\n"),
	} {
		_, err := definition.Parse(definitionX, []byte(content))
		wantInvalid(t, name, err)
	}
}

// The outcomes of github_checks verify the head they evaluated, so the
// Stages their events trigger may take the Change Proposal and the event
// as inputs (Q17).
func TestChecksOutcomesProvideTheChangeProposalAndTheEvent(t *testing.T) {
	for name, content := range map[string]string{
		"the review Stage takes the CI result": ciGate,
		"ci_fix takes only the event":          v3Replace(t, ciGate, "    instructions: Make the failing checks pass on the Change Proposal.\n    inputs: [work_item, change_proposal, event]\n", "    instructions: Make the failing checks pass on the Change Proposal.\n    inputs: [event]\n"),
		"a timed_out event to ci_fix": v3Replace(t, v3Replace(t, ciGate, ciOutcomes,
			ciOutcomes+"      timed_out:\n        actions:\n          - omnigrex_event: ci.timed_out\n"),
			"      - omnigrex_event: ci.failed\n    outcomes:", "      - omnigrex_event: ci.failed\n      - omnigrex_event: ci.timed_out\n    outcomes:"),
	} {
		if _, err := definition.Parse(definitionX, []byte(content)); err != nil {
			t.Errorf("%s: Parse() error = %v", name, err)
		}
	}
}

// V4 registers the Stage kind github_checks (plan section 6.5) in a file of
// its own, as TestEveryRegisteredKindHasItsOwnFile checks, and M7 the Stage
// kinds github_merge (M7-Q25) and repository_publish (M7-Q43).
func TestRegistriesHoldWhatV4Implements(t *testing.T) {
	if kinds := definition.Registered().StageKinds; !equalNames(kinds, []string{"agent", "github_checks", "github_merge", "repository_publish"}) {
		t.Errorf("registered Stage kinds = %q, want agent, github_checks, github_merge, and repository_publish", kinds)
	}
}

// The snapshot keeps the github_checks configuration, so an in-flight
// Attempt keeps its selection and deadline when the Definition changes
// later (Q8).
func TestSnapshotKeepsTheChecksConfiguration(t *testing.T) {
	parsed := mustParse(t, definitionX, withSelection(t, "    checks:\n      - { name: build, source: check, app_id: 15368 }\n"))
	snapshot, err := parsed.Snapshot(strings.Repeat("a", 40))
	if err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}
	for _, want := range []string{"github_checks", "build", "15368", "deadline"} {
		if !strings.Contains(string(snapshot.Canonical), want) {
			t.Errorf("snapshot %s lacks %q", snapshot.Canonical, want)
		}
	}
	restored, err := definition.Restore(snapshot.Hash, snapshot.Canonical)
	if err != nil {
		t.Fatalf("Restore() error = %v", err)
	}
	again, err := restored.Snapshot(strings.Repeat("a", 40))
	if err != nil || again.Hash != snapshot.Hash {
		t.Errorf("Snapshot() of the restored Definition = %v, %v, want hash %s", again.Hash, err, snapshot.Hash)
	}
	other := mustParse(t, definitionX, withDeadline(t, "    deadline: 30m\n"))
	otherSnapshot, err := other.Snapshot(strings.Repeat("a", 40))
	if err != nil || otherSnapshot.Hash == mustSnapshotHash(t, mustParse(t, definitionX, ciGate)) {
		t.Errorf("a changed deadline keeps the snapshot hash: %v", err)
	}
}

func mustSnapshotHash(t *testing.T, parsed definition.Definition) string {
	t.Helper()
	snapshot, err := parsed.Snapshot(strings.Repeat("a", 40))
	if err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}
	return snapshot.Hash
}

// The generated schema offers the github_checks members, and a schema node
// that names the kind github_checks, so editors validate a CI Stage as the
// validator does (Q7).
func TestSchemaNamesTheGithubChecksMembers(t *testing.T) {
	schema := generatedSchema(t)
	members, kinds := map[string]bool{}, map[string]bool{}
	walkSchemas(schema, "#", func(_ string, node map[string]any) {
		if properties, ok := node["properties"].(map[string]any); ok {
			for name := range properties {
				members[name] = true
			}
		}
		if value, ok := node["const"].(string); ok {
			kinds[value] = true
		}
		if values, ok := node["enum"].([]any); ok {
			for _, value := range values {
				if name, ok := value.(string); ok {
					kinds[name] = true
				}
			}
		}
	})
	for _, name := range []string{"kind", "checks", "deadline", "passed", "failed", "timed_out", "name", "source", "app_id"} {
		if !members[name] {
			t.Errorf("the schema has no %s member, which V4 implements", name)
		}
	}
	for _, value := range []string{"github_checks", "required"} {
		if !kinds[value] {
			t.Errorf("the schema names no %q value, which V4 implements", value)
		}
	}
}
