package main

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"testing"
	"time"

	githubapi "github.com/jozala/omnigrex/internal/github"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
)

// run mirrors the Work Items beside the effects (UI-Q41), tells the GitHub
// provider the address of the UI, which the mirrored entries link to (UI-Q43),
// and tells both the provider and the core when the collaboration on GitHub is
// off (UI-Q13).
// run needs a database, a GitHub, and a runtime, so the test reads it instead,
// as TestTheCoordinatorIsComposedWithTheTelemetryPort does.
func TestRunMirrorsAndKnowsTheAddressOfTheUI(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	workers, addresses, off := 0, 0, 0
	ast.Inspect(file, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.CallExpr:
			if function, ok := node.Fun.(*ast.Ident); ok && function.Name == "consumeResults" && len(node.Args) != 0 && isSelector(node.Args[0], "configurable", "Mirror") {
				workers++
			}
		case *ast.KeyValueExpr:
			if key, ok := node.Key.(*ast.Ident); ok && key.Name == "UIAddress" && isSelector(node.Value, "settings", "UIURL") {
				addresses++
			}
			if key, ok := node.Key.(*ast.Ident); ok && key.Name == "CollaborationOff" && isSelector(node.Value, "settings", "GitHubCollaborationOff") {
				off++
			}
		}
		return true
	})
	if workers != 1 || addresses != 1 {
		t.Errorf("run starts %d workers of configurable.Mirror and sets UIAddress: settings.UIURL %d times, want one of each", workers, addresses)
	}
	if off != 2 {
		t.Errorf("run sets CollaborationOff: settings.GitHubCollaborationOff %d times, want it for the GitHub provider and for the coordinator", off)
	}
}

// installedApp is an App with one installation, which records the repositories
// that its tokens reach.
type installedApp struct {
	githubapi.RepositoryInstallationAPI
	repositories []int64
}

func (*installedApp) AppJWT(context.Context) (string, error) { return "app-jwt", nil }

func (*installedApp) ResolveRepositoryInstallation(context.Context, string, string, string) (int64, error) {
	return 41, nil
}

func (app *installedApp) CreateInstallationToken(_ context.Context, _ string, _ int64, repositories ...int64) (githubapi.InstallationToken, error) {
	app.repositories = repositories
	return githubapi.InstallationToken{Token: "installation-token", ExpiresAt: time.Now().Add(time.Hour)}, nil
}

// The tokens of the agents' GitHub tools reach the Work Item's repository
// alone, for either App (decision 0106).
func TestTheCredentialsOfTheToolsReachOneRepository(t *testing.T) {
	repository := mcpgithub.RepositoryScope{ID: 7, Owner: "acme", Name: "widgets"}
	for name, credential := range map[string]func(roleRepositoryCredentials) (string, error){
		"Developer": func(credentials roleRepositoryCredentials) (string, error) {
			return credentials.DeveloperCredential(t.Context(), repository)
		},
		"Reviewer": func(credentials roleRepositoryCredentials) (string, error) {
			return credentials.ReviewerCredential(t.Context(), repository)
		},
	} {
		app := &installedApp{}
		provider, err := githubapi.NewRepositoryInstallationCredentialProvider(app, app, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := credential(roleRepositoryCredentials{developer: provider, reviewer: provider}); err != nil || !slices.Equal(app.repositories, []int64{7}) {
			t.Errorf("the token of the %s App reaches %v, %v, want the repository 7 alone", name, app.repositories, err)
		}
	}
}
