package coordinator

import (
	"context"
	"slices"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/role"
)

// Telemetry is the coordinator's neutral telemetry port (plan section 3.15,
// LL4 and LL6): the core reports its operations and Human Handoffs through
// it and imports no telemetry provider. Its values are plain strings, never
// a Workflow, Stage, repository, or Work Item.
type Telemetry interface {
	// StartOperation starts one coordinator operation, named
	// coordinator.submit_turn, coordinator.consume_result, or
	// coordinator.process_effect, and returns the context the operation
	// runs in and the function that ends it with its error, nil when it
	// succeeded. Every started operation ends exactly once.
	StartOperation(ctx context.Context, name string) (context.Context, func(error))
	// RecordHandoff records one Human Handoff by its cause and the Role
	// bound to its Stage, "none" for a Stage that runs no Turn, once the
	// write that recorded it is durable.
	RecordHandoff(ctx context.Context, cause, role string)
}

const (
	// operationSubmitTurn is one run of a Turn submission.
	operationSubmitTurn = "coordinator.submit_turn"
	// operationConsumeResult is one consumption of one claimed Turn result.
	operationConsumeResult = "coordinator.consume_result"
	// operationProcessEffect is one run of one claimed effect, whichever
	// worker runs it.
	operationProcessEffect = "coordinator.process_effect"
	// handoffRoleNone is the Role of a Human Handoff whose Stage runs no
	// Turn, such as a github_checks Stage.
	handoffRoleNone = "none"
)

// startOperation starts the coordinator operation name; without a
// telemetry port it records nothing.
func (coordinator *Coordinator) startOperation(ctx context.Context, name string) (context.Context, func(error)) {
	if coordinator.config.Telemetry == nil {
		return ctx, func(error) {}
	}
	return coordinator.config.Telemetry.StartOperation(ctx, name)
}

// recordHandoff counts the Human Handoff of attempt, which a durable write
// of item recorded. Callers count each Handoff once, when the write that
// moved its Attempt to Human Handoff succeeded: a failed write or one whose
// commit outcome is unknown counts nothing, and its retry finds the
// Handoff recorded and counts nothing more (logChange). The count reads
// nothing: the Attempt recorded its Stages' Roles when it started.
func (coordinator *Coordinator) recordHandoff(ctx context.Context, attempt repository.Attempt) {
	if coordinator.config.Telemetry == nil {
		return
	}
	coordinator.config.Telemetry.RecordHandoff(ctx, string(attempt.Handoff.Cause), handoffRole(attempt))
}

// handoffRole is the Role bound to the Stage of attempt's Handoff: the
// Stage whose budget a LIMIT_EXHAUSTED Handoff names, and otherwise the
// Stage of the activation the Handoff names. A Stage that runs no Turn,
// such as github_checks, has no bound Role and is none, as is a Handoff
// that names no Stage.
func handoffRole(attempt repository.Attempt) string {
	stage := attempt.Handoff.Stage
	if stage == "" {
		if index := slices.IndexFunc(attempt.Activations, func(activation repository.Activation) bool {
			return activation.ID == attempt.Handoff.Activation
		}); index >= 0 {
			stage = attempt.Activations[index].Stage
		}
	}
	if bound, found := attempt.StageRoles[stage]; found {
		return string(bound)
	}
	return handoffRoleNone
}

// stageRoles binds each agent Stage of loaded to the Role of its Agent
// Profile in set, the Profiles of the commit the Attempt starts on, which
// the Attempt records (repository.Attempt.StageRoles).
func stageRoles(set definition.Set, loaded definition.Definition) map[string]role.ID {
	roles := map[string]role.ID{}
	for _, name := range loaded.StageNames() {
		// A Stage that runs no Turn binds no Agent Profile, so none is found.
		stage, _ := loaded.Stage(name)
		if profile, found := set.Profile(stage.Profile()); found {
			roles[name] = profile.Role()
		}
	}
	return roles
}
