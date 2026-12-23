package definition_test

// Phase-two slice V9 (plan sections 3.6 and 3.15 LL2; Q11, Q17; decided
// 2026-12-10, prefix and optional): complete Stage inputs, as the
// Definition expresses them, and the template's restored fix-loop guidance.
// Written from the plan before the implementation.
//
// The Definition vocabulary these tests assume (orchestrator decision of
// 2026-12-11 on V9 open question 3):
//
//   - An agent Stage's inputs member is a list. Each item is either the name
//     of an input source, as before, or a one-member object named after its
//     source whose value holds the source's options, or a literal value:
//
//     inputs:
//     - work_item
//     - comment: { prefix: "The maintainer asks:", optional: true }
//     - { literal: Write the greeting in British English., prefix: "House style:" }
//
//   - The sources are issue, change_proposal, and event, as before; comment,
//     the text after the /omnigrex <name> line of the triggering command,
//     which only omnigrex_action supplies; and review, the triggering review
//     with its inline comments, which only github_pull_request_review
//     supplies. literal is the core's input of a value written in the
//     Definition, which every activation has.
//   - The options of a source are prefix, text of 1 to 4000 characters that
//     introduces the input in the prompt, and optional, a boolean, false by
//     default. A literal takes its text, 1 to 4000 characters, and a prefix;
//     a literal is always supplied, so it takes no optional.
//   - A required input that a trigger of its Stage cannot supply fails
//     Parse, with an error naming the input and the trigger, so binding and
//     doctor, which both load through the Definition loader, refuse it
//     (Q17). An optional input never fails for that: a trigger that cannot
//     supply it activates the Stage without it.
//   - A source appears at most once in a Stage's inputs; several literals
//     may, though no two identical items.
//   - The snapshot makes every default explicit (Q8): a source by name is
//     the same Definition as its object with no options or with optional
//     false, and a prefix, optional true, or a literal is part of the
//     Definition. The inputs keep their Definition order.
//
// The schema golden of the GitHub provider
// (internal/provider/github/testdata/workflow-schema.json) holds the input
// shape as $defs input and input_options.

import (
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
)

const (
	// v9Commit is the source commit of the V9 snapshots.
	v9Commit = "9999999999999999999999999999999999999999"
	// maxInputText bounds a literal and a prefix, in characters.
	maxInputText = 4000
)

// v9Inputs subscribes a Stage to each trigger kind that supplies inputs:
// development starts the Attempt with the Issue, review takes the event of
// the published outcome, human_fix takes the triggering review, and notes
// the triggering command's text.
const v9Inputs = `version: 1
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
  review:
    profile: reviewer
    instructions: Review the Change Proposal.
    inputs: [work_item, change_proposal, event]
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      approved:
        kind: review_approved
        ends_attempt: true
  human_fix:
    profile: developer
    instructions: Address the changes a maintainer requested.
    inputs: [work_item, change_proposal, review]
    triggers:
      - github_pull_request_review: changes_requested
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
  notes:
    profile: developer
    instructions: Write release notes for the Change Proposal.
    inputs: [work_item, comment]
    triggers:
      - omnigrex_action: notes
        description: Runs it.
    outcomes:
      published:
        kind: change_proposal_published
        ends_attempt: true
`

// Lines of v9Inputs that the tests replace.
const (
	notesInputs    = "    instructions: Write release notes for the Change Proposal.\n    inputs: [work_item, comment]\n"
	notesTriggers  = "      - omnigrex_action: notes\n        description: Runs it.\n"
	fixInputs      = "    instructions: Address the changes a maintainer requested.\n    inputs: [work_item, change_proposal, review]\n"
	fixTriggers    = "      - github_pull_request_review: changes_requested\n"
	reviewInputs   = "    instructions: Review the Change Proposal.\n    inputs: [work_item, change_proposal, event]\n"
	developInputs  = "    instructions: Implement the Issue and open one Change Proposal.\n    inputs: [work_item]\n"
	developTrigger = "      - omnigrex_event: workflow.started\n"
)

