package fakegithub_test

// Phase-two V2 review fix round 2 (R1): GitHub names a repository label
// case-insensitively. A label that differs from an existing repository label
// only in case is that label: adding it to an Issue adds the repository's
// label, spelt as the repository spells it, and creating it fails as
// already existing. The fake models that, so the scenarios can prove that
// the coordinator matches labels as GitHub does. Removing a label matches
// the Issue's label exactly in the fake, which is stricter than GitHub: a
// client removes a label by the name GitHub reports for it.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

func labelNames(labels []githubapi.Label) []string {
	names := make([]string, 0, len(labels))
	for _, label := range labels {
		names = append(names, label.Name)
	}
	return names
}

func TestALabelThatDiffersOnlyInCaseIsTheRepositorysLabel(t *testing.T) {
	fixture := newFixture(t)
	ctx := context.Background()
	alice := fixture.fake.AddUser("alice", fakegithub.Write)
	issue, err := fixture.fake.CreateIssue(alice, "Labels", "Body")
	fixture.must(err)

	fixture.must(fixture.fake.CreateLabel(alice, "reviewing"))
	if err := fixture.fake.CreateLabel(alice, "Reviewing"); err == nil {
		t.Error("CreateLabel() created Reviewing beside the repository label reviewing")
	}
	_, err = fixture.client.CreateRepositoryLabel(ctx, fixture.token, owner, repository, githubapi.Label{Name: "REVIEWING", Color: "ededed"})
	var apiErr *githubapi.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("CreateRepositoryLabel(REVIEWING) error = %v, want HTTP 422: the label already exists", err)
	}

	added, err := fixture.client.AddIssueLabels(ctx, fixture.token, owner, repository, issue, []string{"Reviewing"})
	if err != nil {
		t.Fatalf("AddIssueLabels(Reviewing) error = %v", err)
	}
	if got := labelNames(added); !slices.Equal(got, []string{"reviewing"}) {
		t.Errorf("AddIssueLabels(Reviewing) = %q, want the repository's label reviewing", got)
	}
	fixture.must(fixture.fake.AddLabel(alice, issue, "REVIEWING"))
	listed, err := fixture.client.ListIssueLabels(ctx, fixture.token, owner, repository, issue)
	if err != nil {
		t.Fatal(err)
	}
	if got := labelNames(listed); !slices.Equal(got, []string{"reviewing"}) {
		t.Errorf("Issue labels = %q, want the repository's label reviewing once", got)
	}
	repositoryLabels, err := fixture.client.ListRepositoryLabels(ctx, fixture.token, owner, repository)
	if err != nil {
		t.Fatal(err)
	}
	if got := labelNames(repositoryLabels); !slices.Equal(got, []string{"reviewing"}) {
		t.Errorf("repository labels = %q, want reviewing alone", got)
	}

	var labeled []string
	for _, delivery := range fixture.fake.Deliveries() {
		if delivery.Event != "issues" || delivery.Action != "labeled" {
			continue
		}
		var payload struct {
			Label struct {
				Name string `json:"name"`
			} `json:"label"`
		}
		if err := json.Unmarshal(delivery.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		labeled = append(labeled, payload.Label.Name)
	}
	if !slices.Equal(labeled, []string{"reviewing"}) {
		t.Errorf("labeled deliveries = %q, want one for the repository's label reviewing", labeled)
	}

	if err := fixture.client.RemoveIssueLabel(ctx, fixture.token, owner, repository, issue, "reviewing"); err != nil {
		t.Fatalf("RemoveIssueLabel(reviewing) error = %v", err)
	}
	if got := fixture.fake.Projection().Issues[0].Labels; len(got) != 0 {
		t.Errorf("Issue labels after the removal = %q, want none", got)
	}
}
