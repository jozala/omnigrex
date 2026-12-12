package repositorytest

import (
	"slices"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// runDueEffectsAfterAnIgnoredFailure checks the V7 rule of the effect queue
// (Q14): a FAILED effect whose action ignores its failure blocks nothing,
// so the effect after it is due in an ACTIVE Attempt, while a FAILED effect
// that does not ignore its failure still blocks the queue. DueEffects is
// how the effects worker finds work after a restart: a coordinator that
// stopped right after it recorded the ignored failure, before it ran the
// next effect inline, must still find the next effect (V7 integrity G4).
func runDueEffectsAfterAnIgnoredFailure(t *testing.T, binding Binding) {
	t.Run("DueEffectsLooksPastAnIgnoredFailure", func(t *testing.T) {
		repositories := binding.Open(t)
		now := effectsEpoch
		failed := func(ignored bool) repository.Effect {
			failure := effect("", "github_label_add", "work:published", repository.EffectFailed)
			failure.Tries, failure.FinishedAt, failure.LastError, failure.IgnoreFailure = 8, now.Add(-time.Hour), "the label could not be added", ignored
			return failure
		}
		next := effect("", "github_comment", "The Change Proposal is published.", repository.EffectPending)
		for issue, queue := range []struct {
			id      string
			effects []repository.Effect
		}{
			{"work-item-after-an-ignored-failure", []repository.Effect{failed(true), next}},
			{"work-item-after-a-failure", []repository.Effect{failed(false), next}},
		} {
			item := activeAttempt(repositories, t, createWithSubject(t, repositories, queue.id, issue+1))
			for index, queued := range queue.effects {
				queued.ID = queue.id + "-effect-" + string(rune('1'+index))
				item.Effects = append(item.Effects, queued)
			}
			saved(t, repositories, item)
		}
		got, err := repositories.WorkItems.DueEffects(t.Context(), now, 10)
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"work-item-after-an-ignored-failure"}; !slices.Equal(got, want) {
			t.Errorf("DueEffects() = %q, want %q: an ignored failure blocks nothing, any other failure blocks the queue", got, want)
		}
	})
}
