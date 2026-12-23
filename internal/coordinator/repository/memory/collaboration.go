package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// maximumQuestions is the platform bound of one clarification round, which
// the PostgreSQL binding enforces too.
const maximumQuestions = 50

// errNotOpen reports a Work Item without collaboration.
var errNotOpen = errors.New("the Work Item collaboration is not open")

// workItemCollaboration is the collaboration of one Work Item: its channel
// and its state.
type workItemCollaboration struct {
	channel repository.CollaborationChannel
	state   collaboration.State
	// inputs counts the admitted human inputs, which derive the input
	// identities.
	inputs int
}

type collaborations struct{ store *store }

var _ repository.Collaboration = collaborations{}

// change applies change to the open collaboration of workItem under the
// store's lock and keeps it only when change succeeds.
func (collaborations collaborations) change(workItem string, change func(*workItemCollaboration) error) error {
	collaborations.store.mutex.Lock()
	defer collaborations.store.mutex.Unlock()
	stored, found := collaborations.store.collaborations[workItem]
	if !found {
		return fmt.Errorf("Work Item %s: %w", workItem, errNotOpen)
	}
	next := *stored
	next.state = cloneState(stored.state)
	if err := change(&next); err != nil {
		return err
	}
	collaborations.store.collaborations[workItem] = &next
	return nil
}

// fenced applies change to the collaboration of the Work Item of the live
// Turn of fence while fence validates, under the same lock: the memory
// execution platform's authority lives in the same process.
func (collaborations collaborations) fenced(ctx context.Context, fence execution.AuthorityFence, workItem string, change func(*workItemCollaboration, execution.Key) error) error {
	if fence == nil {
		return fmt.Errorf("a fenced collaboration record needs a fence: %w", repository.ErrInvalid)
	}
	return collaborations.change(workItem, func(collaboration *workItemCollaboration) error {
		if err := fence.Validate(ctx); err != nil {
			return err
		}
		return change(collaboration, fence.Authority().Key)
	})
}

func (collaborations collaborations) read(workItem string) (collaboration.State, bool) {
	collaborations.store.mutex.Lock()
	defer collaborations.store.mutex.Unlock()
	stored, found := collaborations.store.collaborations[workItem]
	if !found {
		return collaboration.State{}, false
	}
	return cloneState(stored.state), true
}

func (collaborations collaborations) Retire(_ context.Context, workItem string) error {
	collaborations.store.mutex.Lock()
	defer collaborations.store.mutex.Unlock()
	stored, found := collaborations.store.collaborations[workItem]
	if !found {
		return nil
	}
	next := *stored
	next.state = cloneState(stored.state)
	if next.state.Retire() {
		collaborations.store.collaborations[workItem] = &next
	}
	return nil
}

func (collaborations collaborations) Open(_ context.Context, workItem string, channel repository.CollaborationChannel) error {
	if workItem == "" || !channel.Valid() {
		return fmt.Errorf("the collaboration channel %+v of Work Item %q lacks its provider or key: %w", channel, workItem, repository.ErrInvalid)
	}
	collaborations.store.mutex.Lock()
	defer collaborations.store.mutex.Unlock()
	if stored, found := collaborations.store.collaborations[workItem]; found {
		if stored.channel != channel {
			return fmt.Errorf("Work Item %s collaboration is bound to another channel: %w", workItem, repository.ErrInvalid)
		}
		return nil
	}
	for other, stored := range collaborations.store.collaborations {
		if stored.channel == channel {
			return fmt.Errorf("the channel's collaboration belongs to Work Item %s: %w", other, repository.ErrInvalid)
		}
	}
	collaborations.store.collaborations[workItem] = &workItemCollaboration{channel: channel}
	return nil
}

func (collaborations collaborations) Get(_ context.Context, workItem string) (collaboration.State, error) {
	state, _ := collaborations.read(workItem)
	return state, nil
}

func (collaborations collaborations) Prepare(_ context.Context, workItem, participant, turn string, lineage ...string) (map[string]json.RawMessage, error) {
	if participant == "" || turn == "" {
		return nil, collaboration.ErrInvalid
	}
	var projection map[string]json.RawMessage
	err := collaborations.change(workItem, func(stored *workItemCollaboration) error {
		state := &stored.state
		state.Prepare(participant, turn, lineage...)
		projection = state.Project(participant, turn)
		var manifest collaboration.Projection
		if err := json.Unmarshal(projection["collaboration_projection"], &manifest); err != nil {
			return err
		}
		for index := range state.Preparations {
			prepared := &state.Preparations[index]
			if prepared.TurnID != turn || prepared.ParticipantID != participant {
				continue
			}
			if prepared.Counts == nil {
				prepared.Counts = manifest.Counts
			}
			manifest.Counts = prepared.Counts
		}
		encoded, err := json.Marshal(manifest)
		projection["collaboration_projection"] = encoded
		return err
	})
	return projection, err
}

