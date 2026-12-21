package configurabletarget_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
)

// countingSnapshots counts the reads of the Definition snapshots.
type countingSnapshots struct {
	repository.DefinitionSnapshots

	mutex sync.Mutex
	reads int
}

func (snapshots *countingSnapshots) Get(ctx context.Context, hash string) (repository.DefinitionSnapshot, error) {
	snapshots.mutex.Lock()
	snapshots.reads++
	snapshots.mutex.Unlock()
	return snapshots.DefinitionSnapshots.Get(ctx, hash)
}

func (snapshots *countingSnapshots) count() int {
	snapshots.mutex.Lock()
	defer snapshots.mutex.Unlock()
	return snapshots.reads
}

// M7 slice S5 (M7-Q26): only a Stage whose evaluation needs the approved
// head, such as github_merge, looks for it across the Work Item's Attempts
// and their Definition snapshots; a github_checks poll reads its own
// Attempt's snapshot only, once when it reads and once when it records.
func TestAChecksPollReadsNoSnapshotForAnApprovedHead(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	snapshots := &countingSnapshots{DefinitionSnapshots: repositories.Snapshots}
	repositories.Snapshots = snapshots
	composed := &composition{repositories: repositories}
	run, maintainer, issue := composedRun(t, composed, v3Files(v4Workflow))
	scriptProposal(run)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	if ci := activeChecks(t, mustReadComposed(t, composed)); ci.State != repository.ActivationActive {
		t.Fatalf("ci activation = %+v, want it waiting for its checks", ci)
	}

	before := snapshots.count()
	run.AdvanceClock(15 * time.Second)
	run.Step()
	if reads := snapshots.count() - before; reads != 2 {
		t.Errorf("Definition snapshot reads of one checks poll = %d, want 2", reads)
	}
}
