package execution_test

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
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestCoreDependencyGraphDoesNotReachExecutionImplementations(t *testing.T) {
	for _, target := range []struct{ os, arch string }{{"darwin", "arm64"}, {"linux", "amd64"}, {"linux", "arm64"}} {
		for _, tags := range []string{"", "integration", "microsandbox", "integration,microsandbox"} {
			command := exec.Command("go", "list", "-deps", "-json", "-tags="+tags,
				"github.com/jozala/omnigrex/internal/agentturn", "github.com/jozala/omnigrex/internal/turnexecution",
				"github.com/jozala/omnigrex/internal/workflow", "github.com/jozala/omnigrex/internal/workflowaction",
				"github.com/jozala/omnigrex/internal/store",
				"github.com/jozala/omnigrex/internal/runtime/execution", "github.com/jozala/omnigrex/internal/runtime/agent",
				"github.com/jozala/omnigrex/internal/runtime/session", "github.com/jozala/omnigrex/internal/mcp",
				"github.com/jozala/omnigrex/internal/retention", "github.com/jozala/omnigrex/internal/workspace")
			command.Env = append(os.Environ(), "GOOS="+target.os, "GOARCH="+target.arch, "CGO_ENABLED=0")
			output, err := command.Output()
			if err != nil {
				t.Fatal(err)
			}
			decoder := json.NewDecoder(strings.NewReader(string(output)))
			for {
				var pkg struct{ ImportPath string }
				if err := decoder.Decode(&pkg); err == io.EOF {
					break
				} else if err != nil {
					t.Fatal(err)
				}
				if backendPackage(pkg.ImportPath) || packageFamily(pkg.ImportPath, "github.com/jozala/omnigrex/internal/runtime/pi") {
					t.Errorf("core graph reaches %s (%s/%s, tags %q)", pkg.ImportPath, target.os, target.arch, tags)
				}
			}
		}
	}
}

// Neutral Session coordination and the Pi adapter must not reach concrete
// persistence, the legacy Workflow, or GitHub clients. The execution owner
// constructs the Session coordinator around a Pi connection, so Pi does not
// depend on Session coordination at all. Fixture composition roots under
// internal/runtime/pi are separate packages and are not part of this graph.
func TestSessionAndPiGraphsDoNotReachStoreWorkflowOrSessionOwner(t *testing.T) {
	const internal = "github.com/jozala/omnigrex/internal/"
	forbidden := map[string][]string{
		internal + "runtime/session": {internal + "store", internal + "workflow", internal + "github"},
		internal + "runtime/pi":      {internal + "store", internal + "runtime/session", internal + "github"},
	}
	// Application Profile and instruction composition stay with the execution
	// owner and the legacy launch materializer, never Session coordination.
	forbidden[internal+"runtime/session"] = append(forbidden[internal+"runtime/session"],
		internal+"agentinstructions", internal+"agentprofile", internal+"role", internal+"runtime/profile")
	reported := map[string]bool{}
	for _, target := range []struct{ os, arch string }{{"darwin", "arm64"}, {"linux", "amd64"}, {"linux", "arm64"}} {
		for _, tags := range []string{"", "integration", "microsandbox", "integration,microsandbox"} {
			command := exec.Command("go", "list", "-json", "-tags="+tags, internal+"runtime/session", internal+"runtime/pi")
			command.Env = append(os.Environ(), "GOOS="+target.os, "GOARCH="+target.arch, "CGO_ENABLED=0")
			output, err := command.Output()
			if err != nil {
				t.Fatal(err)
			}
			decoder := json.NewDecoder(strings.NewReader(string(output)))
			for {
				var pkg struct {
					ImportPath string
					Deps       []string
				}
				if err := decoder.Decode(&pkg); err == io.EOF {
					break
				} else if err != nil {
					t.Fatal(err)
				}
				families, ok := forbidden[pkg.ImportPath]
				if !ok {
					t.Fatalf("unexpected package %s in go list output", pkg.ImportPath)
				}
				for _, dependency := range pkg.Deps {
					for _, family := range families {
						if packageFamily(dependency, family) && !reported[pkg.ImportPath+" "+dependency] {
							reported[pkg.ImportPath+" "+dependency] = true
							t.Errorf("%s reaches %s (%s/%s, tags %q)", pkg.ImportPath, dependency, target.os, target.arch, tags)
						}
					}
				}
			}
		}
	}
}

