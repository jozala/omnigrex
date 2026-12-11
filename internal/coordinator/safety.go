package coordinator

import (
	"context"
	"errors"
	"fmt"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// safetyReportPrefix starts the key of a safety report, which the source
// Job's identity completes.
const safetyReportPrefix = "safety-report-"

// ReportExhaustions handles at most one exhaustion notice of the
// coordinator's route (decision 0074, plan section 3.10): an irreversible
// platform Job of one of its Turn requests, its result delivery, the stop
// of its stale Runtime Process, or the reconciliation of its mutations,
// exhausted its attempts and keeps retrying with backoff. The coordinator
// asks its provider to publish one safety report on the Work Item's subject
// (integration.ActionSafetyReport), keyed by the source Job, so a Job that
// exhausts again never reports twice, logs the Job's diagnostic, and
// acknowledges the notice. The report leaves the Attempt and its
// projection as they are: the Job's success lets the Workflow go on.
// Nothing is reported while the closure of the subject owns the Turn, whose
// Attempt it cancelled, or for a request that no Work Item runs any more.
// A failed report is retried with the unacknowledged notice.
func (coordinator *Coordinator) ReportExhaustions(ctx context.Context) (bool, error) {
	if coordinator.config.Exhaustions == nil {
		return false, nil
	}
	exhausted, found, err := coordinator.config.Exhaustions.NextExhaustion(ctx, coordinator.config.Route)
	if err != nil || !found {
		return false, err
	}
	attributes := []any{"job", exhausted.ID, "kind", string(exhausted.Kind), "turn_request", exhausted.RequestID, "diagnostic", exhausted.Diagnostic}
	state, err := coordinator.activation(ctx, workItemOfRequest(exhausted.RequestID), func(activation repository.Activation) bool {
		return Turn{Activation: activation.ID}.requests(exhausted.RequestID)
	})
	switch {
	case errors.Is(err, repository.ErrNotFound):
		coordinator.config.Logger.WarnContext(ctx, "an exhausted Job of a Turn request that no Work Item runs keeps retrying; nothing is reported", attributes...)
	case err != nil:
		return true, err
	case state.attempt.State == repository.AttemptCancelled:
		coordinator.config.Logger.WarnContext(ctx, "an exhausted Job of a Turn that the closure of its subject owns keeps retrying; nothing is reported",
			append(attributes, "work_item", state.item.ID, "attempt", state.attempt.Number)...)
	default:
		coordinator.config.Logger.ErrorContext(ctx, "an irreversible Job of a Turn exhausted its attempts and keeps retrying; a safety report is published",
			append(attributes, "work_item", state.item.ID, "attempt", state.attempt.Number, "activation", state.activation.ID, "stage", state.activation.Stage)...)
		if err := coordinator.act(ctx, "", referenceOf(state.item), safetyReportPrefix+exhausted.ID, integration.ActionSafetyReport, string(exhausted.Kind)); err != nil {
			return true, fmt.Errorf("publish the safety report of Job %s: %w", exhausted.ID, err)
		}
	}
	if err := coordinator.config.Exhaustions.AcknowledgeExhaustion(ctx, coordinator.config.Route, exhausted.ID); err != nil {
		return true, fmt.Errorf("acknowledge the exhaustion of Job %s: %w", exhausted.ID, err)
	}
	return true, nil
}
