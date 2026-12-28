package repository

import (
	"bytes"
	"encoding/json"
	"slices"
	"time"
)

// Standing is where a Work Item stands: closed, dormant, not started, or else
// the state of its latest Attempt, whose constants it shares.
type Standing string

const (
	StandingClosed     Standing = "CLOSED"
	StandingDormant    Standing = "DORMANT"
	StandingNotStarted Standing = "NOT_STARTED"
)

// ListFilter narrows a list of Work Items (WorkItems.List), unless they are "",
// to those that stand as Standing says, to those of Repository, as owner/name,
// to those whose latest Workflow is Workflow, and to those that involve the
// person in Omnigrex whose ExternalID is Involving: they created it, edited its
// texts, or an entry of its conversation is theirs (UI-Q22).
type ListFilter struct {
	Standing             Standing
	Repository, Workflow string
	Involving            string
}

// ListedWorkItem is what a list of Work Items tells of one (UI-Q23), so that it
// reads no whole Work Item: its ID and number, its repository, its latest title
// and Workflow, its Change Proposal, its last checks, the end of its Change
// Proposal, and when its latest Attempt started.
//
// The others tell what goes on in an ACTIVE latest Attempt: ActiveStage is the
// Stage of its active activation, or else of its first queued one, WaitsForInput
// tells that the active one waits for a human answer, and Completing that an
// outcome that ends the Attempt still has actions to run.
//
// What the active activation runs for is told only of that one, and not of a queued
// one: when it became active in StageStarted, or zero when that was not recorded, and
// either its Turn request in TurnRequest or, when its provider evaluates the Stage
// instead (Activation.Checks), the hash of the Attempt's Definition in EvaluatedIn.
type ListedWorkItem struct {
	ID                        string
	Number                    int64
	Repository                CodeRepository
	Title, Workflow           string
	ChangeProposal            json.RawMessage
	LastChecks                LastChecks
	ChangeProposalEnd         ChangeProposalEnd
	Started                   time.Time
	ActiveStage               string
	WaitsForInput, Completing bool
	StageStarted              time.Time
	TurnRequest, EvaluatedIn  string
}

// ChecksOutcomes are what an evaluation of checks can come to. They tell it from
// the other evaluated Stage on the head of a Change Proposal, which merges it.
var ChecksOutcomes = []string{"passed", "failed", "timed_out"}

// StandingOf is where item stands.
func StandingOf(item WorkItem) Standing {
	switch {
	case item.Closed:
		return StandingClosed
	case item.Dormant:
		return StandingDormant
	case len(item.Attempts) == 0:
		return StandingNotStarted
	}
	return Standing(item.Attempts[len(item.Attempts)-1].State)
}

// Listed is what a list tells of item.
func Listed(item WorkItem) ListedWorkItem {
	row := ListedWorkItem{
		ID: item.ID, Number: item.Number, Repository: item.Repository, Title: item.Texts[len(item.Texts)-1].Title, Workflow: item.Workflow,
		ChangeProposal:    bytes.Clone(item.ChangeProposal),
		LastChecks:        LastChecks{Outcome: item.LastChecks.Outcome, ChangeProposal: bytes.Clone(item.LastChecks.ChangeProposal)},
		ChangeProposalEnd: ChangeProposalEnd{State: item.ChangeProposalEnd.State, ChangeProposal: bytes.Clone(item.ChangeProposalEnd.ChangeProposal)},
	}
	if len(item.Attempts) != 0 {
		row.Started = item.Attempts[len(item.Attempts)-1].Started
	}
	attempt, active := item.ActiveAttempt()
	if !active {
		return row
	}
	row.Completing = slices.ContainsFunc(item.Effects, func(effect Effect) bool {
		return effect.Attempt == attempt.Number && effect.Kind == EffectKindCompleteAttempt && effect.State == EffectPending
	})
	for _, state := range []ActivationState{ActivationActive, ActivationPending} {
		index := slices.IndexFunc(attempt.Activations, func(activation Activation) bool { return activation.State == state })
		if index >= 0 {
			activation := attempt.Activations[index]
			row.ActiveStage = activation.Stage
			_, row.WaitsForInput = item.Waiting(activation.ID)
			if state == ActivationActive {
				row.StageStarted, row.TurnRequest = activation.Started, activation.TurnRequestID
				if activation.Checks != nil {
					row.EvaluatedIn = attempt.Definition
				}
			}
			break
		}
	}
	return row
}
