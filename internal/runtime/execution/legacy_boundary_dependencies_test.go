package execution_test

// Phase-two plan sections 6.1, 6.4 (F1a and F1b), 6.6, and 11, and phase-one
// plan section 13: before F1b deletes the legacy coordinator, every package
// that survives F1b depends only on neutral ports and never on the legacy
// coordinator. The legacy coordinator keeps running through adapters that
// implement those ports, wired by the composition root.
//
// This file is the contract F1b relies on. It classifies every package of the
// module, in every build variant, as either legacy side or survivor:
//
//   - legacyBoundaryPackages and legacyBoundaryFamilies name the legacy side:
//     the legacy coordinator packages F1b deletes, the mixed packages whose
//     legacy files F1b deletes, the legacy adapter home, the legacy-bound test
//     harnesses, and the composition root. Each entry records why.
//   - Every other package of the module is a survivor. No survivor reaches a
//     legacy-side package, directly or transitively. A new package is a
//     survivor unless this file names it, so F1b can delete or rewrite the
//     legacy side without touching any survivor.
//
// The concrete PostgreSQL Store is on the legacy side for F1a: it still holds
// legacy coordinator policy and imports internal/workflow, so a survivor that
// imported it would reach the legacy coordinator. Survivors reach PostgreSQL
// through ports they declare; internal/store and the legacy adapters implement
// them, and cmd/omnigrex wires them, as turnexecution already does.
//
// Only production sources are classified; test files are outside this
// contract. Mutation recovery must survive F1b, so its worker lives in a
// survivor package and reconciles through the capability-neutral gateway
// hook (internal/mcp/reconciliation_test.go), not in internal/mcp/legacyworkflow.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
)

const legacyBoundaryModule = "github.com/jozala/omnigrex/"

// legacyBoundaryPackages are the exact legacy-side packages, relative to the
// module path, with the reason each one is on the legacy side.
var legacyBoundaryPackages = map[string]string{
	// Legacy coordinator packages that F1b deletes whole.
	"internal/workflow":           "legacy code-defined Workflow Definition, reducer, and event model",
	"internal/workflowaction":     "legacy Workflow action executor",
	"internal/mcp/legacyworkflow": "legacy registrar, planning and terminal tools, and the legacy bindings of the GitHub and clarification ports",
	// Mixed packages whose legacy files F1b deletes.
	"internal/agentturn": "legacy Turn source, result consumer, outcome reconciler, envelope, review admission, and legacy profile inputs",
	"internal/store":     "PostgreSQL port bindings that still hold legacy coordinator policy and import internal/workflow",
	// Test support bound to the legacy composition; F1b deletes or rewrites it.
	"internal/mcp/mcptest":           "gateway test harness bound to the legacy registrar and Store",
	"internal/scenario/legacytarget": "the legacy scenario target, which lives only until F1",
	// The composition root wires the legacy adapters to survivor ports.
	"cmd/omnigrex": "composition root",
}

// legacyBoundaryFamilies are legacy-side package trees, relative to the module
// path. internal/legacycoordinator is the optional home for legacy
// implementations of the new neutral ports that have no natural place in the
// packages above, such as the webhook coordinator, GitHub visible-effect and
// label workers, or Assignment collection. F1b deletes it whole.
var legacyBoundaryFamilies = map[string]string{
	"internal/legacycoordinator": "legacy adapters implementing survivor ports",
}

// legacyBoundarySurvivors are the surviving components F1a decouples, and the
// neutral packages they compose. They must exist in every build variant, so
// that the rule is never vacuous for them.
var legacyBoundarySurvivors = []string{
	// GitHub and clarification MCP groups, the generic gateway with its
	// reconciliation hook, and the reusable collaboration domain (Q13, Q26).
	"internal/mcp", "internal/mcp/github", "internal/mcp/clarification", "internal/mcp/memoryledger", "internal/collaboration",
	// GitHub client and webhook intake behind a coordinator port.
	"internal/github", "internal/github/webhook",
	// Doctor and preflight, bound to Agent Profiles and Role Policies.
	"internal/doctor", "internal/runtime/composition", "internal/agentinstructions", "internal/agentprofile", "internal/role",
	// The platform-level Pi diagnostic fixture.
	"internal/runtime/pi/fixture",
	// Retained-state collection and the neutral execution platform.
	"internal/retention", "internal/turnexecution", "internal/turnexecution/memory", "internal/workspace",
	// The scenario driver and its configurable-coordinator target.
	"internal/scenario", "internal/scenario/fakegithub", "internal/scenario/scriptedagent", "internal/scenario/memorytarget", "internal/scenario/baseline",
	// Schema and PostgreSQL test support that F1b keeps.
	"internal/store/migrations", "internal/store/postgrestest",
}

// legacyBoundarySide reports whether path, relative to the module path, is on
// the legacy side of the F1a contract.
func legacyBoundarySide(path string) bool {
	if _, ok := legacyBoundaryPackages[path]; ok {
		return true
	}
	for family := range legacyBoundaryFamilies {
		if packageFamily(path, family) {
			return true
		}
	}
	return false
}

