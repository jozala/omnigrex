package repositorytest

import (
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// runDueEffectsInRecordingOrder checks the M7 slice S2 tie-break of the
// effect queue (M7-Q20): Work Items whose next effects are due at the same
// time come in the order in which the binding first recorded those effects,
// not in ID order, so the Work Items that one Dispatcher Turn started are
// admitted in the order it started them; a Work Item due at that time only
// for its projection follows them, and an effect appended to a Work Item
// later never moves it ahead of an effect recorded before.
func runDueEffectsInRecordingOrder(t *testing.T, binding Binding) {
	t.Run("DueEffectsTakesEffectsDueAtOnceInRecordingOrder", func(t *testing.T) {
		repositories := binding.Open(t)
		projected := withAttempt(repositories, t, createWithSubject(t, repositories, "work-item-a-projection", 1), repository.AttemptActive)
		projected.Projection = repository.Projection{Requested: 1}
		saved(t, repositories, projected)
		// Recorded in the reverse of ID order: c, then b, then a.
		var items []repository.WorkItem
		for index, id := range []string{"work-item-c", "work-item-b", "work-item-a"} {
			item := activeAttempt(repositories, t, createWithSubject(t, repositories, id, index+2))
			item.Effects = append(item.Effects, effect(id+"-submit", "submit_turn", "", repository.EffectPending))
			items = append(items, saved(t, repositories, item))
		}
		// A second effect of c recorded last leaves c's next effect first.
		first := items[0]
		first.Effects = append(first.Effects, effect("work-item-c-label", "github_label_add", "work:started", repository.EffectPending))
		saved(t, repositories, first)

		got, err := repositories.WorkItems.DueEffects(t.Context(), effectsEpoch, 10)
		if want := []string{"work-item-c", "work-item-b", "work-item-a", "work-item-a-projection"}; err != nil || !slices.Equal(got, want) {
			t.Errorf("DueEffects() = (%q, %v), want %q: effects due at once in the order they were recorded, then a due projection", got, err, want)
		}
	})
}
