package getplan_test

// get_plan answers without arguments with the index of the Work Item's own
// revisions and its pinned chain and the text of its current plan, and
// with a level or a revision with that one plan; a call that names no plan
// the Work Item holds returns no plan and says why (M7-Q34, Q42).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/getplan"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

var updateDefinitionSnapshot = flag.Bool("update-definition-snapshot", false, "rewrite testdata/definition.json from the current get_plan Definition")

type fakeProvider struct{ err error }

func (provider fakeProvider) ValidateInvocation(mcp.Invocation, mcp.ToolDefinition) error {
	return provider.err
}

type fakePorts struct {
	plans getplan.Plans
	err   error
}

func (ports fakePorts) Plans(context.Context) (getplan.Plans, error) { return ports.plans, ports.err }

func (fakePorts) Authority() execution.TurnAuthority { return execution.TurnAuthority{} }

// noPorts are a Turn's ports without the coordinator's plans.
type noPorts struct{}

func (noPorts) Authority() execution.TurnAuthority { return execution.TurnAuthority{} }

// chain is a slice #2 with two own revisions, P2 current, of which a
// repository_publish Stage published P1 only, that pins the milestone #1's
// P1. A published P1 beside an unpublished, current P2 is no state the
// coordinator records (M7-Q68), so the marks show only that each revision
// carries its own.
var chain = getplan.Plans{
	Own: []getplan.Plan{
		{Issue: "Issue #2", Revision: 2, Commit: "c2", Text: "Slice plan two.", Current: true},
		{Issue: "Issue #2", Revision: 1, Commit: "c1", Text: "Slice plan one.", Published: true},
	},
	Pinned: []getplan.Plan{{Issue: "Issue #1", Revision: 1, Commit: "m1", Text: "Milestone plan one & <more>."}},
}

func call(t *testing.T, provider fakeProvider, ports mcp.TurnPorts, arguments string) (string, error) {
	t.Helper()
	tool, err := getplan.New(provider)
	if err != nil {
		t.Fatal(err)
	}
	result, err := tool.Execute(t.Context(), mcp.Invocation{Name: getplan.ToolName, Arguments: json.RawMessage(arguments), Class: mcp.ReadTool, Ports: ports})
	return string(result), err
}

func TestDefinitionSnapshot(t *testing.T) {
	tool, err := getplan.New(fakeProvider{})
	if err != nil {
		t.Fatal(err)
	}
	definition := tool.Definition()
	if definition.Name != getplan.ToolName || definition.Class != mcp.ReadTool {
		t.Fatalf("Definition() = %s of class %v, want the read tool %s", definition.Name, definition.Class, getplan.ToolName)
	}
	encoded, err := json.MarshalIndent(definition, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	encoded = append(encoded, '\n')
	path := filepath.Join("testdata", "definition.json")
	if *updateDefinitionSnapshot {
		if err := os.WriteFile(path, encoded, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the snapshot: %v", err)
	}
	if !bytes.Equal(encoded, want) {
		t.Fatalf("the get_plan Definition differs from %s; its name, description, and input schema must not change unnoticed.\ngot:\n%s", path, encoded)
	}
}

func TestExecuteAnswersTheIndexOrOnePlan(t *testing.T) {
	for name, test := range map[string]struct {
		plans     getplan.Plans
		arguments string
		want      string
	}{
		"the index with the current plan": {chain, `{}`, `{"own_revisions":[{"issue":"Issue #2","revision":"P2","commit":"c2","current":true,"published":false},` +
			`{"issue":"Issue #2","revision":"P1","commit":"c1","published":true}],"pinned_plans":[{"level":1,"issue":"Issue #1","revision":"P1","commit":"m1"}],` +
			`"current_plan":{"issue":"Issue #2","revision":"P2","commit":"c2","text":"Slice plan two."}}`},
		"a pinned plan by its level": {chain, `{"level":1}`,
			`{"level":1,"issue":"Issue #1","revision":"P1","commit":"m1","text":"Milestone plan one & <more>."}`},
		"an own revision": {chain, `{"revision":"P1"}`, `{"issue":"Issue #2","revision":"P1","commit":"c1","text":"Slice plan one.","published":true}`},
		"the current own revision": {chain, `{"revision":"P2"}`,
			`{"issue":"Issue #2","revision":"P2","commit":"c2","text":"Slice plan two.","current":true,"published":false}`},
		"the index of a Work Item without a plan of its own": {getplan.Plans{Pinned: chain.Pinned}, `{}`,
			`{"own_revisions":[],"pinned_plans":[{"level":1,"issue":"Issue #1","revision":"P1","commit":"m1"}],"current_plan":null,` +
				`"note":"This Work Item has no plan of its own. Call get_plan with level 1 to read its nearest pinned plan."}`},
		"the index of a Work Item without plans": {getplan.Plans{}, `{}`,
			`{"own_revisions":[],"pinned_plans":[],"current_plan":null,"note":"This Work Item has no plan of its own."}`},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := call(t, fakeProvider{}, fakePorts{plans: test.plans}, test.arguments)
			if err != nil || got != test.want {
				t.Errorf("Execute(%s) = (%s, %v), want %s", test.arguments, got, err, test.want)
			}
		})
	}
}

