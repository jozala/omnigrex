package main

// Phase-two V3, the V2 r3 nit on guard J2: app_logins_composition_test.go
// tests withAppLogins, and this test pins that run composes with it. run
// needs a database, a GitHub, and a runtime to reach the coordinator, so the
// test reads the composition root instead.
//
// Phase-two F2e-2 (plan section 3.14, Q29): cmd/omnigrex composes the
// coordinator with the GitHub provider, and coordinator.New no longer picks
// the provider itself. In run, and only there:
//
//   - githubprovider.New is called exactly once, with
//     githubServices.withAppLogins(githubprovider.Config{...}): the provider
//     owns GitHub, the Apps' credentials, and their bot logins;
//   - coordinator.New is called exactly once, with a coordinator.Config{...}
//     literal whose Provider is the provider that githubprovider.New
//     returned, and which sets none of the provider's fields;
//   - the webhook Processor is composed over the provider's intake bound to
//     that coordinator, githubServices.processor(provider.Intake(core)),
//     directly or through a variable assigned from it, so the GitHub
//     provider, not the core, is the webhook.Coordinator.
//
// A composition that sets the App logins on the core, picks the provider
// elsewhere, or hands the core to the Processor fails it.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
)

// runComposition is what the test reads from package main's composition.
type runComposition struct {
	// providers and coordinators are the positions of every
	// githubprovider.New and coordinator.New call.
	providers, coordinators []string
	// provider and core are the variables that run assigns the results of
	// githubprovider.New and coordinator.New to.
	provider, core string
	// coreConfig is the Config literal run passes to coordinator.New.
	coreConfig *ast.CompositeLit
	// intakes are the variables run assigns provider.Intake(core) to, and
	// processors the arguments of its githubServices.processor calls.
	intakes    map[string]bool
	processors []ast.Expr
}

