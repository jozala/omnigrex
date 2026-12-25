package coordinator

import (
	"context"
	"errors"
	"fmt"
	"time"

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
	overview := make([]OverviewItem, 0, len(listed))
	for _, item := range listed {
		if row := coordinator.overviewItem(standing, item, used[item.Number]); filter.State == "" || row.State == filter.State {
			overview = append(overview, row)
		}
	}
	return overview, nil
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
