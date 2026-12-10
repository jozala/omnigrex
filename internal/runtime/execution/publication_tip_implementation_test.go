package execution_test

// F2b (ledger carry-over from V1p r1): the proposed Git tip of a
// publish_changes reservation has one implementation. The execution
// platform records it through the ports it binds to one claimed execution,
// under that claim's own lease; nothing records it by looking an execution
// up by its key, as the coordinator's former publication port
// (store.PublicationTips) did beside the platform's ports. Every source of
// the module is parsed, in every build variant, including test support
// packages; only _test.go files are outside this contract.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const (
	publicationTipMethod = "RecordProposedPublicationTip"
	executionPackagePath = "github.com/jozala/omnigrex/internal/runtime/execution"
)

func TestTheProposedPublicationTipIsNeverRecordedByExecutionKey(t *testing.T) {
	root := filepath.Clean("../../..")
	declarations := 0
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			name := entry.Name()
			if path != root && (strings.HasPrefix(name, ".") || name == "testdata" || name == "vendor" || name == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		isKey := executionKeyType(file, filepath.ToSlash(filepath.Dir(relative)) == "internal/runtime/execution")
		check := func(owner string, function *ast.FuncType) {
			declarations++
			for _, parameter := range function.Params.List {
				if isKey(parameter.Type) {
					t.Errorf("%s: %s.%s records the proposed publication tip by execution key; "+
						"the claimed execution's platform ports are its only implementation", relative, owner, publicationTipMethod)
				}
			}
		}
		ast.Inspect(file, func(node ast.Node) bool {
			switch node := node.(type) {
			case *ast.FuncDecl:
				if node.Name.Name == publicationTipMethod {
					check(receiverName(node), node.Type)
				}
			case *ast.TypeSpec:
				if methods, ok := node.Type.(*ast.InterfaceType); ok {
					for _, method := range methods.Methods.List {
						function, ok := method.Type.(*ast.FuncType)
						if !ok {
							continue
						}
						for _, name := range method.Names {
							if name.Name == publicationTipMethod {
								check(node.Name.Name, function)
							}
						}
					}
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if declarations == 0 {
		t.Fatalf("no source of the module declares %s; this guard would be vacuous", publicationTipMethod)
	}
}

// executionKeyType returns whether an expression of file names the type
// execution.Key; inExecution reports that file belongs to the package that
// declares it.
func executionKeyType(file *ast.File, inExecution bool) func(ast.Expr) bool {
	names := map[string]bool{}
	for _, imported := range file.Imports {
		path, err := strconv.Unquote(imported.Path.Value)
		if err != nil || path != executionPackagePath {
			continue
		}
		if imported.Name != nil {
			names[imported.Name.Name] = true
		} else {
			names["execution"] = true
		}
	}
	return func(expression ast.Expr) bool {
		switch expression := expression.(type) {
		case *ast.StarExpr:
			return executionKeyType(file, inExecution)(expression.X)
		case *ast.Ident:
			return inExecution && expression.Name == "Key"
		case *ast.SelectorExpr:
			qualifier, ok := expression.X.(*ast.Ident)
			return ok && names[qualifier.Name] && expression.Sel.Name == "Key"
		}
		return false
	}
}

// receiverName is the receiver type of a method, or "func" for a function.
func receiverName(function *ast.FuncDecl) string {
	if function.Recv == nil || len(function.Recv.List) == 0 {
		return "func"
	}
	expression := function.Recv.List[0].Type
	if star, ok := expression.(*ast.StarExpr); ok {
		expression = star.X
	}
	if identifier, ok := expression.(*ast.Ident); ok {
		return identifier.Name
	}
	return "receiver"
}
