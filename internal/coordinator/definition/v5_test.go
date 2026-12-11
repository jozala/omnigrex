package definition_test

// Phase-two slice V5 (plan sections 3.5, 3.6, 3.9, and 3.10; Q4, Q12, Q15,
// Q16, Q17): the human trigger kinds github_label, github_command,
// github_pull_request_review, and github_push, each in a registry file of its
// own (plan section 6.5), with a per-trigger actor policy and the
// reactivates flag. The tests are written from the plan before the
// implementation.
//
// The YAML vocabulary follows the one-member trigger objects of the earlier
// slices (- omnigrex_event: <event>) and these choices where the plan is not
// concrete:
//
//   - A trigger is an object with exactly one kind member and the optional
//     modifiers actor and reactivates. omnigrex_event takes no modifier: the
//     coordinator emits its events, so it has no actor, and an event is never
//     emitted outside an active Attempt, so it cannot reactivate.
//   - github_label: <label> activates the Stage when an actor adds the label
//     to the Issue (edge-triggered, never by the label's presence); the
//     coordinator removes the label once the activation is requested
//     (consumed). The label follows the label rules of V2: no label that
//     Omnigrex owns (githubsettings.Builtin, which includes omnigrex:run and
//     the binding labels) and no Stage status label, in any case, and
//     Labels() lists it, so the binding also rejects the repository's
//     COMPLETED and Human Handoff labels.
//   - github_command: <name> activates the Stage on a new Issue comment whose
//     first nonblank line is exactly "/omnigrex <name>". A name is a
//     lowercase word, at most 32 characters, of letters, digits, and inner
//     hyphens; answer, steer, and amend stay the clarification commands
//     (decision 0062) and are rejected.
//   - github_pull_request_review: approved | changes_requested activates the
//     Stage when an actor submits a native review in that state on the Work
//     Item's Change Proposal; the review's commit_id is the request's
//     revision.
//   - github_push: change_proposal activates the Stage when an actor pushes
//     to the head branch of the Work Item's Change Proposal; the pushed head
//     is the request's revision. change_proposal is the only target in V5.
//   - actor: write | maintain | admin is the trigger's actor policy, the
//     lowest repository permission that may fire it; without it the policy is
//     write, write-or-above (Q16). No policy admits read or triage.
//   - reactivates: true lets the trigger start a new Attempt at its own Stage
//     while the Work Item is in Human Handoff or COMPLETED (Q12); without it
//     the trigger fires only in an active Attempt.
//   - Inputs (Q17): every trigger provides the issue input. Only the
//     triggers that carry a revision, github_pull_request_review and
//     github_push, provide change_proposal, at that revision. The event input
//     is the omnigrex_event that a Stage emitted, which no human trigger is,
//     so a Stage whose triggers include a human trigger cannot take it.
//   - One trigger occurrence activates at most one Stage, as one event does:
//     two Stages may not subscribe to the same label (in any case), command,
//     review state, or push target.
//   - The snapshot makes every default explicit (Q8): actor write and
//     reactivates false snapshot as written.
//
// Expected API of package internal/coordinator/definition, beside V3's and
// V6's:
//
//	// Trigger is one trigger of a Stage, in Definition order: its kind, its
//	// value (the event, label, command name, review state, or push
//	// target), its actor policy (write, maintain, or admin; "" for
//	// omnigrex_event), and whether it reactivates (Q12, Q16).
//	type Trigger struct {
//		Kind        string
//		Value       string
//		Actor       string
//		Reactivates bool
//	}
//	func (Stage) Triggers() []Trigger

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
)

// humanTriggers subscribes Stages to every human trigger kind. development
// starts the Attempt and may also be redone by a maintainer's label; review
// runs on the published Change Proposal, again on a push to it, and anew on a
// push after the Attempt ended; review_fix addresses a human's requested
// changes; and notes runs on a command, from a maintainer only, and may
// restart the Work Item.
const humanTriggers = `version: 1
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [issue]
    status_label: omnigrex:developing
    triggers:
      - omnigrex_event: workflow.started
      - github_label: work:redo
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
  review:
    profile: reviewer
    instructions: Review the Change Proposal.
    inputs: [issue, change_proposal]
    status_label: omnigrex:reviewing
    max_activations_per_attempt: 3
    triggers:
      - omnigrex_event: proposal.published
      - github_push: change_proposal
        reactivates: true
    outcomes:
      approved:
        kind: review_approved
        ends_attempt: true
  review_fix:
    profile: developer
    instructions: Address the changes a maintainer requested.
    inputs: [issue, change_proposal]
    triggers:
      - github_pull_request_review: changes_requested
        actor: write
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
  notes:
    profile: developer
    instructions: Write release notes for the Change Proposal.
    inputs: [issue]
    triggers:
      - github_command: release-notes
        actor: maintain
        reactivates: true
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
`