func (collaborations collaborations) Record(_ context.Context, workItem, participant, turn, collection string, index, offset int) (collaboration.RecordPage, error) {
	state, _ := collaborations.read(workItem)
	preparation := slices.IndexFunc(state.Preparations, func(prepared collaboration.Preparation) bool {
		return prepared.ParticipantID == participant && prepared.TurnID == turn
	})
	if preparation < 0 {
		return collaboration.RecordPage{}, collaboration.ErrInvalid
	}
	limit, counted := state.Preparations[preparation].Counts[collection]
	records := state.Records(participant, turn, collection)
	if !counted || index < 0 || index >= limit || index >= len(records) {
		return collaboration.RecordPage{}, collaboration.ErrInvalid
	}
	return collaboration.PageRecord(records[index], limit, index, offset)
}

func (collaborations collaborations) Request(ctx context.Context, fence execution.AuthorityFence, workItem, operation, introduction string, questions []collaboration.Question, preflight func(collaboration.Round) error) (collaboration.Round, error) {
	var round collaboration.Round
	var rejection *collaboration.RequestValidationError
	err := collaborations.fenced(ctx, fence, workItem, func(stored *workItemCollaboration, key execution.Key) error {
		state := &stored.state
		for _, prior := range state.RequestRejections {
			if prior.OperationID == operation && prior.ParticipantID == key.AssignmentID && prior.TurnID == key.AgentTurnID && prior.ExecutionEpoch == key.ExecutionEpoch {
				recorded := prior.Validation
				rejection = &recorded
				return nil
			}
		}
		id := "R" + operation
		if index := slices.IndexFunc(state.Rounds, func(recorded collaboration.Round) bool { return recorded.ID == id }); index >= 0 {
			round = state.Rounds[index].Clone()
			return nil
		}
		unsettled := slices.ContainsFunc(state.Rounds, func(prior collaboration.Round) bool { return !prior.Published && !prior.PublicationFailed })
		cannotPause, err := collaborations.cannotPause(workItem, key.AssignmentID)
		if err != nil {
			return err
		}
		switch {
		case cannotPause:
			err = &collaboration.RequestValidationError{Code: collaboration.StageCannotPause}
		case unsettled:
			err = &collaboration.RequestValidationError{Code: "earlier_publication_unsettled"}
		case len(questions) > maximumQuestions:
			err = &collaboration.RequestValidationError{Code: "question_limit_exceeded"}
		default:
			round, err = state.Request(id, key.AssignmentID, key.AgentTurnID, "", questions)
		}
		if err != nil {
			if !errors.As(err, &rejection) {
				return err
			}
			state.RequestRejections = append(state.RequestRejections, collaboration.RequestRejection{
				OperationID: operation, ParticipantID: key.AssignmentID, TurnID: key.AgentTurnID, ExecutionEpoch: key.ExecutionEpoch, Validation: *rejection,
			})
			return nil
		}
		round.Introduction = introduction
		state.Rounds[len(state.Rounds)-1] = round.Clone()
		if preflight != nil {
			return preflight(round)
		}
		return nil
	})
	if err != nil {
		return collaboration.Round{}, err
	}
	if rejection != nil {
		return collaboration.Round{}, rejection
	}
	return round, nil
}

func (collaborations collaborations) ConfirmPublication(_ context.Context, workItem, round string, source collaboration.Source) error {
	return collaborations.change(workItem, func(stored *workItemCollaboration) error { return stored.state.Publish(round, source) })
}

func (collaborations collaborations) SaveArtifact(ctx context.Context, fence execution.AuthorityFence, workItem, id string, artifact collaboration.RenderedPublication) error {
	return collaborations.fenced(ctx, fence, workItem, func(stored *workItemCollaboration, key execution.Key) error {
		for index := range stored.state.Rounds {
			round := &stored.state.Rounds[index]
			if round.ID != id || round.TurnID != key.AgentTurnID || round.ParticipantID != key.AssignmentID || round.PublicationFailed {
				continue
			}
			if artifact.Body == "" || artifact.Marker == "" {
				return collaboration.ErrInvalid
			}
			if round.Artifact != nil && *round.Artifact != artifact {
				return fmt.Errorf("round %s already saved another artifact: %w", id, repository.ErrInvalid)
			}
			round.Artifact = &artifact
			return nil
		}
		return collaboration.ErrInvalid
	})
}

