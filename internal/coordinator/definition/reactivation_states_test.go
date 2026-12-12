package definition_test

// Phase-two F2a, decision E4 (Q12, decision 0022): reactivates also takes a
// non-empty list of the finished Attempt states a human trigger may start a
// new Attempt from, completed and human_handoff. reactivates: true keeps
// meaning both, so it is the same Definition as [completed, human_handoff],
// in either order. A push during Human Handoff only tracks the Change
// Proposal's head (decision 0022), so a push trigger that restarts work
// after COMPLETED says reactivates: [completed].

import (
	"regexp"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
)

// withReactivates is humanTriggers with the notes Stage's command trigger
// reactivating as value, written in block style.
func withReactivates(value string) string {
	return strings.Replace(humanTriggers,
		"      - github_command: release-notes\n        actor: maintain\n        reactivates: true\n",
		"      - github_command: release-notes\n        actor: maintain\n        reactivates: "+value+"\n", 1)
}

var validReactivationStates = map[string]string{
	"completed":                       withReactivates("[completed]"),
	"human_handoff":                   withReactivates("[human_handoff]"),
	"both":                            withReactivates("[completed, human_handoff]"),
	"both, the other order":           withReactivates("[human_handoff, completed]"),
	"block-style list":                withReactivates("\n          - completed\n          - human_handoff"),
	"flow-style trigger with a state": strings.Replace(humanTriggers, "      - github_label: work:redo\n", "      - { github_label: work:redo, reactivates: [human_handoff] }\n", 1),
}

var invalidReactivationStates = map[string]string{
	"empty list":            withReactivates("[]"),
	"unknown state":         withReactivates("[merged]"),
	"active":                withReactivates("[active]"),
	"cancelled":             withReactivates("[cancelled]"),
	"upper-case state":      withReactivates("[COMPLETED]"),
	"legacy state name":     withReactivates("[needs_human]"),
	"hyphenated state":      withReactivates("[human-handoff]"),
	"duplicate state":       withReactivates("[completed, completed]"),
	"duplicate among two":   withReactivates("[completed, human_handoff, completed]"),
	"a state, not a list":   withReactivates("completed"),
	"a boolean in the list": withReactivates("[true]"),
	"a nested list":         withReactivates("[[completed]]"),
	"a state of an object":  withReactivates("{ completed: true }"),
	"states on an event":    strings.Replace(humanTriggers, "      - omnigrex_event: workflow.started\n", "      - omnigrex_event: workflow.started\n        reactivates: [completed]\n", 1),
}

func TestParseAcceptsReactivationStates(t *testing.T) {
	for name, content := range validReactivationStates {
		if _, err := definition.Parse(definitionX, []byte(content)); err != nil {
			t.Errorf("%s: Parse() error = %v, want valid", name, err)
		}
	}
}

func TestParseRejectsInvalidReactivationStates(t *testing.T) {
	for name, content := range invalidReactivationStates {
		_, err := definition.Parse(definitionX, []byte(content))
		wantInvalid(t, name, err)
	}
}

