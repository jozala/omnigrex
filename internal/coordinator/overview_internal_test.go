package coordinator

import (
	"context"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// standingItems lists for each standing one Work Item, so that a test sees
// which one the overview asks for.
type standingItems struct {
	repository.WorkItems
	listed map[repository.Standing]repository.ListedWorkItem
}

func (items standingItems) List(_ context.Context, filter repository.ListFilter) ([]repository.ListedWorkItem, error) {
	item, found := items.listed[filter.Standing]
	if !found {
		return nil, nil
	}
	return []repository.ListedWorkItem{item}, nil
}

// The filter for a state asks for the Work Items that stand so (UI-Q23), and an
// Attempt that completes, whose Stages all ended, still runs.
func TestOverviewTellsTheStateOfEachStanding(t *testing.T) {
	items := standingItems{listed: map[repository.Standing]repository.ListedWorkItem{
		repository.Standing(repository.AttemptActive):       {Number: 1, Completing: true},
		repository.Standing(repository.AttemptHumanHandoff): {Number: 2},
		repository.Standing(repository.AttemptCompleted):    {Number: 3},
		repository.Standing(repository.AttemptCancelled):    {Number: 4},
		repository.StandingClosed:                           {Number: 5},
		repository.StandingDormant:                          {Number: 6},
		repository.StandingNotStarted:                       {Number: 7},
	}}
	coordinator := &Coordinator{config: Config{Repositories: repository.Repositories{WorkItems: items}}}
	for state, reference := range map[WorkItemState]string{
		"running": "W-1", "human_handoff": "W-2", "completed": "W-3", "cancelled": "W-4", "closed": "W-5", "dormant": "W-6", "not_started": "W-7",
	} {
		overview, err := coordinator.Overview(t.Context(), OverviewFilter{State: state})
		if err != nil || len(overview) != 1 || overview[0].Reference != reference || overview[0].State != state {
			t.Errorf("Overview() of the state %s = (%+v, %v), want %s in that state", state, overview, err, reference)
		}
	}
	if overview, err := coordinator.Overview(t.Context(), OverviewFilter{State: StateIdle}); err != nil || len(overview) != 0 {
		t.Errorf("Overview() of the state idle = (%+v, %v), want nothing", overview, err)
	}
}
