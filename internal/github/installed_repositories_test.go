package github_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
)

// The repositories of an App are those of all its installations, page by page,
// each read with a token of its installation. A suspended installation serves
// none, and one that fails makes no list, since it would lack repositories.
func TestInstalledRepositoriesListsEveryInstallation(t *testing.T) {
	repository := func(id int, name string) string {
		return fmt.Sprintf(`{"id":%d,"name":%q,"full_name":"acme/%s","owner":{"login":"acme"}}`, id, name, name)
	}
	broken := false
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		next := func(path string) {
			writer.Header().Set("Link", fmt.Sprintf(`<%s%s>; rel="next"`, server.URL, path))
		}
		switch asked := request.Header.Get("Authorization") + " " + request.Method + " " + request.URL.RequestURI(); asked {
		case "Bearer app-jwt GET /app/installations?per_page=100":
			next("/app/installations?per_page=100&page=2")
			_, _ = fmt.Fprint(writer, `[{"id":1,"suspended_at":null},{"id":2,"suspended_at":"2026-12-25T09:00:00Z"}]`)
		case "Bearer app-jwt GET /app/installations?per_page=100&page=2":
			_, _ = fmt.Fprint(writer, `[{"id":3,"suspended_at":null}]`)
		case "Bearer app-jwt POST /app/installations/1/access_tokens", "Bearer app-jwt POST /app/installations/3/access_tokens":
			_, _ = fmt.Fprintf(writer, `{"token":"token-%s","expires_at":"2026-12-25T10:00:00Z"}`, request.URL.Path[len("/app/installations/"):][:1])
		case "Bearer token-1 GET /installation/repositories?per_page=100":
			next("/installation/repositories?per_page=100&page=2")
			_, _ = fmt.Fprintf(writer, `{"repositories":[%s]}`, repository(7, "widgets"))
		case "Bearer token-1 GET /installation/repositories?per_page=100&page=2":
			_, _ = fmt.Fprintf(writer, `{"repositories":[%s]}`, repository(8, "gadgets"))
		case "Bearer token-3 GET /installation/repositories?per_page=100":
			if broken {
				http.Error(writer, `{"message":"no"}`, http.StatusBadGateway)
				return
			}
			_, _ = fmt.Fprintf(writer, `{"repositories":[%s]}`, repository(9, "app"))
		default:
			t.Errorf("unexpected request %s", asked)
			http.NotFound(writer, request)
		}
	}))
	t.Cleanup(server.Close)
	client, err := githubapi.NewAPIClient(server.Client(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	want := []githubapi.InstallationRepository{{ID: 7, Owner: "acme", Name: "widgets"}, {ID: 8, Owner: "acme", Name: "gadgets"}, {ID: 9, Owner: "acme", Name: "app"}}
	if got, err := client.InstalledRepositories(t.Context(), "app-jwt"); err != nil || !slices.Equal(got, want) {
		t.Errorf("InstalledRepositories() = %+v, %v, want %+v", got, err, want)
	}
	broken = true
	if got, err := client.InstalledRepositories(t.Context(), "app-jwt"); err == nil || got != nil {
		t.Errorf("InstalledRepositories() with an installation that fails = %+v, %v, want an error alone", got, err)
	}
}
