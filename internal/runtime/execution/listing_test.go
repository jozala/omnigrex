package execution_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
)

const listedModule = "github.com/jozala/omnigrex/"

// buildVariant is one build context that the dependency tests classify.
type buildVariant struct{ os, arch, cgo, tags string }

func (variant buildVariant) String() string {
	return fmt.Sprintf("%s/%s, CGO_ENABLED=%s, tags %q", variant.os, variant.arch, variant.cgo, variant.tags)
}

// buildVariants are the contexts of the supported platforms with every
// combination of the tags that select production files.
func buildVariants(cgo ...string) []buildVariant {
	var variants []buildVariant
	for _, target := range []struct{ os, arch string }{{"darwin", "arm64"}, {"linux", "amd64"}, {"linux", "arm64"}} {
		for _, enabled := range cgo {
			for _, tags := range []string{"", "integration", "microsandbox", "integration,microsandbox"} {
				variants = append(variants, buildVariant{target.os, target.arch, enabled, tags})
			}
		}
	}
	return variants
}

// listedPackage is what the dependency tests read from go list.
type listedPackage struct {
	ImportPath                         string
	GoFiles                            []string
	Imports, TestImports, XTestImports []string
	Deps                               []string
}

// moduleListing is every package of the module in one build variant, by import path.
type moduleListing map[string]listedPackage

// graph returns the packages that go list -deps reports for roots: the roots
// and everything they reach. A missing root fails the test, because a rule
// about it would be vacuous.
func (listing moduleListing) graph(t *testing.T, variant buildVariant, roots ...string) []string {
	t.Helper()
	var paths []string
	for _, root := range roots {
		pkg, ok := listing[root]
		if !ok {
			t.Fatalf("go list reports no package %s (%s)", root, variant)
		}
		paths = append(append(paths, root), pkg.Deps...)
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}

var moduleListings sync.Map // buildVariant -> func() (moduleListing, error)

// listModule lists the module once per build variant for all tests of the
// package, because each go list run loads the whole module again.
func listModule(t *testing.T, variant buildVariant) moduleListing {
	t.Helper()
	list, _ := moduleListings.LoadOrStore(variant, sync.OnceValues(func() (moduleListing, error) {
		packages, err := goList(variant, listedModule+"...")
		listing := moduleListing{}
		for _, pkg := range packages {
			listing[pkg.ImportPath] = pkg
		}
		return listing, err
	}))
	listing, err := list.(func() (moduleListing, error))()
	if err != nil {
		t.Fatal(err)
	}
	if len(listing) == 0 {
		t.Fatalf("go list (%s) listed no package of the module; every rule would be vacuous", variant)
	}
	return listing
}

func goList(variant buildVariant, arguments ...string) ([]listedPackage, error) {
	// Naming the fields spares go list the ones that are slow to compute.
	command := exec.Command("go", append([]string{"list", "-json=ImportPath,GoFiles,Imports,TestImports,XTestImports,Deps", "-tags=" + variant.tags}, arguments...)...)
	command.Env = append(os.Environ(), "GOOS="+variant.os, "GOARCH="+variant.arch, "CGO_ENABLED="+variant.cgo)
	output, err := command.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			err = fmt.Errorf("%w\n%s", err, exitErr.Stderr)
		}
		return nil, fmt.Errorf("go list %s (%s): %w", strings.Join(arguments, " "), variant, err)
	}
	var packages []listedPackage
	decoder := json.NewDecoder(strings.NewReader(string(output)))
	for {
		var pkg listedPackage
		if err := decoder.Decode(&pkg); err == io.EOF {
			return packages, nil
		} else if err != nil {
			return nil, err
		}
		packages = append(packages, pkg)
	}
}
