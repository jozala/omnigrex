package coordinator

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// WorkItemState is the state of a Work Item as Omnigrex shows it to people
// (UI-Q23, Q29). The first three are those of an ACTIVE latest Attempt.
type WorkItemState string

const (
	// StateRunning has a Stage active or queued, or completes its Attempt.
	StateRunning WorkItemState = "running"
	// StateWaitingForInput waits for a person's answer.
	StateWaitingForInput WorkItemState = "waiting_for_input"
	// StateIdle is an Idle Attempt.
	StateIdle         WorkItemState = "idle"
	StateHumanHandoff WorkItemState = "human_handoff"
	StateCompleted    WorkItemState = "completed"
	StateCancelled    WorkItemState = "cancelled"
	StateClosed       WorkItemState = "closed"
	StateDormant      WorkItemState = "dormant"
	StateNotStarted   WorkItemState = "not_started"
)

// standings are where the Work Items of each state stand.
var standings = map[WorkItemState]repository.Standing{
	StateRunning:         repository.Standing(repository.AttemptActive),
	StateWaitingForInput: repository.Standing(repository.AttemptActive),
	StateIdle:            repository.Standing(repository.AttemptActive),
	StateHumanHandoff:    repository.Standing(repository.AttemptHumanHandoff),
	StateCompleted:       repository.Standing(repository.AttemptCompleted),
	StateCancelled:       repository.Standing(repository.AttemptCancelled),
	StateClosed:          repository.StandingClosed,
	StateDormant:         repository.StandingDormant,
	StateNotStarted:      repository.StandingNotStarted,
}

// ErrUnknownState reports a WorkItemState that is none.
var ErrUnknownState = errors.New("unknown state of a Work Item")

// OverviewFilter narrows the overview: State to the Work Items in one state, or
// "" to the active ones, whose latest Attempt is ACTIVE, Repository to those of
// one repository, as owner/name, and Workflow to those whose latest Workflow it
// is.
type OverviewFilter struct {
	State                WorkItemState
	Repository, Workflow string
}

// OverviewItem is a Work Item of the overview (UI-Q23). A text that has nothing
// to tell is "", and so is a time that was not recorded.
type OverviewItem struct {
	Reference, Title, Repository, Workflow string
	State                                  WorkItemState
	// ActiveStage is the Stage that is active, or else the first queued one.
	ActiveStage string
	// StageWaits is what the active Stage waits for, or nil when it waits for nothing
	// of that kind, such as while an agent works.
	StageWaits *StageWaits
	// ChangeProposal is the name of the Change Proposal, and
	// ChangeProposalURL the link to it, as the provider gives both.
	ChangeProposal, ChangeProposalURL string
	// Merged is whether the Change Proposal was merged, as far as Omnigrex knows, after
	// which no agent works on the Work Item again, also not on an answer that it waits
	// for (UI-Q55).
	Merged bool
	// CIOutcome is what the checks of the Change Proposal last came to, one of
	// repository.ChecksOutcomes, or "" before the first ones ended.
	CIOutcome string
	// Started is when the latest Attempt started.
	Started time.Time
	// Usage is what all its Turns used, or nil when none reported any.
	Usage *Usage
}

// StageWaits is what the active Stage of a running Work Item waits for, which nobody
// has to do anything about, and when that Stage started, or zero when that was not
// recorded.
type StageWaits struct {
	For   StageWaitsFor
	Since time.Time
}

// StageWaitsFor is what a Stage waits for.
type StageWaitsFor string

const (
	// WaitsForChecks waits for checks of the Code Host (definition.Stage.WaitsForChecks).
	WaitsForChecks StageWaitsFor = "checks"
	// WaitsForFreeAgent has its Turn queued until an agent takes it. A Turn that
	// Omnigrex did not request yet, such as one held back until its next try, is not
	// queued.
	WaitsForFreeAgent StageWaitsFor = "free_agent"
)

// Overview returns the Work Items of all repositories that filter leaves, the
// newest first, from what Omnigrex recorded alone.
func (coordinator *Coordinator) Overview(ctx context.Context, filter OverviewFilter) ([]OverviewItem, error) {
	standing := repository.Standing(repository.AttemptActive)
	if filter.State != "" {
		known := false
		if standing, known = standings[filter.State]; !known {
			return nil, ErrUnknownState
		}
	}
	listed, err := coordinator.config.Repositories.WorkItems.List(ctx, repository.ListFilter{Standing: standing, Repository: filter.Repository, Workflow: filter.Workflow})
	if err != nil {
		return nil, fmt.Errorf("read the overview: %w", err)
	}
	used, err := coordinator.usedBy(ctx, listed)
	if err != nil {
		return nil, err
	}
	waits, err := coordinator.stageWaits(ctx, listed)
	if err != nil {
		return nil, err
	}
	overview := make([]OverviewItem, 0, len(listed))
	for _, item := range listed {
		row := coordinator.overviewItem(standing, item, used[item.Number])
		row.StageWaits = waits[item.Number]
		if filter.State == "" || row.State == filter.State {
			overview = append(overview, row)
		}
	}
	return overview, nil
}