// withNotes is v9Inputs whose notes Stage takes inputs, a YAML flow list or
// a block list indented for the Stage, and the triggers, indented for the
// triggers list.
func withNotes(inputs, triggers string) string {
	return strings.Replace(strings.Replace(v9Inputs,
		notesInputs, "    instructions: Write release notes for the Change Proposal.\n    inputs: "+inputs+"\n", 1),
		notesTriggers, triggers, 1)
}

// withFix is v9Inputs whose human_fix Stage takes inputs and the triggers.
func withFix(inputs, triggers string) string {
	return strings.Replace(strings.Replace(v9Inputs,
		fixInputs, "    instructions: Address the changes a maintainer requested.\n    inputs: "+inputs+"\n", 1),
		fixTriggers, triggers, 1)
}

// withReviewInputs is v9Inputs whose review Stage takes inputs.
func withReviewInputs(inputs string) string {
	return strings.Replace(v9Inputs, reviewInputs, "    instructions: Review the Change Proposal.\n    inputs: "+inputs+"\n", 1)
}

// withDevelopmentInputs is v9Inputs whose development Stage takes inputs.
func withDevelopmentInputs(inputs string) string {
	return strings.Replace(v9Inputs, developInputs, "    instructions: Implement the Issue and open one Change Proposal.\n    inputs: "+inputs+"\n", 1)
}

// Q17 and the 2026-12-10 decision: every input form is accepted where its
// triggers supply it, and an optional input wherever its source exists.
func TestParseAcceptsEveryInputForm(t *testing.T) {
	bound := `"` + strings.Repeat("é", maxInputText) + `"`
	if utf8.RuneCountInString(strings.Repeat("é", maxInputText)) != maxInputText {
		t.Fatal("the bound fixture is not maxInputText characters")
	}
	for name, content := range map[string]string{
		"the command's text and the review":    v9Inputs,
		"a source as an object without option": withNotes("[{work_item: {}}, {comment: {}}]", notesTriggers),
		"a prefixed command text":              withNotes(`[work_item, {comment: {prefix: "The maintainer asks:"}}]`, notesTriggers),
		"a prefixed and optional Issue":        withNotes(`[{work_item: {prefix: "The request:", optional: true}}, comment]`, notesTriggers),
		"optional false":                       withNotes("[work_item, {comment: {optional: false}}]", notesTriggers),
		"a prefixed review":                    withFix(`[work_item, change_proposal, {review: {prefix: "The maintainer reviewed:"}}]`, fixTriggers),
		"a prefixed event":                     withReviewInputs(`[work_item, change_proposal, {event: {prefix: "The development Stage reported:"}}]`),
		"a prefixed Change Proposal":           withReviewInputs(`[work_item, {change_proposal: {prefix: "Review this:"}}, event]`),
		"a literal":                            withDevelopmentInputs("[work_item, {literal: Write the greeting in British English.}]"),
		"a prefixed literal":                   withDevelopmentInputs(`[work_item, {literal: Write the greeting in British English., prefix: "House style:"}]`),
		"several literals":                     withDevelopmentInputs("[{literal: Use British English.}, work_item, {literal: Keep it short.}]"),
		"only a literal":                       withDevelopmentInputs("[{literal: Use British English.}]"),
		"a literal of the bound":               withDevelopmentInputs("[{literal: " + bound + "}]"),
		"a prefix of the bound":                withDevelopmentInputs("[{work_item: {prefix: " + bound + "}}]"),
		"a literal with a prefix of the bound": withDevelopmentInputs("[{literal: Use British English., prefix: " + bound + "}]"),
		"block style":                          withNotes("\n      - work_item\n      - comment:\n          prefix: \"The maintainer asks:\"\n          optional: true\n      - literal: Keep the notes short.\n        prefix: \"Style:\"", notesTriggers),
		"an optional command text beside a label": withNotes("[work_item, {comment: {optional: true}}]",
			notesTriggers+"      - github_label: work:notes\n"),
		"an optional review beside a command": withFix("[work_item, {change_proposal: {optional: true}}, {review: {optional: true}}]",
			fixTriggers+"      - omnigrex_action: fix\n        description: Runs it.\n"),
		"an optional event beside a push": strings.Replace(withReviewInputs("[work_item, change_proposal, {event: {optional: true}}]"),
			"    triggers:\n      - omnigrex_event: proposal.published\n", "    triggers:\n      - omnigrex_event: proposal.published\n      - github_push: change_proposal\n", 1),
		"a literal on a label-triggered Stage": withNotes(`[work_item, {literal: Write the notes in English., prefix: "Language:"}]`, "      - github_label: work:notes\n"),
	} {
		wantAccepted(t, name, content)
	}
}

