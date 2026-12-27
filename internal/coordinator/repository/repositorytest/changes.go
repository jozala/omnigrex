package repositorytest

import (
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// RunChanges runs the conformance tests of Changes (M9 slice U6): a binding tells a
// write to a Work Item when whoever reads then has it.
func RunChanges(t *testing.T, open Open) {
	t.Run("AWriteIsToldOnceItCanBeRead", func(t *testing.T) {
		repositories := open(t)
		item := createUnlinked(t, repositories, "written")
		var told []int
		repositories.Changes.Listen(func(workItem string, _ *repository.WorkItem) {
			read, err := repositories.WorkItems.Get(t.Context(), workItem)
			if err != nil {
				t.Fatal(err)
			}
			entries, err := repositories.Conversation.List(t.Context(), workItem)
			if err != nil {
				t.Fatal(err)
			}
			if read.Closed {
				told = append(told, -len(entries))
			} else {
				told = append(told, len(entries))
			}
		})
		if _, err := repositories.Conversation.Record(t.Context(), item.ID, omnigrexEntry("told")); err != nil {
			t.Fatal(err)
		}
		item, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		stale := item
		item.Closed = true
		if _, err := repositories.WorkItems.Save(t.Context(), item); err != nil {
			t.Fatal(err)
		}
		if _, err := repositories.WorkItems.Save(t.Context(), stale); err == nil {
			t.Fatal("a stale Save succeeded")
		}
		if want := []int{2, -2}; !slices.Equal(told, want) {
			t.Errorf("a listener reads %v entries, negative once the Work Item is closed, want %v", told, want)
		}
	})
}