// Parse every production file, including native CGO and platform/tag variants
// that the local Go toolchain cannot compile. Concrete constructors belong only
// to the composition root or the implementation that owns them.
func TestProductionSourceKeepsExecutionAndAgentBoundaries(t *testing.T) {
	root := filepath.Clean("../..")
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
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
		owner := filepath.ToSlash(filepath.Dir(relative))
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		for _, imported := range file.Imports {
			dependency, err := strconv.Unquote(imported.Path.Value)
			if err != nil {
				return err
			}
			if boundaryImportForbidden(owner, dependency) {
				t.Errorf("%s imports implementation-owned %s", relative, dependency)
			}
		}
		if owner == "runtime/execution" || owner == "runtime/agent" {
			ast.Inspect(file, func(node ast.Node) bool {
				field, ok := node.(*ast.Field)
				if !ok {
					return true
				}
				for _, name := range field.Names {
					if !name.IsExported() {
						continue
					}
					switch name.Name {
					case "HostPath", "ContainerID", "VolumeName", "Labels", "VendorOptions":
						t.Errorf("%s exposes implementation-specific field %s", relative, name.Name)
					}
					if m, ok := field.Type.(*ast.MapType); ok {
						if value, ok := m.Value.(*ast.Ident); ok && value.Name == "any" {
							t.Errorf("%s exposes untyped option map %s", relative, name.Name)
						}
						if value, ok := m.Value.(*ast.InterfaceType); ok && len(value.Methods.List) == 0 {
							t.Errorf("%s exposes untyped option map %s", relative, name.Name)
						}
					}
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func boundaryImportForbidden(owner, dependency string) bool {
	const internal = "github.com/jozala/omnigrex/internal/"
	composition := packageFamily(owner, "runtime/composition")
	concrete := packageFamily(owner, "runtime/docker") || packageFamily(owner, "runtime/microsandbox")
	if backendPackage(dependency) && !composition && !concrete {
		return true
	}
	if packageFamily(dependency, internal+"runtime/pi") && !composition && !packageFamily(owner, "runtime/pi") {
		return true
	}
	// Session coordination is built on neutral authority ports, never on the
	// concrete Store or legacy Workflow types.
	if packageFamily(owner, "runtime/session") && (packageFamily(dependency, internal+"store") || packageFamily(dependency, internal+"workflow")) {
		return true
	}
	// Session coordination never interprets application Profiles, Role
	// policy, Runtime Profiles, or composed instructions.
	if packageFamily(owner, "runtime/session") && (packageFamily(dependency, internal+"agentinstructions") || packageFamily(dependency, internal+"agentprofile") ||
		packageFamily(dependency, internal+"role") || packageFamily(dependency, internal+"runtime/profile")) {
		return true
	}
	// The execution owner, not Pi, constructs Session coordination. Only the Pi
	// adapter package itself is held to this rule; its fixture command is a
	// composition root.
	if owner == "runtime/pi" && (packageFamily(dependency, internal+"store") || packageFamily(dependency, internal+"runtime/session")) {
		return true
	}
	if owner == "runtime/execution" || owner == "runtime/agent" {
		if strings.HasPrefix(dependency, internal) && dependency != internal+"runtime/agentevent" && dependency != internal+"uuidtext" {
			return true
		}
	}
	return mcpBoundaryImportForbidden(owner, dependency)
}

// Phase-one plan sections 5, 8, and 11.5 as delivered by slice S5. The generic
// MCP gateway core (the internal/mcp package itself) does not import the
// Workflow domain, its capability-group children, or either ledger binding.
// The reusable clarification group does not import GitHub providers or
// legacy-Workflow tools, and GitHub providers do not import legacy-Workflow
// tools. The memory ledger binding has no Workflow, Store, or GitHub
// dependency. Slice S7a adds the rest of WP3: the generic core imports
// neither GitHub clients, the concrete Store, nor application Profile or
// instruction composition. Slice S11 adds Role Policy: the generic core and
// the memory ledger check an explicit compiled grant against registered
// capabilities and never see a Role; the legacy registrar and the GitHub
// providers apply Role Policy. Adapters such as legacyworkflow and the GitHub
// providers are checked as adapters.
func mcpBoundaryImportForbidden(owner, dependency string) bool {
	const internal = "github.com/jozala/omnigrex/internal/"
	var forbidden []string
	switch {
	case owner == "mcp":
		forbidden = []string{"workflow", "mcp/legacyworkflow", "mcp/clarification", "mcp/github", "mcp/memoryledger",
			"github", "store", "agentprofile", "agentinstructions", "role"}
	case packageFamily(owner, "mcp/clarification"):
		forbidden = []string{"github", "mcp/github", "mcp/legacyworkflow"}
	case packageFamily(owner, "mcp/github"):
		forbidden = []string{"mcp/legacyworkflow"}
	case packageFamily(owner, "mcp/memoryledger"):
		forbidden = []string{"workflow", "store", "github", "mcp/legacyworkflow", "mcp/clarification", "mcp/github", "role"}
	}
	for _, family := range forbidden {
		if packageFamily(dependency, internal+family) {
			return true
		}
	}
	return false
}

// The import rules above are vacuous for packages that do not exist, so prove
// the S5 packages exist and that no build context lets the generic gateway,
// the reusable clarification group, or the memory ledger reach
// legacy-Workflow tools transitively.
func TestMCPCapabilityGroupsExistAndKeepTheirDependencyDirection(t *testing.T) {
	const module = "github.com/jozala/omnigrex/internal/"
	forbidden := map[string][]string{
		"mcp":                {"mcp/legacyworkflow", "mcp/clarification", "mcp/memoryledger"},
		"mcp/clarification":  {"mcp/legacyworkflow", "mcp/github"},
		"mcp/legacyworkflow": nil,
		"mcp/memoryledger":   {"mcp/legacyworkflow", "mcp/clarification", "mcp/github"},
	}
	for _, target := range []struct{ os, arch string }{{"darwin", "arm64"}, {"linux", "amd64"}} {
		for _, tags := range []string{"", "integration"} {
			for root, families := range forbidden {
				command := exec.Command("go", "list", "-deps", "-json", "-tags="+tags, module+root)
				command.Env = append(os.Environ(), "GOOS="+target.os, "GOARCH="+target.arch, "CGO_ENABLED=0")
				output, err := command.Output()
				if err != nil {
					var exitErr *exec.ExitError
					if errors.As(err, &exitErr) {
						t.Fatalf("go list %s (%s/%s, tags %q): %v\n%s", root, target.os, target.arch, tags, err, exitErr.Stderr)
					}
					t.Fatal(err)
				}
				decoder := json.NewDecoder(strings.NewReader(string(output)))
				for {
					var pkg struct{ ImportPath string }
					if err := decoder.Decode(&pkg); err == io.EOF {
						break
					} else if err != nil {
						t.Fatal(err)
					}
					for _, family := range families {
						if packageFamily(pkg.ImportPath, module+family) {
							t.Errorf("%s reaches %s (%s/%s, tags %q)", root, pkg.ImportPath, target.os, target.arch, tags)
						}
					}
				}
			}
		}
	}
}

// Phase-one plan sections 8 and 8.3: TokenScope validation, backend scope,
// publication identity, and runtime provider authentication in the generic
// gateway must not parse the raw stored application Profile. Legacy adapters
// supply validated values instead.
func TestGenericMCPGatewayDoesNotParseTheRawApplicationProfile(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "mcp", "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		checked++
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			if selector, ok := node.(*ast.SelectorExpr); ok && selector.Sel.Name == "AgentProfileConfig" {
				t.Errorf("%s reads the raw application Profile through %s", filepath.ToSlash(path), selector.Sel.Name)
			}
			return true
		})
	}
	if checked == 0 {
		t.Fatal("no generic MCP gateway sources found")
	}
}

func packageFamily(path, family string) bool {
	return path == family || strings.HasPrefix(path, family+"/")
}

func backendPackage(path string) bool {
	for _, family := range []string{"github.com/moby", "github.com/docker", "github.com/superradcompany/microsandbox", "github.com/jozala/omnigrex/internal/runtime/docker", "github.com/jozala/omnigrex/internal/runtime/microsandbox"} {
		if packageFamily(path, family) {
			return true
		}
	}
	return false
}

func TestBoundaryRulesRejectLeakageAndPermitOwnedComposition(t *testing.T) {
	for _, tc := range []struct {
		owner, dependency string
		forbidden         bool
	}{
		{"agentturn", "github.com/moby/moby/api/types/container", true},
		{"runtime/pi", "github.com/superradcompany/microsandbox/sdk/go", true},
		{"runtime/execution", "github.com/jozala/omnigrex/internal/store", true},
		{"workflow", "github.com/jozala/omnigrex/internal/runtime/pi", true},
		{"runtime/composition", "github.com/jozala/omnigrex/internal/runtime/pi", false},
		{"runtime/docker", "github.com/moby/moby/client", false},
		{"runtime/execution", "github.com/jozala/omnigrex/internal/uuidtext", false},
		{"mcp", "github.com/jozala/omnigrex/internal/runtime/docker/helpers", true},
		{"mcp", "github.com/jozala/omnigrex/internal/runtime/pi/protocol", true},
		{"runtime/composition", "github.com/jozala/omnigrex/internal/runtime/microsandbox/native", false},
		{"runtime/pi", "github.com/jozala/omnigrex/internal/runtime/pi/protocol", false},
		{"runtime/agent", "github.com/jozala/omnigrex/internal/runtime/dockerish", true},
		{"workspace", "github.com/jozala/omnigrex/internal/runtime/dockerish", false},
		{"mcp", "github.com/jozala/omnigrex/internal/workflow", true},
		{"mcp", "github.com/jozala/omnigrex/internal/mcp/legacyworkflow", true},
		{"mcp", "github.com/jozala/omnigrex/internal/mcp/clarification", true},
		{"mcp", "github.com/jozala/omnigrex/internal/mcp/github", true},
		{"mcp", "github.com/jozala/omnigrex/internal/mcp/memoryledger", true},
		{"mcp", "github.com/jozala/omnigrex/internal/role", true},
		{"mcp/memoryledger", "github.com/jozala/omnigrex/internal/role", true},
		{"mcp/legacyworkflow", "github.com/jozala/omnigrex/internal/role", false},
		{"mcp/github", "github.com/jozala/omnigrex/internal/role", false},
		{"mcp", "github.com/jozala/omnigrex/internal/runtime/execution", false},
		{"mcp/clarification", "github.com/jozala/omnigrex/internal/github", true},
		{"mcp/clarification", "github.com/jozala/omnigrex/internal/mcp/github", true},
		{"mcp/clarification", "github.com/jozala/omnigrex/internal/mcp/legacyworkflow", true},
		{"mcp/clarification", "github.com/jozala/omnigrex/internal/collaboration", false},
		{"mcp/clarification", "github.com/jozala/omnigrex/internal/mcp", false},
		{"mcp/github", "github.com/jozala/omnigrex/internal/mcp/legacyworkflow", true},
		{"mcp/memoryledger", "github.com/jozala/omnigrex/internal/store", true},
		{"mcp/memoryledger", "github.com/jozala/omnigrex/internal/workflow", true},
		{"mcp/memoryledger", "github.com/jozala/omnigrex/internal/mcp", false},
		{"mcp/legacyworkflow", "github.com/jozala/omnigrex/internal/workflow", false},
		{"mcp/legacyworkflow", "github.com/jozala/omnigrex/internal/store", false},
		{"mcp/legacyworkflow", "github.com/jozala/omnigrex/internal/collaboration", false},
		{"runtime/session", "github.com/jozala/omnigrex/internal/store", true},
		{"runtime/session", "github.com/jozala/omnigrex/internal/store/migrations", true},
		{"runtime/session", "github.com/jozala/omnigrex/internal/workflow", true},
		{"runtime/session", "github.com/jozala/omnigrex/internal/runtime/execution", false},
		{"runtime/session", "github.com/jozala/omnigrex/internal/agentinstructions", true},
		{"runtime/session", "github.com/jozala/omnigrex/internal/agentprofile", true},
		{"runtime/session", "github.com/jozala/omnigrex/internal/role", true},
		{"runtime/session", "github.com/jozala/omnigrex/internal/runtime/profile", true},
		{"runtime/session", "github.com/jozala/omnigrex/internal/runtime/agent", false},
		{"runtime/pi", "github.com/jozala/omnigrex/internal/store", true},
		{"runtime/pi", "github.com/jozala/omnigrex/internal/runtime/session", true},
		{"runtime/pi", "github.com/jozala/omnigrex/internal/runtime/agent", false},
		{"runtime/pi/fixture", "github.com/jozala/omnigrex/internal/store", false},
		{"agentturn", "github.com/jozala/omnigrex/internal/runtime/session", false},
		{"agentturn", "github.com/jozala/omnigrex/internal/store", false},
		{"mcp", "github.com/jozala/omnigrex/internal/github", true},
		{"mcp", "github.com/jozala/omnigrex/internal/store", true},
		{"mcp", "github.com/jozala/omnigrex/internal/store/migrations", true},
		{"mcp", "github.com/jozala/omnigrex/internal/agentprofile", true},
		{"mcp", "github.com/jozala/omnigrex/internal/agentinstructions", true},
		{"mcp", "github.com/jozala/omnigrex/internal/providerauth", false},
		{"mcp/github", "github.com/jozala/omnigrex/internal/github", false},
		{"mcp/github", "github.com/jozala/omnigrex/internal/store", false},
		{"mcp/github", "github.com/jozala/omnigrex/internal/mcp", false},
		{"mcp/legacyworkflow", "github.com/jozala/omnigrex/internal/mcp/github", false},
		{"mcp/memoryledger", "github.com/jozala/omnigrex/internal/github", true},
	} {
		if got := boundaryImportForbidden(tc.owner, tc.dependency); got != tc.forbidden {
			t.Errorf("%s -> %s: forbidden=%t", tc.owner, tc.dependency, got)
		}
	}
}

// Phase-one plan sections 5, 8, WP3 exit, and 11.5 as delivered by slice S7a:
// once the GitHub capability providers live in internal/mcp/github, no build
// context lets the generic gateway core reach GitHub clients, the concrete
// Store, the Workflow domain, application Profile or instruction composition,
// or any of its capability-group children. The reusable clarification group
// no longer reaches GitHub clients through the core, and the memory ledger
// binding no longer reaches Store, Workflow, or GitHub through it. The GitHub
// providers exist and do not reach legacy-Workflow tools; they may still reach
// legacy Store state, which the plan records as phase-two debt. Slice S11
// adds Role Policy to the families the generic core and the memory ledger
// must not reach.
func TestMCPGenericCoreAndReusableGroupsDoNotReachGitHubOrLegacyState(t *testing.T) {
	const module = "github.com/jozala/omnigrex/internal/"
	rules := []struct {
		root     string
		families []string
	}{
		{"mcp", []string{"github", "store", "workflow", "agentprofile", "agentinstructions", "role",
			"mcp/github", "mcp/legacyworkflow", "mcp/clarification", "mcp/memoryledger"}},
		{"mcp/clarification", []string{"github", "mcp/github", "mcp/legacyworkflow"}},
		{"mcp/memoryledger", []string{"github", "store", "workflow", "role", "mcp/github", "mcp/legacyworkflow", "mcp/clarification"}},
		{"mcp/github", []string{"mcp/legacyworkflow"}},
	}
	reported := map[string]bool{}
	for _, target := range []struct{ os, arch string }{{"darwin", "arm64"}, {"linux", "amd64"}, {"linux", "arm64"}} {
		for _, tags := range []string{"", "integration", "microsandbox", "integration,microsandbox"} {
			for _, rule := range rules {
				root, families := rule.root, rule.families
				command := exec.Command("go", "list", "-deps", "-json", "-tags="+tags, module+root)
				command.Env = append(os.Environ(), "GOOS="+target.os, "GOARCH="+target.arch, "CGO_ENABLED=0")
				output, err := command.Output()
				if err != nil {
					// A missing package would make its rule vacuous, so it fails
					// the test; the other rules are still checked and reported.
					var exitErr *exec.ExitError
					if errors.As(err, &exitErr) && !reported[root+" go list"] {
						reported[root+" go list"] = true
						t.Errorf("go list %s (%s/%s, tags %q): %v\n%s", root, target.os, target.arch, tags, err, exitErr.Stderr)
					} else if !errors.As(err, &exitErr) {
						t.Fatal(err)
					}
					continue
				}
				decoder := json.NewDecoder(strings.NewReader(string(output)))
				for {
					var pkg struct{ ImportPath string }
					if err := decoder.Decode(&pkg); err == io.EOF {
						break
					} else if err != nil {
						t.Fatal(err)
					}
					for _, family := range families {
						if packageFamily(pkg.ImportPath, module+family) && !reported[root+" "+pkg.ImportPath] {
							reported[root+" "+pkg.ImportPath] = true
							t.Errorf("%s reaches %s (%s/%s, tags %q)", root, pkg.ImportPath, target.os, target.arch, tags)
						}
					}
				}
			}
		}
	}
}

// Slice S7a deletes the temporary GitHub tool path that S5 left in the generic
// core: the opaque Backend that executed every GitHub-path tool and its
// GitHubToolCapabilities adapter. The GitHub providers register their own
// capabilities through the hook contract instead, so no build variant of the
// generic package keeps either declaration.
func TestGenericMCPCoreNoLongerDeclaresTheTemporaryGitHubToolPath(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "mcp", "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		checked++
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, declaration := range file.Decls {
			switch declaration := declaration.(type) {
			case *ast.FuncDecl:
				if declaration.Recv == nil && declaration.Name.Name == "GitHubToolCapabilities" {
					t.Errorf("%s still declares %s", filepath.ToSlash(path), declaration.Name.Name)
				}
			case *ast.GenDecl:
				for _, spec := range declaration.Specs {
					if typeSpec, ok := spec.(*ast.TypeSpec); ok && typeSpec.Name.Name == "Backend" {
						t.Errorf("%s still declares type %s", filepath.ToSlash(path), typeSpec.Name.Name)
					}
				}
			}
		}
	}
	if checked == 0 {
		t.Fatal("no generic MCP gateway sources found")
	}
}

// The Pi adapter consumes checked neutral launch inputs: the legacy launch
// materializer, not Pi, interprets Workflow Stages and Purposes, decodes the
// application Agent Profile, applies Role Policy, and composes instructions.
// The per-launch input carrier it shares with the execution owner is held to
// the same rule. Runtime Profiles stay available to Pi, which compiles their
// process contract. Fixture composition roots are separate packages.
func TestPiAndLaunchInputGraphsDoNotReachApplicationComposition(t *testing.T) {
	const internal = "github.com/jozala/omnigrex/internal/"
	application := []string{internal + "store", internal + "workflow", internal + "github", internal + "agentprofile", internal + "agentinstructions", internal + "role"}
	forbidden := map[string][]string{
		internal + "runtime/pi":         append(slices.Clone(application), internal+"runtime/session"),
		internal + "runtime/turnlaunch": append(slices.Clone(application), internal+"runtime/session"),
	}
	reported := map[string]bool{}
	for _, target := range []struct{ os, arch string }{{"darwin", "arm64"}, {"linux", "amd64"}, {"linux", "arm64"}} {
		for _, tags := range []string{"", "integration", "microsandbox", "integration,microsandbox"} {
			command := exec.Command("go", "list", "-json", "-tags="+tags, internal+"runtime/pi", internal+"runtime/turnlaunch")
			command.Env = append(os.Environ(), "GOOS="+target.os, "GOARCH="+target.arch, "CGO_ENABLED=0")
			output, err := command.Output()
			if err != nil {
				t.Fatal(err)
			}
			decoder := json.NewDecoder(strings.NewReader(string(output)))
			for {
				var pkg struct {
					ImportPath string
					Deps       []string
				}
				if err := decoder.Decode(&pkg); err == io.EOF {
					break
				} else if err != nil {
					t.Fatal(err)
				}
				families, ok := forbidden[pkg.ImportPath]
				if !ok {
					t.Fatalf("unexpected package %s in go list output", pkg.ImportPath)
				}
				for _, dependency := range pkg.Deps {
					for _, family := range families {
						if packageFamily(dependency, family) && !reported[pkg.ImportPath+" "+dependency] {
							reported[pkg.ImportPath+" "+dependency] = true
							t.Errorf("%s reaches %s (%s/%s, tags %q)", pkg.ImportPath, dependency, target.os, target.arch, tags)
						}
					}
				}
			}
		}
	}
}

// launchInputImportForbidden extends the production source rules for the Pi
// adapter and the per-launch input carrier. Only those packages themselves are
// held to it; the Pi fixture command is a composition root.
func launchInputImportForbidden(owner, dependency string) bool {
	const internal = "github.com/jozala/omnigrex/internal/"
	if owner != "runtime/pi" && owner != "runtime/turnlaunch" {
		return false
	}
	for _, family := range []string{"store", "workflow", "github", "agentprofile", "agentinstructions", "role", "runtime/session"} {
		if packageFamily(dependency, internal+family) {
			return true
		}
	}
	return false
}

func TestProductionSourceKeepsPiOnCheckedLaunchInputs(t *testing.T) {
	for _, owner := range []string{"runtime/pi", "runtime/turnlaunch"} {
		directory := filepath.Join("..", "..", filepath.FromSlash(owner))
		entries, err := os.ReadDir(directory)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
				continue
			}
			path := filepath.Join(directory, entry.Name())
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, imported := range file.Imports {
				dependency, err := strconv.Unquote(imported.Path.Value)
				if err != nil {
					t.Fatal(err)
				}
				if launchInputImportForbidden(owner, dependency) {
					t.Errorf("%s imports application composition %s", path, dependency)
				}
			}
		}
	}
}

