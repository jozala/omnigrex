package repository

import (
	"encoding/json"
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

// ListFilter narrows a list of Work Items (WorkItems.List) to those that stand
// as Standing says, and, unless they are "", to those of Repository, as
// owner/name, and to those whose latest Workflow is Workflow.
type ListFilter struct {
	Standing             Standing
	Repository, Workflow string
}

// ListedWorkItem is what a list of Work Items tells of one (UI-Q23), so that it
// reads no whole Work Item: its number, its repository, its latest title and
// Workflow, its Change Proposal, its last checks, and when its latest Attempt
// started.
//
// The others tell what goes on in an ACTIVE latest Attempt: ActiveStage is the
// Stage of its active activation, or else of its first queued one, WaitsForInput
// tells that the active one waits for a human answer, and Completing that an
// outcome that ends the Attempt still has actions to run.
type ListedWorkItem struct {
	Number                    int64
	Repository                CodeRepository
	Title, Workflow           string
	ChangeProposal            json.RawMessage
	LastChecks                LastChecks
	Started                   time.Time
	ActiveStage               string
	WaitsForInput, Completing bool
}

// ChecksOutcomes are what an evaluation of checks can come to. They tell it from
// the other evaluated Stage on the head of a Change Proposal, which merges it.
var ChecksOutcomes = []string{"passed", "failed", "timed_out"}
