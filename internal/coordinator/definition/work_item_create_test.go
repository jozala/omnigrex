package definition_test

import (
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
)

// workItemCreateDefinition is a Definition whose done outcome runs action.
func workItemCreateDefinition(action string) string {
	return `version: 1
stages:
  report:
    profile: developer
    instructions: Report what the Issue needs.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      reported:
        kind: done
        ends_attempt: true
        actions:
          - ` + action + `
`
}

// A work_item_create action records its title prefix and labels as its
// options, in one canonical form however the Definition orders them, and a
// snapshot restores them (M6-Q10).
func TestWorkItemCreateOptionsAreCanonicalAndSurviveTheSnapshot(t *testing.T) {
	const commit = "0123456789abcdef0123456789abcdef01234567"
	var canonical []byte
	for _, action := range []string{
		`work_item_create: {include_agent_output: true, title_prefix: "Plan: ", labels: [b, a]}`,
		`work_item_create: {labels: [b, a], title_prefix: "Plan: ", include_agent_output: true}`,
	} {
		parsed, err := definition.Parse(".omnigrex/workflows/x.yaml", []byte(workItemCreateDefinition(action)))
		if err != nil {
			t.Fatalf("Parse(%s) error = %v", action, err)
		}
		stage, _ := parsed.Stage("report")
		actions := stage.OutcomeActions("reported")
		if want := `{"labels":["b","a"],"title_prefix":"Plan: "}`; len(actions) != 1 || actions[0].Options != want || actions[0].Value != "" || !actions[0].IncludeAgentOutput {
			t.Fatalf("actions = %+v, want the options %s and no text", actions, want)
		}
		snapshot, err := parsed.Snapshot(commit)
		if err != nil {
			t.Fatal(err)
		}
		if canonical != nil && string(snapshot.Canonical) != string(canonical) {
			t.Errorf("canonical forms differ:\n%s\n%s", canonical, snapshot.Canonical)
		}
		canonical = snapshot.Canonical
		restored, err := definition.Restore(snapshot.Hash, snapshot.Canonical)
		if err != nil {
			t.Fatal(err)
		}
		restoredStage, _ := restored.Stage("report")
		if got := restoredStage.OutcomeActions("reported"); len(got) != 1 || got[0] != actions[0] {
			t.Errorf("restored actions = %+v, want %+v", got, actions)
		}
	}
}

// The new Work Item needs a description: an action without text that appends
// nothing is refused, and so are members the kind does not have.
func TestWorkItemCreateWithoutADescriptionOrWithAnUnknownMemberIsRefused(t *testing.T) {
	for action, reason := range map[string]string{
		`work_item_create: {title_prefix: "Plan: "}`:                     "writes nothing",
		`work_item_create: {include_agent_output: true, assignees: [a]}`: "assignees",
		`work_item_create: {include_agent_output: true, labels: []}`:     "labels",
	} {
		_, err := definition.Parse(".omnigrex/workflows/x.yaml", []byte(workItemCreateDefinition(action)))
		if err == nil || !strings.Contains(err.Error(), reason) {
			t.Errorf("Parse(%s) error = %v, want it refused for %q", action, err, reason)
		}
	}
	if _, err := definition.Parse(".omnigrex/workflows/x.yaml", []byte(workItemCreateDefinition(`work_item_create: Follow up on this Work Item.`))); err != nil {
		t.Errorf("Parse(text alone) error = %v", err)
	}
}
