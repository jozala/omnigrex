package repositorytest

import (
	"errors"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// runIdentity checks what a Work Item is (M8 slice S1): its number from one
// sequence (UI-Q2), the current name of its repository (UI-Q3), and its
// Linked Issue, which belongs to no other Work Item (UI-Q15, Q27).
func runIdentity(t *testing.T, binding Binding) {
	open := binding.Open
	t.Run("WorkItemsAreNumberedInOneSequence", func(t *testing.T) {
		repositories := open(t)
		other := workItemOf("work-item-2", "x", 2)
		other.Repository = repository.CodeRepository{ID: 9124, Owner: "acme", Name: "gadgets"}
		for number, item := range []repository.WorkItem{workItemOf("work-item-1", "x", 1), other, workItemOf("work-item-3", "x", 3)} {
			created, err := repositories.WorkItems.Create(t.Context(), item)
			if err != nil || created.Number != int64(number+1) {
				t.Fatalf("Create(%s) = (number %d, %v), want number %d", item.ID, created.Number, err, number+1)
			}
			if id, err := repositories.WorkItems.Numbered(t.Context(), created.Number); err != nil || id != item.ID {
				t.Errorf("Numbered(%d) = (%q, %v), want %q", created.Number, id, err, item.ID)
			}
		}
		if _, err := repositories.WorkItems.Numbered(t.Context(), 99); !errors.Is(err, repository.ErrNotFound) {
			t.Errorf("Numbered() of an unused number error = %v, want ErrNotFound", err)
		}
	})
	t.Run("ALinkedIssueBelongsToOneWorkItem", func(t *testing.T) {
		repositories := open(t)
		if _, err := repositories.WorkItems.Linked(t.Context(), issueOf(1).ID); !errors.Is(err, repository.ErrNotFound) {
			t.Errorf("Linked() of an Issue without a Work Item error = %v, want ErrNotFound", err)
		}
		stored := createWithIssue(t, repositories, "work-item-1", 1)
		existing, err := repositories.WorkItems.Create(t.Context(), workItemOf("work-item-2", "y", 1))
		if !errors.Is(err, repository.ErrExists) {
			t.Fatalf("Create() of a second Work Item of the Issue error = %v, want ErrExists", err)
		}
		wantWorkItem(t, "Create() of a second Work Item of the Issue", existing, stored)
		if id, err := repositories.WorkItems.Linked(t.Context(), issueOf(1).ID); err != nil || id != "work-item-1" {
			t.Errorf("Linked() = (%q, %v), want work-item-1", id, err)
		}
		if _, err := repositories.WorkItems.Get(t.Context(), "work-item-2"); !errors.Is(err, repository.ErrNotFound) {
			t.Errorf("Get() of the refused Work Item error = %v, want ErrNotFound", err)
		}
	})
	t.Run("AWorkItemNeedsNoLinkedIssue", func(t *testing.T) {
		repositories := open(t)
		for _, id := range []string{"work-item-1", "work-item-2"} {
			item := newWorkItem(id, "x")
			item.Issue = repository.LinkedIssue{}
			created, err := repositories.WorkItems.Create(t.Context(), item)
			if err != nil {
				t.Fatalf("Create(%s) error = %v", id, err)
			}
			got, err := repositories.WorkItems.Get(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			wantWorkItem(t, "Get()", got, created)
		}
	})
	t.Run("ARenamedRepositoryIsNamedAsItsLatestWorkItemNamesIt", func(t *testing.T) {
		repositories := open(t)
		first := createWithIssue(t, repositories, "work-item-1", 1)
		renamed := workItemOf("work-item-2", "x", 2)
		renamed.Repository.Name = "tools"
		if _, err := repositories.WorkItems.Create(t.Context(), renamed); err != nil {
			t.Fatal(err)
		}
		got, err := repositories.WorkItems.Get(t.Context(), "work-item-1")
		if err != nil || got.Repository != renamed.Repository {
			t.Errorf("Get() = (repository %+v, %v), want %+v", got.Repository, err, renamed.Repository)
		}
		// A Save from a read before the rename keeps the new name.
		if got, err = repositories.WorkItems.Save(t.Context(), first); err != nil || got.Repository != renamed.Repository {
			t.Errorf("Save() = (repository %+v, %v), want %+v", got.Repository, err, renamed.Repository)
		}
	})
}