func TestParseAcceptsEveryHumanTriggerValue(t *testing.T) {
	trigger := func(replacement string) string {
		return strings.Replace(humanTriggers, "      - github_command: release-notes\n        actor: maintain\n        reactivates: true\n", replacement, 1)
	}
	for name, content := range map[string]string{
		"approved review":           trigger("      - github_pull_request_review: approved\n"),
		"admin policy":              trigger("      - github_command: release-notes\n        actor: admin\n"),
		"write policy":              trigger("      - github_command: release-notes\n        actor: write\n"),
		"reactivates false":         trigger("      - github_command: release-notes\n        reactivates: false\n"),
		"one-letter command":        trigger("      - github_command: n\n"),
		"command with digits":       trigger("      - github_command: notes2\n"),
		"longest command":           trigger("      - github_command: " + strings.Repeat("n", 32) + "\n"),
		"reactivating label":        trigger("      - github_label: work:notes\n        reactivates: true\n"),
		"flow-style trigger":        trigger("      - { github_label: work:notes, actor: maintain, reactivates: true }\n"),
		"label with spaces":         trigger("      - github_label: \"needs release notes\"\n"),
		"omnigrex-prefixed label":   trigger("      - github_label: omnigrex:notes\n"),
		"one Stage, many triggers":  trigger("      - github_command: release-notes\n      - github_label: work:notes\n      - github_pull_request_review: approved\n"),
		"review and push of one CP": strings.Replace(humanTriggers, "      - github_pull_request_review: changes_requested\n", "      - github_pull_request_review: approved\n", 1),
	} {
		if _, err := definition.Parse(definitionX, []byte(content)); err != nil {
			t.Errorf("%s: Parse() error = %v", name, err)
		}
	}
}

func TestParseRejectsInvalidHumanTriggers(t *testing.T) {
	trigger := func(replacement string) string {
		return strings.Replace(humanTriggers, "      - github_command: release-notes\n        actor: maintain\n        reactivates: true\n", replacement, 1)
	}
	for name, content := range map[string]string{
		"empty label":                     trigger("      - github_label: \"\"\n"),
		"non-string label":                trigger("      - github_label: [work:notes]\n"),
		"overlong label":                  trigger("      - github_label: " + strings.Repeat("l", 51) + "\n"),
		"COMPLETED label":                 trigger("      - github_label: omnigrex:completed\n"),
		"Human Handoff label":             trigger("      - github_label: Omnigrex:Human-Handoff\n"),
		"waiting label":                   trigger("      - github_label: omnigrex:waiting-for-input\n"),
		"resume label":                    trigger("      - github_label: omnigrex:run\n"),
		"binding label":                   trigger("      - github_label: omnigrex:workflow:y\n"),
		"status label":                    trigger("      - github_label: omnigrex:reviewing\n"),
		"status label in another case":    trigger("      - github_label: OMNIGREX:Developing\n"),
		"empty command":                   trigger("      - github_command: \"\"\n"),
		"uppercase command":               trigger("      - github_command: Notes\n"),
		"command with a slash":            trigger("      - github_command: /notes\n"),
		"command of two words":            trigger("      - github_command: release notes\n"),
		"command with an underscore":      trigger("      - github_command: release_notes\n"),
		"command ending in a hyphen":      trigger("      - github_command: notes-\n"),
		"overlong command":                trigger("      - github_command: " + strings.Repeat("n", 33) + "\n"),
		"answer command":                  trigger("      - github_command: answer\n"),
		"steer command":                   trigger("      - github_command: steer\n"),
		"amend command":                   trigger("      - github_command: amend\n"),
		"commented review":                trigger("      - github_pull_request_review: commented\n"),
		"uppercase review state":          trigger("      - github_pull_request_review: APPROVED\n"),
		"push to the default branch":      trigger("      - github_push: main\n"),
		"read policy":                     trigger("      - github_command: release-notes\n        actor: read\n"),
		"triage policy":                   trigger("      - github_command: release-notes\n        actor: triage\n"),
		"unknown policy":                  trigger("      - github_command: release-notes\n        actor: owner\n"),
		"non-string policy":               trigger("      - github_command: release-notes\n        actor: [write]\n"),
		"non-boolean reactivates":         trigger("      - github_command: release-notes\n        reactivates: \"yes\"\n"),
		"unknown modifier":                trigger("      - github_command: release-notes\n        actors: maintain\n"),
		"modifiers without a kind":        trigger("      - { actor: write, reactivates: true }\n"),
		"two human kinds":                 trigger("      - { github_command: release-notes, github_label: work:notes }\n"),
		"reactivating omnigrex_event":     strings.Replace(humanTriggers, "      - omnigrex_event: workflow.started\n", "      - omnigrex_event: workflow.started\n        reactivates: true\n", 1),
		"omnigrex_event with a policy":    strings.Replace(humanTriggers, "      - omnigrex_event: workflow.started\n", "      - omnigrex_event: workflow.started\n        actor: write\n", 1),
		"label of two Stages":             trigger("      - github_label: work:redo\n"),
		"label of two Stages in any case": trigger("      - github_label: Work:Redo\n"),
		"command of two Stages":           strings.Replace(humanTriggers, "      - github_label: work:redo\n", "      - github_command: release-notes\n", 1),
		"review state of two Stages":      trigger("      - github_pull_request_review: changes_requested\n"),
		"push of two Stages":              trigger("      - github_push: change_proposal\n"),
	} {
		_, err := definition.Parse(definitionX, []byte(content))
		wantInvalid(t, name, err)
	}
}