// The input shape is closed: an unknown source, an unknown option, a
// source's options beside it instead of in it, an object of two sources, a
// literal without text or with optional, and a source twice are rejected,
// as are a prefix and a literal outside their bounds.
func TestParseRejectsInvalidInputs(t *testing.T) {
	over := strings.Repeat("a", maxInputText+1)
	for name, tc := range map[string]struct {
		content string
		names   []string
	}{
		"an unknown source":                 {withNotes("[work_item, pull_request]", notesTriggers), []string{"pull_request"}},
		"an unknown source object":          {withNotes("[work_item, {pull_request: {}}]", notesTriggers), []string{"pull_request"}},
		"an unknown option":                 {withNotes("[work_item, {comment: {required: true}}]", notesTriggers), []string{"required"}},
		"a non-boolean optional":            {withNotes(`[work_item, {comment: {optional: "yes"}}]`, notesTriggers), []string{"optional"}},
		"an empty prefix":                   {withNotes(`[work_item, {comment: {prefix: ""}}]`, notesTriggers), []string{"prefix"}},
		"a prefix over the bound":           {withNotes("[work_item, {comment: {prefix: "+over+"}}]", notesTriggers), []string{"prefix"}},
		"a non-string prefix":               {withNotes("[work_item, {comment: {prefix: [a, b]}}]", notesTriggers), []string{"prefix"}},
		"options beside the source":         {withNotes(`[work_item, {comment: {}, prefix: "The maintainer asks:"}]`, notesTriggers), []string{"prefix"}},
		"two sources in one object":         {withNotes("[{work_item: {}, comment: {}}]", notesTriggers), []string{"comment"}},
		"options that are no object":        {withNotes("[work_item, {comment: true}]", notesTriggers), []string{"comment"}},
		"a bare literal":                    {withDevelopmentInputs("[work_item, literal]"), []string{"literal"}},
		"an empty literal":                  {withDevelopmentInputs(`[work_item, {literal: ""}]`), []string{"literal"}},
		"a literal over the bound":          {withDevelopmentInputs("[work_item, {literal: " + over + "}]"), []string{"literal"}},
		"a non-string literal":              {withDevelopmentInputs("[work_item, {literal: [a, b]}]"), []string{"literal"}},
		"an optional literal":               {withDevelopmentInputs("[work_item, {literal: Use British English., optional: true}]"), []string{"optional"}},
		"a literal's prefix over the bound": {withDevelopmentInputs("[work_item, {literal: Use British English., prefix: " + over + "}]"), []string{"prefix"}},
		"a literal with an unknown member":  {withDevelopmentInputs("[work_item, {literal: Use British English., text: Keep it short.}]"), []string{"text"}},
		"a source twice":                    {withNotes(`[work_item, comment, {comment: {prefix: "Again:"}}]`, notesTriggers), []string{"comment"}},
		"a source twice, both as objects":   {withNotes(`[{work_item: {}}, {work_item: {optional: true}}, comment]`, notesTriggers), []string{"work_item"}},
		"one literal twice":                 {withDevelopmentInputs("[work_item, {literal: Keep it short.}, {literal: Keep it short.}]"), []string{"inputs"}},
		"a non-list inputs member":          {withDevelopmentInputs("work_item"), []string{"inputs"}},
		"inputs of a github_checks Stage":   {strings.Replace(ciGate, "    kind: github_checks\n", "    kind: github_checks\n    inputs: [work_item]\n", 1), []string{"inputs"}},
	} {
		wantRejected(t, name, tc.content, tc.names...)
	}
}

