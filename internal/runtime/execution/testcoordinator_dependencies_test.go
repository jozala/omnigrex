package execution_test

// Phase-two plan 6.6 and F2b: the test-only coordinator
// (internal/store/testcoordinator) remained only as fixture plumbing of the
// Pi gates (the MCP gateway composition, execution expiry, and the owner
// restart of the restart modes) until F2 deletes it. Once it is gone, the
// Pi gates run on the production composition of the configurable
// coordinator. No package of the module, production or test, in any build
// variant, imports the test coordinator's tree, the tree holds no package,
// and the integration-only store reads that served it are gone with it.

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const testCoordinatorTree = storeBoundaryModule + "internal/store/testcoordinator"

func TestNothingImportsTheTestCoordinator(t *testing.T) {
	reported := map[string]bool{}
	report := func(key, format string, arguments ...any) {
		if !reported[key] {
			reported[key] = true
			t.Errorf(format, arguments...)
		}
	}
	for _, target := range []struct{ os, arch string }{{"darwin", "arm64"}, {"linux", "amd64"}} {
		for _, tags := range []string{"", "integration", "microsandbox", "integration,microsandbox"} {
			variant := target.os + "/" + target.arch + ", tags " + `"` + tags + `"`
			command := exec.Command("go", "list", "-e", "-json", "-tags="+tags, storeBoundaryModule+"...")
			command.Env = append(os.Environ(), "GOOS="+target.os, "GOARCH="+target.arch, "CGO_ENABLED=0")
			output, err := command.Output()
			if err != nil {
				var exitErr *exec.ExitError
				if errors.As(err, &exitErr) {
					t.Fatalf("go list (%s): %v\n%s", variant, err, exitErr.Stderr)
				}
				t.Fatal(err)
			}
			listed := 0
			decoder := json.NewDecoder(strings.NewReader(string(output)))
			for {
				var pkg struct {
					ImportPath                         string
					Imports, TestImports, XTestImports []string
				}
				if err := decoder.Decode(&pkg); err == io.EOF {
					break
				} else if err != nil {
					t.Fatal(err)
				}
				listed++
				if packageFamily(pkg.ImportPath, testCoordinatorTree) {
					report("exists "+pkg.ImportPath, "%s still exists (%s); F2 deletes the test coordinator", pkg.ImportPath, variant)
					continue
				}
				for _, imports := range [][]string{pkg.Imports, pkg.TestImports, pkg.XTestImports} {
					for _, imported := range imports {
						if packageFamily(imported, testCoordinatorTree) {
							report(pkg.ImportPath+" "+imported, "%s imports %s (%s); the Pi gates run on the production composition of the configurable coordinator",
								pkg.ImportPath, imported, variant)
						}
					}
				}
			}
			if listed == 0 {
				t.Fatalf("go list (%s) listed no package of the module; this guard would be vacuous", variant)
			}
		}
	}
	// The integration-only store reads and rewrite that existed only for the
	// test coordinator go with it.
	integrationReads := filepath.Join("..", "..", "store", "testcoordinator_integration.go")
	if _, err := os.Stat(integrationReads); err == nil {
		t.Errorf("internal/store/testcoordinator_integration.go still exists; it served only the test coordinator")
	} else if !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}
