package telemetry

// Phase-two slice V13, fix round 1 (integrity nit 3): the Human Handoff
// causes the counter knows are exactly the causes the coordinator's
// repository declares, so a cause added to one and not the other fails
// here rather than being dropped from the counter silently.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// repositoryHandoffCauses are the values of every HandoffCause constant
// that the non-test Go files of internal/coordinator/repository declare.
func repositoryHandoffCauses(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "coordinator", "repository", "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	var causes []string
	fileSet := token.NewFileSet()
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fileSet, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, declaration := range file.Decls {
			general, ok := declaration.(*ast.GenDecl)
			if !ok || general.Tok != token.CONST {
				continue
			}
			for _, spec := range general.Specs {
				value := spec.(*ast.ValueSpec)
				if kind, ok := value.Type.(*ast.Ident); !ok || kind.Name != "HandoffCause" {
					continue
				}
				for _, literal := range value.Values {
					basic, ok := literal.(*ast.BasicLit)
					if !ok || basic.Kind != token.STRING {
						t.Fatalf("%s: a HandoffCause constant is not a string literal", fileSet.Position(literal.Pos()))
					}
					cause, err := strconv.Unquote(basic.Value)
					if err != nil {
						t.Fatal(err)
					}
					causes = append(causes, cause)
				}
			}
		}
	}
	if len(causes) == 0 {
		t.Fatal("no HandoffCause constant found in internal/coordinator/repository")
	}
	slices.Sort(causes)
	return causes
}

func TestTheCountedHandoffCausesAreTheRepositorysCauses(t *testing.T) {
	declared := repositoryHandoffCauses(t)
	counted := slices.Clone(handoffCauses[:])
	slices.Sort(counted)
	if !slices.Equal(counted, declared) {
		t.Errorf("the Human Handoff counter counts the causes %q, want exactly the repository's %q", counted, declared)
	}
	var listed []string
	for _, cause := range v13HandoffCauses {
		listed = append(listed, string(cause))
	}
	slices.Sort(listed)
	if !slices.Equal(listed, declared) {
		t.Errorf("the causes these tests record are %q, want exactly the repository's %q", listed, declared)
	}
}
