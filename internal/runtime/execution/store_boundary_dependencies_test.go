package execution_test

// Phase-two plan sections 6.1, 6.4 (F1b), and 11: F1a made every surviving
// package depend only on neutral ports, with the concrete PostgreSQL Store on
// the other side of the boundary. F1b deleted the legacy coordinator and the
// F1a boundary test with it, but the Store stays: it now holds only the
// PostgreSQL bindings of the surviving ports. This guard keeps the direction
// F1a established. No production package of the module reaches
// internal/store, directly or transitively, in any build variant, except the
// packages named in storeBoundaryBindings below, each with its reason.
// Survivors declare the ports they need; internal/store implements them, and
// the composition root wires them.
//
// Only production sources are classified; test files are outside this
// contract.
//
// This guard passes when it is written: its purpose is to catch a regression,
// not to drive a change.

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
)

const storeBoundaryModule = "github.com/jozala/omnigrex/"

// storeBoundaryBindings are the package trees, relative to the module path,
// that may reach internal/store, with the reason each one may.
var storeBoundaryBindings = map[string]string{
	"internal/store": "the PostgreSQL bindings themselves, their migrations, PostgreSQL test support, and the test-only coordinator of the Pi gates",
	"cmd/omnigrex":   "the composition root wires the PostgreSQL bindings to the surviving ports",
	"internal/scenario/postgrestarget": "scenario test support: the configurable coordinator composed on the PostgreSQL bindings as cmd/omnigrex composes it, " +
		"so V1's scenarios run on PostgreSQL",
}

// storeBoundarySurvivors are the surviving components that must reach
// PostgreSQL only through ports. They must exist in every build variant, so
// that the rule is never vacuous for them. A package not named here is still
// a survivor unless storeBoundaryBindings names its tree.
var storeBoundarySurvivors = []string{
	// GitHub webhook intake behind its coordinator and inbox ports.
	"internal/github", "internal/github/webhook",
	// The reusable collaboration domain and the MCP gateway with its
	// capability groups, memory ledger, and tool set composition.
	"internal/collaboration",
	"internal/mcp", "internal/mcp/github", "internal/mcp/clarification", "internal/mcp/memoryledger", "internal/mcp/toolset",
	// Retained-state collection, doctor, and workspaces.
	"internal/retention", "internal/doctor", "internal/workspace",
	// The neutral execution platform and its memory binding; its PostgreSQL
	// bindings live in internal/store.
	"internal/turnexecution", "internal/turnexecution/memory",
	// The configurable coordinator.
	"internal/coordinator",
}

const storeBoundaryStore = storeBoundaryModule + "internal/store"

func storeBoundaryBinding(path string) bool {
	for tree := range storeBoundaryBindings {
		if packageFamily(path, tree) {
			return true
		}
	}
	return false
}

func TestSurvivorsDoNotReachTheConcreteStore(t *testing.T) {
	reported := map[string]bool{}
	for _, target := range []struct{ os, arch string }{{"darwin", "arm64"}, {"linux", "amd64"}, {"linux", "arm64"}} {
		for _, cgo := range []string{"0", "1"} {
			for _, tags := range []string{"", "integration", "microsandbox", "integration,microsandbox"} {
				variant := target.os + "/" + target.arch + ", CGO_ENABLED=" + cgo + ", tags " + `"` + tags + `"`
				command := exec.Command("go", "list", "-json", "-tags="+tags, storeBoundaryModule+"...")
				command.Env = append(os.Environ(), "GOOS="+target.os, "GOARCH="+target.arch, "CGO_ENABLED="+cgo)
				output, err := command.Output()
				if err != nil {
					var exitErr *exec.ExitError
					if errors.As(err, &exitErr) {
						t.Fatalf("go list (%s): %v\n%s", variant, err, exitErr.Stderr)
					}
					t.Fatal(err)
				}
				listed := map[string]bool{}
				decoder := json.NewDecoder(strings.NewReader(string(output)))
				for {
					var pkg struct {
						ImportPath string
						GoFiles    []string
						Deps       []string
					}
					if err := decoder.Decode(&pkg); err == io.EOF {
						break
					} else if err != nil {
						t.Fatal(err)
					}
					relative, ok := strings.CutPrefix(pkg.ImportPath, storeBoundaryModule)
					if !ok {
						t.Fatalf("unexpected package %s in go list output", pkg.ImportPath)
					}
					if len(pkg.GoFiles) != 0 {
						listed[relative] = true
					}
					if storeBoundaryBinding(relative) {
						continue
					}
					for _, dependency := range pkg.Deps {
						if packageFamily(dependency, storeBoundaryStore) && !reported[relative+" "+dependency] {
							reported[relative+" "+dependency] = true
							t.Errorf("%s reaches %s (%s); survivors reach PostgreSQL only through the ports they declare", relative, dependency, variant)
						}
					}
				}
				for _, survivor := range storeBoundarySurvivors {
					if !listed[survivor] && !reported["missing "+survivor] {
						reported["missing "+survivor] = true
						t.Errorf("survivor %s has no production source (%s); the store boundary would be vacuous for it", survivor, variant)
					}
				}
			}
		}
	}
}

func TestStoreBoundaryClassifiesBindingsAndSurvivors(t *testing.T) {
	for _, tc := range []struct {
		path    string
		binding bool
	}{
		{"internal/store", true},
		{"internal/store/migrations", true},
		{"internal/store/testcoordinator", true},
		{"cmd/omnigrex", true},
		{"internal/scenario/postgrestarget", true},
		{"internal/scenario/configurabletarget", false},
		{"internal/scenario/memorytarget", false},
		{"cmd/omnigrex-environment", false},
		{"internal/storeish", false},
		{"internal/github/webhook", false},
		{"internal/collaboration", false},
		{"internal/retention", false},
		{"internal/doctor", false},
		{"internal/workspace", false},
		{"internal/mcp/github", false},
		{"internal/coordinator/completestage", false},
		{"internal/turnexecution", false},
	} {
		if got := storeBoundaryBinding(tc.path); got != tc.binding {
			t.Errorf("storeBoundaryBinding(%s) = %t, want %t", tc.path, got, tc.binding)
		}
	}
	for _, survivor := range storeBoundarySurvivors {
		if storeBoundaryBinding(survivor) {
			t.Errorf("survivor %s is classified as a PostgreSQL binding", survivor)
		}
	}
}