type legacyBoundaryVariant struct {
	os, arch, cgo, tags string
}

func (variant legacyBoundaryVariant) String() string {
	return fmt.Sprintf("%s/%s, CGO_ENABLED=%s, tags %q", variant.os, variant.arch, variant.cgo, variant.tags)
}

// legacyBoundaryVariants covers every production build constraint of the
// module: linux and !linux files, integration files, and microsandbox && cgo
// files, on each supported target.
func legacyBoundaryVariants() []legacyBoundaryVariant {
	var variants []legacyBoundaryVariant
	for _, target := range []struct{ os, arch string }{{"darwin", "arm64"}, {"linux", "amd64"}, {"linux", "arm64"}} {
		for _, cgo := range []string{"0", "1"} {
			for _, tags := range []string{"", "integration", "microsandbox", "integration,microsandbox"} {
				variants = append(variants, legacyBoundaryVariant{os: target.os, arch: target.arch, cgo: cgo, tags: tags})
			}
		}
	}
	return variants
}

type legacyBoundaryPackage struct {
	ImportPath string
	GoFiles    []string
	Deps       []string
}

func listLegacyBoundaryPackages(t *testing.T, variant legacyBoundaryVariant) []legacyBoundaryPackage {
	t.Helper()
	command := exec.Command("go", "list", "-json", "-tags="+variant.tags, legacyBoundaryModule+"...")
	command.Env = append(os.Environ(), "GOOS="+variant.os, "GOARCH="+variant.arch, "CGO_ENABLED="+variant.cgo)
	output, err := command.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			t.Fatalf("go list (%s): %v\n%s", variant, err, exitErr.Stderr)
		}
		t.Fatal(err)
	}
	var packages []legacyBoundaryPackage
	decoder := json.NewDecoder(strings.NewReader(string(output)))
	for {
		var pkg legacyBoundaryPackage
		if err := decoder.Decode(&pkg); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		packages = append(packages, pkg)
	}
	return packages
}

func TestSurvivingPackagesDoNotReachTheLegacyCoordinator(t *testing.T) {
	reported := map[string]bool{}
	for _, variant := range legacyBoundaryVariants() {
		packages := listLegacyBoundaryPackages(t, variant)
		present := map[string]bool{}
		for _, pkg := range packages {
			path, ok := strings.CutPrefix(pkg.ImportPath, legacyBoundaryModule)
			if !ok {
				t.Fatalf("go list reports %s outside the module (%s)", pkg.ImportPath, variant)
			}
			if len(pkg.GoFiles) != 0 {
				present[path] = true
			}
			if legacyBoundarySide(path) {
				continue
			}
			for _, dependency := range pkg.Deps {
				dependencyPath, ok := strings.CutPrefix(dependency, legacyBoundaryModule)
				if !ok || !legacyBoundarySide(dependencyPath) || reported[path+" "+dependencyPath] {
					continue
				}
				reported[path+" "+dependencyPath] = true
				t.Errorf("survivor %s reaches legacy-side %s (%s)", path, dependencyPath, variant)
			}
		}
		for _, survivor := range legacyBoundarySurvivors {
			if !present[survivor] && !reported["missing "+survivor] {
				reported["missing "+survivor] = true
				t.Errorf("surviving package %s has no production source (%s)", survivor, variant)
			}
		}
	}
}

// The classification above is the contract, so its edge cases are pinned:
// mixed legacy packages are exact, not families, so their surviving
// subpackages stay survivors, and package-family matching respects path
// boundaries.
func TestLegacyBoundaryClassification(t *testing.T) {
	for _, tc := range []struct {
		path   string
		legacy bool
	}{
		{"internal/workflow", true},
		{"internal/workflowaction", true},
		{"internal/mcp/legacyworkflow", true},
		{"internal/agentturn", true},
		{"internal/store", true},
		{"internal/mcp/mcptest", true},
		{"internal/scenario/legacytarget", true},
		{"cmd/omnigrex", true},
		{"internal/legacycoordinator", true},
		{"internal/legacycoordinator/webhook", true},
		{"internal/store/migrations", false},
		{"internal/store/postgrestest", false},
		{"internal/workflowdefinition", false},
		{"internal/legacycoordinatorx", false},
		{"internal/mcp", false},
		{"internal/mcp/github", false},
		{"internal/mcp/clarification", false},
		{"internal/github", false},
		{"internal/github/webhook", false},
		{"internal/doctor", false},
		{"internal/runtime/composition", false},
		{"internal/runtime/pi/fixture", false},
		{"internal/retention", false},
		{"internal/agentinstructions", false},
		{"internal/scenario", false},
		{"internal/scenario/memorytarget", false},
		{"cmd/omnigrex-environment", false},
	} {
		if got := legacyBoundarySide(tc.path); got != tc.legacy {
			t.Errorf("legacyBoundarySide(%q) = %t, want %t", tc.path, got, tc.legacy)
		}
	}
	for _, survivor := range legacyBoundarySurvivors {
		if legacyBoundarySide(survivor) {
			t.Errorf("surviving package %s is classified as legacy side", survivor)
		}
	}
}
