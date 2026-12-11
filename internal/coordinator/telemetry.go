package coordinator

import (
	"context"
	"slices"

	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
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
	// RecordHandoff records one Human Handoff by its cause and the Role of
	// its activation's Stage, "none" for an activation that runs no Turn
	// and "" when the Role cannot be read, once the write that recorded it
	// is durable.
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
	// handoffRoleNone is the Role of a Human Handoff whose activation runs
	// no Turn, such as a github_checks activation.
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
// Handoff recorded and counts nothing more (logChange).
func (coordinator *Coordinator) recordHandoff(ctx context.Context, item repository.WorkItem, attempt repository.Attempt) {
	if coordinator.config.Telemetry == nil {
		return
	}
	coordinator.config.Telemetry.RecordHandoff(ctx, string(attempt.Handoff.Cause), coordinator.handoffRole(ctx, item, attempt))
}

// handoffRole is the Role of the Stage of the activation that attempt's
// Handoff names: none for an activation that runs no Turn, which holds no
// Participant, and otherwise the Role of its Participant's Agent Profile
// at the Attempt's commit, the Profile the activation's Turns ran with
// (Q19); "" when it cannot be read.
func (coordinator *Coordinator) handoffRole(ctx context.Context, item repository.WorkItem, attempt repository.Attempt) string {
	index := slices.IndexFunc(attempt.Activations, func(activation repository.Activation) bool {
		return activation.ID == attempt.Handoff.Activation
	})
	if index < 0 {
		return ""
	}
	activation := attempt.Activations[index]
	if activation.Participant == "" {
		return handoffRoleNone
	}
	participant := slices.IndexFunc(item.Participants, func(participant repository.Participant) bool {
		return participant.ID == activation.Participant
	})
	if participant < 0 {
		return ""
	}
	var profiles map[agentprofile.Name]agentprofile.Profile
	reads, err := coordinator.reads(ctx, "", referenceOf(item))
	if err == nil {
		profiles, err = coordinator.profiles.Profiles(ctx, reads, attempt.SourceCommit)
	}
	if err != nil {
		coordinator.config.Logger.WarnContext(ctx, "the Role of a Human Handoff was not read; it is counted as unknown",
			"work_item", item.ID, "attempt", attempt.Number, "error", err)
		return ""
	}
	profile, found := profiles[agentprofile.Name(item.Participants[participant].Profile)]
	if !found {
		return ""
	}
	return string(profile.Role())
}
