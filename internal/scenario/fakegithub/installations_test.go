package fakegithub_test

// M9 slice U5 test support: owners change the installations of the Apps, so a
// scenario can show which repositories Omnigrex offers.

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// installed asks the fake GitHub which repositories the App reaches, as GitHub's
// REST API lists them, or returns nil when the App has no installation.
func (fixture *fixture) installed(t *testing.T) []string {
	t.Helper()
	get := func(path, credential string, value any) {
		t.Helper()
		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, fixture.fake.URL()+path, nil)
		fixture.must(err)
		request.Header.Set("Authorization", "Bearer "+credential)
		response, err := http.DefaultClient.Do(request)
		fixture.must(err)
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		fixture.must(err)
		if response.StatusCode != http.StatusOK {
			t.Fatalf("GET %s = %d %s", path, response.StatusCode, body)
		}
		fixture.must(json.Unmarshal(body, value))
	}
	var installations []struct {
		ID          int64   `json:"id"`
		SuspendedAt *string `json:"suspended_at"`
	}
	jwt := fixture.fake.AppJWT(developerApp)
	get("/app/installations", jwt, &installations)
	if len(installations) == 0 || installations[0].SuspendedAt != nil {
		return nil
	}
	minted, err := fixture.client.CreateInstallationToken(t.Context(), jwt, installations[0].ID)
	fixture.must(err)
	names := []string{}
	for _, page := range []string{"1", "2"} {
		var list struct {
			Repositories []struct {
				FullName string `json:"full_name"`
			} `json:"repositories"`
		}
		get("/installation/repositories?per_page=1&page="+page, minted.Token, &list)
		for _, repository := range list.Repositories {
			names = append(names, repository.FullName)
		}
	}
	return names
}

func TestOwnersChangeTheInstallations(t *testing.T) {
	t.Parallel()
	fixture := newFixture(t)
	gadgets, err := fixture.fake.AddRepository("gadgets", repositoryID+1, map[string]string{"README.md": "gadgets\n"})
	fixture.must(err)
	const widgets, other = owner + "/" + repository, owner + "/gadgets"
	jwt := fixture.fake.AppJWT(developerApp)
	want := func(when string, reached bool, names ...string) {
		t.Helper()
		if got := fixture.installed(t); !slices.Equal(got, names) {
			t.Errorf("%s the App reaches %q, want %q", when, got, names)
		}
		if _, err := fixture.client.ResolveRepositoryInstallation(t.Context(), jwt, owner, "gadgets"); (err == nil) != reached {
			t.Errorf("%s the installation of gadgets = %v, want one: %t", when, err, reached)
		}
	}
	want("at first", true, widgets, other)
	gadgets.SetRepositoryInstalled(false)
	want("without gadgets", false, widgets)
	gadgets.SetRepositoryInstalled(true)
	gadgets.RenameRepository("gizmos")
	want("with another name", false, widgets, owner+"/gizmos")
	gadgets.RenameRepository("gadgets")
	want("with gadgets again", true, widgets, other)
	fixture.fake.ChangeInstallation(fakegithub.InstallationSuspended)
	want("while suspended", false)
	fixture.fake.ChangeInstallation(fakegithub.InstallationUnsuspended)
	want("after the suspension", true, widgets, other)
	fixture.fake.ChangeInstallation(fakegithub.InstallationDeleted)
	want("after deleting", false)
	if _, err := fixture.client.GetRepository(t.Context(), fixture.token, owner, repository); err == nil {
		t.Error("a token of the deleted installation still reads the repository")
	}
	fixture.fake.ChangeInstallation(fakegithub.InstallationCreated)
	want("after installing again", true, widgets, other)

	for {
		processed, err := fixture.fake.ProcessNext(t.Context())
		fixture.must(err)
		if !processed {
			break
		}
	}
	var received []string
	for _, delivery := range fixture.inbox.deliveries {
		received = append(received, delivery.EventName+"."+delivery.Action)
	}
	if events := []string{
		"installation.suspend", "installation.unsuspend", "installation.deleted", "installation.created",
		"installation_repositories.removed", "installation_repositories.added",
	}; !slices.Equal(received, events) {
		t.Errorf("deliveries = %q, want %q", received, events)
	}

	gadgets.SetRepositoryInstalled(false)
	fixture.fake.LoseDeliveries()
	if processed, err := fixture.fake.ProcessNext(t.Context()); processed || err != nil {
		t.Errorf("ProcessNext() after losing the deliveries = %t, %v, want none", processed, err)
	}
}
