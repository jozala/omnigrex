package scenario_test

// The memory target registers the platform's maintenance workers: an
// execution whose worker loses it (WorkerLost) stays unfinished, and once
// the clock passes its lease, expired-execution recovery and the
// stale-runtime stop worker end the Turn with a recovery result that the
// coordinator consumes.

import (
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// turnEndings returns the probe's Turn-ending labels of Issue number: every
// probe:turn-* label.
func turnEndings(t *testing.T, run *scenario.Run, number int) []string {
	t.Helper()
	var labels []string
	for _, label := range issueProjection(t, run.Effects(), number).Labels {
		if strings.HasPrefix(label, "probe:turn-") {
			labels = append(labels, label)
		}
	}
	return labels
}

func TestAbandonedTurnIsRecoveredAfterItsLeaseExpires(t *testing.T) {
	run := scenario.New(t, scenario.Config{Target: probeTarget()})
	issue := activate(run, scriptedagent.Comment("Probe agent reporting."), scriptedagent.WorkerLost())

	if got := turnEndings(t, run, issue); len(got) != 0 {
		t.Fatalf("Turn ended with %v while its lost execution is inside its lease", got)
	}
	run.Step()
	if got := turnEndings(t, run, issue); len(got) != 0 {
		t.Fatalf("Turn ended with %v before its lease expired", got)
	}

	// A day is longer than any execution lease of the target.
	run.AdvanceClock(24 * time.Hour)
	run.Step()
	if got := turnEndings(t, run, issue); len(got) != 1 || got[0] != "probe:turn-recovered" {
		t.Fatalf("Turn endings = %v after the lease expired, want platform recovery", got)
	}
	if admissions := run.Effects().Admissions; len(admissions) != 1 {
		t.Fatalf("admissions = %+v, want only the abandoned Turn", admissions)
	}
}