// required-input-not-supplied-rejected (Q17): a required input that a
// subscribed trigger cannot supply fails Definition validation, with an
// error naming the input and the trigger; the same input marked optional
// validates (optional-input-not-supplied).
func TestARequiredInputThatATriggerCannotSupplyIsRejected(t *testing.T) {
	for name, tc := range map[string]struct {
		required, optional string
		names              []string
	}{
		"the command's text on a label": {
			withNotes("[work_item, comment]", "      - github_label: work:notes\n"),
			withNotes("[work_item, {comment: {optional: true}}]", "      - github_label: work:notes\n"),
			[]string{"comment", "work:notes"},
		},
		"the command's text beside a label": {
			withNotes("[work_item, comment]", notesTriggers+"      - github_label: work:notes\n"),
			withNotes("[work_item, {comment: {optional: true}}]", notesTriggers+"      - github_label: work:notes\n"),
			[]string{"comment", "work:notes"},
		},
		"a prefixed command text on a label": {
			withNotes(`[work_item, {comment: {prefix: "The maintainer asks:"}}]`, "      - github_label: work:notes\n"),
			withNotes(`[work_item, {comment: {prefix: "The maintainer asks:", optional: true}}]`, "      - github_label: work:notes\n"),
			[]string{"comment", "work:notes"},
		},
		"the command's text on a review": {
			withFix("[work_item, change_proposal, comment]", fixTriggers),
			withFix("[work_item, change_proposal, {comment: {optional: true}}]", fixTriggers),
			[]string{"comment", "changes_requested"},
		},
		"the command's text on a push": {
			withFix("[work_item, change_proposal, comment]", "      - github_push: change_proposal\n"),
			withFix("[work_item, change_proposal, {comment: {optional: true}}]", "      - github_push: change_proposal\n"),
			[]string{"comment", "change_proposal"},
		},
		"the command's text on an event": {
			withReviewInputs("[work_item, change_proposal, comment]"),
			withReviewInputs("[work_item, change_proposal, {comment: {optional: true}}]"),
			[]string{"comment", "proposal.published"},
		},
		"the command's text on the built-in start": {
			withDevelopmentInputs("[work_item, comment]"),
			withDevelopmentInputs("[work_item, {comment: {optional: true}}]"),
			[]string{"comment", "workflow.started"},
		},
		"the review on a command": {
			withNotes("[work_item, review]", notesTriggers),
			withNotes("[work_item, {review: {optional: true}}]", notesTriggers),
			[]string{"review", "notes"},
		},
		"the review on a label": {
			withNotes("[work_item, review]", "      - github_label: work:notes\n"),
			withNotes("[work_item, {review: {optional: true}}]", "      - github_label: work:notes\n"),
			[]string{"review", "work:notes"},
		},
		"the review on a push": {
			withFix("[work_item, change_proposal, review]", "      - github_push: change_proposal\n"),
			withFix("[work_item, change_proposal, {review: {optional: true}}]", "      - github_push: change_proposal\n"),
			[]string{"review", "change_proposal"},
		},
		"the review beside a push": {
			withFix("[work_item, change_proposal, review]", fixTriggers+"      - github_push: change_proposal\n"),
			withFix("[work_item, change_proposal, {review: {optional: true}}]", fixTriggers+"      - github_push: change_proposal\n"),
			[]string{"review", "change_proposal"},
		},
		"the review on an event": {
			withReviewInputs("[work_item, change_proposal, review]"),
			withReviewInputs("[work_item, change_proposal, {review: {optional: true}}]"),
			[]string{"review", "proposal.published"},
		},
		"the Change Proposal on a label": {
			withNotes("[work_item, change_proposal]", "      - github_label: work:notes\n"),
			withNotes("[work_item, {change_proposal: {optional: true}}]", "      - github_label: work:notes\n"),
			[]string{"change_proposal", "work:notes"},
		},
		"the event on a command": {
			withNotes("[work_item, event]", notesTriggers),
			withNotes("[work_item, {event: {optional: true}}]", notesTriggers),
			[]string{"event", "notes"},
		},
	} {
		wantRejected(t, name+" (required)", tc.required, tc.names...)
		wantAccepted(t, name+" (optional)", tc.optional)
	}
}

