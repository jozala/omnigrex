package execution_test

// Phase-one plan sections 5, 6.2, WP5, slice S9, and 11.5: the durable
// technical Agent Turn lifecycle moves out of the mixed legacy launcher,
// execution worker, and stop worker into internal/turnexecution.
//
// The rules below are encoded from the plan, not from an implementation:
//
//   - internal/turnexecution exists and, in every build variant, neither it
//     nor any package under it reaches the concrete PostgreSQL Store, the
//     legacy Workflow domain and reducer (internal/workflow), legacy Workflow
//     actions, GitHub clients, application Profile or instruction
//     composition, Role Policy (internal/role), the GitHub, clarification, or
//     legacy-Workflow MCP capability groups, the legacy-domain helpers the
//     plan assigns to legacy adapters (publication, reviewpolicy,
//     collaboration), the legacy startup reconciler, the legacy agentturn
//     adapter, the Pi adapter, or a concrete execution backend. "Use narrow
//     PostgreSQL-bound authority/resource operations rather than importing
//     concrete Store into the core": the PostgreSQL bindings of its ports are
//     concrete adapters supplied by composition (internal/store hosts them, as
//     it already hosts the Session authority binding) and are never placed
//     inside the internal/turnexecution tree.
//   - The legacy internal/agentturn adapter depends on internal/turnexecution,
//     never the reverse.
//   - The platform is the execution owner: it constructs Session coordination,
//     so internal/turnexecution depends on internal/runtime/session and the
//     legacy adapter no longer calls session.NewRuntimeCoordinator.
//   - The two application ports named in section 6.2,
//     LaunchMaterializer.Materialize and PromptPreparer.Refresh, are declared
//     by the platform that calls them, and the carriers reachable from their
//     signatures mention no Store, Workflow, Profile, instruction, Role, or
//     GitHub type. The legacy adapter implements them and no longer declares
//     them.
//   - The unused Role Policy catalog stored by the stale-runtime stop worker
//     is removed with the move (inventory section 4).

