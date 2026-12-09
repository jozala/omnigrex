package coordinator_test

// Phase-two slice V6 integrity review round 4, N-5: the D7 backoff of a
// Work Item whose wait closes, so that it is no longer answered, is
// forgotten. When the Work Item is answered again, it is resumed at once,
// not after the stale backoff.

import (
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// Kills: removing retain(answered) from ProcessEffects.
func TestABackedOffWorkItemWhoseWaitClosesForgetsItsBackoff(t *testing.T) {
	h := newHarness(t)
	failing, _ := h.waitingWorkItem()
	answered := []string{failing.ID}
	b := newBackoff(t, h, &answered, map[string]bool{failing.ID: true}, repository.WorkItem{})

	if tried := b.run(); tried != 1 {
		t.Fatalf("first run tried %d failing resumptions, want 1", tried)
	}
	if tried := b.run(); tried != 0 {
		t.Fatalf("second run at the same instant tried the backed-off Work Item %d times, want it backed off", tried)
	}

	// Its wait closes: the Work Item is no longer answered.
	answered = nil
	b.run()

	// It waits again and is answered, at the same instant.
	answered = []string{failing.ID}
	if tried := b.run(); tried != 1 {
		t.Errorf("resumptions tried once the Work Item was answered again = %d, want 1: the backoff of its closed wait must be forgotten", tried)
	}
}