// Q8: the snapshot of an Attempt holds every input with its options, so a
// restored Definition renders the inputs the Attempt started with; a
// default spelled out is the default.
func TestTheSnapshotHoldsTheInputsWithTheirOptions(t *testing.T) {
	hash := func(content string) string {
		t.Helper()
		return snapshotOf(t, content, v9Commit).Hash
	}
	for name, pair := range map[string][2]string{
		"a source as an object without options": {v9Inputs, withNotes("[{work_item: {}}, {comment: {}}]", notesTriggers)},
		"optional false is the default":         {v9Inputs, withNotes("[work_item, {comment: {optional: false}}]", notesTriggers)},
		"block and flow styles":                 {withNotes(`[work_item, {comment: {prefix: "Asks:"}}]`, notesTriggers), withNotes("\n      - work_item\n      - comment:\n          prefix: \"Asks:\"", notesTriggers)},
	} {
		if hash(pair[0]) != hash(pair[1]) {
			t.Errorf("%s: the snapshots differ", name)
		}
	}
	for name, pair := range map[string][2]string{
		"a prefix":          {v9Inputs, withNotes(`[work_item, {comment: {prefix: "The maintainer asks:"}}]`, notesTriggers)},
		"another prefix":    {withNotes(`[work_item, {comment: {prefix: "Asks:"}}]`, notesTriggers), withNotes(`[work_item, {comment: {prefix: "Says:"}}]`, notesTriggers)},
		"optional true":     {v9Inputs, withNotes("[work_item, {comment: {optional: true}}]", notesTriggers)},
		"a literal":         {v9Inputs, withNotes("[work_item, comment, {literal: Keep it short.}]", notesTriggers)},
		"another literal":   {withNotes("[work_item, comment, {literal: Keep it short.}]", notesTriggers), withNotes("[work_item, comment, {literal: Keep it long.}]", notesTriggers)},
		"a literal prefix":  {withNotes("[work_item, comment, {literal: Keep it short.}]", notesTriggers), withNotes(`[work_item, comment, {literal: Keep it short., prefix: "Style:"}]`, notesTriggers)},
		"the inputs' order": {v9Inputs, withNotes("[comment, work_item]", notesTriggers)},
	} {
		if hash(pair[0]) == hash(pair[1]) {
			t.Errorf("%s: the snapshots are equal, want the inputs in the snapshot", name)
		}
	}

	// A restored snapshot is the Definition it was taken of.
	full := withNotes(`[{work_item: {prefix: "The request:"}}, {comment: {prefix: "The maintainer asks:", optional: true}}, {literal: Keep the notes short., prefix: "Style:"}, {literal: Use British English.}]`,
		notesTriggers+"      - github_label: work:notes\n")
	full = strings.Replace(full, fixInputs, "    instructions: Address the changes a maintainer requested.\n    inputs: [work_item, change_proposal, {review: {prefix: \"The maintainer reviewed:\"}}]\n", 1)
	snapshot := snapshotOf(t, full, v9Commit)
	restored, err := definition.Restore(snapshot.Hash, snapshot.Canonical)
	if err != nil {
		t.Fatalf("Restore() error = %v", err)
	}
	again, err := restored.Snapshot(v9Commit)
	if err != nil {
		t.Fatalf("Snapshot() of the restored Definition error = %v", err)
	}
	if again.Hash != snapshot.Hash {
		t.Errorf("the restored Definition's snapshot %s, want the snapshot it was restored from:\n%s", again.Canonical, snapshot.Canonical)
	}
	for _, member := range []string{"prefix", "optional", "literal", "The maintainer asks:", "Keep the notes short.", "The maintainer reviewed:"} {
		if !strings.Contains(string(snapshot.Canonical), member) {
			t.Errorf("the snapshot %s holds no %s", snapshot.Canonical, member)
		}
	}
}

