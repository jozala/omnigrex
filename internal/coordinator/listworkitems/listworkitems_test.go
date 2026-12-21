package listworkitems_test

// M7 slice S2 (M7-Q28): list_work_items is a read tool whose definition is
// what agents read, so a change shows in its snapshot; the gateway's
// tools/list snapshots (internal/mcp) leave it out, since only the
// coordinator's Turn ports serve it. Its result is the coordinator's list,
// and a list the coordinator cannot read now tells the agent to call again
// without the cause.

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

	"github.com/jozala/omnigrex/internal/coordinator/listworkitems"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

var updateDefinitionSnapshot = flag.Bool("update-definition-snapshot", false, "rewrite testdata/definition.json from the current list_work_items Definition")

type fakeProvider struct{ err error }

func (provider fakeProvider) ValidateInvocation(mcp.Invocation, mcp.ToolDefinition) error {
	return provider.err
}

type fakePorts struct {
	listed []listworkitems.WorkItem
	err    error
}

func (ports fakePorts) ListWorkItems(context.Context) ([]listworkitems.WorkItem, error) {
	return ports.listed, ports.err
}

func (fakePorts) Authority() execution.TurnAuthority { return execution.TurnAuthority{} }

// otherPorts are a Turn's ports without the coordinator's.
type otherPorts struct{}

func (otherPorts) Authority() execution.TurnAuthority { return execution.TurnAuthority{} }

func capability(t *testing.T, provider listworkitems.Provider) mcp.Capability {
	t.Helper()
	tool, err := listworkitems.New(provider)
	if err != nil {
		t.Fatal(err)
	}
	return tool
}

func invocation(ports mcp.TurnPorts) mcp.Invocation {
	return mcp.Invocation{Name: listworkitems.ToolName, Arguments: json.RawMessage(`{}`), Class: mcp.ReadTool, Ports: ports}
}

func TestDefinitionSnapshot(t *testing.T) {
	definition := capability(t, fakeProvider{}).Definition()
	if definition.Name != listworkitems.ToolName || definition.Class != mcp.ReadTool {
		t.Fatalf("Definition() = %s of class %v, want the read tool %s", definition.Name, definition.Class, listworkitems.ToolName)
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
		t.Fatalf("the list_work_items Definition differs from %s; its name, description, and input schema must not change unnoticed.\ngot:\n%s", path, encoded)
	}
}

func TestExecuteReturnsTheCoordinatorsList(t *testing.T) {
	tool := capability(t, fakeProvider{})
	result, err := tool.Execute(t.Context(), invocation(fakePorts{}))
	if err != nil || string(result) != `{"work_items":[]}` {
		t.Errorf("Execute() of no Started Work Items = (%s, %v), want an empty list", result, err)
	}
	listed := []listworkitems.WorkItem{{
		Key: "S2", WorkItem: "Issue #3", Title: "S2: Link", Workflow: "slice", DependsOn: []string{"S1"}, IssueState: listworkitems.IssueOpen,
		Attempt:        &listworkitems.Attempt{State: listworkitems.AttemptIdle},
		ChangeProposal: &listworkitems.ChangeProposal{Number: 4, Head: "abc", HeadBranch: "omnigrex/issue-3", State: "open"},
	}, {
		Key: "S1", WorkItem: "Issue #2", Title: "S1: Add", Workflow: "slice", DependsOn: []string{}, IssueState: listworkitems.IssueClosed,
		Attempt: &listworkitems.Attempt{State: listworkitems.AttemptHumanHandoff, HandoffCause: "BLOCKED"},
	}}
	result, err = tool.Execute(t.Context(), invocation(fakePorts{listed: listed}))
	want := `{"work_items":[` +
		`{"key":"S2","work_item":"Issue #3","title":"S2: Link","workflow":"slice","depends_on":["S1"],"issue_state":"open","attempt":{"state":"idle"},` +
		`"change_proposal":{"number":4,"head":"abc","head_branch":"omnigrex/issue-3","state":"open"}},` +
		`{"key":"S1","work_item":"Issue #2","title":"S1: Add","workflow":"slice","depends_on":[],"issue_state":"closed","attempt":{"state":"human_handoff","handoff_cause":"BLOCKED"}}]}`
	if err != nil || string(result) != want {
		t.Errorf("Execute() = (%s, %v), want %s", result, err, want)
	}
}

func TestExecuteFailsWithoutTheCause(t *testing.T) {
	tool := capability(t, fakeProvider{})
	_, err := tool.Execute(t.Context(), invocation(fakePorts{err: errors.New("GitHub answered 502 for token secret-1")}))
	var failure mcp.ClassifiedReadFailure
	if !errors.As(err, &failure) || strings.Contains(failure.ToolMessage(), "502") || !strings.Contains(failure.ToolMessage(), "call list_work_items again") {
		t.Errorf("Execute() of an unreadable list error = %v, want a message without the cause that tells the agent to call again", err)
	}
	if _, err := tool.Execute(t.Context(), invocation(fakePorts{err: context.Canceled})); !errors.Is(err, context.Canceled) {
		t.Errorf("Execute() of a cancelled call error = %v, want the cancellation", err)
	}
	if _, err := tool.Execute(t.Context(), invocation(otherPorts{})); !errors.Is(err, mcp.ErrToolDependency) {
		t.Errorf("Execute() without the coordinator's ports error = %v, want ErrToolDependency", err)
	}
	invalid := errors.New("invalid invocation")
	if _, err := capability(t, fakeProvider{err: invalid}).Execute(t.Context(), invocation(fakePorts{})); !errors.Is(err, invalid) {
		t.Errorf("Execute() of an invocation the provider refuses error = %v, want the refusal", err)
	}
	if _, err := listworkitems.New(nil); !errors.Is(err, mcp.ErrInvalidConfiguration) {
		t.Errorf("New(nil) error = %v, want ErrInvalidConfiguration", err)
	}
}
