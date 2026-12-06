package mcp

import (
	"context"
	"errors"

	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
)

func startToolOperation(ctx context.Context, invocation Invocation) (context.Context, *telemetry.Operation) {
	scope := invocation.Scope
	attributes := append(scope.Correlation.Owner.attribute(),
		attribute.String("agent_participant_id", scope.AgentParticipantID),
		attribute.String("agent_session_id", scope.AgentSessionID),
		attribute.String("agent_turn_id", scope.AgentTurnID))
	for _, label := range scope.Correlation.Labels {
		attributes = append(attributes, label.attribute()...)
	}
	return telemetry.StartOperation(ctx, telemetry.MCPToolExecute, append(attributes, attribute.String("tool_name", invocation.Name))...)
}

func observeToolError(ctx context.Context, err error) {
	switch {
	case errors.Is(err, execution.ErrAuthorityLost):
		telemetry.SetOutcome(ctx, telemetry.Cancelled, "fence_lost")
	case errors.Is(err, context.DeadlineExceeded):
		telemetry.SetOutcome(ctx, telemetry.Timeout, "deadline_exceeded")
	case errors.Is(err, context.Canceled):
		telemetry.SetOutcome(ctx, telemetry.Cancelled, "cancelled")
	}
}

func toolSucceeded(ctx context.Context, name string) {
	outcome := telemetry.Success
	if name == ToolReportBlocked {
		outcome = telemetry.DomainOutcome
	}
	telemetry.SetOutcome(ctx, outcome, "")
}