// The generated schema and Parse agree on the input shape (Q7): the schema
// describes the forms, the sources, and the bounds; which trigger supplies
// which source, and a source's uniqueness across forms, are Parse's alone.
func TestSchemaAndValidatorAgreeOnInputs(t *testing.T) {
	schema := generatedSchema(t)
	over := strings.Repeat("a", maxInputText+1)
	for name, tc := range map[string]schemaCase{
		"every source by name":             {content: v9Inputs, valid: true},
		"sources as objects":               {content: withNotes(`[{work_item: {prefix: "The request:", optional: true}}, {comment: {}}]`, notesTriggers), valid: true},
		"a prefixed literal":               {content: withDevelopmentInputs(`[work_item, {literal: Keep it short., prefix: "Style:"}]`), valid: true},
		"an optional review on a command":  {content: withNotes("[work_item, {review: {optional: true}}]", notesTriggers), valid: true},
		"an unknown source":                {content: withNotes("[work_item, pull_request]", notesTriggers)},
		"an unknown option":                {content: withNotes("[work_item, {comment: {required: true}}]", notesTriggers)},
		"options beside the source":        {content: withNotes(`[work_item, {comment: {}, prefix: "Asks:"}]`, notesTriggers)},
		"two sources in one object":        {content: withNotes("[{work_item: {}, comment: {}}]", notesTriggers)},
		"a prefix over the bound":          {content: withNotes("[work_item, {comment: {prefix: "+over+"}}]", notesTriggers)},
		"an empty prefix":                  {content: withNotes(`[work_item, {comment: {prefix: ""}}]`, notesTriggers)},
		"a literal over the bound":         {content: withDevelopmentInputs("[work_item, {literal: " + over + "}]")},
		"an empty literal":                 {content: withDevelopmentInputs(`[work_item, {literal: ""}]`)},
		"an optional literal":              {content: withDevelopmentInputs("[work_item, {literal: Keep it short., optional: true}]")},
		"a bare literal":                   {content: withDevelopmentInputs("[work_item, literal]")},
		"one item twice":                   {content: withNotes("[work_item, comment, comment]", notesTriggers)},
		"a source twice in two forms":      {content: withNotes(`[work_item, comment, {comment: {prefix: "Again:"}}]`, notesTriggers), semantic: true},
		"a required review on a command":   {content: withNotes("[work_item, review]", notesTriggers), semantic: true},
		"a required comment on a label":    {content: withNotes("[work_item, comment]", "      - github_label: work:notes\n"), semantic: true},
		"a required comment on an event":   {content: withReviewInputs("[work_item, change_proposal, comment]"), semantic: true},
		"a required review on the start":   {content: withDevelopmentInputs("[work_item, review]"), semantic: true},
		"a required comment on the review": {content: withFix("[work_item, change_proposal, comment]", fixTriggers), semantic: true},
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

// LL2: the template's ci_fix, review, and review_fix instructions carry the
// fix-loop and CI-repair guidance of main, which F1 dropped without a
// decision: a CI repair reads the failing checks' diagnostics and keeps the
// earlier review findings, a fix of requested changes addresses every
// finding and says in its summary what changed since the review, and a
// review of a changed head checks the earlier findings again instead of
// carrying a stale verdict forward.
func TestTheTemplateCarriesTheFixLoopAndCIRepairGuidance(t *testing.T) {
	var document struct {
		Stages map[string]struct {
			Instructions string `yaml:"instructions"`
		} `yaml:"stages"`
	}
	if err := yaml.Unmarshal(repositoryFile(t, templatePath), &document); err != nil {
		t.Fatal(err)
	}
	for stage, want := range map[string][]*regexp.Regexp{
		"ci_fix": {
			regexp.MustCompile(`(?i)diagnos|get_check_runs?`),
			regexp.MustCompile(`(?i)\bfindings?\b`),
		},
		"review_fix": {
			regexp.MustCompile(`(?i)\bfindings?\b`),
			regexp.MustCompile(`(?i)\bsummary\b`),
		},
		"review": {
			regexp.MustCompile(`(?i)\bfindings?\b`),
			regexp.MustCompile(`(?i)\b(earlier|previous)\b`),
		},
	} {
		instructions := document.Stages[stage].Instructions
		for _, pattern := range want {
			if !pattern.MatchString(instructions) {
				t.Errorf("the template's %s instructions %q do not match %s", stage, instructions, pattern)
			}
		}
	}
	mustParse(t, templatePath, string(repositoryFile(t, templatePath)))
}