// Q17: a human trigger provides the issue input, and the change_proposal
// input only when it carries a revision; no human trigger provides the event
// input. Every trigger of a Stage must provide each of its inputs.
func TestHumanTriggersProvideTheirInputs(t *testing.T) {
	stage := func(trigger, inputs string) string {
		return strings.Replace(strings.Replace(humanTriggers,
			"      - github_command: release-notes\n        actor: maintain\n        reactivates: true\n", trigger, 1),
			"    instructions: Write release notes for the Change Proposal.\n    inputs: [issue]\n",
			"    instructions: Write release notes for the Change Proposal.\n    inputs: "+inputs+"\n", 1)
	}
	for name, tc := range map[string]struct {
		content string
		valid   bool
	}{
		"label with the Issue":                  {stage("      - github_label: work:notes\n", "[issue]"), true},
		"command with the Issue":                {stage("      - github_command: release-notes\n", "[issue]"), true},
		"review with the Change Proposal":       {stage("      - github_pull_request_review: approved\n", "[issue, change_proposal]"), true},
		"label without a Change Proposal":       {stage("      - github_label: work:notes\n", "[issue, change_proposal]"), false},
		"command without a Change Proposal":     {stage("      - github_command: release-notes\n", "[change_proposal]"), false},
		"label without an event":                {stage("      - github_label: work:notes\n", "[issue, event]"), false},
		"review without an event":               {stage("      - github_pull_request_review: approved\n", "[event]"), false},
		"push beside an event that provides it": {strings.Replace(humanTriggers, "    inputs: [issue, change_proposal]\n    status_label: omnigrex:reviewing\n", "    inputs: [issue, change_proposal, event]\n    status_label: omnigrex:reviewing\n", 1), false},
	} {
		_, err := definition.Parse(definitionX, []byte(tc.content))
		if tc.valid && err != nil {
			t.Errorf("%s: Parse() error = %v, want valid", name, err)
		}
		if !tc.valid {
			wantInvalid(t, name, err)
		}
	}
}

// A push trigger provides the change_proposal input at the pushed head.
func TestAPushTriggerProvidesTheChangeProposal(t *testing.T) {
	content := strings.Replace(humanTriggers, "      - github_push: change_proposal\n        reactivates: true\n", "", 1)
	mustParse(t, definitionX, strings.Replace(content, "      - github_pull_request_review: changes_requested\n        actor: write\n", "      - github_push: change_proposal\n", 1))
}

// A trigger label is a label the Definition names, so the binding checks it
// against the repository's COMPLETED and Human Handoff labels.
func TestLabelsListTheTriggerLabels(t *testing.T) {
	if labels := githubprovider.Labels(mustParse(t, definitionX, humanTriggers)); !slices.Contains(labels, "work:redo") {
		t.Errorf("Labels() = %q, want the trigger label work:redo", labels)
	}
}

