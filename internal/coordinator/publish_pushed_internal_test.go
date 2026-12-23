package coordinator

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	_ "github.com/jozala/omnigrex/internal/provider/github" // registers repository_publish and github_checks
)

// M7 slice S7, fix round 3: the heads the publish Stage pushed are those
// of the Work Item's activations of its name in the Attempts whose
// Definition snapshot makes it a Stage that publishes. An earlier Attempt
// whose snapshot made a Stage of the same name a github_checks Stage
// recorded a Change Proposal head, which the publish Stage never pushed,
// so a Side Pull Request reset to it is no head of its own (M7-Q54).
// Fix round 5: the states of the same activations come along, so the
// provider finds the commits they recorded before a branch pointed at them.
func TestPushedHeadsCountOnlyTheActivationsOfAStageThatPublishes(t *testing.T) {
	const workflow = `version: 1
stages:
  planning:
    profile: planner
    instructions: Write the plan.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      planned:
        kind: plan_published
`
	checks := workflow + `  publish_plan:
    kind: github_checks
    checks: required
    deadline: 60m
    triggers:
      - omnigrex_action: publish
        description: Runs publish.
    outcomes:
      passed: {}
      failed: {}
`
	publishes := workflow + `  publish_plan:
    kind: repository_publish
    document: plan
    path: docs/plan.md
    message: Add the plan
    triggers:
      - omnigrex_action: publish
        description: Runs publish.
    outcomes:
      published: {}
`
	repositories := repositorymemory.New()
	hashes := map[string]string{}
	for name, content := range map[string]string{"checks": checks, "publishes": publishes} {
		parsed, err := definition.Parse(".omnigrex/workflows/x.yaml", []byte(content))
		if err != nil {
			t.Fatalf("parse the %s Definition: %v", name, err)
		}
		snapshot, err := parsed.Snapshot(strings.Repeat("c", 40))
		if err != nil {
			t.Fatal(err)
		}
		if err := repositories.Snapshots.Put(t.Context(), repository.DefinitionSnapshot{Hash: snapshot.Hash, Canonical: snapshot.Canonical}); err != nil {
			t.Fatal(err)
		}
		hashes[name] = snapshot.Hash
	}
	headed := func(head string, state string) repository.Activation {
		return repository.Activation{Stage: "publish_plan", Checks: &repository.ChecksEvaluation{Head: head, State: json.RawMessage(state)}}
	}
	item := repository.WorkItem{ID: "milestone", Attempts: []repository.Attempt{
		{Number: 1, Definition: hashes["checks"], Activations: []repository.Activation{headed("change-proposal-head", `{"checks":1}`)}},
		{Number: 2, Definition: hashes["publishes"], Activations: []repository.Activation{
			headed("side-head", `{"head":"side-head"}`), headed("", `{"pending":"pending-commit"}`), headed("", ""), {Stage: "planning"},
		}},
	}}
	coordinator := &Coordinator{config: Config{Repositories: repositories}}
	heads, states, err := coordinator.pushedHeads(t.Context(), item, "publish_plan")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(heads, []string{"side-head"}) {
		t.Errorf("pushedHeads() heads = %q, want only the head of the repository_publish Attempt", heads)
	}
	if got := fmt.Sprintf("%s", states); got != `[{"head":"side-head"} {"pending":"pending-commit"}]` {
		t.Errorf("pushedHeads() states = %s, want the states of the repository_publish Attempt's activations only", got)
	}
}