import (
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const turnExecutionPackage = "github.com/jozala/omnigrex/internal/turnexecution"

// Families the technical execution platform must never reach, relative to
// github.com/jozala/omnigrex/internal/.
var turnExecutionForbiddenFamilies = []string{
	"store", "workflow", "workflowaction", "github", "agentprofile", "agentinstructions", "role",
	"mcp/legacyworkflow", "mcp/github", "mcp/clarification",
	"publication", "reviewpolicy", "collaboration", "startup", "agentturn",
	"runtime/pi",
}

func TestTurnExecutionPlatformExistsAndDoesNotReachLegacyApplicationOrBackends(t *testing.T) {
	const internal = "github.com/jozala/omnigrex/internal/"
	reported := map[string]bool{}
	for _, target := range []struct{ os, arch string }{{"darwin", "arm64"}, {"linux", "amd64"}, {"linux", "arm64"}} {
		for _, tags := range []string{"", "integration", "microsandbox", "integration,microsandbox"} {
			// The explicit root makes a missing package fail go list; the
			// pattern adds any package placed under it.
			command := exec.Command("go", "list", "-json", "-tags="+tags, turnExecutionPackage, turnExecutionPackage+"/...")
			command.Env = append(os.Environ(), "GOOS="+target.os, "GOARCH="+target.arch, "CGO_ENABLED=0")
			output, err := command.Output()
			if err != nil {
				var exitErr *exec.ExitError
				if errors.As(err, &exitErr) {
					t.Fatalf("go list %s (%s/%s, tags %q): %v\n%s", turnExecutionPackage, target.os, target.arch, tags, err, exitErr.Stderr)
				}
				t.Fatal(err)
			}
			decoder := json.NewDecoder(strings.NewReader(string(output)))
			sawRoot, ownsSession := false, false
			for {
				var pkg struct {
					ImportPath string
					Imports    []string
					Deps       []string
				}
				if err := decoder.Decode(&pkg); err == io.EOF {
					break
				} else if err != nil {
					t.Fatal(err)
				}
				if !packageFamily(pkg.ImportPath, turnExecutionPackage) {
					t.Fatalf("unexpected package %s in go list output", pkg.ImportPath)
				}
				sawRoot = sawRoot || pkg.ImportPath == turnExecutionPackage
				for _, imported := range pkg.Imports {
					ownsSession = ownsSession || imported == internal+"runtime/session"
				}
				for _, dependency := range pkg.Deps {
					forbidden := backendPackage(dependency)
					for _, family := range turnExecutionForbiddenFamilies {
						forbidden = forbidden || packageFamily(dependency, internal+family)
					}
					if forbidden && !reported[pkg.ImportPath+" "+dependency] {
						reported[pkg.ImportPath+" "+dependency] = true
						t.Errorf("%s reaches %s (%s/%s, tags %q)", pkg.ImportPath, dependency, target.os, target.arch, tags)
					}
				}
			}
			if !sawRoot {
				t.Fatalf("go list did not report %s (%s/%s, tags %q)", turnExecutionPackage, target.os, target.arch, tags)
			}
			if !ownsSession && !reported["session owner"] {
				reported["session owner"] = true
				t.Errorf("internal/turnexecution does not import internal/runtime/session; the execution owner constructs Session coordination (%s/%s, tags %q)", target.os, target.arch, tags)
			}
		}
	}
}

func TestLegacyAgentTurnAdapterDependsOnTurnExecutionPlatform(t *testing.T) {
	const agentturn = "github.com/jozala/omnigrex/internal/agentturn"
	for _, target := range []struct{ os, arch string }{{"darwin", "arm64"}, {"linux", "amd64"}} {
		for _, tags := range []string{"", "integration"} {
			command := exec.Command("go", "list", "-json", "-tags="+tags, agentturn)
			command.Env = append(os.Environ(), "GOOS="+target.os, "GOARCH="+target.arch, "CGO_ENABLED=0")
			output, err := command.Output()
			if err != nil {
				t.Fatal(err)
			}
			var pkg struct{ Deps []string }
			if err := json.Unmarshal(output, &pkg); err != nil {
				t.Fatal(err)
			}
			found := false
			for _, dependency := range pkg.Deps {
				found = found || dependency == turnExecutionPackage
			}
			if !found {
				t.Errorf("internal/agentturn does not depend on internal/turnexecution (%s/%s, tags %q)", target.os, target.arch, tags)
			}
		}
	}
}

// turnExecutionImportForbidden is the direct-import rule for production
// source in the internal/turnexecution tree, relative to internal/.
func turnExecutionImportForbidden(owner, dependency string) bool {
	const internal = "github.com/jozala/omnigrex/internal/"
	if !packageFamily(owner, "turnexecution") {
		return false
	}
	if backendPackage(dependency) {
		return true
	}
	for _, family := range turnExecutionForbiddenFamilies {
		if packageFamily(dependency, internal+family) {
			return true
		}
	}
	return false
}

func TestTurnExecutionRulesRejectLegacyApplicationAndPermitNeutralRuntime(t *testing.T) {
	const internal = "github.com/jozala/omnigrex/internal/"
	for _, tc := range []struct {
		owner, dependency string
		forbidden         bool
	}{
		{"turnexecution", internal + "store", true},
		{"turnexecution", internal + "store/migrations", true},
		{"turnexecution", internal + "workflow", true},
		{"turnexecution", internal + "workflowaction", true},
		{"turnexecution", internal + "github", true},
		{"turnexecution", internal + "github/webhook", true},
		{"turnexecution", internal + "agentprofile", true},
		{"turnexecution", internal + "agentinstructions", true},
		{"turnexecution", internal + "role", true},
		{"turnexecution", internal + "mcp/legacyworkflow", true},
		{"turnexecution", internal + "mcp/github", true},
		{"turnexecution", internal + "mcp/clarification", true},
		{"turnexecution", internal + "publication", true},
		{"turnexecution", internal + "reviewpolicy", true},
		{"turnexecution", internal + "collaboration", true},
		{"turnexecution", internal + "startup", true},
		{"turnexecution", internal + "agentturn", true},
		{"turnexecution", internal + "runtime/pi", true},
		{"turnexecution", internal + "runtime/docker", true},
		{"turnexecution", "github.com/superradcompany/microsandbox/sdk/go", true},
		{"turnexecution/memory", internal + "store", true},
		{"turnexecution/memory", internal + "workflow", true},
		{"turnexecution", internal + "runtime/execution", false},
		{"turnexecution", internal + "runtime/agent", false},
		{"turnexecution", internal + "runtime/agentevent", false},
		{"turnexecution", internal + "runtime/session", false},
		{"turnexecution", internal + "runtime/turnlaunch", false},
		{"turnexecution", internal + "runtime/profile", false},
		{"turnexecution", internal + "mcp", false},
		{"turnexecution", internal + "workspace", false},
		{"turnexecution", internal + "stepbudget", false},
		{"turnexecution", internal + "turnconfig", false},
		{"turnexecution", internal + "telemetry", false},
		{"turnexecution", internal + "workflowish", false},
		{"agentturn", internal + "store", false},
		{"agentturn", internal + "workflow", false},
		{"agentturn", internal + "turnexecution", false},
		{"store", internal + "turnexecution", false},
	} {
		if got := turnExecutionImportForbidden(tc.owner, tc.dependency); got != tc.forbidden {
			t.Errorf("%s -> %s: forbidden=%t", tc.owner, tc.dependency, got)
		}
	}
}

// Parse every production file of the platform, including platform and tag
// variants the local toolchain does not compile.
func TestProductionSourceKeepsTurnExecutionNeutral(t *testing.T) {
	root := filepath.Clean("../..")
	files := turnExecutionProductionFiles(t, root)
	for _, source := range files {
		for _, imported := range source.file.Imports {
			dependency, err := strconv.Unquote(imported.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			if turnExecutionImportForbidden(source.owner, dependency) {
				t.Errorf("%s imports %s", source.relative, dependency)
			}
		}
	}
}

type turnExecutionSource struct {
	relative, owner string
	file            *ast.File
}

func turnExecutionProductionFiles(t *testing.T, root string) []turnExecutionSource {
	t.Helper()
	sources, err := collectTurnExecutionSources(root)
	if err != nil {
		t.Fatalf("internal/turnexecution production sources: %v", err)
	}
	if len(sources) == 0 {
		t.Fatal("no internal/turnexecution production sources found")
	}
	return sources
}

func collectTurnExecutionSources(root string) ([]turnExecutionSource, error) {
	directory := filepath.Join(root, "turnexecution")
	var sources []turnExecutionSource
	err := filepath.WalkDir(directory, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		sources = append(sources, turnExecutionSource{relative: filepath.ToSlash(relative), owner: filepath.ToSlash(filepath.Dir(relative)), file: file})
		return nil
	})
	return sources, err
}

// The platform calls the application launch and prompt hooks of section 6.2,
// so it declares them. Their carriers, followed through every type the
// platform declares and reaches from the port signatures, never mention a
// concrete Store type or other application composition type; an alias of a
// Store type would still need the forbidden import.
func TestLaunchAndPromptPortsAreDeclaredByThePlatformWithNeutralCarriers(t *testing.T) {
	root := filepath.Clean("../..")
	const internal = "github.com/jozala/omnigrex/internal/"
	application := []string{"store", "workflow", "workflowaction", "github", "agentprofile", "agentinstructions", "role", "mcp/legacyworkflow", "mcp/github"}
	ports := map[string]string{"LaunchMaterializer": "Materialize", "PromptPreparer": "Refresh"}

	type declaration struct {
		spec    *ast.TypeSpec
		imports map[string]string
	}
	// Declarations of the turnexecution tree, keyed by package directory and
	// type name.
	declared := map[string]map[string]declaration{}
	sources, err := collectTurnExecutionSources(root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	for _, source := range sources {
		imports := fileImportNames(t, source.file)
		for _, decl := range source.file.Decls {
			general, ok := decl.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, spec := range general.Specs {
				if typeSpec, ok := spec.(*ast.TypeSpec); ok {
					if declared[source.owner] == nil {
						declared[source.owner] = map[string]declaration{}
					}
					declared[source.owner][typeSpec.Name.Name] = declaration{spec: typeSpec, imports: imports}
				}
			}
		}
	}

	for port, method := range ports {
		var owner string
		var found declaration
		for directory, types := range declared {
			if candidate, ok := types[port]; ok {
				if _, isInterface := candidate.spec.Type.(*ast.InterfaceType); isInterface {
					owner, found = directory, candidate
				}
			}
		}
		if found.spec == nil {
			t.Errorf("internal/turnexecution does not declare the %s port interface", port)
			continue
		}
		var signature *ast.FuncType
		for _, field := range found.spec.Type.(*ast.InterfaceType).Methods.List {
			for _, name := range field.Names {
				if name.Name == method {
					signature, _ = field.Type.(*ast.FuncType)
				}
			}
		}
		if signature == nil {
			t.Errorf("%s/%s does not declare method %s", owner, port, method)
			continue
		}
		visited := map[string]bool{port: true}
		var walk func(ast.Node, map[string]string, string)
		walk = func(node ast.Node, imports map[string]string, path string) {
			ast.Inspect(node, func(node ast.Node) bool {
				switch expression := node.(type) {
				case *ast.SelectorExpr:
					if qualifier, ok := expression.X.(*ast.Ident); ok {
						if importPath, ok := imports[qualifier.Name]; ok {
							for _, family := range application {
								if packageFamily(importPath, internal+family) {
									t.Errorf("%s port carrier %s mentions %s.%s", port, path, importPath, expression.Sel.Name)
								}
							}
						}
					}
					return false
				case *ast.Ident:
					if local, ok := declared[owner][expression.Name]; ok && !visited[expression.Name] {
						visited[expression.Name] = true
						walk(local.spec.Type, local.imports, path+" -> "+expression.Name)
					}
				}
				return true
			})
		}
		walk(signature, found.imports, port+"."+method)
	}

	// The legacy adapter implements the ports; it no longer declares them or
	// their Store-shaped carriers.
	for _, path := range agentTurnProductionFiles(t, root) {
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			general, ok := decl.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, spec := range general.Specs {
				if typeSpec, ok := spec.(*ast.TypeSpec); ok {
					if _, isPort := ports[typeSpec.Name.Name]; isPort {
						t.Errorf("%s still declares the %s port", filepath.ToSlash(path), typeSpec.Name.Name)
					}
				}
			}
		}
	}
}

// The execution owner constructs Session coordination around the agent
// connection (WP2), and after WP5 the execution owner is the platform. The
// stale-runtime stop worker's Role Policy catalog was stored but never read
// (inventory section 4) and is removed with the move, wherever a stop worker
// type ends up.
func TestLegacyAdapterNoLongerOwnsSessionCoordinationOrStopWorkerPolicy(t *testing.T) {
	root := filepath.Clean("../..")
	const internal = "github.com/jozala/omnigrex/internal/"
	paths := agentTurnProductionFiles(t, root)
	sources, err := collectTurnExecutionSources(root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	for _, source := range sources {
		paths = append(paths, filepath.Join(root, filepath.FromSlash(source.relative)))
	}
	for _, path := range paths {
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		imports := fileImportNames(t, file)
		legacy := strings.Contains(filepath.ToSlash(path), "/agentturn/")
		ast.Inspect(file, func(node ast.Node) bool {
			switch node := node.(type) {
			case *ast.SelectorExpr:
				if qualifier, ok := node.X.(*ast.Ident); ok && legacy && node.Sel.Name == "NewRuntimeCoordinator" &&
					imports[qualifier.Name] == internal+"runtime/session" {
					t.Errorf("%s constructs Session coordination; the execution platform owns it", filepath.ToSlash(path))
				}
			case *ast.TypeSpec:
				structure, ok := node.Type.(*ast.StructType)
				if !ok || !strings.Contains(node.Name.Name, "Stop") {
					return true
				}
				for _, field := range structure.Fields.List {
					selector, ok := field.Type.(*ast.SelectorExpr)
					if !ok {
						continue
					}
					if qualifier, ok := selector.X.(*ast.Ident); ok && selector.Sel.Name == "PolicyCatalog" && imports[qualifier.Name] == internal+"role" {
						t.Errorf("%s: %s still stores a Role Policy catalog", filepath.ToSlash(path), node.Name.Name)
					}
				}
			}
			return true
		})
	}
}

func agentTurnProductionFiles(t *testing.T, root string) []string {
	t.Helper()
	directory := filepath.Join(root, "agentturn")
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		paths = append(paths, filepath.Join(directory, entry.Name()))
	}
	if len(paths) == 0 {
		t.Fatal("no internal/agentturn production sources found")
	}
	return paths
}

// fileImportNames maps each file-local import name to its path. Unnamed
// imports use the last path element, which holds for every internal package.
func fileImportNames(t *testing.T, file *ast.File) map[string]string {
	t.Helper()
	names := map[string]string{}
	for _, imported := range file.Imports {
		path, err := strconv.Unquote(imported.Path.Value)
		if err != nil {
			t.Fatal(err)
		}
		name := path[strings.LastIndex(path, "/")+1:]
		if imported.Name != nil {
			name = imported.Name.Name
		}
		names[name] = path
	}
	return names
}