// The snapshot makes every default explicit (Q8): a trigger written with
// actor write and reactivates false is the same Definition as one without
// them, and another policy or reactivates is another Definition.
func TestSnapshotsMakeTheTriggerDefaultsExplicit(t *testing.T) {
	const commit = "0123456789abcdef0123456789abcdef01234567"
	snapshot := func(content string) definition.Snapshot {
		t.Helper()
		taken, err := mustParse(t, definitionX, content).Snapshot(commit)
		if err != nil {
			t.Fatalf("Snapshot() error = %v", err)
		}
		return taken
	}
	base := snapshot(humanTriggers)
	explicit := snapshot(strings.Replace(humanTriggers, "      - github_label: work:redo\n", "      - github_label: work:redo\n        actor: write\n        reactivates: false\n", 1))
	if explicit.Hash != base.Hash || string(explicit.Canonical) != string(base.Canonical) {
		t.Errorf("snapshot with explicit defaults = %s, want the snapshot without them %s", explicit.Canonical, base.Canonical)
	}
	for name, content := range map[string]string{
		"another policy":       strings.Replace(humanTriggers, "      - github_label: work:redo\n", "      - github_label: work:redo\n        actor: admin\n", 1),
		"a reactivating label": strings.Replace(humanTriggers, "      - github_label: work:redo\n", "      - github_label: work:redo\n        reactivates: true\n", 1),
		"another label":        strings.Replace(humanTriggers, "github_label: work:redo", "github_label: work:again", 1),
	} {
		if other := snapshot(content); other.Hash == base.Hash {
			t.Errorf("%s: snapshot hash %s, want another Definition's", name, other.Hash)
		}
	}
	var document map[string]any
	if err := json.Unmarshal(base.Canonical, &document); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(base.Canonical), `"actor":"write"`) || !strings.Contains(string(base.Canonical), `"reactivates":false`) {
		t.Errorf("canonical snapshot %s, want the defaults actor write and reactivates false written out", base.Canonical)
	}
}

// Every human trigger kind is registered from a file of its own (plan section
// 6.5; TestEveryRegisteredKindHasItsOwnFile checks the files).
func TestRegistriesHoldTheHumanTriggers(t *testing.T) {
	triggers := definition.Registered().Triggers
	for _, kind := range []string{"github_command", "github_label", "github_pull_request_review", "github_push", "omnigrex_event"} {
		if !slices.Contains(triggers, kind) {
			t.Errorf("Registered().Triggers = %q, want %s", triggers, kind)
		}
	}
}

// The generated schema and Parse agree on the human triggers (Q7): the
// schema describes their values and modifiers; the semantic rules (Omnigrex's
// labels, status labels, reserved commands, inputs, one Stage per trigger,
// and no modifier on omnigrex_event) are Parse's alone.
func TestSchemaAndValidatorAgreeOnHumanTriggers(t *testing.T) {
	schema := generatedSchema(t)
	trigger := func(replacement string) string {
		return strings.Replace(humanTriggers, "      - github_command: release-notes\n        actor: maintain\n        reactivates: true\n", replacement, 1)
	}
	for name, tc := range map[string]schemaCase{
		"every human trigger":     {content: humanTriggers, valid: true},
		"approved review":         {content: trigger("      - github_pull_request_review: approved\n"), valid: true},
		"flow-style modifiers":    {content: trigger("      - { github_label: work:notes, actor: admin, reactivates: false }\n"), valid: true},
		"empty label":             {content: trigger("      - github_label: \"\"\n")},
		"overlong label":          {content: trigger("      - github_label: " + strings.Repeat("l", 51) + "\n")},
		"uppercase command":       {content: trigger("      - github_command: Notes\n")},
		"overlong command":        {content: trigger("      - github_command: " + strings.Repeat("n", 33) + "\n")},
		"commented review":        {content: trigger("      - github_pull_request_review: commented\n")},
		"push to a branch":        {content: trigger("      - github_push: main\n")},
		"read policy":             {content: trigger("      - github_command: release-notes\n        actor: read\n")},
		"non-boolean reactivates": {content: trigger("      - github_command: release-notes\n        reactivates: 1\n")},
		"unknown modifier":        {content: trigger("      - github_command: release-notes\n        when: always\n")},
		"modifiers alone":         {content: trigger("      - { actor: write }\n")},
		"two kinds":               {content: trigger("      - { github_command: release-notes, github_push: change_proposal }\n")},
		"reserved command":        {content: trigger("      - github_command: answer\n"), semantic: true},
		"Omnigrex's label":        {content: trigger("      - github_label: omnigrex:run\n"), semantic: true},
		"status label":            {content: trigger("      - github_label: omnigrex:reviewing\n"), semantic: true},
		"label of two Stages":     {content: trigger("      - github_label: work:redo\n"), semantic: true},
		"label without a CP":      {content: strings.Replace(humanTriggers, "      - github_pull_request_review: changes_requested\n", "      - github_label: work:fix\n", 1), semantic: true},
		"reactivating event":      {content: strings.Replace(humanTriggers, "      - omnigrex_event: workflow.started\n", "      - omnigrex_event: workflow.started\n        reactivates: true\n", 1), semantic: true},
	} {
		schemaErr := validateDocument(t, schema, tc.content)
		_, parseErr := definition.Parse(definitionX, []byte(tc.content))
		if !tc.semantic && (schemaErr == nil) != tc.valid {
			t.Errorf("%s: schema verdict %v, want valid %t", name, schemaErr, tc.valid)
		}
		if (parseErr == nil) != tc.valid {
			t.Errorf("%s: Parse() error = %v, want valid %t", name, parseErr, tc.valid)
		}
	}
}