func (collaborations collaborations) Resolve(ctx context.Context, fence execution.AuthorityFence, workItem, operation, round string, resolutions []collaboration.Resolution) error {
	if operation == "" || len(resolutions) == 0 {
		return collaboration.ErrInvalid
	}
	var rejection *collaboration.ResolutionValidationError
	err := collaborations.fenced(ctx, fence, workItem, func(stored *workItemCollaboration, key execution.Key) error {
		state := &stored.state
		bound := slices.Clone(resolutions)
		for index := range bound {
			bound[index].OriginOperationID = operation
		}
		if slices.ContainsFunc(state.Rounds, func(recorded collaboration.Round) bool {
			return recorded.ID == round && recorded.HasResolutionEffect(operation, resolutions)
		}) {
			return nil
		}
		for _, prior := range state.ResolutionRejections {
			if prior.OperationID == operation && prior.ParticipantID == key.AssignmentID {
				recorded := prior.Validation
				rejection = &recorded
				return nil
			}
		}
		if err := state.Resolve(round, key.AgentTurnID, bound); err != nil {
			if !errors.Is(err, collaboration.ErrInvalid) {
				return err
			}
			rejection = &collaboration.ResolutionValidationError{Code: "invalid_resolution"}
			var detail *collaboration.ResolutionValidationError
			if errors.As(err, &detail) {
				rejection = detail
			}
			state.ResolutionRejections = append(state.ResolutionRejections, collaboration.ResolutionRejection{OperationID: operation, ParticipantID: key.AssignmentID, Validation: *rejection})
		}
		return nil
	})
	if err != nil {
		return err
	}
	if rejection != nil {
		return rejection
	}
	return nil
}

func (collaborations collaborations) Assess(ctx context.Context, fence execution.AuthorityFence, workItem, operation string, assessments []collaboration.Assessment) error {
	return collaborations.fenced(ctx, fence, workItem, func(stored *workItemCollaboration, key execution.Key) error {
		if stored.state.HasAssessmentEffect(operation, assessments) {
			return nil
		}
		return stored.state.Assess(operation, key.AssignmentID, key.AgentTurnID, assessments)
	})
}

func (collaborations collaborations) GetClarificationRound(_ context.Context, workItem, round string) (collaboration.Round, error) {
	state, _ := collaborations.read(workItem)
	if index := slices.IndexFunc(state.Rounds, func(recorded collaboration.Round) bool { return recorded.ID == round }); index >= 0 {
		return state.Rounds[index], nil
	}
	return collaboration.Round{}, collaboration.ErrInvalid
}

func (collaborations collaborations) GetRequestRejection(_ context.Context, workItem, participant, turn string, epoch int64, operation string) (*collaboration.RequestValidationError, error) {
	state, _ := collaborations.read(workItem)
	for _, rejection := range state.RequestRejections {
		if rejection.OperationID == operation && rejection.ParticipantID == participant && rejection.TurnID == turn && rejection.ExecutionEpoch == epoch {
			recorded := rejection.Validation
			return &recorded, nil
		}
	}
	return nil, nil
}

// ReconcileClarificationNonPublication proves nothing: the memory platform
// keeps no stopped-Turn evidence, so an unresolved request stays on
// exact-artifact reconciliation.
func (collaborations collaborations) ReconcileClarificationNonPublication(context.Context, string, string, string) (bool, error) {
	return false, nil
}

func (collaborations collaborations) GetResolutionRejection(_ context.Context, workItem, participant, operation string) (*collaboration.ResolutionValidationError, error) {
	state, _ := collaborations.read(workItem)
	for _, rejection := range state.ResolutionRejections {
		if rejection.OperationID == operation && rejection.ParticipantID == participant {
			recorded := rejection.Validation
			return &recorded, nil
		}
	}
	return nil, nil
}

func (collaborations collaborations) HasHumanInputAssessmentEffect(_ context.Context, workItem, operation, participant string, assessments []collaboration.Assessment) (bool, error) {
	state, _ := collaborations.read(workItem)
	for _, assessment := range assessments {
		if !slices.ContainsFunc(state.Inputs, func(input collaboration.Input) bool {
			return input.ID == assessment.InputID && input.ParticipantID == participant
		}) {
			return false, nil
		}
	}
	return state.HasAssessmentEffect(operation, assessments), nil
}

func (collaborations collaborations) FindCollaborationWorkItem(_ context.Context, channel repository.CollaborationChannel) (string, error) {
	collaborations.store.mutex.Lock()
	defer collaborations.store.mutex.Unlock()
	for workItem, stored := range collaborations.store.collaborations {
		if stored.channel == channel {
			return workItem, nil
		}
	}
	return "", nil
}