// stageWaits is what the active Stages of items wait for, by the numbers of their Work
// Items. However many items there are, it reads the queue of the Turns once, and each
// Definition with a Stage that its provider evaluates once.
func (coordinator *Coordinator) stageWaits(ctx context.Context, items []repository.ListedWorkItem) (map[int64]*StageWaits, error) {
	return coordinator.stageWaitsWith(ctx, items, coordinator.restore)
}

func (coordinator *Coordinator) stageWaitsWith(ctx context.Context, items []repository.ListedWorkItem, restore definitionReader) (map[int64]*StageWaits, error) {
	var requests []string
	definitions := map[string]definition.Definition{}
	for _, item := range items {
		// The Turn of a Stage that waits for a person ended.
		if item.TurnRequest != "" && !item.WaitsForInput {
			requests = append(requests, item.TurnRequest)
		}
		if _, read := definitions[item.EvaluatedIn]; item.EvaluatedIn == "" || read {
			continue
		}
		restored, err := restore(ctx, item.EvaluatedIn)
		if err != nil {
			// The rest is worth reading without it.
			coordinator.config.Logger.WarnContext(ctx, "the overview or the page of a Work Item does not tell what its Stage waits for", "work_item", item.ID, "definition", item.EvaluatedIn, "error", err)
		}
		definitions[item.EvaluatedIn] = restored
	}
	var queued map[string]bool
	if len(requests) != 0 {
		var err error
		if queued, err = coordinator.config.Turns.Queued(ctx, requests); err != nil {
			return nil, fmt.Errorf("read which Turns wait for a free agent: %w", err)
		}
	}
	waits := map[int64]*StageWaits{}
	for _, item := range items {
		// A Definition that could not be read has no Stages.
		if stage, found := definitions[item.EvaluatedIn].Stage(item.ActiveStage); found && stage.WaitsForChecks() {
			waits[item.Number] = &StageWaits{For: WaitsForChecks, Since: item.StageStarted}
		} else if queued[item.TurnRequest] {
			waits[item.Number] = &StageWaits{For: WaitsForFreeAgent, Since: item.StageStarted}
		}
	}
	return waits, nil
}

// overviewItem is item, which stands as standing and used what used says, as the
// overview shows it.
func (coordinator *Coordinator) overviewItem(standing repository.Standing, item repository.ListedWorkItem, used []repository.ModelUsage) OverviewItem {
	row := OverviewItem{
		Reference: repository.WorkItemName(item.Number), Title: coordinator.redact(item.Title), Repository: item.Repository.Owner + "/" + item.Repository.Name,
		Workflow: item.Workflow, State: stateOf(standing, item), ActiveStage: item.ActiveStage, Started: item.Started, Usage: sumOf(used),
		Merged: item.ChangeProposalEnd.State == repository.ChangeProposalMerged,
	}
	if len(item.ChangeProposal) != 0 {
		row.ChangeProposal, row.ChangeProposalURL = coordinator.config.Provider.NameChangeProposal(item.ChangeProposal)
		// The last checks may be those of a Change Proposal that this one replaced.
		if coordinator.config.Provider.SameChangeProposal(item.LastChecks.ChangeProposal, item.ChangeProposal) {
			row.CIOutcome = item.LastChecks.Outcome
		}
	}
	return row
}

func stateOf(standing repository.Standing, item repository.ListedWorkItem) WorkItemState {
	if standing == repository.Standing(repository.AttemptActive) {
		switch {
		case item.WaitsForInput:
			return StateWaitingForInput
		case item.ActiveStage != "" || item.Completing:
			return StateRunning
		}
		return StateIdle
	}
	for state, candidate := range standings {
		if candidate == standing {
			return state
		}
	}
	return ""
}

// SeeUser returns the record of the person of the ID id at the authentication
// proxy, which it makes when it sees them for the first time (UI-Q19). Their
// name and email address are the ones that the proxy gives now.
func (coordinator *Coordinator) SeeUser(ctx context.Context, id, name, email string) (repository.User, error) {
	return coordinator.config.Repositories.Users.See(ctx, repository.User{ID: id, Name: name, Email: email, FirstSeen: coordinator.config.Now()})
}
