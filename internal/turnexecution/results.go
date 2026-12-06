package turnexecution

import (
	"context"
	"fmt"
	"time"

	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// RecoveryEnding is the technical ending of an execution that fenced
// recovery stopped and reconciled. No live execution reported how its prompt
// ended.
type RecoveryEnding struct {
	// RuntimeOOM records that the stop confirmed an out-of-memory kill.
	RuntimeOOM bool
	// MutationReconciliationExhausted records that reconciliation could not
	// establish every mutation outcome and recorded the unknowable ones FAILED.
	MutationReconciliationExhausted bool
	// MutationReconciliationDiagnostic explains that exhaustion.
	MutationReconciliationDiagnostic string
}

// PublishedResult is the immutable technical result checkpoint of one
// Turn/epoch, bound to its request and registered result route. It records
// technical facts, never a business outcome.
type PublishedResult struct {
	RequestID      string
	AgentTurnID    string
	ExecutionEpoch int64
	Route          ResultRoute
	// Digest is the canonical digest of the checkpoint.
	Digest    string
	Technical TechnicalResult
}

// ResultDeliveries is the durable result-ready delivery of published results.
// Every route, the legacy route included, is delivered and consumed through
// it. An unregistered route is ErrResultRouteUnregistered.
type ResultDeliveries interface {
	// ClaimResult claims the next result-ready delivery of route under a
	// delivery lease. False means none is claimable.
	ClaimResult(ctx context.Context, route ResultRoute, owner string, leaseDuration time.Duration) (ResultDelivery, bool, error)
}

// ResultDelivery is one claimed delivery attempt of a published result. Its
// binding keeps the delivery lease private; lost delivery authority is
// execution.ErrAuthorityLost.
type ResultDelivery interface {
	Result() PublishedResult
	// Heartbeat extends the delivery lease.
	Heartbeat(context.Context, time.Duration) error
	// Release ends a failed delivery attempt without consuming the result;
	// the result stays pending and is delivered again after retryDelay.
	Release(ctx context.Context, cause error, retryDelay time.Duration) error
	// Acknowledge is the final consumption commit: it records the receipt,
	// ends delivery, and finishes the Turn, so the Session admits its next
	// request. A replay by the same delivery attempt with the same receipt
	// returns nil; any other receipt is ErrResultConflict.
	Acknowledge(context.Context, ConsumptionReceipt) error
}

// ConsumptionReceipt identifies the consumer's interpretation of a result.
type ConsumptionReceipt struct {
	ID string
}

// Validate reports whether the result represents exactly one execution
// ending: a prompt response, a classified prompt error, a launch
// prerequisite conflict, or a recovery ending. An ending without prompt
// evidence carries no prompt diagnostics or Workspace Capture.
func (result TechnicalResult) Validate() error {
	endings := 0
	for _, present := range []bool{result.PromptResponse != nil, result.PromptError != "", result.PrerequisiteConflict, result.Recovery != nil} {
		if present {
			endings++
		}
	}
	withoutPromptEvidence := result.PromptDiagnostic == "" && result.PromptProviderDiagnostic == nil && result.Capture == (execution.CaptureRef{})
	switch {
	case endings != 1:
		return fmt.Errorf("%w: exactly one ending is required", ErrResultInvalid)
	case result.PromptResponse != nil && result.PromptResponse.Status == "":
		return fmt.Errorf("%w: prompt response without status", ErrResultInvalid)
	case result.PromptError != "" && !result.PromptError.valid():
		return fmt.Errorf("%w: prompt error classification", ErrResultInvalid)
	case (result.PrerequisiteConflict || result.Recovery != nil) && !withoutPromptEvidence:
		return fmt.Errorf("%w: ending without a prompt carries prompt evidence", ErrResultInvalid)
	case result.Recovery != nil && result.Recovery.MutationReconciliationExhausted != (result.Recovery.MutationReconciliationDiagnostic != ""):
		return fmt.Errorf("%w: reconciliation exhaustion requires its diagnostic", ErrResultInvalid)
	}
	return nil
}
