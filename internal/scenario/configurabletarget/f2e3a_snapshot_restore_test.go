package configurabletarget_test

// Phase-two slice F2e-3a, r1 correctness nit 3: a transient failure to
// restore the Attempt's Definition snapshot during a checks poll is an
// unavailable read, as at b06c474. The poll logs the read warning, records
// the waiting evaluation with its next poll one poll interval (15 s) later
// and no claim held, rather than leaving the claim to its one-minute lease,
// and at the deadline the Stage decides timed_out, or hands off with cause
// CHECKS_TIMED_OUT, naming "the Definition snapshot of the Attempt". Every
// expectation below was measured at b06c474 with this test, adapted there
// only at the harness seam.

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// failingSnapshots fails the next armed reads of the Definition snapshots,
// as a snapshot store that is briefly unavailable.
type failingSnapshots struct {
	repository.DefinitionSnapshots

	mutex    sync.Mutex
	failures int
	failed   int
}

func (snapshots *failingSnapshots) arm(failures int) {
	snapshots.mutex.Lock()
	defer snapshots.mutex.Unlock()
	snapshots.failures = failures
}

func (snapshots *failingSnapshots) failedReads() int {
	snapshots.mutex.Lock()
	defer snapshots.mutex.Unlock()
	return snapshots.failed
}

func (snapshots *failingSnapshots) Get(ctx context.Context, hash string) (repository.DefinitionSnapshot, error) {
	snapshots.mutex.Lock()
	fail := snapshots.failures > 0
	if fail {
		snapshots.failures--
		snapshots.failed++
	}
	snapshots.mutex.Unlock()
	if fail {
		return repository.DefinitionSnapshot{}, errors.New("injected: the snapshot store is unavailable")
	}
	return snapshots.DefinitionSnapshots.Get(ctx, hash)
}

// lockedBuffer is the coordinator's log.
type lockedBuffer struct {
	mutex  sync.Mutex
	buffer bytes.Buffer
}

func (log *lockedBuffer) Write(p []byte) (int, error) {
	log.mutex.Lock()
	defer log.mutex.Unlock()
	return log.buffer.Write(p)
}

func (log *lockedBuffer) String() string {
	log.mutex.Lock()
	defer log.mutex.Unlock()
	return log.buffer.String()
}

// snapshotRun starts a composed Run of definition whose snapshot reads
// fail when armed and whose coordinator logs to the returned log, and
// binds its Issue: development publishes, and ci waits for its checks.
func snapshotRun(t *testing.T, definition string) (*scenario.Run, *composition, *failingSnapshots, *lockedBuffer) {
	t.Helper()
	repositories := repositorymemory.New()
	snapshots := &failingSnapshots{DefinitionSnapshots: repositories.Snapshots}
	repositories.Snapshots = snapshots
	log := &lockedBuffer{}
	composed := &composition{repositories: repositories, configure: func(config *configurabletarget.Composition) {
		config.Core.Logger = slog.New(slog.NewTextHandler(log, nil))
	}}
	run, maintainer, issue := composedRun(t, composed, v3Files(definition))
	scriptProposal(run)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	if ci := activeChecks(t, mustReadComposed(t, composed)); ci.State != repository.ActivationActive {
		t.Fatalf("ci activation = %+v, want it waiting for its checks", ci)
	}
	return run, composed, snapshots, log
}

func mustReadComposed(t *testing.T, composed *composition) repository.WorkItem {
	t.Helper()
	item, err := composed.items.read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return item
}

const (
	readWarning     = "a read of the checks of a Work Item failed; the next poll reads them again"
	snapshotNamedIn = "the read of the Definition snapshot of the Attempt was unavailable"
)

func TestATransientSnapshotFailureWaitsOnePollInterval(t *testing.T) {
	t.Parallel()
	run, composed, snapshots, log := snapshotRun(t, v4Workflow)
	run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeApproved, "CI passed and the greeting is right."))
	snapshots.arm(1)
	run.AdvanceClock(baseline.CIPollInterval)
	run.Step()
	polled := run.Now()
	if snapshots.failedReads() != 1 {
		t.Fatalf("failed snapshot reads = %d, want the armed one", snapshots.failedReads())
	}
	if !bytes.Contains([]byte(log.String()), []byte(readWarning)) {
		t.Errorf("coordinator log = %q, want the warning %q", log.String(), readWarning)
	}
	ci := activeChecks(t, mustReadComposed(t, composed))
	if ci.State != repository.ActivationActive || ci.Checks == nil || !ci.Checks.ClaimedUntil.IsZero() || !ci.Checks.NextPoll.Equal(polled.Add(15*time.Second)) {
		t.Fatalf("ci activation after the failed poll = %+v, want it waiting, unclaimed, with its next poll at %s, 15 s later", ci, polled.Add(15*time.Second))
	}

	run.SetCheckRun(proposalHead(t, run), baseline.CheckName, "completed", "success")
	run.AdvanceClock(15 * time.Second)
	run.Step()
	settle(run)
	ci = activationsOf(mustReadComposed(t, composed).Attempts[0], "ci")[0]
	if ci.Outcome != "passed" {
		t.Errorf("ci activation 15 s after the failed poll = %+v, want it passed by the next poll", ci)
	}
}

func TestASnapshotFailureAtTheDeadlineNamesTheSnapshot(t *testing.T) {
	t.Parallel()
	t.Run("without a timed_out outcome", func(t *testing.T) {
		run, composed, snapshots, _ := snapshotRun(t, v4Workflow)
		snapshots.arm(1)
		run.AdvanceClock(baseline.CIDeadline + baseline.CIPollInterval)
		run.Step()
		attempt := wantHandoff(t, mustReadComposed(t, composed), repository.HandoffChecksTimedOut)
		if want := "The selected checks could not be read within 1h0m0s: " + snapshotNamedIn + "."; attempt.Handoff.Detail != want {
			t.Errorf("the timeout detail = %q, want %q", attempt.Handoff.Detail, want)
		}
	})
	t.Run("with a timed_out outcome", func(t *testing.T) {
		withTimedOut := v4Replace(t, v4Workflow,
			"      failed:\n        actions:\n          - omnigrex_event: ci.failed\n",
			"      failed:\n        actions:\n          - omnigrex_event: ci.failed\n      timed_out:\n        actions:\n          - github_comment: CI did not finish in time.\n")
		run, composed, snapshots, _ := snapshotRun(t, withTimedOut)
		head := proposalHead(t, run)
		snapshots.arm(1)
		run.AdvanceClock(baseline.CIDeadline + baseline.CIPollInterval)
		run.Step()
		ci := activationsOf(mustReadComposed(t, composed).Attempts[0], "ci")
		want := "The selected checks could not be read within 1h0m0s on " + head + ": " + snapshotNamedIn + "."
		if len(ci) != 1 || ci[0].Outcome != "timed_out" || ci[0].OutcomeSummary != want {
			t.Errorf("ci activations = %+v, want timed_out with the summary %q", ci, want)
		}
	})
}
