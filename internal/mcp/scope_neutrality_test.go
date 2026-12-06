package mcp_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Phase-one plan sections 8.2 and 13: the generic gateway's registration and
// invocation scope is neutral. It carries the ledger-derived execution
// identity, the explicit grant, expiry, provider-auth entitlement, ports, and
// binding-supplied correlation and capability context that it never
// interprets. GitHub resources and legacy Workflow, Stage, Role, and Profile
// correlation belong to the GitHub provider and the legacy binding.
func TestGenericCoreScopeCarriesNoGitHubOrWorkflowFields(t *testing.T) {
	forbiddenFields := []string{"WorkflowID", "Stage", "Role", "AgentProfileName", "RoleDisplayName", "Repository", "Issue",
		"PullRequest", "Branch", "BranchExists", "RecoveredPublication", "DefaultBranch", "HeadSHA", "TurnCreatedAt"}
	forbiddenTypes := []string{"RepositoryScope", "IssueScope", "PullRequestScope"}
	forbiddenImports := []string{"github.com/jozala/omnigrex/internal/role", "github.com/jozala/omnigrex/internal/workflow",
		"github.com/jozala/omnigrex/internal/github", "github.com/jozala/omnigrex/internal/store"}
	scopeTypes := []string{"TokenScope", "ToolScope", "Correlation", "Label", "Invocation", "Registration"}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	structs := map[string]bool{}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, imported := range file.Imports {
			dependency, err := strconv.Unquote(imported.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			if slices.Contains(forbiddenImports, dependency) {
				t.Errorf("%s imports %s", path, dependency)
			}
		}
		ast.Inspect(file, func(node ast.Node) bool {
			spec, ok := node.(*ast.TypeSpec)
			if !ok {
				return true
			}
			if slices.Contains(forbiddenTypes, spec.Name.Name) {
				t.Errorf("%s declares GitHub scope type %s", path, spec.Name.Name)
			}
			fields, ok := spec.Type.(*ast.StructType)
			if !ok || !slices.Contains(scopeTypes, spec.Name.Name) {
				return true
			}
			structs[spec.Name.Name] = true
			for _, field := range fields.Fields.List {
				for _, name := range field.Names {
					if slices.Contains(forbiddenFields, name.Name) {
						t.Errorf("%s: %s.%s is GitHub or legacy Workflow scope", path, spec.Name.Name, name.Name)
					}
				}
			}
			return true
		})
	}
	for _, name := range scopeTypes {
		if !structs[name] {
			t.Errorf("scope type %s was not checked", name)
		}
	}
}
