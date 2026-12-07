package scenario_test

// The memory target registers the platform's maintenance workers: an
// execution whose agent hangs and whose Runtime Process is lost stays
// unfinished, and once the clock passes its lease, expired-execution
// recovery and the stale-runtime stop worker end the Turn with a recovery
// result that the coordinator consumes.

import (
	"slices"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

func TestAbandonedTurnIsRecoveredAfterItsLeaseExpires(t *testing.T) {
	run := scenario.New(t, scenario.Config{Target: probeTarget()})
	issue := activate(run, scriptedagent.Comment("Probe agent reporting."), scriptedagent.Hang())

	ended := func() []string {
		var labels []string
		for _, label := range issueProjection(t, run.Effects(), issue).Labels {
			if label == "probe:turn-finished" || label == "probe:turn-failed" || label == "probe:turn-recovered" {
				labels = append(labels, label)
			}
		}
		return labels
	}
	if got := ended(); len(got) != 0 {
		t.Fatalf("Turn ended with %v while its agent hangs inside its lease", got)
	}
	run.Step()
	if got := ended(); len(got) != 0 {
		t.Fatalf("Turn ended with %v before its lease expired", got)
	}

	// A day is longer than any execution lease of the target.
	run.AdvanceClock(24 * time.Hour)
	run.Step()
	if got := ended(); !slices.Equal(got, []string{"probe:turn-recovered"}) {
		t.Fatalf("Turn endings = %v after the lease expired, want platform recovery", got)
	}
	if admissions := run.Effects().Admissions; len(admissions) != 1 {
		t.Fatalf("admissions = %+v, want only the abandoned Turn", admissions)
	}
}
