package session

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jozala/omnigrex/internal/runtime/agent"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// Status is the durable lifecycle state of one Agent Session.
type Status string

const (
	StatusCreating Status = "CREATING"
	StatusActive   Status = "ACTIVE"
	StatusRetained Status = "RETAINED"
)

// ControlOwner identifies who currently controls an Agent Session.
type ControlOwner string

const (
	ControlAutomation ControlOwner = "AUTOMATION"
	ControlHuman      ControlOwner = "HUMAN"
)

// Record is the durable Agent Session state that coordination checks. The
// execution owner's persistence adapter supplies it; coordination never reads
// persistence directly.
type Record struct {
	ID                          string
	ParticipantID               string
	RuntimeSessionID            string
	RuntimeCapabilities         json.RawMessage
	RuntimeProfileContentSHA256 string
	RuntimeImageDigest          string
	Status                      Status
	ControlOwner                ControlOwner
	ControlRevision             int64
	NextExecutionEpoch          int64
}

// TurnSession is durable Session coordination bound to one live Turn
// execution's authority. The adapter that claimed execution keeps the secret
// lease material private. Validate is only a standalone check; every other
// operation re-checks the complete authority inside its own transaction.
type TurnSession interface {
	execution.AuthorityFence
	// ReserveRuntime records the exact runtime Session identity before any
	// external preparation. Retries after response loss return the same identity.
	ReserveRuntime(context.Context) (Record, error)
	// BindRuntime activates only the reserved identity with its reported capabilities.
	BindRuntime(context.Context, agent.Ready) (Record, error)
	// MarkStateInitialized records that the exact retained state is attached.
	MarkStateInitialized(context.Context, execution.StateRef) error
	// ValidatePromptFence admits a prompt only to the durable runtime Session identity.
	ValidatePromptFence(context.Context, string) error
}

// HumanPromptAdmission admits one human prompt at a time under the exact
// durable Session control fence: Session ID, control revision, and runtime
// Session identity.
type HumanPromptAdmission interface {
	AcquireHumanPromptLease(ctx context.Context, sessionID string, controlRevision int64, runtimeSessionID string, duration time.Duration) (HumanPromptLease, error)
}

// HumanPromptLease is one durable human prompt admission. Its adapter keeps the
// admission token private, so heartbeat and release always target exactly this
// admission. Loss of the admission is reported with ErrHumanPromptLeaseLost.
type HumanPromptLease interface {
	Heartbeat(context.Context, time.Duration) error
	Release(context.Context) error
}

// Correlation is opaque owner correlation attached to runtime events. Session
// coordination never interprets it.
type Correlation struct {
	WorkflowID    string
	RetryOfTurnID string
}
