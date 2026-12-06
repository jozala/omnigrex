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
	forbiddenImports := []string{"github.com/jozala/omnigrex/internal/role", "github.com/jozala/omnigrex/internal/workflow",
		"github.com/jozala/omnigrex/internal/github", "github.com/jozala/omnigrex/internal/store"}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	declarations := map[string]ast.Expr{}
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
			if spec, ok := node.(*ast.TypeSpec); ok {
				declarations[spec.Name.Name] = spec.Type
			}
			return true
		})
	}
	for _, violation := range scopeViolations(declarations) {
		t.Error(violation)
	}
}

// The check follows embedded local types and inline struct field types, so
// promoted or nested fields cannot hide GitHub or Workflow scope.
func TestScopeNeutralityCheckFollowsEmbeddedAndInlineStructs(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "fixture.go", `package fixture
type Label struct{ Key, Value string }
type Correlation struct{ Owner Label; Labels []Label }
type githubScope struct{ Repository string }
type nested struct{ inner struct{ Stage string } }
type TokenScope struct{ *githubScope }
type ToolScope struct{ Extra struct{ HeadSHA string } }
type Invocation struct{ Items []struct{ WorkflowID string } }
type Registration struct{ nested }
type RepositoryScope struct{}
`, 0)
	if err != nil {
		t.Fatal(err)
	}
	declarations := map[string]ast.Expr{}
	for _, declaration := range file.Decls {
		for _, spec := range declaration.(*ast.GenDecl).Specs {
			declarations[spec.(*ast.TypeSpec).Name.Name] = spec.(*ast.TypeSpec).Type
		}
	}
	violations := scopeViolations(declarations)
	for _, want := range []string{"TokenScope.githubScope.Repository", "ToolScope.Extra.HeadSHA", "Invocation.Items.WorkflowID",
		"Registration.nested.inner.Stage", "declares GitHub scope type RepositoryScope"} {
		found := false
		for _, violation := range violations {
			found = found || strings.Contains(violation, want)
		}
		if !found {
			t.Errorf("missed %s in %q", want, violations)
		}
	}
}

func scopeViolations(declarations map[string]ast.Expr) []string {
	forbiddenFields := []string{"WorkflowID", "Stage", "Role", "AgentProfileName", "RoleDisplayName", "Repository", "Issue",
		"PullRequest", "Branch", "BranchExists", "RecoveredPublication", "DefaultBranch", "HeadSHA", "TurnCreatedAt"}
	var violations []string
	for _, name := range []string{"RepositoryScope", "IssueScope", "PullRequestScope"} {
		if _, declared := declarations[name]; declared {
			violations = append(violations, "core declares GitHub scope type "+name)
		}
	}
	var walk func(path string, expression ast.Expr, visiting map[string]bool)
	walk = func(path string, expression ast.Expr, visiting map[string]bool) {
		switch typed := expression.(type) {
		case *ast.StarExpr:
			walk(path, typed.X, visiting)
		case *ast.ArrayType:
			walk(path, typed.Elt, visiting)
		case *ast.MapType:
			walk(path, typed.Key, visiting)
			walk(path, typed.Value, visiting)
		case *ast.StructType:
			for _, field := range typed.Fields.List {
				if len(field.Names) == 0 {
					embedded := field.Type
					if star, ok := embedded.(*ast.StarExpr); ok {
						embedded = star.X
					}
					if ident, ok := embedded.(*ast.Ident); ok {
						if slices.Contains(forbiddenFields, ident.Name) {
							violations = append(violations, path+"."+ident.Name+" is GitHub or legacy Workflow scope")
						}
						if local, declared := declarations[ident.Name]; declared && !visiting[ident.Name] {
							visiting[ident.Name] = true
							walk(path+"."+ident.Name, local, visiting)
							delete(visiting, ident.Name)
						}
					}
					continue
				}
				for _, name := range field.Names {
					if slices.Contains(forbiddenFields, name.Name) {
						violations = append(violations, path+"."+name.Name+" is GitHub or legacy Workflow scope")
					}
					walk(path+"."+name.Name, field.Type, visiting)
				}
			}
		}
	}
	for _, name := range []string{"TokenScope", "ToolScope", "Correlation", "Label", "Invocation", "Registration"} {
		declaration, declared := declarations[name]
		if _, isStruct := declaration.(*ast.StructType); !declared || !isStruct {
			violations = append(violations, "scope type "+name+" is not a checked struct")
			continue
		}
		walk(name, declaration, map[string]bool{name: true})
	}
	return violations
}
