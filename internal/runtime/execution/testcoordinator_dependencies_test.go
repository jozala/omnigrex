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
	"errors"
	"os"
	"path/filepath"
	"slices"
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
	for _, variant := range buildVariants("0") {
		for path, pkg := range listModule(t, variant) {
			if packageFamily(path, testCoordinatorTree) {
				report("exists "+path, "%s still exists (%s); F2 deletes the test coordinator", path, variant)
				continue
			}
			for _, imported := range slices.Concat(pkg.Imports, pkg.TestImports, pkg.XTestImports) {
				if packageFamily(imported, testCoordinatorTree) {
					report(path+" "+imported, "%s imports %s (%s); the Pi gates run on the production composition of the configurable coordinator",
						path, imported, variant)
				}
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
