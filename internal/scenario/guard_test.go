package scenario_test

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
)

const scenarioPackage = "github.com/jozala/omnigrex/internal/scenario"

func inScenarioTree(path string) bool {
	return path == scenarioPackage || strings.HasPrefix(path, scenarioPackage+"/")
}

// The scenario driver is test support: it exists as a package, and no
// production package outside its own tree imports it, in any build variant.
func TestScenarioDriverIsNeverImportedByProductionCode(t *testing.T) {
	for _, target := range []struct{ os, arch string }{{"darwin", "arm64"}, {"linux", "amd64"}} {
		for _, tags := range []string{"", "integration", "microsandbox", "integration,microsandbox"} {
			command := exec.Command("go", "list", "-json=ImportPath,GoFiles,Imports", "-tags="+tags, "github.com/jozala/omnigrex/...")
			command.Env = append(os.Environ(), "GOOS="+target.os, "GOARCH="+target.arch, "CGO_ENABLED=0")
			output, err := command.Output()
			if err != nil {
				var exitErr *exec.ExitError
				if errors.As(err, &exitErr) {
					t.Fatalf("go list (%s/%s, tags %q): %v\n%s", target.os, target.arch, tags, err, exitErr.Stderr)
				}
				t.Fatal(err)
			}
			decoder := json.NewDecoder(strings.NewReader(string(output)))
			sawDriver := false
			for {
				var pkg struct {
					ImportPath string
					GoFiles    []string
					Imports    []string
				}
				if err := decoder.Decode(&pkg); err == io.EOF {
					break
				} else if err != nil {
					t.Fatal(err)
				}
				if pkg.ImportPath == scenarioPackage && len(pkg.GoFiles) != 0 {
					sawDriver = true
				}
				if inScenarioTree(pkg.ImportPath) {
					continue
				}
				for _, imported := range pkg.Imports {
					if inScenarioTree(imported) {
						t.Errorf("production package %s imports test-support package %s (%s/%s, tags %q)", pkg.ImportPath, imported, target.os, target.arch, tags)
					}
				}
			}
			if !sawDriver {
				t.Fatalf("go list reports no production source in %s (%s/%s, tags %q)", scenarioPackage, target.os, target.arch, tags)
			}
		}
	}
}
