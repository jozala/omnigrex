package createworkitem_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/createworkitem"
	"github.com/jozala/omnigrex/internal/mcp"
)

var updateDefinitionSnapshot = flag.Bool("update-definition-snapshot", false, "rewrite testdata/definition.json from the current create_work_item Definition")

// M7 S1 fix round 2 (integrity nit B): create_work_item's name,
// description, and input schema are what agents read, so a change of any
// of them shows in this snapshot. The gateway's tools/list snapshots
// (internal/mcp) leave create_work_item out, since only the coordinator's
// Turn ports serve it.
func TestDefinitionSnapshot(t *testing.T) {
	capability, err := createworkitem.New(fakeProvider{})
	if err != nil {
		t.Fatal(err)
	}
	definition := capability.Definition()
	if definition.Name != createworkitem.ToolName || definition.Class != mcp.MutationTool {
		t.Fatalf("Definition() = %s of class %v, want the mutation tool %s", definition.Name, definition.Class, createworkitem.ToolName)
	}
	encoded, err := json.MarshalIndent(definition, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	encoded = append(encoded, '\n')
	path := filepath.Join("testdata", "definition.json")
	if *updateDefinitionSnapshot {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, encoded, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the snapshot: %v", err)
	}
	if !bytes.Equal(encoded, want) {
		t.Fatalf("the create_work_item Definition differs from %s; its name, description, and input schema must not change unnoticed.\ngot:\n%s", path, encoded)
	}
}
