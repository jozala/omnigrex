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
// inventory). F2e-3b moves the Turn preparation and the MCP composition
// behind the provider, so no core file imports a provider package any more:
// the allowlist of F2e-3a is gone. The core also reaches no provider
// package through a package of this module that it imports, at any depth,
// so a GitHub dependency cannot hide behind a neutral-looking package
// outside internal/coordinator.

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
	coreSources(t, parser.ImportsOnly, func(path string, file *ast.File) {
		for _, imported := range file.Imports {
			dependency, err := strconv.Unquote(imported.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			for _, family := range providerFamilies {
				if inFamily(dependency, family) {
					t.Errorf("internal/coordinator/%s imports %s", path, dependency)
				}
			}
		}
	})
}

// F2e-3b: the core reaches no provider package through any package of this
// module it imports, directly or transitively, whatever the build
// constraints of the files on the way. Each reported chain starts at a core
// file and ends at the provider package it reaches. The core's test-support
// packages, such as the repository conformance suite repositorytest, are
// compiled only into tests and may use the GitHub test fakes; they still
// import no provider package directly
// (TestCoordinatorCoreImportsNoProviderPackage). They are no roots of the
// walk, but a production core file that imports one compiles it into the
// core, so the walk follows it, and everything it reaches, like any other
// package (F2e-3b r1 integrity nit 2).
func TestCoordinatorCoreReachesNoProviderPackage(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	// chains maps every module package reached so far, outside the core,
	// to the import chain from a core file that reached it first.
	chains := map[string]string{}
	reported := map[string]bool{}
	var queue []string
	reach := func(dependency, chain string) {
		if !strings.HasPrefix(dependency, module) {
			return
		}
		// A core package is a root of the walk already, except a
		// test-support one, which is followed once reached.
		if inFamily(dependency, module+"internal/coordinator") && !strings.HasSuffix(dependency, "test") {
			return
		}
		for _, family := range providerFamilies {
			if inFamily(dependency, family) {
				if !reported[chain] {
					reported[chain] = true
					t.Errorf("the core reaches %s: %s", dependency, chain)
				}
				return
			}
		}
		if _, seen := chains[dependency]; seen {
			return
		}
		chains[dependency] = chain
		queue = append(queue, dependency)
	}
	coreSources(t, parser.ImportsOnly, func(path string, file *ast.File) {
		if strings.HasSuffix(filepath.Base(filepath.Dir(path)), "test") {
			return
		}
		for _, imported := range file.Imports {
			dependency, err := strconv.Unquote(imported.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			reach(dependency, "internal/coordinator/"+path+" -> "+strings.TrimPrefix(dependency, module))
		}
	})
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		directory := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(current, module)))
		entries, err := os.ReadDir(directory)
		if err != nil {
			t.Fatalf("read the package %s of the chain %s: %v", current, chains[current], err)
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(directory, name), nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, imported := range file.Imports {
				dependency, err := strconv.Unquote(imported.Path.Value)
				if err != nil {
					t.Fatal(err)
				}
				reach(dependency, chains[current]+" -> "+strings.TrimPrefix(dependency, module))
			}
		}
	}
	if len(chains) == 0 {
		t.Fatal("the core imports no package of this module outside internal/coordinator; the check reached nothing")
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
