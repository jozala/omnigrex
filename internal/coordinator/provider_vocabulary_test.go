package coordinator_test

// Phase-two slice F2e-3a (approved F2e-3 split, decision 5): the provider
// renders what the core reports on the Work Item's subject, such as why a
// binding did not bind or why a trigger started no new Attempt, from neutral
// core requests, and the published text stays byte-identical
// (refusal_texts_test.go). So no string the core's own files write names
// GitHub's presentation: no Pull Request, no label, no Issue to reopen, no
// omnigrex: label, and no provider kind name.
//
// F2e-3b (orchestrator decision 2 of the F2e split): the Turn preparation
// is checked too, and the provider renders the Issue and repository text of
// a Turn's prompt as input content, so no core string names an Issue by its
// number or tells the agent to read the Issue; the prompt stays
// byte-identical (prompt_texts_test.go of the scenario target).
//
// The check covers the root package and the integration contracts; the
// Definition package keeps its schema text, and the repository its
// presentation labels, until V12 replaces them with indicators.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// providerVocabulary are the words of GitHub's presentation that a string
// of the core may not contain.
var providerVocabulary = []string{
	"Pull Request",
	"label `",
	"the label",
	"omnigrex:",
	"github_",
	"this Issue",
	"closed Issue",
	"Reopen the Issue",
	"new Issue",
	"Reopen the Pull Request",
	// F2e-3b: the prompt's Issue and repository text.
	"Issue #",
	"read the Issue",
}

func TestTheCoreWritesNoProviderPresentation(t *testing.T) {
	checked := 0
	for _, directory := range []string{".", "integration"} {
		entries, err := os.ReadDir(directory)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			name := entry.Name()
			path := filepath.ToSlash(filepath.Join(directory, name))
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			files := token.NewFileSet()
			file, err := parser.ParseFile(files, path, nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			checked++
			ast.Inspect(file, func(node ast.Node) bool {
				if _, imports := node.(*ast.ImportSpec); imports {
					return false
				}
				literal, ok := node.(*ast.BasicLit)
				if !ok || literal.Kind != token.STRING {
					return true
				}
				text, err := strconv.Unquote(literal.Value)
				if err != nil {
					t.Fatal(err)
				}
				for _, word := range providerVocabulary {
					if strings.Contains(text, word) {
						t.Errorf("%s writes %q, which names GitHub's presentation (%q); the provider renders it", files.Position(literal.Pos()), text, word)
					}
				}
				return true
			})
		}
	}
	if checked == 0 {
		t.Fatal("no production source of the core was checked")
	}
}
