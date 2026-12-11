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
//
// F2e is delivered in parts (orchestrator decision after the F2e-3
// inventory). After F2e-3a the Work Item reads, the checks, and the
// evidence are behind the provider, and only the Turn preparation and the
// MCP composition still import a provider package: turnPreparation lists
// exactly those files. The list can only shrink: a file outside it that
// imports a provider package fails, and so does a listed file that no
// longer imports one or no longer exists. F2e-3b empties the list and
// removes it.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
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

// turnPreparation are the core's production files, relative to
// internal/coordinator, that may still import a provider package until
// F2e-3b moves the Turn preparation and the MCP composition behind the
// provider (approved F2e-3 split, decision 6).
var turnPreparation = []string{
	"completestage/completestage.go",
	"recovery.go",
	"tools.go",
	"turns.go",
}

func inFamily(path, family string) bool {
	return path == family || strings.HasPrefix(path, family+"/")
}

// coreSources parses every production Go file of the core and calls visit
// with its path relative to internal/coordinator.
func coreSources(t *testing.T, mode parser.Mode, visit func(path string, file *ast.File)) {
	t.Helper()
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
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, mode)
		if err != nil {
			return err
		}
		checked++
		visit(filepath.ToSlash(path), file)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("no production source of the coordinator core was checked")
	}
}

func TestCoordinatorCoreImportsNoProviderPackage(t *testing.T) {
	err := filepath.WalkDir(".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		// A GitHub-specific package such as githubchecks or githubsettings
		// belongs to the GitHub provider.
		if entry.IsDir() && path != "." && strings.HasPrefix(entry.Name(), "github") {
			t.Errorf("internal/coordinator/%s is a GitHub package inside the coordinator core", filepath.ToSlash(path))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	importing := map[string]bool{}
	coreSources(t, parser.ImportsOnly, func(path string, file *ast.File) {
		for _, imported := range file.Imports {
			dependency, err := strconv.Unquote(imported.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			for _, family := range providerFamilies {
				if !inFamily(dependency, family) {
					continue
				}
				importing[path] = true
				if !slices.Contains(turnPreparation, path) {
					t.Errorf("internal/coordinator/%s imports %s", path, dependency)
				}
			}
		}
	})
	for _, path := range turnPreparation {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("the allowlisted internal/coordinator/%s does not exist; remove it from turnPreparation", path)
			continue
		}
		if !importing[path] {
			t.Errorf("the allowlisted internal/coordinator/%s imports no provider package; remove it from turnPreparation", path)
		}
	}
}

// The Change Proposal reference is the provider's (F2e-3a): the core holds
// it as opaque bytes, so no core package declares its GitHub codec, the
// Pull Request reference that completestage declared until F2e-3a.
func TestNoCorePackageDeclaresTheChangeProposalCodec(t *testing.T) {
	codec := []string{"PullRequest", "EncodePullRequest", "DecodePullRequest"}
	coreSources(t, parser.SkipObjectResolution, func(path string, file *ast.File) {
		for _, declaration := range file.Decls {
			var names []string
			switch declared := declaration.(type) {
			case *ast.FuncDecl:
				if declared.Recv == nil {
					names = append(names, declared.Name.Name)
				}
			case *ast.GenDecl:
				for _, spec := range declared.Specs {
					if typed, ok := spec.(*ast.TypeSpec); ok {
						names = append(names, typed.Name.Name)
					}
				}
			}
			for _, name := range names {
				if slices.Contains(codec, name) {
					t.Errorf("internal/coordinator/%s declares %s, the provider's Change Proposal reference codec", path, name)
				}
			}
		}
	})
}