func TestExecuteNamesWhatTheWorkItemHoldsForAnUnknownPlan(t *testing.T) {
	for arguments, want := range map[string]string{
		`{"level":2}`:                  "this Work Item pins 1 plan, so there is no level 2; call get_plan without arguments for the index",
		`{"revision":"P3"}`:            "this Work Item has 2 plan revisions of its own, so there is no revision P3; call get_plan without arguments for the index",
		`{"revision":"P01"}`:           `the revision "P01" is no revision name such as P1`,
		`{"revision":"p1"}`:            `the revision "p1" is no revision name such as P1`,
		`{"level":1,"revision":"P1"}`:  "pass level or revision, not both: get_plan returns one plan per call",
		`{"level":1,"revision":"P99"}`: "pass level or revision, not both: get_plan returns one plan per call",
	} {
		_, err := call(t, fakeProvider{}, fakePorts{plans: chain}, arguments)
		var failure mcp.ClassifiedReadFailure
		if !errors.As(err, &failure) || failure.ToolMessage() != "Omnigrex returned no plan: "+want+"." || failure.ReadFailure().Code != "plan_not_found" {
			t.Errorf("Execute(%s) error = %v, want the classified failure %q", arguments, err, want)
		}
	}
}

func TestExecuteFailsClosed(t *testing.T) {
	if _, err := call(t, fakeProvider{err: mcp.ErrToolNotAuthorized}, fakePorts{plans: chain}, `{}`); !errors.Is(err, mcp.ErrToolNotAuthorized) {
		t.Errorf("Execute() of an invocation the provider refuses error = %v, want ErrToolNotAuthorized", err)
	}
	if _, err := call(t, fakeProvider{}, noPorts{}, `{}`); !errors.Is(err, mcp.ErrToolDependency) {
		t.Errorf("Execute() without the coordinator's ports error = %v, want ErrToolDependency", err)
	}
	_, err := call(t, fakeProvider{}, fakePorts{err: errors.New("the store is down at postgres://secret")}, `{}`)
	if !errors.Is(err, mcp.ErrToolDependency) {
		t.Errorf("Execute() of a failed read error = %v, want ErrToolDependency", err)
	}
	var failure mcp.ClassifiedReadFailure
	if errors.As(err, &failure) && strings.Contains(failure.ToolMessage(), "secret") {
		t.Errorf("Execute() of a failed read shows the agent %q", failure.ToolMessage())
	}
	if _, err := getplan.New(nil); !errors.Is(err, mcp.ErrInvalidConfiguration) {
		t.Errorf("New(nil) error = %v, want ErrInvalidConfiguration", err)
	}
}