// The generated schema accepts the list form and rejects every invalid list
// that Parse rejects, except the rule that is Parse's alone: no modifier on
// omnigrex_event.
func TestSchemaAndValidatorAgreeOnReactivationStates(t *testing.T) {
	schema := generatedSchema(t)
	semantic := map[string]bool{"states on an event": true}
	cases := map[string]schemaCase{}
	for name, content := range validReactivationStates {
		cases[name] = schemaCase{content: content, valid: true}
	}
	for name, content := range invalidReactivationStates {
		cases[name] = schemaCase{content: content, semantic: semantic[name]}
	}
	for name, tc := range cases {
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

// reactivationSnapshot is the snapshot of content, or "" when it does not
// parse, which the caller reports.
func reactivationSnapshot(t *testing.T, name, content string) definition.Snapshot {
	t.Helper()
	parsed, err := definition.Parse(definitionX, []byte(content))
	if err != nil {
		t.Errorf("%s: Parse() error = %v", name, err)
		return definition.Snapshot{}
	}
	taken, err := parsed.Snapshot("0123456789abcdef0123456789abcdef01234567")
	if err != nil {
		t.Errorf("%s: Snapshot() error = %v", name, err)
	}
	return taken
}

// reactivates: true is the same Definition as both states, in either order,
// and each state alone, or none, is another Definition (Q8).
func TestReactivatesTrueIsBothStates(t *testing.T) {
	both := reactivationSnapshot(t, "true", withReactivates("true"))
	for name, value := range map[string]string{
		"[completed, human_handoff]": "[completed, human_handoff]",
		"[human_handoff, completed]": "[human_handoff, completed]",
	} {
		if same := reactivationSnapshot(t, name, withReactivates(value)); same.Hash != both.Hash || string(same.Canonical) != string(both.Canonical) {
			t.Errorf("reactivates: %s snapshot %s, want the one of reactivates: true %s", name, same.Canonical, both.Canonical)
		}
	}
	distinct := map[string]definition.Snapshot{
		"true":            both,
		"[completed]":     reactivationSnapshot(t, "[completed]", withReactivates("[completed]")),
		"[human_handoff]": reactivationSnapshot(t, "[human_handoff]", withReactivates("[human_handoff]")),
		"false":           reactivationSnapshot(t, "false", withReactivates("false")),
	}
	for name, snapshot := range distinct {
		for other, otherSnapshot := range distinct {
			if name < other && snapshot.Hash == otherSnapshot.Hash {
				t.Errorf("reactivates: %s and reactivates: %s have one snapshot %s, want two Definitions", name, other, snapshot.Canonical)
			}
		}
	}
}

var templatePushReactivates = regexp.MustCompile(`(- github_push: change_proposal\n\s+reactivates: )[^\n]*`)

// The template's push trigger on the ci Stage restarts work after COMPLETED
// only: during Human Handoff a push only tracks the head (decision 0022), and
// only omnigrex:run resumes.
func TestLegacyEquivalentTemplatePushReactivatesOnlyFromCompleted(t *testing.T) {
	content := string(repositoryFile(t, templatePath))
	parsed, err := definition.Parse(templatePath, []byte(content))
	if err != nil {
		t.Fatalf("the strict validator rejects the template: %v", err)
	}
	ci, ok := parsed.Stage("ci")
	if !ok {
		t.Fatal("the template has no Stage ci")
	}
	pushes := 0
	for _, trigger := range ci.Triggers() {
		if trigger.Kind == "github_push" && trigger.Value == "change_proposal" {
			pushes++
		}
	}
	if pushes != 1 || !templatePushReactivates.MatchString(content) {
		t.Fatalf("the template's ci Stage has %d github_push: change_proposal triggers, want one written with a reactivates member in block style", pushes)
	}
	snapshot := func(value string) definition.Snapshot {
		t.Helper()
		rewritten := templatePushReactivates.ReplaceAllString(content, "${1}"+value)
		parsed, err := definition.Parse(templatePath, []byte(rewritten))
		if err != nil {
			t.Fatalf("the template with reactivates: %s: Parse() error = %v", value, err)
		}
		taken, err := parsed.Snapshot("0123456789abcdef0123456789abcdef01234567")
		if err != nil {
			t.Fatal(err)
		}
		return taken
	}
	template, err := parsed.Snapshot("0123456789abcdef0123456789abcdef01234567")
	if err != nil {
		t.Fatal(err)
	}
	if want := snapshot("[completed]"); template.Hash != want.Hash {
		t.Errorf("the template's push trigger is not reactivates: [completed]:\n%s\nwant:\n%s", template.Canonical, want.Canonical)
	}
	if both := snapshot("true"); template.Hash == both.Hash {
		t.Error("the template's push trigger reactivates from Human Handoff too, want COMPLETED only (decision 0022)")
	}
}
