package coordinator

import (
	"context"
	"errors"
	"fmt"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// safetyReportPrefix starts the key of a safety report, which the source
// Job's identity completes.
const safetyReportPrefix = "safety-report-"

// ReportExhaustions handles at most one exhaustion notice of the
// coordinator's route that is due (decision 0074, plan section 3.10): an
// irreversible platform Job of one of its Turn requests, its result
// delivery, the stop of its stale Runtime Process, or the reconciliation of
// its mutations, exhausted its attempts and keeps retrying with backoff. The
// coordinator asks its provider to publish one safety report on the Work
// Item's subject (integration.ActionSafetyReport), keyed by the source Job,
// so a Job that exhausts again, or a report that is tried again, never
// reports twice, logs the Job's diagnostic, and acknowledges the notice.
// The report leaves the Attempt and its projection as they are: the Job's
// success lets the Workflow go on. Nothing is reported while the closure of
// the subject owns the Turn, whose Attempt it cancelled.
//
// A report that fails is tried again like an effect: after
// firstEffectRetry, doubled for every further try, and meanwhile the
// notice holds up no later one. After maxEffectTries tries, or when the
// failure is permanent, such as a subject the provider can no longer act
// on or a Turn request that no Work Item runs, the notice is acknowledged
// without a report and the failure is logged as an error. A failed report
// is no error of the worker; only a failure to record the notice's state
// is.
func (coordinator *Coordinator) ReportExhaustions(ctx context.Context) (bool, error) {
	if coordinator.config.Exhaustions == nil {
		return false, nil
	}
	now := coordinator.config.Now()
	exhausted, found, err := coordinator.config.Exhaustions.NextExhaustion(ctx, coordinator.config.Route, now)
	if err != nil || !found {
		return false, err
	}
	attributes := []any{"job", exhausted.ID, "kind", string(exhausted.Kind), "turn_request", exhausted.RequestID, "diagnostic", exhausted.Diagnostic}
	if failure := coordinator.reportExhaustion(ctx, exhausted, attributes); failure != nil {
		tries := exhausted.Tries + 1
		attributes = append(attributes, "tries", tries, "error", failure)
		if tries < maxEffectTries && !permanentFailure(failure) {
			retry := now.Add(firstEffectRetry << (tries - 1))
			coordinator.config.Logger.WarnContext(ctx, "the safety report of an exhausted Job failed; it is tried again", append(attributes, "retry_at", retry)...)
			if err := coordinator.config.Exhaustions.RetryExhaustion(ctx, coordinator.config.Route, exhausted.ID, tries, retry); err != nil {
				return true, fmt.Errorf("record the failed safety report of Job %s: %w", exhausted.ID, err)
			}
			return true, nil
		}
		coordinator.config.Logger.ErrorContext(ctx, "the safety report of an exhausted Job failed for good; the Job keeps retrying without a report", attributes...)
	}
	if err := coordinator.config.Exhaustions.AcknowledgeExhaustion(ctx, coordinator.config.Route, exhausted.ID); err != nil {
		return true, fmt.Errorf("acknowledge the exhaustion of Job %s: %w", exhausted.ID, err)
	}
	return true, nil
}

// reportExhaustion publishes the safety report of an exhausted Job unless
// the closure of the subject owns its Turn, and logs it.
func (coordinator *Coordinator) reportExhaustion(ctx context.Context, exhausted turnexecution.ExhaustedJob, attributes []any) error {
	state, err := coordinator.activation(ctx, workItemOfRequest(exhausted.RequestID), func(activation repository.Activation) bool {
		return Turn{Activation: activation.ID}.requests(exhausted.RequestID)
	})
	if err != nil {
		return fmt.Errorf("read the Turn of Job %s: %w", exhausted.ID, err)
	}
	attributes = append(attributes, "work_item", state.item.ID, "attempt", state.attempt.Number)
	if state.attempt.State == repository.AttemptCancelled {
		coordinator.config.Logger.WarnContext(ctx, "an exhausted Job of a Turn that the closure of its subject owns keeps retrying; nothing is reported", attributes...)
		return nil
	}
	if err := coordinator.act(ctx, "", coordinator.referenceOf(state.item), safetyReportPrefix+exhausted.ID, integration.ActionSafetyReport, string(exhausted.Kind)); err != nil {
		return fmt.Errorf("publish the safety report of Job %s: %w", exhausted.ID, err)
	}
	coordinator.config.Logger.ErrorContext(ctx, "an irreversible Job of a Turn exhausted its attempts and keeps retrying; a safety report is published",
		append(attributes, "activation", state.activation.ID, "stage", state.activation.Stage)...)
	return nil
}

// permanentFailure reports a failure that no retry of a safety report can
// cure: the provider can no longer act on the subject, or the Work Item,
// its activation, or its Definition snapshot is gone.
func permanentFailure(failure error) bool {
	return errors.Is(failure, integration.ErrPermanent) || errors.Is(failure, repository.ErrNotFound) || errors.Is(failure, errPermanent)
}