// cannotPause reports whether participant's ACTIVE activation runs a Stage
// that cannot pause for human input (repository.WorkItem.CannotPause).
// The caller holds the store's lock.
func (collaborations collaborations) cannotPause(workItem, participant string) (bool, error) {
	item, found := collaborations.store.workItems[workItem]
	if !found {
		return false, nil
	}
	attempt, active := item.ActiveAttempt()
	if !active {
		return false, nil
	}
	restored, err := definition.Restore(attempt.Definition, collaborations.store.snapshots[attempt.Definition])
	if err != nil {
		return false, fmt.Errorf("restore the Definition of Work Item %s: %w", workItem, err)
	}
	return item.CannotPause(restored, participant), nil
}

// AdmitHumanInput admits one human input into the Work Item's collaboration
// by its HumanInputRoute, under the store's lock: without an ACTIVE Attempt
// it records nothing and returns the zero Receipt. An accepted input
// advances the Work Item's revision.
func (collaborations collaborations) AdmitHumanInput(_ context.Context, input collaboration.HumanInput) (collaboration.Receipt, error) {
	var receipt collaboration.Receipt
	err := collaborations.change(input.WorkItemID, func(stored *workItemCollaboration) error {
		item, found := collaborations.store.workItems[input.WorkItemID]
		if !found {
			return nil
		}
		attempt, active := item.ActiveAttempt()
		if !active {
			return nil
		}
		restored, err := definition.Restore(attempt.Definition, collaborations.store.snapshots[attempt.Definition])
		if err != nil {
			return fmt.Errorf("restore the Definition of Work Item %s: %w", input.WorkItemID, err)
		}
		route := item.HumanInputRoute(restored)
		stored.inputs++
		id := uuid.NewSHA1(uuid.NameSpaceURL, fmt.Appendf(nil, "omnigrex:work-item:%s:input:%d", input.WorkItemID, stored.inputs))
		receipt = stored.state.Accept("A"+id.String(), input.Command, collaboration.Admission{
			SourceSequence: input.SourceSequence, Active: true,
			ParticipantID: route.Running, Refusal: route.Refusal, RoundsRetired: route.RoundsRetired, Routed: true, Actor: input.Actor, Source: input.Source, At: input.At,
			TriggerCommands: input.TriggerCommands, Repeatable: input.Repeatable,
		})
		if receipt.ResponseID != "" {
			item.Revision++
			collaborations.store.workItems[input.WorkItemID] = item
		}
		return nil
	})
	return receipt, err
}

func (collaborations collaborations) ReserveCollaborationReceipt(_ context.Context, workItem, id string, artifact collaboration.RenderedPublication) (collaboration.RenderedPublication, uint64, error) {
	var reserved collaboration.RenderedPublication
	var attempt uint64
	err := collaborations.change(workItem, func(stored *workItemCollaboration) error {
		index := slices.IndexFunc(stored.state.Receipts, func(receipt collaboration.Receipt) bool { return receipt.ID == id })
		if index < 0 {
			return collaboration.ErrInvalid
		}
		receipt := &stored.state.Receipts[index]
		if receipt.Artifact != nil && !receipt.PublicationRejected {
			reserved = *receipt.Artifact
			return nil
		}
		if artifact.Body == "" || artifact.Marker == "" {
			return collaboration.ErrInvalid
		}
		if receipt.Artifact == nil {
			receipt.Artifact = &artifact
		}
		receipt.PublicationAttempt++
		receipt.PublicationRejected = false
		reserved, attempt = *receipt.Artifact, receipt.PublicationAttempt
		return nil
	})
	return reserved, attempt, err
}

func (collaborations collaborations) RejectCollaborationReceipt(_ context.Context, workItem, id string, attempt uint64) error {
	return collaborations.change(workItem, func(stored *workItemCollaboration) error {
		index := slices.IndexFunc(stored.state.Receipts, func(receipt collaboration.Receipt) bool { return receipt.ID == id })
		if index < 0 || attempt == 0 || stored.state.Receipts[index].Artifact == nil || stored.state.Receipts[index].PublicationAttempt != attempt {
			return collaboration.ErrInvalid
		}
		stored.state.Receipts[index].PublicationRejected = true
		return nil
	})
}

// cloneState returns a deep copy of state, so a failed change leaves the
// stored state as it was.
func cloneState(state collaboration.State) collaboration.State {
	encoded, err := json.Marshal(state)
	if err != nil {
		panic(fmt.Sprintf("memory: encode the collaboration state: %v", err))
	}
	var cloned collaboration.State
	if err := json.Unmarshal(encoded, &cloned); err != nil {
		panic(fmt.Sprintf("memory: decode the collaboration state: %v", err))
	}
	return cloned
}
