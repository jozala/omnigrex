package coordinator

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/turnexecution"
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

// noModelCalls has the calls of a deployment whose agents reported none.
type noModelCalls struct{ repository.ModelCalls }

func (noModelCalls) Sum(context.Context, []int64) ([]repository.ModelUsage, error) { return nil, nil }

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
	coordinator := &Coordinator{config: Config{Repositories: repository.Repositories{WorkItems: items, ModelCalls: noModelCalls{}}}}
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

// unnamedProposals is a provider that can name none of its Change Proposals.
type unnamedProposals struct{ integration.Provider }

func (unnamedProposals) NameChangeProposal(json.RawMessage) (name, url string) { return "", "" }

func (unnamedProposals) SameChangeProposal(recorded, observed json.RawMessage) bool {
	return string(recorded) == string(observed)
}

// The outcome of the last checks is told only of the Change Proposal that they
// checked, whatever the names of the two are.
func TestOverviewTellsTheChecksOfTheChangeProposalAlone(t *testing.T) {
	for checked, want := range map[string]string{"1": "", "2": "passed"} {
		items := standingItems{listed: map[repository.Standing]repository.ListedWorkItem{repository.Standing(repository.AttemptActive): {
			Number: 1, ChangeProposal: json.RawMessage("2"), LastChecks: repository.LastChecks{Outcome: "passed", ChangeProposal: json.RawMessage(checked)},
		}}}
		coordinator := &Coordinator{config: Config{Provider: unnamedProposals{}, Repositories: repository.Repositories{WorkItems: items, ModelCalls: noModelCalls{}}}}
		overview, err := coordinator.Overview(t.Context(), OverviewFilter{})
		if err != nil || len(overview) != 1 || overview[0].CIOutcome != want {
			t.Errorf("Overview() after checks of Change Proposal %s = (%+v, %v), want the outcome %q", checked, overview, err, want)
		}
	}
}

// queuedTurns has the Turns of the requests in queued queued, and keeps the requests
// that each read asked for.
type queuedTurns struct {
	turnexecution.TurnRequests
	queued []string
	asked  [][]string
}

func (turns *queuedTurns) Queued(_ context.Context, requestIDs []string) (map[string]bool, error) {
	turns.asked = append(turns.asked, requestIDs)
	queued := map[string]bool{}
	for _, id := range requestIDs {
		if slices.Contains(turns.queued, id) {
			queued[id] = true
		}
	}
	return queued, nil
}

// readSnapshots has one Definition snapshot and keeps the hashes that were read.
type readSnapshots struct {
	repository.DefinitionSnapshots
	stored repository.DefinitionSnapshot
	read   []string
}

func (snapshots *readSnapshots) Get(_ context.Context, hash string) (repository.DefinitionSnapshot, error) {
	snapshots.read = append(snapshots.read, hash)
	if hash != snapshots.stored.Hash {
		return repository.DefinitionSnapshot{}, repository.ErrNotFound
	}
	return snapshots.stored, nil
}

// What the Stages wait for costs one read of the queue and one of each Definition,
// however many Work Items there are, and a Definition that cannot be read hides nothing
// but what its own Stages wait for.
func TestStageWaitsReadsTheQueueAndEachDefinitionOnce(t *testing.T) {
	parsed, err := definition.Parse(".omnigrex/workflows/x.yaml", []byte(`version: 1
stages:
  develop:
    profile: developer
    instructions: Implement it.
    inputs: [work_item]
    triggers: [{omnigrex_event: workflow.started}]
    outcomes:
      published:
        kind: change_proposal_published
        actions: [{omnigrex_event: proposal.published}]
  ci:
    kind: github_checks
    checks: required
    deadline: 60m
    triggers: [{omnigrex_event: proposal.published}]
    outcomes: {passed: {ends_attempt: true}, failed: {}}
`))
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := parsed.Snapshot(strings.Repeat("c", 40))
	if err != nil {
		t.Fatal(err)
	}
	snapshots := &readSnapshots{stored: repository.DefinitionSnapshot{Hash: snapshot.Hash, Canonical: snapshot.Canonical}}
	turns := &queuedTurns{queued: []string{"queued-1", "queued-2", "asked"}}
	var log strings.Builder
	coordinator := &Coordinator{config: Config{
		Repositories: repository.Repositories{Snapshots: snapshots}, Turns: turns, Logger: slog.New(slog.NewTextHandler(&log, nil)),
	}}
	started := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	waits, err := coordinator.stageWaits(t.Context(), []repository.ListedWorkItem{
		{Number: 1, ActiveStage: "ci", EvaluatedIn: snapshot.Hash, StageStarted: started},
		{Number: 2, ActiveStage: "ci", EvaluatedIn: snapshot.Hash},
		{ID: "work-item-3", Number: 3, ActiveStage: "ci", EvaluatedIn: "unreadable"},
		{Number: 4, ActiveStage: "develop", TurnRequest: "queued-1", StageStarted: started},
		{Number: 5, ActiveStage: "develop", TurnRequest: "queued-2"},
		{Number: 6, ActiveStage: "develop", TurnRequest: "running"},
		{Number: 7, ActiveStage: "develop", TurnRequest: "asked", WaitsForInput: true},
		{Number: 8, ActiveStage: "ci"},
		{Number: 9},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[int64]StageWaits{
		1: {WaitsForChecks, started}, 2: {For: WaitsForChecks}, 4: {WaitsForFreeAgent, started}, 5: {For: WaitsForFreeAgent},
	}
	for number := range int64(10) {
		wanted, waiting := want[number]
		if got := waits[number]; (got != nil) != waiting || waiting && *got != wanted {
			t.Errorf("W-%d waits for %+v, want %+v: %t", number, got, wanted, waiting)
		}
	}
	if !slices.Equal(snapshots.read, []string{snapshot.Hash, "unreadable"}) {
		t.Errorf("the Definitions %q were read, want each once", snapshots.read)
	}
	if warned := log.String(); strings.Count(warned, "level=WARN") != 1 || !strings.Contains(warned, "work_item=work-item-3") {
		t.Errorf("the log is %q, want one warning that names the Work Item with the unreadable Definition", warned)
	}
	if len(turns.asked) != 1 || !slices.Equal(turns.asked[0], []string{"queued-1", "queued-2", "running"}) {
		t.Errorf("the queue was asked for %q, want once for the Turns that may wait", turns.asked)
	}
}
