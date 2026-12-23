package definition_test

// M8 slice S4 (M8 plan section 2.4, UI-Q11, decision 0108): the rules of the
// omnigrex_action trigger that the acceptance scenarios do not cover. An
// action has a description on one line and says which text it takes; it has
// neither a target nor an actor policy; at most one trigger of a Workflow
// declares it; and its Stage gets the Work Item's current Change Proposal.

import (
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
)

// withAction is humanTriggers whose notes Stage takes inputs and has the
// action release-notes with the members, each a line of its own.
func withAction(inputs string, members ...string) string {
	action := "      - omnigrex_action: release-notes\n"
	for _, member := range members {
		action += "        " + member + "\n"
	}
	content := strings.Replace(humanTriggers, notesAction+"        reactivates: true\n", action, 1)
	return strings.Replace(content,
		"    instructions: Write release notes for the Change Proposal.\n    inputs: [work_item]\n",
		"    instructions: Write release notes for the Change Proposal.\n    inputs: "+inputs+"\n", 1)
}

func TestParseReadsTheTextThatAnActionTakes(t *testing.T) {
	for member, want := range map[string]string{
		"":                "optional",
		"input: optional": "optional",
		"input: none":     "none",
		"input: required": "required",
	} {
		members := []string{"description: Write the release notes."}
		if member != "" {
			members = append(members, member)
		}
		parsed := mustParse(t, definitionX, withAction("[work_item]", members...))
		snapshot, err := parsed.Snapshot(v10Commit)
		if err != nil {
			t.Fatal(err)
		}
		restored, err := definition.Restore(snapshot.Hash, snapshot.Canonical)
		if err != nil {
			t.Fatal(err)
		}
		action := []definition.Trigger{{Kind: definition.TriggerAction, Value: "release-notes", Description: "Write the release notes.", Input: want}}
		for name, read := range map[string]definition.Definition{"parsed": parsed, "restored": restored} {
			if got := triggersOf(t, read, "notes"); !slices.Equal(got, action) {
				t.Errorf("%q: the %s action = %+v, want %+v", member, name, got, action)
			}
		}
	}
}

func TestAnActionDescriptionIsOneLine(t *testing.T) {
	folded := withAction("[work_item]", "description: |", "  Write the", "  release notes.")
	if got := triggersOf(t, mustParse(t, definitionX, folded), "notes")[0].Description; got != "Write the release notes." {
		t.Errorf("description = %q, want it on one line", got)
	}
}

func TestAnActionTakesOnlyItsOwnMembers(t *testing.T) {
	const described = "description: Write the release notes."
	longest := "description: " + strings.Repeat("é", definition.MaxActionDescriptionLength)
	schema := generatedSchema(t)
	for name, tc := range map[string]schemaCase{
		"the longest description":            {content: withAction("[work_item]", longest), valid: true},
		"the action's text as input":         {content: withAction("[work_item, comment]", described, "input: required"), valid: true},
		"the current Change Proposal":        {content: withAction("[work_item, change_proposal]", described), valid: true},
		"no text, for an optional input":     {content: withAction("[{comment: {optional: true}}]", described, "input: none"), valid: true},
		"no text, for a required input":      {content: withAction("[comment]", described, "input: none"), semantic: true},
		"an event as input":                  {content: withAction("[event]", described), semantic: true},
		"no description":                     {content: withAction("[work_item]"), semantic: true},
		"a blank description":                {content: withAction("[work_item]", `description: "  "`), semantic: true},
		"an empty description":               {content: withAction("[work_item]", `description: ""`)},
		"an overlong description":            {content: withAction("[work_item]", longest+"é")},
		"an unknown input":                   {content: withAction("[work_item]", described, "input: maybe")},
		"a target":                           {content: withAction("[work_item]", described, "on: change_proposal"), semantic: true},
		"the default target, stated":         {content: withAction("[work_item]", described, "on: issue"), semantic: true},
		"an actor policy":                    {content: withAction("[work_item]", described, "actor: maintain"), semantic: true},
		"the default actor policy, stated":   {content: withAction("[work_item]", described, "actor: write"), semantic: true},
		"a description of a label trigger":   {content: strings.Replace(humanTriggers, "      - github_label: work:redo\n", "      - github_label: work:redo\n        description: Redo it.\n", 1), semantic: true},
		"an input of a label trigger":        {content: strings.Replace(humanTriggers, "      - github_label: work:redo\n", "      - github_label: work:redo\n        input: none\n", 1), semantic: true},
		"a description of an event trigger":  {content: strings.Replace(humanTriggers, "      - omnigrex_event: workflow.started\n", "      - omnigrex_event: workflow.started\n        description: Start.\n", 1), semantic: true},
		"github_command, which is no longer": {content: strings.Replace(humanTriggers, "omnigrex_action: release-notes", "github_command: release-notes", 1)},
	} {
		schemaErr := validateDocument(t, schema, tc.content)
		_, parseErr := definition.Parse(definitionX, []byte(tc.content))
		if want := tc.valid || tc.semantic; (schemaErr == nil) != want {
			t.Errorf("%s: schema verdict %v, want valid %t", name, schemaErr, want)
		}
		if (parseErr == nil) != tc.valid {
			t.Errorf("%s: Parse() error = %v, want valid %t", name, parseErr, tc.valid)
		}
	}
}

func TestOneTriggerDeclaresAnAction(t *testing.T) {
	const action = "      - omnigrex_action: release-notes\n        description: Write them again.\n        input: none\n"
	wantRejected(t, "two Stages", strings.Replace(humanTriggers, "      - github_label: work:redo\n", action, 1), "development", "notes", "release-notes")
	once := withAction("[work_item]", "description: Write the release notes.")
	twice := strings.Replace(once, "        description: Write the release notes.\n", "        description: Write the release notes.\n"+action, 1)
	wantRejected(t, "one Stage twice", twice, "notes", "release-notes")
}
