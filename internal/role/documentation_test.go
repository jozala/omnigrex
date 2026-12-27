package role_test

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/role"
)

// TestTheToolReferenceMatchesTheRolePolicies compares the tables of
// docs/reference/agent-tools.md with the tools that each Role really has.
func TestTheToolReferenceMatchesTheRolePolicies(t *testing.T) {
	content, err := os.ReadFile("../../docs/reference/agent-tools.md")
	if err != nil {
		t.Fatal(err)
	}
	roles := []role.ID{role.Developer, role.Reviewer, role.Planner, role.Dispatcher}
	documented := map[role.ID][]string{}
	tool := regexp.MustCompile("`([a-z_]+)`")
	for _, line := range strings.Split(string(content), "\n") {
		if !strings.HasPrefix(line, "| `") {
			continue
		}
		cells := strings.Split(strings.Trim(line, "| "), " | ")
		for _, name := range tool.FindAllStringSubmatch(cells[0], -1) {
			for index, id := range roles {
				// A table without a column for each Role is of tools that all have.
				if len(cells) == 2 || cells[2+index] == "Yes" {
					documented[id] = append(documented[id], name[1])
				}
			}
		}
	}
	for _, id := range roles {
		policy, ok := role.BuiltinPolicyCatalog().Lookup(id)
		if !ok {
			t.Fatalf("no policy for %s", id)
		}
		slices.Sort(policy.MCPTools)
		slices.Sort(documented[id])
		if !slices.Equal(policy.MCPTools, documented[id]) {
			t.Errorf("%s has the tools\n%q, but the reference says\n%q", id, policy.MCPTools, documented[id])
		}
	}
}
