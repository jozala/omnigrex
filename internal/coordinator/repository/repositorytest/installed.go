package repositorytest

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// runInstalled checks the list of the installed repositories (UI-Q4).
func runInstalled(t *testing.T, binding Binding) {
	widgets := repository.CodeRepository{ID: 7, Owner: "acme", Name: "widgets"}
	gadgets := repository.CodeRepository{ID: 8, Owner: "acme", Name: "Gadgets"}
	other := repository.CodeRepository{ID: 9, Owner: "Zebra", Name: "app"}
	replace := func(t *testing.T, repositories repository.Repositories, listed ...repository.CodeRepository) {
		t.Helper()
		if _, err := repositories.Installed.Replace(t.Context(), listed); err != nil {
			t.Fatalf("Replace(%+v) error = %v", listed, err)
		}
	}
	want := func(t *testing.T, repositories repository.Repositories, want ...repository.CodeRepository) {
		t.Helper()
		if got, err := repositories.Installed.List(t.Context()); err != nil || !slices.Equal(got, want) {
			t.Errorf("List() = %+v, %v, want %+v", got, err, want)
		}
	}
	t.Run("TheInstalledRepositoriesAreThoseOfTheLastList", func(t *testing.T) {
		repositories := binding.Open(t)
		want(t, repositories)
		replace(t, repositories, widgets, gadgets, other)
		want(t, repositories, other, gadgets, widgets)
		replace(t, repositories, widgets)
		want(t, repositories, widgets)
		replace(t, repositories)
		want(t, repositories)
		replace(t, repositories, gadgets)
		want(t, repositories, gadgets)
	})
	t.Run("AWorkItemStaysAndFollowsTheNameOfItsRepository", func(t *testing.T) {
		repositories := binding.Open(t)
		item := repository.WorkItem{
			ID: "9b2f3f53-3f0c-4d53-9d0c-5b1f7f0a5d10", Repository: widgets,
			Texts: []repository.TextRevision{{Title: "Add a greeting", Author: repository.OmnigrexPerson, At: time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)}},
		}
		if _, err := repositories.WorkItems.Create(t.Context(), item); err != nil {
			t.Fatal(err)
		}
		// A Work Item makes no repository an installed one.
		want(t, repositories)
		renamed := repository.CodeRepository{ID: widgets.ID, Owner: "acme", Name: "gizmos"}
		replace(t, repositories, renamed)
		replace(t, repositories)
		if stored, err := repositories.WorkItems.Get(t.Context(), item.ID); err != nil || stored.Repository != renamed {
			t.Errorf("the Work Item is in %+v, %v, want it kept in %+v", stored.Repository, err, renamed)
		}
	})
	t.Run("TheWorkItemsOfWhatChangedAreReturned", func(t *testing.T) {
		repositories := binding.Open(t)
		const inWidgets, inGadgets = "9b2f3f53-3f0c-4d53-9d0c-5b1f7f0a5d10", "9b2f3f53-3f0c-4d53-9d0c-5b1f7f0a5d11"
		for id, in := range map[string]repository.CodeRepository{inWidgets: widgets, inGadgets: gadgets} {
			if _, err := repositories.WorkItems.Create(t.Context(), repository.WorkItem{
				ID: id, Repository: in,
				Texts: []repository.TextRevision{{Title: "Add a greeting", Author: repository.OmnigrexPerson, At: time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)}},
			}); err != nil {
				t.Fatal(err)
			}
		}
		renamed := repository.CodeRepository{ID: gadgets.ID, Owner: "acme", Name: "gizmos"}
		for _, step := range []struct {
			when     string
			listed   []repository.CodeRepository
			affected []string
		}{
			{"the first list", []repository.CodeRepository{widgets, gadgets}, []string{inWidgets, inGadgets}},
			{"the same list in another order", []repository.CodeRepository{gadgets, widgets}, nil},
			{"a repository without a Work Item", []repository.CodeRepository{gadgets, widgets, other}, nil},
			{"another name", []repository.CodeRepository{widgets, renamed, other}, []string{inGadgets}},
			{"a repository that is gone", []repository.CodeRepository{renamed, other}, []string{inWidgets}},
			{"the same without it", []repository.CodeRepository{renamed, other}, nil},
			{"a repository that is back", []repository.CodeRepository{renamed, widgets}, []string{inWidgets}},
		} {
			if affected, err := repositories.Installed.Replace(t.Context(), step.listed); err != nil || !slices.Equal(affected, step.affected) {
				t.Errorf("Replace() with %s = %q, %v, want %q", step.when, affected, err, step.affected)
			}
		}
	})
	t.Run("AnInstalledRepositoryHasAnIdentityOfItsOwn", func(t *testing.T) {
		repositories := binding.Open(t)
		replace(t, repositories, widgets)
		for _, listed := range [][]repository.CodeRepository{{{Owner: "acme", Name: "app"}}, {{ID: 1, Name: "app"}}, {{ID: 1, Owner: "acme"}}, {widgets, widgets}} {
			if _, err := repositories.Installed.Replace(t.Context(), listed); !errors.Is(err, repository.ErrInvalid) {
				t.Errorf("Replace(%+v) error = %v, want ErrInvalid", listed, err)
			}
		}
		want(t, repositories, widgets)
	})
}