func TestRunComposesTheCoordinatorWithTheGitHubProvider(t *testing.T) {
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fileSet := token.NewFileSet()
	found := runComposition{intakes: map[string]bool{}}
	for _, file := range files {
		name := file.Name()
		if file.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(fileSet, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, declaration := range parsed.Decls {
			function, ok := declaration.(*ast.FuncDecl)
			if !ok || function.Body == nil {
				continue
			}
			inRun := function.Name.Name == "run" && function.Recv == nil
			ast.Inspect(function.Body, func(node ast.Node) bool {
				switch node := node.(type) {
				case *ast.CallExpr:
					found.call(t, fileSet, function, inRun, node)
				case *ast.AssignStmt:
					if inRun {
						found.assignment(node)
					}
				}
				return true
			})
		}
	}
	if len(found.providers) != 1 {
		t.Errorf("package main calls githubprovider.New at %q, want exactly once, in run", found.providers)
	}
	if len(found.coordinators) != 1 {
		t.Errorf("package main calls coordinator.New at %q, want exactly once, in run", found.coordinators)
	}
	if found.provider == "" || found.core == "" || found.coreConfig == nil {
		t.Fatalf("run assigns the provider to %q and the coordinator to %q, want both composed in run", found.provider, found.core)
	}
	if !hasField(found.coreConfig, "Provider", found.provider) {
		t.Errorf("coordinator.New's Config does not set Provider: %s, the provider that githubprovider.New returned", found.provider)
	}
	for _, field := range []string{"GitHub", "Credential", "ReviewerCredential", "Apps", "DeveloperLogin", "ReviewerLogin", "Deliveries"} {
		if hasField(found.coreConfig, field, "") {
			t.Errorf("coordinator.New's Config sets %s, which the GitHub provider owns", field)
		}
	}
	if len(found.processors) != 1 {
		t.Fatalf("run composes the webhook Processor with %d arguments, want githubServices.processor(%s.Intake(%s))", len(found.processors), found.provider, found.core)
	}
	argument := found.processors[0]
	if call, ok := argument.(*ast.CallExpr); ok && isIntake(call, found.provider, found.core) {
		return
	}
	if identifier, ok := argument.(*ast.Ident); ok && found.intakes[identifier.Name] {
		return
	}
	t.Errorf("run composes the webhook Processor with %T, want %s.Intake(%s), the provider's intake bound to the coordinator", argument, found.provider, found.core)
}

// call records a githubprovider.New, coordinator.New, or
// githubServices.processor call of function.
func (found *runComposition) call(t *testing.T, fileSet *token.FileSet, function *ast.FuncDecl, inRun bool, call *ast.CallExpr) {
	t.Helper()
	position := fileSet.Position(call.Pos()).String()
	switch {
	case selects(call.Fun, "githubprovider", "New"):
		found.providers = append(found.providers, position)
		if !inRun {
			t.Errorf("%s: githubprovider.New is called in %s, want only in run", position, function.Name.Name)
		}
		if len(call.Args) != 1 || !composesAppLogins(call.Args[0]) {
			t.Errorf("%s: githubprovider.New is not called with githubServices.withAppLogins(githubprovider.Config{...})", position)
		}
	case selects(call.Fun, "coordinator", "New"):
		found.coordinators = append(found.coordinators, position)
		if !inRun {
			t.Errorf("%s: coordinator.New is called in %s, want only in run", position, function.Name.Name)
		}
		literal, ok := configLiteral(call)
		if !ok {
			t.Errorf("%s: coordinator.New is not called with a coordinator.Config{...} literal", position)
			return
		}
		found.coreConfig = literal
	case selects(call.Fun, "githubServices", "processor") && inRun:
		found.processors = append(found.processors, call.Args...)
	}
}

// assignment records the variables that run assigns the provider, the
// coordinator, and the provider's intake bound to it to. run composes them
// in that order.
func (found *runComposition) assignment(assignment *ast.AssignStmt) {
	if len(assignment.Rhs) != 1 || len(assignment.Lhs) == 0 {
		return
	}
	call, ok := assignment.Rhs[0].(*ast.CallExpr)
	target, named := assignment.Lhs[0].(*ast.Ident)
	if !ok || !named {
		return
	}
	switch {
	case selects(call.Fun, "githubprovider", "New"):
		found.provider = target.Name
	case selects(call.Fun, "coordinator", "New"):
		found.core = target.Name
	case found.provider != "" && found.core != "" && isIntake(call, found.provider, found.core):
		found.intakes[target.Name] = true
	}
}

// composesAppLogins reports whether argument is
// githubServices.withAppLogins(githubprovider.Config{...}).
func composesAppLogins(argument ast.Expr) bool {
	call, ok := argument.(*ast.CallExpr)
	if !ok || !selects(call.Fun, "githubServices", "withAppLogins") || len(call.Args) != 1 {
		return false
	}
	literal, ok := call.Args[0].(*ast.CompositeLit)
	return ok && selects(literal.Type, "githubprovider", "Config")
}

// configLiteral returns the coordinator.Config{...} literal of a
// coordinator.New call.
func configLiteral(call *ast.CallExpr) (*ast.CompositeLit, bool) {
	if len(call.Args) != 1 {
		return nil, false
	}
	literal, ok := call.Args[0].(*ast.CompositeLit)
	return literal, ok && selects(literal.Type, "coordinator", "Config")
}

// hasField reports whether the literal sets field, to the identifier value
// unless value is empty.
func hasField(literal *ast.CompositeLit, field, value string) bool {
	for _, element := range literal.Elts {
		pair, ok := element.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key, ok := pair.Key.(*ast.Ident)
		if !ok || key.Name != field {
			continue
		}
		if value == "" {
			return true
		}
		identifier, ok := pair.Value.(*ast.Ident)
		return ok && identifier.Name == value
	}
	return false
}

// isIntake reports whether call is provider.Intake(core).
func isIntake(call *ast.CallExpr, provider, core string) bool {
	if !selects(call.Fun, provider, "Intake") || len(call.Args) != 1 {
		return false
	}
	identifier, ok := call.Args[0].(*ast.Ident)
	return ok && identifier.Name == core
}

// selects reports whether expression is the selector receiver.name.
func selects(expression ast.Expr, receiver, name string) bool {
	selector, ok := expression.(*ast.SelectorExpr)
	if !ok || selector.Sel.Name != name {
		return false
	}
	identifier, ok := selector.X.(*ast.Ident)
	return ok && identifier.Name == receiver
}
