package coordinator_test

// Phase-two slice F2e (plan section 3.14, Q29): the coordinator core defines
// neutral contracts, and integration providers implement them outside
// internal/coordinator. The core imports no GitHub package and no provider
// package; the GitHub provider lives under internal/provider and imports the
// core, never the reverse.
//
// The core is every package under internal/coordinator. The check parses
// every production (non-test) Go file of the tree, whatever its build
// constraints, so no build tag or platform variant hides an import.

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/jozala/omnigrex/"

// providerFamilies are the package families the core never imports: the
// GitHub integration, the GitHub MCP capability provider, and every
// integration provider. The agents' GitHub MCP tools keep their GitHub
// vocabulary (plan section 3.14), but the core does not depend on them: their
// composition lives behind the provider or neutral MCP contracts.
var providerFamilies = []string{module + "internal/github", module + "internal/mcp/github", module + "internal/provider"}

func inFamily(path, family string) bool {
	return path == family || strings.HasPrefix(path, family+"/")
}

func TestCoordinatorCoreImportsNoProviderPackage(t *testing.T) {
	root := "."
	checked := 0
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == "testdata" {
				return filepath.SkipDir
			}
			// A GitHub-specific package such as githubchecks or
			// githubsettings belongs to the GitHub provider.
			if path != root && strings.HasPrefix(entry.Name(), "github") {
				t.Errorf("internal/coordinator/%s is a GitHub package inside the coordinator core", filepath.ToSlash(path))
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		checked++
		for _, imported := range file.Imports {
			dependency, err := strconv.Unquote(imported.Path.Value)
			if err != nil {
				return err
			}
			for _, family := range providerFamilies {
				if inFamily(dependency, family) {
					t.Errorf("internal/coordinator/%s imports %s", filepath.ToSlash(path), dependency)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("no production source of the coordinator core was checked")
	}
}
