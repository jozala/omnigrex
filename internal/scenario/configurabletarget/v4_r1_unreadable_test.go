package configurabletarget_test

// Phase-two slice V4, review fix round 1, N3: the reads of the checks of a
// github_checks activation that can never succeed, besides the undecodable
// Change Proposal reference TestAPermanentReadErrorHandsTheGateOffAtOnce
// pins, hand the gate off at once with cause CHECKS_UNREADABLE. A Work
// Item's Subject and an activation's Stage never change, so the tests
// distort what the coordinator reads of the Work Item instead, as a stored
// Work Item that no longer decodes would read.

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
)

// distortion changes what the coordinator reads of a Work Item, and undoes
// the change on a Work Item it saves.
type distortion struct {
	distort, undo func(item *repository.WorkItem)
}

// distortedWorkItems are Work Items read through an active distortion.
type distortedWorkItems struct {
	repository.WorkItems

	mutex  sync.Mutex
	active *distortion
}

func (items *distortedWorkItems) current() *distortion {
	items.mutex.Lock()
	defer items.mutex.Unlock()
	return items.active
}

func (items *distortedWorkItems) set(active *distortion) {
	items.mutex.Lock()
	defer items.mutex.Unlock()
	items.active = active
}

func (items *distortedWorkItems) Get(ctx context.Context, id string) (repository.WorkItem, error) {
	item, err := items.WorkItems.Get(ctx, id)
	if active := items.current(); err == nil && active != nil {
		active.distort(&item)
	}
	return item, err
}

func (items *distortedWorkItems) Save(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	active := items.current()
	if active != nil {
		item = item.Clone()
		active.undo(&item)
	}
	saved, err := items.WorkItems.Save(ctx, item)
	if err == nil && active != nil {
		active.distort(&saved)
	}
	return saved, err
}

// wantUnreadable starts the CI gate, distorts the Work Item the coordinator
// reads from then on, and requires that the next poll hands ci off with
// cause CHECKS_UNREADABLE instead of waiting for the deadline.
func wantUnreadable(t *testing.T, distorted distortion) {
	t.Helper()
	repositories := repositorymemory.New()
	recorded := &recordedWorkItems{WorkItems: repositories.WorkItems, t: t}
	items := &distortedWorkItems{WorkItems: recorded}
	repositories.WorkItems = items
	files := v3Files(v4Workflow)
	files[".omnigrex/team/developer.md"], files[".omnigrex/team/reviewer.md"] = developerProfile, reviewerProfile
	run := scenario.New(t, scenario.Config{Target: configurabletarget.MemoryObserved(repositories, &configurabletarget.Intake{}), Files: files})
	maintainer := run.User(baseline.Maintainer, fakegithub.Write)
	issue := run.OpenIssue(maintainer, "Add a greeting", "Add a file with a friendly greeting for new contributors.")
	scriptProposal(run)
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	if ci := activeChecks(t, mustRead(t, recorded.read)); ci.State != repository.ActivationActive {
		t.Fatalf("ci activation = %+v, want it active", ci)
	}

	items.set(&distorted)
	run.AdvanceClock(baseline.CIPollInterval)
	run.Step()
	items.set(nil)

	attempt := wantHandoff(t, mustRead(t, recorded.read), repository.HandoffChecksUnreadable)
	if ci := activationsOf(attempt, "ci"); len(ci) != 1 || attempt.Handoff.Activation != ci[0].ID || ci[0].Outcome != "" {
		t.Errorf("Handoff %+v, ci activations %+v: want the one ci activation handed off without an outcome", attempt.Handoff, ci)
	}
}

// A Work Item Subject that is not a GitHub Issue names no repository whose
// checks the coordinator could read.
func TestAnUndecodableSubjectHandsTheGateOffAtOnce(t *testing.T) {
	t.Parallel()
	var original json.RawMessage
	wantUnreadable(t, distortion{
		distort: func(item *repository.WorkItem) {
			original, item.Subject = item.Subject, json.RawMessage(`{"integration":"gitlab","project":7}`)
		},
		undo: func(item *repository.WorkItem) { item.Subject = original },
	})
}

// An activation whose Stage the Attempt's Definition snapshot lacks has no
// check selection to evaluate.
func TestAStageMissingFromTheSnapshotHandsTheGateOffAtOnce(t *testing.T) {
	t.Parallel()
	rename := func(from, to string) func(item *repository.WorkItem) {
		return func(item *repository.WorkItem) {
			for index := range item.Attempts {
				for position := range item.Attempts[index].Activations {
					if activation := &item.Attempts[index].Activations[position]; activation.Stage == from {
						activation.Stage = to
					}
				}
			}
		}
	}
	wantUnreadable(t, distortion{distort: rename("ci", "ci_removed"), undo: rename("ci_removed", "ci")})
}