func TestLaunchInputRulesRejectApplicationCompositionAndPermitFixtures(t *testing.T) {
	for _, tc := range []struct {
		owner, dependency string
		forbidden         bool
	}{
		{"runtime/pi", "github.com/jozala/omnigrex/internal/workflow", true},
		{"runtime/pi", "github.com/jozala/omnigrex/internal/agentprofile", true},
		{"runtime/pi", "github.com/jozala/omnigrex/internal/agentinstructions", true},
		{"runtime/pi", "github.com/jozala/omnigrex/internal/role", true},
		{"runtime/pi", "github.com/jozala/omnigrex/internal/store", true},
		{"runtime/turnlaunch", "github.com/jozala/omnigrex/internal/workflow", true},
		{"runtime/turnlaunch", "github.com/jozala/omnigrex/internal/role", true},
		{"runtime/turnlaunch", "github.com/jozala/omnigrex/internal/agentinstructions", true},
		{"runtime/turnlaunch", "github.com/jozala/omnigrex/internal/runtime/session", true},
		{"runtime/pi", "github.com/jozala/omnigrex/internal/runtime/profile", false},
		{"runtime/pi", "github.com/jozala/omnigrex/internal/runtime/turnlaunch", false},
		{"runtime/pi", "github.com/jozala/omnigrex/internal/stepbudget", false},
		{"runtime/turnlaunch", "github.com/jozala/omnigrex/internal/stepbudget", false},
		{"runtime/turnlaunch", "github.com/jozala/omnigrex/internal/runtime/agent", false},
		{"runtime/pi/fixture", "github.com/jozala/omnigrex/internal/role", false},
		{"runtime/pi/fixture", "github.com/jozala/omnigrex/internal/agentprofile", false},
		{"agentturn", "github.com/jozala/omnigrex/internal/agentinstructions", false},
		{"doctor", "github.com/jozala/omnigrex/internal/agentprofile", false},
	} {
		if got := launchInputImportForbidden(tc.owner, tc.dependency); got != tc.forbidden {
			t.Errorf("%s -> %s: forbidden=%t", tc.owner, tc.dependency, got)
		}
	}
}
