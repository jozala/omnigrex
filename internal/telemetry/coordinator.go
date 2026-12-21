package telemetry

import (
	"context"
	"slices"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// handoffCauses are the configurable coordinator's Human Handoff causes
// (repository.HandoffCause), the only cause values of
// omnigrex.coordinator.handoffs.
var handoffCauses = [...]string{
	"LIMIT_EXHAUSTED", "EFFECT_FAILED", "NO_OUTCOME", "STEP_BUDGET_EXHAUSTED", "PROMPT_FAILED", "TURN_FAILED",
	"MUTATIONS_UNRECONCILED", "BLOCKED", "CHECKS_TIMED_OUT", "CHANGE_PROPOSAL_CHANGED", "CHECKS_UNREADABLE",
	"MERGE_REFUSED", "MERGE_TIMED_OUT", "PUBLISH_REFUSED", "PUBLISH_TIMED_OUT",
}

// Coordinator implements the configurable coordinator's neutral telemetry
// port (coordinator.Telemetry), which the coordinator core defines so that
// it imports no telemetry provider. Its operations are spans and
// operation metrics like every other operation, and it counts Human
// Handoffs by cause and Role, never by Workflow, Stage, repository, or
// Work Item.
type Coordinator struct{}

// StartOperation starts the coordinator operation name and returns its
// context and the function that ends it with its error. A name outside the
// fixed operation vocabulary is a span without operation metrics.
func (Coordinator) StartOperation(ctx context.Context, name string) (context.Context, func(error)) {
	ctx, operation := StartOperation(ctx, OperationName(name))
	return ctx, func(err error) { operation.Finish(&err) }
}

// RecordHandoff counts one Human Handoff in omnigrex.coordinator.handoffs
// by its cause and the Role of its activation: DEVELOPER, REVIEWER,
// PLANNER, or DISPATCHER, none for an activation that runs no Turn, and unknown for any
// other value. A cause outside the coordinator's vocabulary is no series.
func (Coordinator) RecordHandoff(ctx context.Context, cause, role string) {
	if !metricsActive.Load() || !slices.Contains(handoffCauses[:], cause) {
		return
	}
	if role != "none" {
		role = budgetRole(role)
	}
	// The name and options are constants validated by the SDK; creation
	// cannot fail.
	handoffs, _ := otel.Meter(Scope).Int64Counter("omnigrex.coordinator.handoffs", metric.WithUnit("{handoff}"))
	handoffs.Add(ctx, 1, metric.WithAttributes(attribute.String("cause", cause), attribute.String("role", role)))
}
