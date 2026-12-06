package execution_test

// Phase-one plan sections 5, WP5 exit, slice S10, 11.2, and 11.5: the
// non-legacy test coordinator that drives the real platform and generic
// gateway, and the neutral memory bindings it runs on, reach no legacy
// package. The memory fixture "must not construct a legacy Definition, raw
// application Profile, or dummy GitHub identity", so neither the memory
// bindings in internal/turnexecution/memory nor any test of the
// internal/turnexecution tree (where the test coordinator lives) may depend,
// directly or transitively, on the legacy Workflow domain, the concrete
// Store, GitHub clients, application Profile or instruction composition,
// Role Policy, the legacy MCP capability groups, the legacy agentturn
// adapter, or a concrete execution backend.
//
// The S9 rule TestTurnExecutionPlatformExistsAndDoesNotReachLegacyApplicationOrBackends
// already holds every production package of the tree to this; this rule
// adds that the memory bindings exist and extends it to the test variants.

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const turnExecutionMemoryPackage = turnExecutionPackage + "/memory"

func TestNonLegacyCoordinatorAndMemoryBindingsReachNoLegacyPackage(t *testing.T) {
	const internal = "github.com/jozala/omnigrex/internal/"
	reported := map[string]bool{}
	for _, target := range []struct{ os, arch string }{{"darwin", "arm64"}, {"linux", "amd64"}} {
		for _, tags := range []string{"", "integration"} {
			// The explicit memory path makes a missing binding package fail
			// go list; -test adds every test variant of the tree.
			command := exec.Command("go", "list", "-json", "-test", "-tags="+tags, turnExecutionMemoryPackage, turnExecutionPackage, turnExecutionPackage+"/...")
			command.Env = append(os.Environ(), "GOOS="+target.os, "GOARCH="+target.arch, "CGO_ENABLED=0")
			output, err := command.Output()
			if err != nil {
				var exitErr *exec.ExitError
				if errors.As(err, &exitErr) {
					t.Fatalf("go list -test %s (%s/%s, tags %q): %v\n%s", turnExecutionMemoryPackage, target.os, target.arch, tags, err, exitErr.Stderr)
				}
				t.Fatal(err)
			}
			decoder := json.NewDecoder(strings.NewReader(string(output)))
			sawMemory, coordinatorImports := false, []string(nil)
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
				base, _, _ := strings.Cut(pkg.ImportPath, " ")
				base = strings.TrimSuffix(strings.TrimSuffix(base, ".test"), "_test")
				if !packageFamily(base, turnExecutionPackage) {
					continue
				}
				sawMemory = sawMemory || base == turnExecutionMemoryPackage
				if strings.HasPrefix(pkg.ImportPath, turnExecutionPackage+"_test ") {
					coordinatorImports = pkg.Imports
				}
				for _, dependency := range pkg.Deps {
					forbidden := backendPackage(dependency)
					for _, family := range turnExecutionForbiddenFamilies {
						forbidden = forbidden || packageFamily(dependency, internal+family)
					}
					if forbidden && !reported[base+" "+dependency] {
						reported[base+" "+dependency] = true
						t.Errorf("%s reaches %s (%s/%s, tags %q)", pkg.ImportPath, dependency, target.os, target.arch, tags)
					}
				}
			}
			if !sawMemory {
				t.Fatalf("go list did not report %s (%s/%s, tags %q)", turnExecutionMemoryPackage, target.os, target.arch, tags)
			}
			// The non-legacy coordinator drives the real platform and the
			// real generic gateway over the memory bindings.
			for _, required := range []string{turnExecutionPackage, turnExecutionMemoryPackage, internal + "mcp"} {
				if !slices.Contains(coordinatorImports, required) && !reported["coordinator "+required] {
					reported["coordinator "+required] = true
					t.Errorf("the non-legacy coordinator tests of internal/turnexecution do not import %s (%s/%s, tags %q)", required, target.os, target.arch, tags)
				}
			}
		}
	}
}
