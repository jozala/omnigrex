package coordinator

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jozala/omnigrex/internal/agentinstructions"
	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/completestage"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/profilelaunch"
	"github.com/jozala/omnigrex/internal/repoenvironment"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/runtime/session"
	"github.com/jozala/omnigrex/internal/runtime/turnlaunch"
	"github.com/jozala/omnigrex/internal/startuptiming"
	"github.com/jozala/omnigrex/internal/stepbudget"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// Turn is the logical intent of one agent Stage Turn request: references to
// the Work Item, its repository and Linked Issue, its Attempt and
// activation, the Stage with its Agent Profile and Role, the Stage's inputs
// with what the activation's trigger supplied to them, the Change Proposal
// and the triggering event the Turn works on, if any, the human answers that ended
// the wait the Turn continues, if it continues one, and the step budget
// resolved when the Turn was requested. Every content the Turn launches with is read
// from these references at launch; the budget is fixed in the request, so a
// changed operator fallback never changes an admitted Turn. The intent
// derives from the Work Item's durable state, the immutable content of the
// Attempt's commit, and the Change Proposal head frozen with the request,
// so a submission retried after a restart requests the same Turn: what the
// provider may report changed in the meantime, such as the branches of the
// Change Proposal, is read at launch. Only a Change Proposal that the
// request adopted is read again on a retry, at the frozen head
// (freezeGrant). The intent names the Work Item's Change Proposal only by
// the provider's opaque reference (plan section 3.14).
//
// The Stage inputs split the same way (Q17, LL5). Frozen in the intent are
// TriggerInput, what the trigger supplied, such as a command's text, and
// Handoff, the Human Handoff that a resume ended. Read when the prompt is
// rendered at Refresh are the stored Work Item with its conversation, of which
// the resume context is what humans wrote since that Human Handoff, and, with
// the launch's credential, the review with its inline comments, so the prompt
// shows them as they are when the Turn starts.
type Turn struct {
	WorkItem   string `json:"work_item"`
	Workflow   string `json:"workflow"`
	Attempt    int    `json:"attempt"`
	Activation string `json:"activation"`
	Stage      string `json:"stage"`
	Profile    string `json:"profile"`
	// ProfileSHA256 is the lowercase hex SHA-256 of the Agent Profile
	// file's bytes at the Attempt's commit, the provenance of the Profile
	// the Turn ran (LL7, decision 0090).
	ProfileSHA256 string `json:"profile_sha256"`
	// ProviderAuthEntitled is the explicit entitlement of the Profile's
	// model to the deployment's runtime provider authentication, which the
	// platform checks before launch and the gateway before it hands the
	// Turn's runtime a credential.
	ProviderAuthEntitled bool    `json:"provider_auth_entitled,omitempty"`
	Role                 role.ID `json:"role"`
	// Number, RepositoryID, and Issue name the Work Item (UI-Q2), its
	// repository, and its Linked Issue there. The repository's owner and
	// name can change before a retried submission, so the coordinator reads
	// them when the Turn needs them (application.workItem).
	Number       int64                  `json:"number"`
	RepositoryID int64                  `json:"repository_id"`
	Issue        repository.LinkedIssue `json:"issue"`
	// Inputs are the Stage's inputs in their Definition order (Q17), with
	// their options and literal texts.
	Inputs []TurnInput `json:"inputs"`
	// TriggerInput is the provider's record of what the activation's
	// trigger supplied to the inputs, frozen with its request, or what the
	// trigger of the activation that a resume restarted supplied (Q11,
	// repository.Activation.TriggerInput); nil for none.
	TriggerInput json.RawMessage `json:"trigger_input,omitempty"`
	// ChangeProposal is the Work Item's Change Proposal at the revision
	// that the activation's request carries, when it carries one: the head
	// that the triggering event's outcome verified, the reviewed commit or
	// the pushed head of a human trigger, or the head when a resume started
	// the activation (Q17, Q20).
	ChangeProposal *TurnChangeProposal `json:"change_proposal,omitempty"`
	// Event is the triggering event when an action emitted it (Q17).
	Event *TurnEvent `json:"event,omitempty"`
	// Answers are the accepted human inputs that ended the wait of the
	// activation which the Turn continues (decision 0055), in acceptance
	// order; none for the activation's first Turn.
	Answers []TurnAnswer `json:"answers,omitempty"`
	// StepBudget is the Agent Profile's max_steps, or the operator's
	// fallback when the Profile omits it.
	StepBudget stepbudget.Limit `json:"step_budget"`
	// Handoff is the Human Handoff record of the Attempt that a resume
	// resumed, for the first agent Turn since that resume and its retries,
	// whose prompt reports what humans wrote since (LL5, UI-Q40). When the
	// Turn's Participant is a new identity whose fresh Agent Session
	// holds none of the interrupted work (decision 8 of the V5 tests), the
	// Turn also receives the Change Proposal, whatever its Stage's inputs.
	Handoff *TurnHandoff `json:"handoff,omitempty"`
}

// TurnInput is one input of a Turn's Stage (Q17): its source, or
// definition.InputLiteral with the literal text, its prefix, and whether
// it is optional.
type TurnInput struct {
	Source   string `json:"source"`
	Prefix   string `json:"prefix,omitempty"`
	Optional bool   `json:"optional,omitempty"`
	Literal  string `json:"literal,omitempty"`
}

// turnInputsOf are the inputs of stage as a Turn's intent records them.
func turnInputsOf(stage definition.Stage) []TurnInput {
	inputs := []TurnInput{}
	for _, input := range stage.InputItems() {
		inputs = append(inputs, TurnInput(input))
	}
	return inputs
}

// sources are the input sources of the Turn's Stage.
func (turn Turn) sources() []string {
	sources := make([]string, 0, len(turn.Inputs))
	for _, input := range turn.Inputs {
		sources = append(sources, input.Source)
	}
	return sources
}

// TurnHandoff is the Human Handoff record of an earlier Attempt: its
// number, its cause, and its detail (Q12), with whether the resumed Turn runs
// on a new Agent Session. When the Work Item was resumed from an earlier Human
// Handoff too and no agent ran since, Since is the number of the first such
// Attempt. Later marks a Turn of a Stage after the resumed one, which ran no
// agent.
type TurnHandoff struct {
	Attempt    int    `json:"attempt"`
	Cause      string `json:"cause"`
	Detail     string `json:"detail"`
	NewSession bool   `json:"new_session,omitempty"`
	Since      int    `json:"since,omitempty"`
	Later      bool   `json:"later,omitempty"`
}

// named names the Human Handoff since which the prompt reports what humans
// wrote.
func (handoff TurnHandoff) named() string {
	if handoff.Since == 0 {
		return "the Human Handoff"
	}
	return fmt.Sprintf("the Human Handoff of Attempt %d", handoff.Since)
}

// TurnChangeProposal is the Work Item's Change Proposal a Turn works on:
// the provider's opaque reference of it, the association's or, for a Change
// Proposal the Turn adopted because the Work Item associated none, the
// reference of the read that adopted it, with what that reference records,
// which a declaration that publishes it associates (decision D2, V5 r4 K1),
// and the verified head the Turn checks out and reviews.
type TurnChangeProposal struct {
	Reference json.RawMessage `json:"reference"`
	Head      string          `json:"head"`
}

// TurnEvent is the event that triggered a Turn's activation: its name, its
// source Stage, the Change Proposal head it carries, if any, and its
// payload.
type TurnEvent struct {
	Name        string          `json:"name"`
	SourceStage string          `json:"source_stage"`
	Revision    string          `json:"revision,omitempty"`
	Payload     json.RawMessage `json:"payload,omitempty"`
}

// TurnAnswer is one accepted human input that ended a wait: its short
// reference (decision 0062, such as A1) and the integration's identity of its
// source, such as the Issue comment's ID.
type TurnAnswer struct {
	Reference string `json:"reference"`
	Source    string `json:"source"`
}

// DecodeTurn decodes the intent of a Turn request the coordinator submitted.
func DecodeTurn(intent json.RawMessage) (Turn, error) {
	var turn Turn
	if err := json.Unmarshal(intent, &turn); err != nil || turn.WorkItem == "" || turn.Activation == "" || turn.Profile == "" || turn.Attempt <= 0 {
		return Turn{}, fmt.Errorf("the Turn request intent %s is not a coordinator Turn", intent)
	}
	return turn, nil
}

// requests reports whether requestID is a Turn request of the activation:
// its first, named by the activation's own ID, or a continuation, the
// activation's ID followed by "." and the continuation's ordinal, or a
// retry of either (repository.RetryRequest).
func (turn Turn) requests(requestID string) bool {
	requestID = repository.RetriedRequest(requestID)
	if requestID == turn.Activation {
		return true
	}
	ordinal, continued := strings.CutPrefix(requestID, turn.Activation+".")
	return continued && ordinal != "" && strings.Trim(ordinal, "0123456789") == "" && ordinal[0] != '0'
}

// activationState is an Attempt's Definition and one of its activations.
type activationState struct {
	item       repository.WorkItem
	attempt    *repository.Attempt
	activation *repository.Activation
	definition definition.Definition
	stage      definition.Stage
}

// activation reads the Work Item and resolves one activation with its
// Stage from the Attempt's Definition snapshot (Q8).
func (coordinator *Coordinator) activation(ctx context.Context, workItem string, match func(repository.Activation) bool) (activationState, error) {
	item, err := coordinator.config.Repositories.WorkItems.Get(ctx, workItem)
	if err != nil {
		return activationState{}, fmt.Errorf("read Work Item %s: %w", workItem, err)
	}
	for attemptIndex := range item.Attempts {
		attempt := &item.Attempts[attemptIndex]
		for activationIndex := range attempt.Activations {
			activation := &attempt.Activations[activationIndex]
			if !match(*activation) {
				continue
			}
			restored, err := coordinator.restore(ctx, attempt.Definition)
			if err != nil {
				return activationState{}, err
			}
			stage, found := restored.Stage(activation.Stage)
			if !found {
				return activationState{}, fmt.Errorf("the Definition snapshot of Work Item %s Attempt %d has no Stage %s", workItem, attempt.Number, activation.Stage)
			}
			return activationState{item: item, attempt: attempt, activation: activation, definition: restored, stage: stage}, nil
		}
	}
	return activationState{}, fmt.Errorf("work Item %s has no such activation: %w", workItem, repository.ErrNotFound)
}

func (coordinator *Coordinator) restore(ctx context.Context, hash string) (definition.Definition, error) {
	snapshot, err := coordinator.config.Repositories.Snapshots.Get(ctx, hash)
	if err != nil {
		return definition.Definition{}, fmt.Errorf("read Definition snapshot %s: %w", hash, err)
	}
	return definition.Restore(snapshot.Hash, snapshot.Canonical)
}

// profile reads an Agent Profile at the exact commit of an Attempt's
// Definition (Q19).
func (coordinator *Coordinator) profile(ctx context.Context, content definition.Content, commit, name string) (agentprofile.Profile, role.Policy, error) {
	profiles, err := coordinator.profiles.Profiles(ctx, content, commit)
	if err != nil {
		return agentprofile.Profile{}, role.Policy{}, fmt.Errorf("load the Agent Profiles at %s: %w", commit, err)
	}
	profile, found := profiles[agentprofile.Name(name)]
	if !found {
		return agentprofile.Profile{}, role.Policy{}, fmt.Errorf("the Agent Profile %s is missing at %s", name, commit)
	}
	policy, found := coordinator.config.Policies.Lookup(profile.Role())
	if !found {
		return agentprofile.Profile{}, role.Policy{}, fmt.Errorf("the current Role Policy has no Role %s", profile.Role())
	}
	return profile, policy, nil
}

// timedSubmit buffers only timing metadata until acceptance supplies the Turn ID.
// A rejected submission has no Turn ID; its request ID still identifies the try.
func (coordinator *Coordinator) timedSubmit(ctx context.Context, item repository.WorkItem, effect repository.Effect) (err error) {
	steps := startuptiming.New(ctx, coordinator.config.Logger, "coordinator_submit")
	var accepted turnexecution.TurnAcceptance
	requestID := ""
	if activation := findActivation(&item, effect.Activation); activation != nil {
		requestID = activation.TurnRequestID
	}
	defer func() {
		timingErr := err
		if errors.Is(timingErr, errNothingSubmitted) {
			timingErr = nil
		}
		steps.Finish(&timingErr, "agent_turn_id", accepted.AgentTurnID, "turn_request_id", requestID)
	}()
	steps.Next("provider_reads")
	reads, err := coordinator.reads(ctx, "", coordinator.referenceOf(item))
	if err != nil {
		return err
	}
	return coordinator.submit(ctx, reads, item, effect, steps, &accepted)
}

// submit opens the Work Item's collaboration on the channel its provider names
// for its subject, provisions the Session, and submits the current Turn request
// of the active activation of a submit_turn effect, with the step budget
// fallback the effect recorded, the tool grant frozen on the activation, and
// the answers of the wait the request continues; an activation that waits
// submits nothing, and neither does one that ended, which is
// errNothingSubmitted unless its agent declared an outcome, in a Turn whose
// acceptance was not recorded. All are idempotent, and the request derives only
// from durable state, so a submission retried after a lost response or a
// restart submits the Turn once, even when a binary upgrade changed the Role
// Policy in between. A continuation is a new Turn request of the same
// activation, <activation>.<n>, which no activation identity equals, so it
// never collides with a resubmission of an earlier request, and it requests the
// grant frozen at the activation's first submission.
func (coordinator *Coordinator) submit(ctx context.Context, reads integration.Reads, item repository.WorkItem, effect repository.Effect, steps *startuptiming.Sequence, accepted *turnexecution.TurnAcceptance) error {
	steps.Next("activation")
	fallback, err := stepbudget.Parse(effect.Value)
	if err != nil {
		return fmt.Errorf("effect %s records no step budget fallback: %w", effect.ID, err)
	}
	state, err := coordinator.activation(ctx, item.ID, func(activation repository.Activation) bool { return activation.ID == effect.Activation })
	if err != nil {
		return err
	}
	if state.activation.State != repository.ActivationActive {
		if state.activation.Outcome == "" {
			return errNothingSubmitted
		}
		return nil
	}
	if _, waiting := state.item.Waiting(state.activation.ID); waiting {
		return nil
	}
	participantIndex := slices.IndexFunc(state.item.Participants, func(participant repository.Participant) bool { return participant.ID == state.activation.Participant })
	if participantIndex < 0 {
		return fmt.Errorf("work Item %s has no Participant %s", state.item.ID, state.activation.Participant)
	}
	participant := state.item.Participants[participantIndex]
	steps.Next("profile")
	profile, policy, err := coordinator.profile(ctx, reads, state.attempt.SourceCommit, participant.Profile)
	if err != nil {
		return err
	}
	// The repository environment is read only when it is needed: to bind
	// the Participant at its first submission in the Attempt, or to
	// provision a Session the platform does not hold yet. Continuations,
	// retries, and later activations of a Participant bound in the Attempt
	// read nothing more.
	commit := state.attempt.SourceCommit
	var environment *repoenvironment.Definition
	environmentRead := false
	readEnvironment := func(ctx context.Context) (*repoenvironment.Definition, error) {
		if environmentRead {
			return environment, nil
		}
		read, err := coordinator.profiles.Environment(ctx, reads, commit)
		if errors.Is(err, repoenvironment.ErrInvalid) {
			return nil, fmt.Errorf("%w: the repository environment %s at %s: %w", errPermanent, repoenvironment.Path, commit, err)
		}
		if err != nil {
			return nil, fmt.Errorf("load the repository environment at %s: %w", commit, err)
		}
		environment, environmentRead = read, true
		return environment, nil
	}
	steps.Next("participant_binding")
	if state.activation.Capabilities == nil && !boundInAttempt(*state.attempt, participant, state.activation.ID) {
		environment, err := readEnvironment(ctx)
		if err != nil {
			return err
		}
		rebound, err := coordinator.bindParticipant(ctx, state.item.ID, state.activation.ID, runtimeBinding(profile, environment))
		if err != nil {
			return err
		}
		if rebound {
			if state, err = coordinator.activation(ctx, item.ID, func(activation repository.Activation) bool { return activation.ID == effect.Activation }); err != nil {
				return err
			}
		}
		participant, _ = state.item.Participant(participant.Profile)
	}
	steps.Next("turn_intent")
	turn := Turn{
		WorkItem: state.item.ID, Workflow: state.item.Workflow, Attempt: state.attempt.Number, Activation: state.activation.ID,
		Stage: state.stage.Name(), Profile: string(profile.Name()), ProfileSHA256: profile.ContentHash(), Role: profile.Role(),
		ProviderAuthEntitled: profile.ProviderAuthEntitled(),
		Number:               state.item.Number, RepositoryID: state.item.Repository.ID, Issue: coordinator.issueOf(state.item),
		Inputs: turnInputsOf(state.stage), TriggerInput: slices.Clone(state.activation.TriggerInput),
		StepBudget: stepbudget.Resolve(profile.MaxSteps(), fallback),
	}
	for _, wait := range state.item.Waits {
		if wait.Activation == state.activation.ID && wait.Continuation == repository.RetriedRequest(state.activation.TurnRequestID) {
			for _, answer := range wait.Answers {
				turn.Answers = append(turn.Answers, TurnAnswer(answer))
			}
		}
	}
	steps.Next("freeze_grant")
	frozen, err := coordinator.freezeGrant(ctx, reads, state.item.ID, state.activation.TurnRequestID, turn, policy.MCPTools)
	if err != nil {
		return err
	}
	steps.Next("turn_inputs")
	if err := coordinator.turnInputs(ctx, reads, state, frozen, &turn); err != nil {
		return err
	}
	steps.Next("open_collaboration")
	if err := coordinator.openCollaboration(ctx, state.item); err != nil {
		return err
	}
	steps.Next("provision_session")
	if err := coordinator.config.Sessions.ProvisionSession(ctx, ParticipantSession{
		WorkItem: state.item.ID, Participant: participant.ID, Session: participant.SessionID, Environment: readEnvironment,
	}); err != nil {
		return fmt.Errorf("provision the Agent Session of Participant %s: %w", participant.ID, err)
	}
	steps.Next("encode_request")
	intent, err := json.Marshal(turn)
	if err != nil {
		return err
	}
	// A retry names the request it retries directly, so its Turn
	// continues the operation lineage of the failed Turn (Q11).
	request := turnexecution.TurnRequest{
		ID: state.activation.TurnRequestID, SessionID: participant.SessionID, Intent: intent,
		Capabilities: frozen.grant, Route: coordinator.config.Route, RetryOf: repository.PreviousRequest(state.activation.TurnRequestID),
	}
	steps.Next("submit_request")
	*accepted, err = coordinator.config.Turns.Submit(ctx, request)
	if errors.Is(err, turnexecution.ErrTurnRequestConflict) && effect.Tries > 1 && state.item.Issue.ID != 0 {
		// The Work Item may have got its Linked Issue, which never changes, or
		// GitHub collaboration was turned off or on, after an earlier
		// try whose response was lost: the Turn that was accepted then has the
		// other of the Linked Issue and none.
		if turn.Issue.ID == 0 {
			turn.Issue = state.item.Issue
		} else {
			turn.Issue = repository.LinkedIssue{}
		}
		if request.Intent, err = json.Marshal(turn); err != nil {
			return err
		}
		*accepted, err = coordinator.config.Turns.Submit(ctx, request)
	}
	if err != nil {
		return fmt.Errorf("submit the Turn of activation %s: %w", state.activation.ID, err)
	}
	return nil
}

// runtimeBinding is the digest of an Agent Profile's runtime binding at a
// commit (decision 0082): its runtime and model, and the repository
// environment, if any, which together select what its Turns run on. Any
// other change of the Profile, such as its instructions, keeps the binding.
func runtimeBinding(profile agentprofile.Profile, environment *repoenvironment.Definition) string {
	// The environment is hashed in a canonical form: its requirements are a
	// sorted set, so an omitted and an empty list, and any order or
	// formatting of the file, bind alike.
	type canonicalEnvironment struct {
		Version      int      `json:"version"`
		Image        string   `json:"image"`
		Platform     string   `json:"platform"`
		Requirements []string `json:"requirements"`
	}
	binding := struct {
		Runtime     string                `json:"runtime"`
		Model       string                `json:"model"`
		Environment *canonicalEnvironment `json:"environment"`
	}{Runtime: profile.Runtime(), Model: profile.Model()}
	if environment != nil {
		requirements := make([]string, 0, len(environment.Requirements))
		for _, requirement := range environment.Requirements {
			requirements = append(requirements, string(requirement))
		}
		slices.Sort(requirements)
		requirements = slices.Compact(requirements)
		binding.Environment = &canonicalEnvironment{
			Version: environment.Version, Image: environment.Image, Platform: environment.Platform, Requirements: requirements,
		}
	}
	encoded, err := json.Marshal(binding)
	if err != nil {
		panic(fmt.Sprintf("encode a runtime binding: %v", err))
	}
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:])
}

// boundInAttempt reports whether participant, current and bound to a
// runtime binding, already ran another activation of attempt than
// activation: the binding of the Attempt's commit was then checked and
// recorded, so a later activation of it in the Attempt needs no check.
func boundInAttempt(attempt repository.Attempt, participant repository.Participant, activation string) bool {
	if !participant.Current() || participant.RuntimeBinding == "" {
		return false
	}
	return slices.ContainsFunc(attempt.Activations, func(other repository.Activation) bool {
		return other.ID != activation && other.Participant == participant.ID && other.Capabilities != nil
	})
}

// bindParticipant binds the Participant that an activation's first Turn
// submission runs to its Agent Profile's runtime binding at the Attempt's
// commit, before the Participant's Session is provisioned (decision 0082):
// a Participant records the binding of its first submission, keeps it for
// its whole life, and runs only Turns of that binding. When the binding of
// the activation's Participant differs, such as after the Profile's model
// or the repository environment changed for a new Attempt, the Participant
// is superseded, and the activation, with every other one that names it and
// was not submitted yet, runs the Profile as a new Participant with a fresh
// Agent Session, whose first Turn receives the Handoff record of the
// interrupted Attempt (resumedHandoff). All activations of an Attempt share
// its commit, so a running Attempt never switches runtime. It reports
// whether the activation's Participant changed.
func (coordinator *Coordinator) bindParticipant(ctx context.Context, workItem, activationID, binding string) (bool, error) {
	for range staleRetries {
		item, err := coordinator.config.Repositories.WorkItems.Get(ctx, workItem)
		if err != nil {
			return false, fmt.Errorf("read Work Item %s: %w", workItem, err)
		}
		activation := findActivation(&item, activationID)
		if activation == nil {
			return false, fmt.Errorf("work Item %s has no activation %s: %w", workItem, activationID, repository.ErrNotFound)
		}
		if activation.Capabilities != nil {
			return false, nil
		}
		index := slices.IndexFunc(item.Participants, func(participant repository.Participant) bool { return participant.ID == activation.Participant })
		if index < 0 {
			return false, fmt.Errorf("work Item %s has no Participant %s", workItem, activation.Participant)
		}
		running := item.Participants[index]
		if running.Current() && running.RuntimeBinding == binding {
			return false, nil
		}
		current := participantFor(&item, running.Profile)
		position := slices.IndexFunc(item.Participants, func(participant repository.Participant) bool { return participant.ID == current.ID })
		if recorded := item.Participants[position].RuntimeBinding; recorded != "" && recorded != binding {
			item.Participants[position].Superseded = true
			current = participantFor(&item, running.Profile)
			position = len(item.Participants) - 1
		}
		item.Participants[position].RuntimeBinding = binding
		for attempt := range item.Attempts {
			for other := range item.Attempts[attempt].Activations {
				pending := &item.Attempts[attempt].Activations[other]
				if pending.State == repository.ActivationEnded || pending.Capabilities != nil || pending.Participant == current.ID {
					continue
				}
				if superseded := slices.IndexFunc(item.Participants, func(participant repository.Participant) bool {
					return participant.ID == pending.Participant && participant.Profile == current.Profile && !participant.Current()
				}); superseded >= 0 {
					pending.Participant = current.ID
				}
			}
		}
		findActivation(&item, activationID).Participant = current.ID
		if _, err := coordinator.config.Repositories.WorkItems.Save(ctx, item); errors.Is(err, repository.ErrStale) {
			continue
		} else if err != nil {
			return false, fmt.Errorf("bind the Participant of activation %s: %w", activationID, err)
		}
		return current.ID != running.ID, nil
	}
	return false, fmt.Errorf("bind the Participant of activation %s: %w", activationID, repository.ErrStale)
}

// frozenRequest is what the first submission of a Turn request froze, as
// every retried submission of the request finds it again: the activation's
// tool grant, the Change Proposal head the request works on, or "" for
// none, and, for a Work Item without an association, the Change Proposal
// that the request adopted at that head (V5 r3 N3, r4 K2).
type frozenRequest struct {
	grant   []string
	head    string
	adopted json.RawMessage
}

// freezeGrant returns what an activation's Turn request froze: the tool
// grant recorded on the activation, or, before its first submission, the
// Role Policy's tools, which it records first, so that every submission of
// every Turn request of the activation, its continuations included,
// requests the grant of its first. With every Turn request's first submission
// it records the Change Proposal head the request works on (V5 r1 D6): for the
// activation's first request the revision its request carries, and
// otherwise the associated Change Proposal's head then, so a continuation
// works on the head an earlier Turn of the activation pushed; a retried
// submission of the same request reuses it. A Change Proposal that is no
// longer open is worked on by no Turn: the submission fails for good,
// which hands the Attempt off.
//
// A request of a Work Item without an association adopts the one open
// Change Proposal of the Work Item's branch (Reads.Branch), at its head
// then, which it freezes as any
// head, so its scope, its prompt, and open_pr agree (V5 r3 N3, r4 K2). The
// adopted reference carries the refs of that read, which a declaration that
// publishes it associates (V5 r4 K1). A retried submission reads the
// adoption's identity and refs again with the frozen head; if they changed
// in between, the retry is not the accepted request, and the platform
// refuses it as a conflict, which hands the Attempt off.
func (coordinator *Coordinator) freezeGrant(ctx context.Context, reads integration.Reads, workItem, requestID string, turn Turn, tools []string) (frozenRequest, error) {
	for range staleRetries {
		item, err := coordinator.config.Repositories.WorkItems.Get(ctx, workItem)
		if err != nil {
			return frozenRequest{}, fmt.Errorf("read Work Item %s: %w", workItem, err)
		}
		recorded := findActivation(&item, turn.Activation)
		if recorded == nil {
			return frozenRequest{}, fmt.Errorf("work Item %s has no activation %s: %w", workItem, turn.Activation, repository.ErrNotFound)
		}
		associated := len(item.ChangeProposal) != 0
		if recorded.Capabilities != nil && recorded.HeadRequest == repository.RetriedRequest(requestID) {
			frozen := frozenRequest{grant: slices.Clone(recorded.Capabilities), head: recorded.Head}
			if !associated && recorded.Head != "" {
				branch, err := reads.Branch(ctx)
				if err != nil {
					return frozenRequest{}, err
				}
				if frozen.adopted = branch.Adoptable; len(frozen.adopted) == 0 {
					detail, err := coordinator.config.Provider.DescribeLoss(integration.ChangeProposalLoss{
						WorkItem: coordinator.referenceOf(item), Adopted: true, Request: requestID, Head: recorded.Head,
					})
					if err != nil {
						return frozenRequest{}, err
					}
					return frozenRequest{}, changedProposalError{detail}
				}
			}
			return frozen, nil
		}
		head := ""
		var adopted json.RawMessage
		if associated {
			read, err := reads.ChangeProposal(ctx, item.ChangeProposal)
			if err != nil {
				return frozenRequest{}, err
			}
			if read.State != integration.ChangeProposalOpen {
				return frozenRequest{}, coordinator.lost(coordinator.referenceOf(item), read)
			}
			head = read.Head
		} else {
			branch, err := reads.Branch(ctx)
			if err != nil {
				return frozenRequest{}, err
			}
			if adopted = branch.Adoptable; len(adopted) != 0 {
				head = branch.Head
			}
		}
		if head != "" && recorded.Capabilities == nil && recorded.Revision != "" {
			head = recorded.Revision
		}
		if recorded.Capabilities == nil {
			recorded.Capabilities = append([]string{}, tools...)
		}
		recorded.Head, recorded.HeadRequest = head, requestID
		if _, err := coordinator.config.Repositories.WorkItems.Save(ctx, item); errors.Is(err, repository.ErrStale) {
			continue
		} else if err != nil {
			return frozenRequest{}, fmt.Errorf("record the tool grant of activation %s: %w", turn.Activation, err)
		}
		return frozenRequest{grant: slices.Clone(recorded.Capabilities), head: recorded.Head, adopted: adopted}, nil
	}
	return frozenRequest{}, fmt.Errorf("record the tool grant of activation %s: %w", turn.Activation, repository.ErrStale)
}

// lost is the failure of a Turn request whose Change Proposal is no longer
// open, as its provider describes it: a replaced Change Proposal stays a
// permanent failure of the request (V3), and a merged or closed one hands
// the Attempt off (V5 r1).
func (coordinator *Coordinator) lost(workItem integration.WorkItemReference, read integration.ChangeProposal) error {
	detail, err := coordinator.config.Provider.DescribeLoss(integration.ChangeProposalLoss{WorkItem: workItem, State: read.State, Number: read.Number})
	if err != nil {
		return err
	}
	if read.State == integration.ChangeProposalReplaced {
		return fmt.Errorf("%w: %s", errPermanent, detail)
	}
	return changedProposalError{detail}
}

// findActivation returns the activation of any Attempt of item with id, or
// nil.
func findActivation(item *repository.WorkItem, id string) *repository.Activation {
	for attempt := range item.Attempts {
		for index := range item.Attempts[attempt].Activations {
			if activation := &item.Attempts[attempt].Activations[index]; activation.ID == id {
				return activation
			}
		}
	}
	return nil
}

// turnInputs resolves the triggering event and the Change Proposal of a
// Turn: the event an action emitted, and the Change Proposal at the head
// frozen with the request (frozenRequest): the Work Item's association,
// which must still be the Change Proposal of its identity, since a replaced
// Change Proposal fails the submission for good (Q20), or else the Change
// Proposal the request adopted. Either reference carries its refs, so a
// declaration that publishes an adopted one associates it with them (V5 r4
// K1).
//
// A required Stage input that the Turn would not have fails the submission
// for good, before any Runtime Process launches, whatever its source: the
// triggering event, the Change Proposal, or a source that the activation's
// trigger input does not supply (integration.TriggerInput,
// Provider.SuppliedInputs), such as a command's text that a resume cannot give
// a Stage the Definition changed to require it. The Issue and a literal every
// activation has, and a resumed activation without an open Change Proposal
// works on none and opens one (V5 r2 E5). The first agent Turn since a resume
// from Human Handoff, and its retries, receive the Human Handoff record of the
// interrupted Attempt (resumedHandoff), on a new Participant identity marked as
// such (decision 8 of the V5 tests).
func (coordinator *Coordinator) turnInputs(ctx context.Context, reads integration.Reads, state activationState, frozen frozenRequest, turn *Turn) error {
	event, triggered := triggeringEvent(state.item, state.activation.ID)
	if triggered {
		turn.Event = &TurnEvent{Name: event.Name, SourceStage: event.SourceStage, Revision: event.Revision, Payload: event.Payload}
	}
	if resumed, first := resumedHandoff(state.item, *state.attempt, *state.activation); first && repository.RetriedRequest(state.activation.TurnRequestID) == state.activation.ID {
		// The resumed agent reads the detail without the deployment's
		// credentials, as everything outside the store does (LL3).
		attempt := state.item.Attempts[resumed.attempt-1]
		turn.Handoff = &TurnHandoff{
			Attempt: attempt.Number, Cause: string(attempt.Handoff.Cause), Detail: coordinator.redactedHandoffDetail(attempt),
			NewSession: resumed.newSession, Later: state.activation.Trigger != triggerResume,
		}
		if resumed.since != resumed.attempt {
			turn.Handoff.Since = resumed.since
		}
	}
	switch {
	case frozen.head != "" && len(state.item.ChangeProposal) != 0:
		if read, err := reads.ChangeProposal(ctx, state.item.ChangeProposal); err != nil {
			return err
		} else if read.State == integration.ChangeProposalReplaced {
			return coordinator.lost(coordinator.referenceOf(state.item), read)
		}
		turn.ChangeProposal = &TurnChangeProposal{Reference: slices.Clone(state.item.ChangeProposal), Head: frozen.head}
	case len(frozen.adopted) != 0:
		turn.ChangeProposal = &TurnChangeProposal{Reference: frozen.adopted, Head: frozen.head}
	}
	for _, input := range turn.Inputs {
		switch {
		case input.Optional || input.Source == definition.InputWorkItem || input.Source == definition.InputLiteral:
		case input.Source == definition.InputChangeProposal:
			if turn.ChangeProposal == nil && state.activation.Trigger != triggerResume {
				// A resume, which no trigger of the Stage carries, restarts
				// the Stage on the Work Item as it is: with no open Change
				// Proposal, the Turn opens one (V5 r2 E5). Otherwise no retry
				// provides the input, so the submission fails for good and
				// the Attempt moves to Human Handoff (V5 r3 F3).
				return changedProposalError{fmt.Sprintf("Activation %s has no open Change Proposal for its %s input.", state.activation.ID, input.Source)}
			}
		case input.Source == definition.InputEvent:
			if turn.Event == nil {
				return missingInput(state, input.Source)
			}
		case input.Source == definition.InputReview:
			trigger, err := integration.DecodeTriggerInput(turn.TriggerInput)
			if err != nil {
				return fmt.Errorf("%w: the trigger input of activation %s: %w", errPermanent, state.activation.ID, err)
			}
			if trigger.Review == "" {
				return missingInput(state, input.Source)
			}
		default:
			// Only the provider knows what its trigger input supplies; a
			// Stage that takes none of its sources never asks it.
			supplied, err := coordinator.config.Provider.SuppliedInputs(turn.TriggerInput)
			if err != nil {
				return fmt.Errorf("%w: the trigger input of activation %s: %w", errPermanent, state.activation.ID, err)
			}
			if !slices.Contains(supplied, input.Source) {
				return missingInput(state, input.Source)
			}
		}
	}
	return nil
}

// missingInputError is a permanent failure of a Turn submission whose
// activation lacks a required input of its Stage, which no retry supplies
// (turnInputs): the Attempt moves to Human Handoff with its detail, and
// no Turn runs.
type missingInputError struct{ detail string }

func (failure missingInputError) Error() string { return failure.detail }

func (missingInputError) Is(target error) bool { return target == errPermanent }

// missingInput is the missingInputError of the activation of state, which
// lacks the required input source.
func missingInput(state activationState, source string) missingInputError {
	return missingInputError{fmt.Sprintf(
		"Activation %s of Stage %s has no %s input, which the Stage requires and the request that started the activation did not supply, so no Turn runs. "+
			"A trigger of the Stage that supplies the %s input can restart the Stage, such as one that reactivates it from Human Handoff.",
		state.activation.ID, state.stage.Name(), source, source)}
}

// changedProposalError is a permanent failure of a Turn submission whose
// Change Proposal was closed or merged, which hands the Attempt off with
// cause CHANGE_PROPOSAL_CHANGED, as a CI gate does (V5 r1, after V4). A
// replaced Change Proposal stays an effect that FAILED (V3).
type changedProposalError struct{ detail string }

func (failure changedProposalError) Error() string { return failure.detail }

func (changedProposalError) Is(target error) bool { return target == errPermanent }

// ClaimedTurn is one claimed Turn execution as the execution platform binds
// it to the coordinator.
type ClaimedTurn struct {
	Request turnexecution.TurnRequest
	Key     execution.Key
	Runtime runtimeprofile.Binding
	// Ledger is the registration-bound mutation ledger of the execution.
	Ledger mcp.Ledger
	// Ports is the platform's capability view of Ledger, which backs the
	// publication-bound reads of the provider's MCP group, such as the
	// GitHub group's snapshot installation, review history, and replay
	// sources; nil on a platform that serves none.
	Ports mcp.TurnPorts
	// Session is a fenced read of the current durable Session.
	Session func(context.Context) (session.Record, error)
}

// BindTurn binds the trusted application hooks of one claimed Turn. The claim is
// stored by then and wrote nothing to the Work Item, so BindTurn tells the listeners
// that the Work Item does not wait for a free agent any more, also when it then
// refuses the claim.
func (coordinator *Coordinator) BindTurn(claimed ClaimedTurn) (turnexecution.TurnApplication, error) {
	turn, err := DecodeTurn(claimed.Request.Intent)
	if err != nil {
		return nil, err
	}
	coordinator.activity.changed(turn.WorkItem, nil)
	if !turn.requests(claimed.Request.ID) || claimed.Ledger == nil || claimed.Session == nil {
		return nil, fmt.Errorf("%w: the claimed Turn does not match its request", turnexecution.ErrRuntimeBinding)
	}
	return &application{coordinator: coordinator, claimed: claimed, turn: turn}, nil
}

// application is the coordinator's view of one claimed Turn.
type application struct {
	coordinator *Coordinator
	claimed     ClaimedTurn
	turn        Turn
	// secrets are the repository credentials resolved for the Turn and its
	// MCP authorization, which its agent holds, so they leave the redacted
	// copy of its declared summary (LL3).
	secrets turnSecrets

	mutex    sync.Mutex
	revision string
	branch   string
	launch   *launchState
}

// workItem reads the Turn's Work Item as its provider references it, in its
// repository by the owner and name last stored.
func (application *application) workItem(ctx context.Context) (integration.WorkItemReference, error) {
	item, err := application.coordinator.config.Repositories.WorkItems.Get(ctx, application.turn.WorkItem)
	if err != nil {
		return integration.WorkItemReference{}, fmt.Errorf("read Work Item %s: %w", application.turn.WorkItem, err)
	}
	return application.coordinator.referenceOf(item), nil
}

// turnReference is item as its provider references it, with the Linked Issue that
// it had when the Turn was requested, so that a recovery of the Turn renders
// what the Turn did.
func (coordinator *Coordinator) turnReference(turn Turn, item repository.WorkItem) integration.WorkItemReference {
	reference := coordinator.referenceOf(item)
	reference.Issue = turn.Issue
	return reference
}

// launchState is what Launch resolved for the hooks of the launch: the Work
// Item as the Turn references it, whether the merge of its Change Proposal
// closes its Linked Issue, the Agent Profile, its Role Policy, the
// Stage, and the head and base branches of the Change Proposal the Turn works
// on, if any.
type launchState struct {
	workItem         integration.WorkItemReference
	closesIssue      bool
	profile          agentprofile.Profile
	policy           role.Policy
	stage            definition.Stage
	headRef, baseRef string
	// branchHead is the head of the Work Item's branch when the Turn works
	// on no Change Proposal and the branch exists, such as after the Change
	// Proposal of earlier work was closed: the Turn works on it (V5 r2 E5),
	// with closed the numbers of the Work Item's Change Proposals from it
	// that were closed without being merged.
	branchHead string
	closed     []int64
	// reads are the provider's reads that the launch opened, with which the
	// prompt reads what its inputs inline.
	reads integration.Reads
}

func (application *application) Describe(context.Context) (turnexecution.Description, error) {
	return turnexecution.Description{Role: string(application.turn.Role), ProviderAuthEntitled: application.turn.ProviderAuthEntitled, RecordUsage: application.recordUsage}, nil
}

// Prerequisites resolves the repository of the launch through the provider.
// The request's grant,
// frozen on its activation, must still be exactly the Role's tools in the
// current Role Policy: a grant that a changed Role Policy no longer matches
// is a launch prerequisite conflict, which a retry would meet again, so it is
// never retried (Q11).
func (application *application) Prerequisites(ctx context.Context, redact func(string)) (turnexecution.Repository, error) {
	turn := application.turn
	policy, found := application.coordinator.config.Policies.Lookup(turn.Role)
	if grant := application.claimed.Request.Capabilities; !found ||
		!slices.Equal(slices.Sorted(slices.Values(grant)), slices.Sorted(slices.Values(policy.MCPTools))) {
		return turnexecution.Repository{}, fmt.Errorf("%w: the frozen grant of the Turn is not the current Role Policy of %s", turnexecution.ErrPrerequisiteConflict, turn.Role)
	}
	workItem, err := application.workItem(ctx)
	if err != nil {
		return turnexecution.Repository{}, err
	}
	repository, err := application.coordinator.config.Provider.Repository(ctx, workItem, func(secret string) {
		application.secrets.keep(secret)
		if redact != nil {
			redact(secret)
		}
	})
	if err != nil {
		return turnexecution.Repository{}, err
	}
	application.mutex.Lock()
	application.revision, application.branch = repository.DefaultRevision, repository.DefaultBranch
	application.mutex.Unlock()
	return repository, nil
}

// Launch revalidates the Turn against the Work Item: its activation must
// still be active with this request, and its Participant's Session must be
// the claimed one. It resolves the Stage from the Attempt's snapshot, the
// Agent Profile and the repository Turn configuration from the snapshot's
// commit, and the current branches of the Change Proposal the Turn works on,
// which must still be the Change Proposal of the Turn's reference.
func (application *application) Launch(ctx context.Context) (turnexecution.LaunchIntent, error) {
	coordinator, turn := application.coordinator, application.turn
	state, err := coordinator.activation(ctx, turn.WorkItem, func(activation repository.Activation) bool { return activation.ID == turn.Activation })
	if err != nil {
		return turnexecution.LaunchIntent{}, err
	}
	record, err := application.claimed.Session(ctx)
	if err != nil {
		return turnexecution.LaunchIntent{}, err
	}
	participant, found := state.item.Participant(turn.Profile)
	if state.activation.State != repository.ActivationActive || state.activation.TurnRequestID != application.claimed.Request.ID ||
		!found || participant.ID != state.activation.Participant || participant.SessionID != record.ID {
		return turnexecution.LaunchIntent{}, fmt.Errorf("%w: activation %s is no longer this Turn's", turnexecution.ErrRuntimeBinding, turn.Activation)
	}
	reads, err := coordinator.reads(ctx, "", coordinator.referenceOf(state.item))
	if err != nil {
		return turnexecution.LaunchIntent{}, err
	}
	profile, policy, err := coordinator.profile(ctx, reads, state.attempt.SourceCommit, turn.Profile)
	if err != nil {
		return turnexecution.LaunchIntent{}, err
	}
	if profile.Role() != turn.Role {
		return turnexecution.LaunchIntent{}, fmt.Errorf("%w: the Agent Profile %s no longer serves Role %s", turnexecution.ErrRuntimeBinding, turn.Profile, turn.Role)
	}
	configuration, err := coordinator.profiles.TurnConfiguration(ctx, reads, state.attempt.SourceCommit)
	if err != nil {
		return turnexecution.LaunchIntent{}, fmt.Errorf("load the Turn configuration at %s: %w", state.attempt.SourceCommit, err)
	}
	launch := &launchState{workItem: coordinator.turnReference(turn, state.item), closesIssue: state.definition.ClosesOnMerge(), profile: profile, policy: policy, stage: state.stage, reads: reads}
	if proposal := turn.ChangeProposal; proposal != nil {
		read, err := reads.ChangeProposal(ctx, proposal.Reference)
		if err != nil {
			return turnexecution.LaunchIntent{}, err
		}
		if read.State == integration.ChangeProposalReplaced {
			detail, err := coordinator.config.Provider.DescribeLoss(integration.ChangeProposalLoss{WorkItem: launch.workItem, State: read.State, Number: read.Number})
			if err != nil {
				return turnexecution.LaunchIntent{}, err
			}
			return turnexecution.LaunchIntent{}, fmt.Errorf("%w: %s", turnexecution.ErrRuntimeBinding, detail)
		}
		launch.headRef, launch.baseRef = read.HeadBranch, read.BaseBranch
	} else if launch.branchHead, launch.closed, err = existingBranch(ctx, reads); err != nil {
		return turnexecution.LaunchIntent{}, err
	}
	budget := turn.StepBudget
	configuration.StepBudget = &budget
	encoded, err := json.Marshal(configuration)
	if err != nil {
		return turnexecution.LaunchIntent{}, err
	}
	application.mutex.Lock()
	application.launch = launch
	application.mutex.Unlock()
	return turnexecution.LaunchIntent{
		Key: application.claimed.Key, Runtime: application.claimed.Runtime, SessionRuntime: application.claimed.Runtime,
		Session: record, TurnConfiguration: encoded, DiscardWorkspace: policy.DiscardWorkspace, Hooks: hooks{application: application},
	}, nil
}

func (application *application) CurrentSession(ctx context.Context) (session.Record, error) {
	return application.claimed.Session(ctx)
}

// Refresh freezes the batch of human input delivered to the Turn before its
// prompt is rendered (decision 0062): the input that the Work Item's
// collaboration accepted for the Turn's Participant and delivered to no
// earlier Turn, and, for an infrastructure retry, the batch delivered to
// the Turns of the requests it retries. Preparing the Turn again returns
// the same batch. The prompt's Stage is the activation's in the Attempt's
// Definition snapshot, so a claimed Turn's prompt renders whether or not it
// launched. From here on people see what the Turn does.
func (application *application) Refresh(ctx context.Context, _ turnexecution.PromptRefresh) (turnexecution.PromptRenderer, error) {
	turn := application.turn
	state, err := application.coordinator.activation(ctx, turn.WorkItem, func(activation repository.Activation) bool { return activation.ID == turn.Activation })
	if err != nil {
		return nil, err
	}
	key := application.claimed.Key
	if err := application.coordinator.activity.begin(ctx, key, application.claimed.Request.ID, state); err != nil {
		return nil, err
	}
	// An infrastructure retry is given the batch delivered to the Turns of
	// the requests it retries, along its RetryOf chain (V7 r4 Q1).
	lineage := []string{application.claimed.Request.ID}
	for request := repository.PreviousRequest(lineage[0]); request != ""; request = repository.PreviousRequest(request) {
		lineage = append(lineage, request)
	}
	projection, err := application.coordinator.config.Repositories.Collaboration.Prepare(ctx, turn.WorkItem, key.AssignmentID, key.AgentTurnID, lineage...)
	if err != nil {
		return nil, fmt.Errorf("prepare the human input of Turn %s: %w", key.AgentTurnID, err)
	}
	delivered, err := deliveredInput(projection)
	if err != nil {
		return nil, err
	}
	application.mutex.Lock()
	launch := application.launch
	application.mutex.Unlock()
	content, err := application.coordinator.config.Provider.TurnContent(application.work(application.coordinator.referenceOf(state.item), launch))
	if err != nil {
		return nil, fmt.Errorf("render the provider's content of Turn %s: %w", key.AgentTurnID, err)
	}
	rendered := prompt{turn: turn, stage: state.stage, content: content, delivered: delivered}
	item, conversation, err := application.coordinator.conversation(ctx, turn.WorkItem)
	if err != nil {
		return nil, err
	}
	rendered.workItem = fmt.Sprintf("Work Item %s of %s/%s", repository.WorkItemName(item.Number), item.Repository.Owner, item.Repository.Name)
	rendered.workItemInput = workItemInput(item, conversation)
	if slices.Contains(turn.sources(), definition.InputReview) {
		if rendered.reviewInput, err = reviewInput(turn.TriggerInput, conversation); err != nil {
			return nil, fmt.Errorf("render the Review of Turn %s: %w", key.AgentTurnID, err)
		}
	}
	if turn.Handoff != nil {
		if rendered.resumeContext, err = resumeContext(item, conversation, *turn.Handoff); err != nil {
			return nil, fmt.Errorf("render what caused the Human Handoff before Turn %s: %w", key.AgentTurnID, err)
		}
	}
	// An infrastructure retry of a request is shown what the request was.
	before, err := application.coordinator.config.Repositories.Conversation.ShowTexts(ctx, turn.WorkItem, repository.RetriedRequest(application.claimed.Request.ID), len(item.Texts))
	if err != nil {
		return nil, fmt.Errorf("record the description shown to Turn %s: %w", key.AgentTurnID, err)
	}
	rendered.descriptionNotice = descriptionNotice(item.Texts, before)
	return rendered, nil
}

// work is what the Turn works on, by its provider's references: the Change
// Proposal of its request at the frozen head, or, once its launch found the
// Work Item's existing branch, that branch's head (V5 r2 E5); the input
// sources of its Stage with what its trigger supplied to them (Q17).
func (application *application) work(workItem integration.WorkItemReference, launch *launchState) integration.TurnWork {
	turn := application.turn
	work := integration.TurnWork{WorkItem: workItem, Sources: turn.sources(), TriggerInput: turn.TriggerInput}
	if launch != nil {
		work.ClosesIssue = launch.closesIssue
	}
	if proposal := turn.ChangeProposal; proposal != nil {
		work.ChangeProposal, work.Head = proposal.Reference, proposal.Head
	}
	if launch != nil && launch.branchHead != "" {
		work.BranchHead, work.Closed = launch.branchHead, launch.closed
	}
	return work
}

// prompt renders the Turn's prompt: the Stage, its input references, the
// Work Item with its conversation, the human input delivered to the Turn, and
// the outcomes it can complete with, around the provider's content of what
// the Turn works on (TurnContent). Larger context is retrieved through MCP
// tools (Q17).
type prompt struct {
	turn      Turn
	stage     definition.Stage
	content   integration.TurnContent
	delivered delivered
	// workItem names the Work Item, workItemInput is its work_item input,
	// reviewInput the review input, or "" when no Review triggered the Stage,
	// descriptionNotice tells a change of its description, and resumeContext
	// what humans wrote since the Human Handoff, for a Turn that resumes one
	// (LL5).
	workItem, workItemInput, reviewInput, descriptionNotice, resumeContext string
}

// delivered is the human input batch of a Turn as its collaboration
// projection shows it: the count of delivered inputs, and the inputs, the
// earlier ones that they may amend, and the rounds they answer when the
// projection inlines them.
type delivered struct {
	count           int
	inputs, earlier []collaboration.Input
	rounds          []collaboration.Round
}

// deliveredInput reads the delivered human input of a collaboration
// projection (collaboration.State.Project).
func deliveredInput(projection map[string]json.RawMessage) (delivered, error) {
	var manifest collaboration.Projection
	if err := json.Unmarshal(projection["collaboration_projection"], &manifest); err != nil {
		return delivered{}, fmt.Errorf("read the collaboration projection: %w", err)
	}
	batch := delivered{count: manifest.Counts["human_input"]}
	if err := json.Unmarshal(projection["human_input"], &batch.inputs); err != nil {
		return delivered{}, fmt.Errorf("read the delivered human input: %w", err)
	}
	if err := json.Unmarshal(projection["human_input_history"], &batch.earlier); err != nil {
		return delivered{}, fmt.Errorf("read the earlier human input: %w", err)
	}
	if err := json.Unmarshal(projection["clarification_history"], &batch.rounds); err != nil {
		return delivered{}, fmt.Errorf("read the clarification history: %w", err)
	}
	return batch, nil
}

// amended returns the input that the amendment input amends. One that the
// batch does not hold has its ID for a reference.
func (batch delivered) amended(input collaboration.Input) collaboration.Input {
	for _, inputs := range [][]collaboration.Input{batch.inputs, batch.earlier} {
		if index := slices.IndexFunc(inputs, func(other collaboration.Input) bool { return other.ID == input.Amends }); index >= 0 {
			return inputs[index]
		}
	}
	return collaboration.Input{Reference: input.Amends}
}

func (prompt prompt) Render() (string, error) {
	turn := prompt.turn
	var text strings.Builder
	fmt.Fprintf(&text, "Work on Stage %s of Workflow %s for %s.\n", turn.Stage, turn.Workflow, prompt.workItem)
	text.WriteString(prompt.descriptionNotice)
	var inputs strings.Builder
	for _, input := range turn.Inputs {
		if err := prompt.renderInput(&inputs, input); err != nil {
			return "", err
		}
	}
	if inputs.Len() != 0 {
		text.WriteString("\nInputs:\n")
		text.WriteString(inputs.String())
	}
	prompt.renderHandoff(&text)
	prompt.renderChangeProposal(&text)
	text.WriteString(prompt.content.Branch)
	prompt.renderDelivered(&text)
	text.WriteString("\nWhen the Stage is done, call complete_stage with one of these outcomes:\n")
	for _, outcome := range prompt.stage.Outcomes() {
		fmt.Fprintf(&text, "- %s (%s)", outcome.Name, outcome.Kind)
		// The description, repository-authored like the instructions, says
		// when to declare the outcome; it stays on the outcome's line (Q5,
		// Q18).
		if description := strings.Join(strings.Fields(outcome.Description), " "); description != "" {
			fmt.Fprintf(&text, ": %s", description)
		}
		text.WriteString("\n")
	}
	return text.String(), nil
}

// renderHandoff renders the Human Handoff record that the first agent Turn
// since a resume receives, with what humans wrote since (LL5), and, on a new
// Participant identity, where to pick up the interrupted work (decision 8 of the
// V5 tests).
func (prompt prompt) renderHandoff(text *strings.Builder) {
	turn := prompt.turn
	if turn.Handoff == nil {
		return
	}
	// The detail is diagnostic text, which may quote what a person or a
	// service wrote: it is quoted as reported text, as an event summary is,
	// so none of it becomes a line or a control sequence of the prompt (V5
	// r1 D8).
	resumes := "This Stage resumes"
	if turn.Handoff.Later {
		resumes = "This is the first agent Turn since a human resumed"
	}
	fmt.Fprintf(text, "\n%s Attempt %d of the Work Item, which moved to Human Handoff (%s) with the reported detail %q.\n", resumes, turn.Handoff.Attempt, turn.Handoff.Cause, turn.Handoff.Detail)
	text.WriteString(prompt.resumeContext)
	if turn.Handoff.NewSession {
		text.WriteString("Your Agent Session is new and holds none of that work; read the Work Item and its conversation to pick it up.\n")
	}
}

// renderChangeProposal renders the Change Proposal that a Turn whose Stage
// does not take change_proposal works on, so the agent knows what it
// continues: the one the interrupted work left, for a resumed Turn that
// received the Human Handoff record, or else the Work Item's open one, such
// as the one that a continuation of a Work Item without an association
// adopted (V5 r3 N3, r4 K4).
func (prompt prompt) renderChangeProposal(text *strings.Builder) {
	turn := prompt.turn
	if turn.ChangeProposal == nil || slices.Contains(turn.sources(), definition.InputChangeProposal) {
		return
	}
	if turn.Handoff != nil && turn.Handoff.NewSession {
		fmt.Fprintf(text, "The interrupted work left the Change Proposal: %s.\n", prompt.content.ChangeProposal)
		return
	}
	fmt.Fprintf(text, "\nThis Turn works on the Work Item's open Change Proposal: %s.\n", prompt.content.ChangeProposal)
}

// renderDelivered renders the human input delivered to the Turn (decision
// 0062): where to read it, that every input needs an assessment before any
// outcome, and each inlined input: an answer with the round and questions it
// answers and those it leaves open, and an amendment, which answers no question
// by itself, with the input it amends and the questions that the answer at the
// start of the amendments left open. An agent chose the IDs of the questions,
// so they are quoted.
func (prompt prompt) renderDelivered(text *strings.Builder) {
	if prompt.delivered.count == 0 {
		return
	}
	fmt.Fprintf(text, "\nHuman input delivered to this Turn: %d. Read every record with get_collaboration_record (collection human_input, from index 0), "+
		"assess each input with assess_human_input, and resolve the questions that it settles with resolve_clarification before you call complete_stage.\n", prompt.delivered.count)
	for _, input := range prompt.delivered.inputs {
		fmt.Fprintf(text, "- Human input %s (id %s)", input.Reference, input.ID)
		var round collaboration.Round
		if index := slices.IndexFunc(prompt.delivered.rounds, func(round collaboration.Round) bool { return round.ID == input.RoundID }); index >= 0 {
			round = prompt.delivered.rounds[index]
		}
		if input.Amends != "" {
			first := prompt.delivered.amended(input)
			fmt.Fprintf(text, " amends %s", first.Reference)
			if round.ID != "" {
				fmt.Fprintf(text, " of round %s (id %s)", round.Reference, round.ID)
			}
			text.WriteString(".\n")
			for first.Amends != "" {
				first = prompt.delivered.amended(first)
			}
			if len(first.OpenQuestions) != 0 {
				fmt.Fprintf(text, "  %s left open the questions %s: this amendment does not settle them unless what the person wrote does.\n", first.Reference, quotedList(first.OpenQuestions))
			}
			continue
		}
		if round.ID != "" {
			var questions []string
			for _, question := range round.Questions {
				if !slices.Contains(input.OpenQuestions, question.ID) {
					questions = append(questions, question.ID)
				}
			}
			fmt.Fprintf(text, " answers round %s (id %s, questions %s)", round.Reference, round.ID, quotedList(questions))
		}
		text.WriteString(".\n")
		if len(input.OpenQuestions) != 0 {
			fmt.Fprintf(text, "  It leaves open the questions %s: this answer does not settle them unless what the person wrote does.\n", quotedList(input.OpenQuestions))
		}
	}
}

// quotedList is texts, each quoted, separated by commas.
func quotedList(texts []string) string {
	quoted := make([]string, len(texts))
	for index, text := range texts {
		quoted[index] = strconv.Quote(text)
	}
	return strings.Join(quoted, ", ")
}

// renderInput renders one input (Q17), after its prefix line, if it has
// one: a literal's text as the Definition wrote it; the triggering event
// with its provenance, the Stage that emitted it or the Started Work Item
// that sent it with its Stage and Workflow (M7-Q24), and payload, whose summary is quoted as reported text
// and whose Stage output follows quoted line by line (M6-Q22); or the provider's entry of an input
// source it renders, such as the Change Proposal
// at the head the Turn works on.
// An optional input that the activation's trigger did not supply renders
// nothing. A required one never gets here, since the Turn's submission
// failed without it (turnInputs), so the prompt fails on one only when the
// provider renders less than it reported it supplies.
func (prompt prompt) renderInput(text *strings.Builder, input TurnInput) error {
	turn := prompt.turn
	entry, rendered := prompt.content.Inputs[input.Source]
	var line string
	switch {
	case input.Source == definition.InputLiteral:
		line = "- " + input.Literal + "\n"
	case input.Source == definition.InputWorkItem:
		line = prompt.workItemInput
	case input.Source == definition.InputReview && prompt.reviewInput != "":
		line = prompt.reviewInput
	case input.Source == definition.InputEvent && turn.Event != nil:
		var event strings.Builder
		var payload eventPayload
		decoded := json.Unmarshal(turn.Event.Payload, &payload) == nil
		switch sender := payload.Sender; {
		case sender != nil && turn.Event.SourceStage != "":
			// An event that a Started Work Item sent (M7-Q24).
			fmt.Fprintf(&event, "- Event %s from Stage %s of %s, a Started Work Item in Workflow %s", turn.Event.Name, turn.Event.SourceStage, sender.Name, sender.Workflow)
		case sender != nil:
			fmt.Fprintf(&event, "- Event %s from %s, a Started Work Item in Workflow %s", turn.Event.Name, sender.Name, sender.Workflow)
		default:
			fmt.Fprintf(&event, "- Event %s from Stage %s", turn.Event.Name, turn.Event.SourceStage)
		}
		if turn.Event.Revision != "" {
			fmt.Fprintf(&event, " at head %s", turn.Event.Revision)
		}
		if decoded {
			switch {
			case payload.Outcome != "":
				fmt.Fprintf(&event, ", after outcome %s with the summary %q", payload.Outcome, payload.Summary)
			case payload.Cause != "":
				// The event that a Started Work Item's on_handoff sent
				// (M7-Q24, Q39).
				fmt.Fprintf(&event, ", after a Human Handoff with the cause %s", payload.Cause)
				if payload.Reason != "" {
					fmt.Fprintf(&event, ", because %s", strings.TrimSuffix(payload.Reason, "."))
				}
			case payload.Reason != "":
				// The event that routed an exhausted budget (M7-Q39), or
				// that a Started Work Item's hook or closure sent (M7-Q24,
				// Q78).
				fmt.Fprintf(&event, ", because %s", strings.TrimSuffix(payload.Reason, "."))
			}
		}
		event.WriteString(".\n")
		if payload.Output != "" {
			event.WriteString(quotedOutput(payload.Output))
		}
		line = event.String()
	case input.Source != definition.InputEvent && rendered:
		line = entry
	case input.Optional:
		return nil
	default:
		return fmt.Errorf("the input source %s is not rendered by this coordinator", input.Source)
	}
	if input.Prefix != "" {
		text.WriteString(input.Prefix + "\n")
	}
	text.WriteString(line)
	return nil
}

// quotedOutput renders the Stage output of an event's declaration in the
// prompt (M6-Q22): readable as the Markdown the agent wrote, and still
// reported text, since every line of it is quoted, so none of it becomes a
// line of the prompt. The output holds no control character but line feeds
// and tabs (complete_stage).
func quotedOutput(output string) string {
	var text strings.Builder
	text.WriteString("  The declaring agent reported this Stage output, quoted line by line:\n")
	for line := range strings.Lines(strings.TrimRight(output, "\n")) {
		text.WriteString(strings.TrimRight("  > "+strings.TrimRight(line, "\n"), " ") + "\n")
	}
	return text.String()
}

// existingBranch returns the head of the Work Item's branch, which a Turn
// without a Change Proposal works on when it exists (V5 r2 E5), and the
// numbers of the Work Item's Change Proposals from it that were closed
// without being merged (Reads.Branch). It returns "" when the
// branch does not exist. The head is read live at each Launch, so a Turn
// works on the branch as it is when it starts, whoever pushed to it last;
// a branch that was renamed is reported as such (V5 r3 N5).
func existingBranch(ctx context.Context, reads integration.Reads) (string, []int64, error) {
	head, err := reads.BranchHead(ctx)
	if err != nil || head == "" {
		return "", nil, err
	}
	branch, err := reads.Branch(ctx)
	if err != nil {
		return "", nil, err
	}
	return head, branch.Closed, nil
}

// hooks are the trusted hooks of one launch.
type hooks struct{ application *application }

// Checkout selects the Change Proposal head the Turn works on; without
// one, the head of the Work Item's existing branch (V5 r2 E5), or else the
// default revision.
func (hooks hooks) Checkout(repository turnexecution.Repository) (string, error) {
	application := hooks.application
	proposal := application.turn.ChangeProposal
	application.mutex.Lock()
	launch := application.launch
	application.mutex.Unlock()
	if proposal == nil {
		if launch != nil && launch.branchHead != "" {
			return launch.branchHead, nil
		}
		return repository.DefaultRevision, nil
	}
	if launch == nil {
		return "", fmt.Errorf("%w: checked out before launch", turnexecution.ErrRuntimeBinding)
	}
	if launch.baseRef != repository.DefaultBranch {
		return "", fmt.Errorf("%w: the Change Proposal's base branch is not the default branch", turnexecution.ErrRuntimeBinding)
	}
	return proposal.Head, nil
}

// RegisterCapabilities registers the request's grant, which the launch
// prerequisites checked against the current Role Policy (fail-closed), under
// the execution's ledger, with the provider's capability context and ports
// of the Turn around the coordinator's ports.
func (hooks hooks) RegisterCapabilities(expiresAt time.Time) (turnexecution.CapabilityRegistration, error) {
	application := hooks.application
	application.mutex.Lock()
	revision, defaultBranch, launch := application.revision, application.branch, application.launch
	application.mutex.Unlock()
	if revision == "" || launch == nil {
		return turnexecution.CapabilityRegistration{}, fmt.Errorf("%w: capabilities registered before the launch prerequisites", turnexecution.ErrRuntimeBinding)
	}
	grant := slices.Clone(application.claimed.Request.Capabilities)
	turn, coordinator := application.turn, application.coordinator
	metadata, _ := coordinator.config.Roles.Lookup(turn.Role)
	capabilityContext, ports, err := coordinator.config.Provider.Capabilities(integration.TurnCapabilities{
		Work: application.work(launch.workItem, launch), HeadBranch: launch.headRef, DefaultBranch: defaultBranch, Revision: revision,
		Role: turn.Role, RoleDisplayName: metadata.DisplayName, Profile: turn.Profile, CreatedAt: coordinator.config.Now(),
		Ports: turnPorts{
			fence: application.claimed.Ledger, coordinator: coordinator, turn: turn, requestID: application.claimed.Request.ID,
			secrets: &application.secrets, defaultRevision: revision,
		},
		Platform: application.claimed.Ports,
	})
	if err != nil {
		return turnexecution.CapabilityRegistration{}, err
	}
	registration, err := coordinator.config.Gateway.Register(mcp.TokenScope{
		Ledger: application.claimed.Ledger, AllowedTools: grant, ExpiresAt: expiresAt, Context: capabilityContext, Ports: ports,
		ProviderAuthEntitled: turn.ProviderAuthEntitled,
	})
	// The agent holds its MCP authorization, so it leaves the redacted
	// copy of the Turn's declared summary too (LL3).
	for _, header := range registration.Server.Headers {
		application.secrets.keep(header.Value)
		if token, bearer := strings.CutPrefix(header.Value, "Bearer "); bearer {
			application.secrets.keep(token)
		}
	}
	return turnexecution.CapabilityRegistration{Registration: registration, Grant: grant}, err
}

// RepositoryCredential resolves the repository credential of the Turn's
// agent, which the Turn's secrets keep, so it leaves the redacted copy of
// the Turn's declared summary (LL3).
func (hooks hooks) RepositoryCredential(ctx context.Context) (string, error) {
	workItem, err := hooks.application.workItem(ctx)
	if err != nil {
		return "", err
	}
	credential, err := hooks.application.coordinator.config.Provider.RepositoryCredential(ctx, workItem)
	if err == nil {
		hooks.application.secrets.keep(credential)
	}
	return credential, err
}

// Materialize composes the launch inputs of the Agent Profile under its
// current Role Policy with the Stage's instructions (Q17, Q19).
func (hooks hooks) Materialize(_ context.Context, materialization turnexecution.LaunchMaterialization) (turnlaunch.Inputs, error) {
	application := hooks.application
	application.mutex.Lock()
	launch := application.launch
	application.mutex.Unlock()
	if launch == nil {
		return turnlaunch.Inputs{}, fmt.Errorf("%w: materialized before launch", turnexecution.ErrRuntimeBinding)
	}
	inputs, err := profilelaunch.ProfileInputs(launch.profile, launch.policy, application.coordinator.config.Operator, agentinstructions.Stage{
		ID: launch.stage.Name(), Role: launch.policy.Role, Instructions: launch.stage.Instructions(),
	})
	if err != nil {
		return turnlaunch.Inputs{}, err
	}
	inputs.MCPTools = slices.Clone(materialization.Grant)
	inputs.StepBudget = materialization.StepBudget
	return inputs, nil
}

// turnPorts are the coordinator's registration-bound ports of one Turn
// (integration.TurnPorts), which the provider's ports of the Turn serve.
// fence is the authority of the Turn's execution, which fences every record
// the Turn's tools make. secrets are the Turn's repository credentials
// (application.secrets).
type turnPorts struct {
	fence       execution.AuthorityFence
	coordinator *Coordinator
	turn        Turn
	requestID   string
	secrets     *turnSecrets
	// defaultRevision is the default-branch commit that the Turn's launch
	// resolved and prepared its workspace from, which a plan revision
	// records as investigated unless the Turn refreshed the default branch
	// later (M6-Q6).
	defaultRevision string
}

var _ integration.TurnPorts = turnPorts{}

func (ports turnPorts) Authority() execution.TurnAuthority { return ports.fence.Authority() }

// The clarification group's ports record and read the Work Item's
// collaboration, every record fenced by the execution's authority.

// RequestClarification rejects a round that shows a credential of the Turn
// (collaboration.QuestionShowsCredential), also in an ID or an option of a
// question.
func (ports turnPorts) RequestClarification(ctx context.Context, operationID, introduction string, questions []collaboration.Question, preflight func(collaboration.Round) error) (collaboration.Round, error) {
	secrets := ports.turnSecrets()
	return ports.coordinator.config.Repositories.Collaboration.Request(ctx, ports.fence, ports.turn.WorkItem, operationID, introduction, questions, func(round collaboration.Round) error {
		texts := [][]string{{round.Introduction}}
		for _, question := range round.Questions {
			shown := []string{question.ID, question.Replaces, question.Body}
			for _, option := range question.Options {
				shown = append(shown, option.ID, option.Label)
			}
			texts = append(texts, shown)
		}
		for index, shown := range texts {
			if slices.ContainsFunc(secrets, func(secret string) bool {
				return secret != "" && slices.ContainsFunc(shown, func(text string) bool { return strings.Contains(text, secret) })
			}) {
				return &collaboration.RequestValidationError{Code: collaboration.QuestionShowsCredential, QuestionIndex: index}
			}
		}
		return preflight(round)
	})
}

func (ports turnPorts) ConfirmClarificationPublication(ctx context.Context, workflowID, roundID string, source collaboration.Source) error {
	return ports.coordinator.confirmQuestions(ctx, ports.turn, workflowID, roundID, source)
}

func (ports turnPorts) ResolveClarification(ctx context.Context, operationID, roundID string, resolutions []collaboration.Resolution) error {
	return ports.coordinator.config.Repositories.Collaboration.Resolve(ctx, ports.fence, ports.turn.WorkItem, operationID, roundID, resolutions)
}

func (ports turnPorts) AssessHumanInput(ctx context.Context, operationID string, assessments []collaboration.Assessment) error {
	return ports.coordinator.config.Repositories.Collaboration.Assess(ctx, ports.fence, ports.turn.WorkItem, operationID, assessments)
}

func (ports turnPorts) GetCollaborationRecord(ctx context.Context, workflowID, participant, turn, collection string, index, offset int) (collaboration.RecordPage, error) {
	return ports.coordinator.config.Repositories.Collaboration.Record(ctx, workflowID, participant, turn, collection, index, offset)
}

// ObserveClarification observes the clarification evidence of the Turn's
// declaration in the Work Item's collaboration (Q18, decisions 0055 and
// 0062): the requests of the Turn's activation, the rounds that its
// Participant asked in this Turn or in an earlier Turn of the activation,
// each published or not and answered or not by an answer delivered to the
// Participant; the human inputs accepted for the Participant and not yet
// delivered to it, in acceptance order; and the inputs delivered to it that
// it has not assessed, or whose latest assessment is uncertain, in delivery
// order. A retired input is neither.
func (ports turnPorts) ObserveClarification(ctx context.Context) (definition.ClarificationEvidence, error) {
	coordinator, key := ports.coordinator, ports.fence.Authority().Key
	item, err := coordinator.config.Repositories.WorkItems.Get(ctx, ports.turn.WorkItem)
	if err != nil {
		return definition.ClarificationEvidence{}, fmt.Errorf("read Work Item %s: %w", ports.turn.WorkItem, err)
	}
	state, err := coordinator.config.Repositories.Collaboration.Get(ctx, ports.turn.WorkItem)
	if err != nil {
		return definition.ClarificationEvidence{}, fmt.Errorf("read the collaboration of Work Item %s: %w", ports.turn.WorkItem, err)
	}
	turns := []string{key.AgentTurnID}
	for _, wait := range item.Waits {
		if wait.Activation == ports.turn.Activation {
			turns = append(turns, wait.AgentTurn)
		}
	}
	var evidence definition.ClarificationEvidence
	for _, round := range state.Rounds {
		if round.ParticipantID != key.AssignmentID || !slices.Contains(turns, round.TurnID) {
			continue
		}
		answered := slices.ContainsFunc(state.Inputs, func(input collaboration.Input) bool {
			return input.Kind == "answer" && input.RoundID == round.ID && input.DeliveredTo != ""
		})
		evidence.Requests = append(evidence.Requests, definition.ClarificationRequest{Reference: round.Reference, Published: round.Published, Answered: answered})
	}
	for _, input := range state.Inputs {
		// A retired input never reaches a Turn (collaboration.State.Retire),
		// so it waits for no delivery or assessment (V7 r3 P6).
		if input.ParticipantID != key.AssignmentID || input.Retired {
			continue
		}
		if input.DeliveredTo == "" {
			evidence.Pending = append(evidence.Pending, input.Reference)
			continue
		}
		switch assessment, assessed := state.LatestAssessment(input.ID); {
		case !assessed:
			evidence.Unassessed = append(evidence.Unassessed, input.Reference)
		case assessment.Disposition == "uncertain":
			evidence.Uncertain = append(evidence.Uncertain, input.Reference)
		}
	}
	return evidence, nil
}

// AdmitReview fences the Turn's native review by the coordinator's rule
// (decision 0076): a review is a verdict, so it is refused while human
// input for the Turn's Participant is unassessed, pending, or uncertain, in
// the same order and words as complete_stage refuses an outcome that does
// not wait for human input. An open or unresolved round alone fences
// nothing. A review of which RecordReview could make no entry is refused too,
// by the check of the record itself, so what is posted can be recorded.
func (ports turnPorts) AdmitReview(ctx context.Context, operation, text string, review repository.Review, changeProposal int64) error {
	evidence, err := ports.ObserveClarification(ctx)
	if err != nil {
		return err
	}
	if fenced := evidence.FenceVerdict("submitting a review"); fenced != nil {
		message, refused := completestage.HumanInputRefusal(fenced)
		if !refused {
			return fenced
		}
		return &mcp.CallRejection{Message: message}
	}
	return recordable(ports.reviewEntry(operation, text, review, changeProposal))
}

// recordable refuses the review that entry records when the conversation
// cannot hold it, and tells the agent what to correct.
func recordable(entry repository.Entry) error {
	err := repository.ValidateEntry(entry)
	if err == nil {
		return nil
	}
	reason := strings.TrimPrefix(err.Error(), repository.ErrInvalid.Error()+": ")
	return &mcp.CallRejection{Message: "The review was not submitted, because Omnigrex could not record it: " + reason + ". Correct it and submit the review again."}
}

// AdmitTurnMutation refuses every new GitHub mutation and clarification
// request of a Turn whose activation no longer runs it: one that a Human
// Handoff or the Attempt's completion ended, or that moved on to a later
// Turn request (V5 r1 D5, V5 r2 E2).
func (ports turnPorts) AdmitTurnMutation(ctx context.Context) error {
	item, err := ports.coordinator.config.Repositories.WorkItems.Get(ctx, ports.turn.WorkItem)
	if err != nil {
		return fmt.Errorf("read Work Item %s: %w", ports.turn.WorkItem, err)
	}
	return ports.admits(item)
}

// admits refuses a mutation of the Turn unless item, its Work Item, still has
// the activation that runs the Turn. A closing, a Human Handoff, and a resume
// each end that.
func (ports turnPorts) admits(item repository.WorkItem) error {
	activation := findActivation(&item, ports.turn.Activation)
	if activation != nil && activation.State == repository.ActivationActive && activation.TurnRequestID == ports.requestID {
		return nil
	}
	return &mcp.CallRejection{Message: "This Turn's activation has ended, so Omnigrex admits no further mutation or clarification request of it: " +
		"the Work Item moved to Human Handoff or its Attempt ended. Stop working and end the Turn."}
}

// CompleteStage resolves the outcome the Turn declares against the Stage of
// the Attempt's snapshot and the Turn's Role, and records the declaration on
// the activation with its verified head, summary, Stage output, and
// operation; the activation ends with it when the Turn's result is
// consumed. The summary and the output are recorded as written, each with
// its copy without the Turn's repository credentials and the deployment's
// secrets, which alone leaves the store by default (LL3). A kind that
// requires an output refuses a declaration without one (M6-Q5), and an
// output that an action of the declaration would not publish whole is
// refused (M6-Q24), so the agent can shorten it in the same Turn. A
// declaration of a revisioned kind, plan_published, is the Work Item's next
// plan revision, recorded and logged with the default-branch commit the
// Turn investigated: its latest refresh, or else its workspace's (M6-Q6).
// The record is fenced by the execution's authority, so an execution that
// lost it records nothing. Declaring the recorded outcome again returns it
// again, unless a new operation declares it with another summary or output,
// which is refused.
func (ports turnPorts) CompleteStage(ctx context.Context, request completestage.Request, evidence definition.Evidence) (definition.Declaration, error) {
	// An output of only whitespace is no output (M6-Q20).
	if strings.TrimSpace(request.Output) == "" {
		request.Output = ""
	}
	for range staleRetries {
		state, err := ports.activation(ctx)
		if err != nil {
			return definition.Declaration{}, err
		}
		if _, waiting := state.item.Waiting(state.activation.ID); state.activation.State != repository.ActivationActive || state.activation.TurnRequestID != ports.requestID || waiting {
			return definition.Declaration{}, mcp.ErrToolPrecondition
		}
		if recorded := state.activation.Outcome; recorded != "" {
			if recorded != request.Outcome {
				return definition.Declaration{}, completestage.ErrAlreadyDeclared
			}
			// The recorded declaration never changes: a new operation that
			// declares it again with another summary or output is refused,
			// so the agent never believes its new text was recorded.
			if request.OperationID != state.activation.OutcomeOperation &&
				(request.Summary != state.activation.OutcomeSummary || request.Output != state.activation.OutcomeOutput) {
				return definition.Declaration{}, completestage.ErrDeclaredDifferently
			}
			return declared(state.stage, *state.activation)
		}
		observed := &observedEvidence{Evidence: evidence, coordinator: ports.coordinator, item: state.item}
		declaration, err := state.stage.Declare(ctx, ports.turn.Role, request.Outcome, observed)
		if err != nil {
			return definition.Declaration{}, err
		}
		if declaration.RequiresOutput() && request.Output == "" {
			return definition.Declaration{}, fmt.Errorf("%w: %s of Stage %s", definition.ErrOutputRequired, declaration.Kind, state.stage.Name())
		}
		state.activation.Outcome, state.activation.OutcomeHead = declaration.Outcome, declaration.Head
		state.activation.OutcomeSummary, state.activation.OutcomeOperation = request.Summary, request.OperationID
		state.item.DeclaredAt = ports.coordinator.config.Now()
		state.activation.RedactedOutcomeSummary = ports.coordinator.redactedCopy(request.Summary, ports.turnSecrets()...)
		state.activation.OutcomeOutput = request.Output
		state.activation.RedactedOutcomeOutput = ports.coordinator.redactedCopy(request.Output, ports.turnSecrets()...)
		if err := ports.coordinator.fitOutput(state, declaration); err != nil {
			return definition.Declaration{}, err
		}
		if declaration.Revisioned() {
			state.activation.PlanRevision = nextPlanRevision(state.item)
			state.activation.InvestigatedCommit = cmp.Or(request.Refreshed, ports.defaultRevision)
		}
		// A verified Change Proposal becomes the Work Item's association
		// (Q20) in the same write, so a later Stage finds it. The
		// association of the Change Proposal it already records stays
		// as recorded at publication, with its refs (decision D2).
		if observed.proposal != nil && len(observed.proposal.Reference) != 0 {
			if !ports.coordinator.config.Provider.SameChangeProposal(state.item.ChangeProposal, observed.proposal.Reference) {
				state.item.ChangeProposal = observed.proposal.Reference
			}
			// Declare verifies no Change Proposal but an open one.
			state.item.ChangeProposalEnd = repository.ChangeProposalEnd{}
		}
		if _, err := ports.coordinator.config.Repositories.WorkItems.SaveFenced(ctx, state.item, ports.fence); errors.Is(err, repository.ErrStale) {
			continue
		} else if errors.Is(err, repository.ErrOutcomeUnknown) {
			// The declaration may have been recorded: it stays unresolved
			// for reconciliation, which reads the record.
			return definition.Declaration{}, mcp.OutcomeUnknown(fmt.Errorf("record the declared outcome: %w", err))
		} else if err != nil {
			return definition.Declaration{}, fmt.Errorf("record the declared outcome: %w", err)
		}
		if declaration.Revisioned() {
			ports.coordinator.config.Logger.InfoContext(ctx, "the coordinator recorded a plan revision of a Work Item",
				"work_item", state.item.ID, "attempt", state.attempt.Number, "activation", state.activation.ID, "stage", state.activation.Stage,
				"outcome", declaration.Outcome, "plan_revision", fmt.Sprintf("P%d", state.activation.PlanRevision),
				"investigated_commit", state.activation.InvestigatedCommit)
		}
		return declaration, nil
	}
	return definition.Declaration{}, fmt.Errorf("record the declared outcome: %w", repository.ErrStale)
}

// nextPlanRevision is the number of the Work Item's next plan revision,
// counted over all its Attempts from 1 (M6-Q6).
func nextPlanRevision(item repository.WorkItem) int {
	latest := 0
	for _, attempt := range item.Attempts {
		for _, activation := range attempt.Activations {
			latest = max(latest, activation.PlanRevision)
		}
	}
	return latest + 1
}

// fitOutput asks the provider whether the actions that would publish the
// Stage output of the declaration recorded on the activation of state
// publish it whole (Provider.FitOutput, M6-Q24): the outcome's actions,
// and for a declaration that hands the Work Item off, the Workflow's
// on_handoff, each with the action context it will run with. A
// declaration without an output publishes no output.
func (coordinator *Coordinator) fitOutput(state activationState, declaration definition.Declaration) error {
	activation := *state.activation
	if activation.OutcomeOutput == "" {
		return nil
	}
	reference := coordinator.referenceOf(state.item)
	actionContext := integration.ActionContext{
		Event: activation.Trigger, Outcome: declaration.Outcome, OutcomeKind: declaration.Kind,
		AgentOutput: activation.OutcomeSummary, RedactedAgentOutput: repository.Redacted(activation.OutcomeSummary, activation.RedactedOutcomeSummary),
		Output: activation.OutcomeOutput, RedactedOutput: repository.Redacted(activation.OutcomeOutput, activation.RedactedOutcomeOutput),
	}
	requests := actionRequests(reference, state.stage.OutcomeActions(declaration.Outcome), actionContext)
	if declaration.HandsOff() {
		actionContext.HandoffCause = repository.HandoffBlocked
		actionContext.HandoffDetail = bounded(blockedDetail(activation.Stage, declaration.Outcome, activation.OutcomeSummary), repository.MaxHandoffDetail)
		actionContext.RedactedHandoffDetail = coordinator.redact(bounded(blockedDetail(activation.Stage, declaration.Outcome, actionContext.RedactedAgentOutput), repository.MaxHandoffDetail))
		requests = append(requests, actionRequests(reference, state.definition.OnHandoff(), actionContext)...)
	}
	return coordinator.config.Provider.FitOutput(requests)
}

// actionRequests are the provider's requests of actions with context, as
// their effects would run them, without the effects' keys.
func actionRequests(reference integration.WorkItemReference, actions []definition.Action, actionContext integration.ActionContext) []integration.ActionRequest {
	var requests []integration.ActionRequest
	for _, action := range actions {
		if action.Kind == definition.ActionEvent {
			continue
		}
		requests = append(requests, integration.ActionRequest{
			WorkItem: reference, Kind: action.Kind, Value: action.Value,
			IncludeAgentOutput: action.IncludeAgentOutput, IncludeHandoffCause: action.IncludeHandoffCause, Unredacted: action.Unredacted,
			Options: action.Options, Context: actionContext,
		})
	}
	return requests
}

// turnSecrets returns the Turn's repository credentials.
func (ports turnPorts) turnSecrets() []string {
	if ports.secrets == nil {
		return nil
	}
	return ports.secrets.all()
}

// observedEvidence adds what item records to the Change Proposal evidence of
// a declaration, and remembers it.
type observedEvidence struct {
	definition.Evidence
	coordinator *Coordinator
	item        repository.WorkItem
	proposal    *definition.ChangeProposalEvidence
}

func (evidence *observedEvidence) ChangeProposal(ctx context.Context) (definition.ChangeProposalEvidence, error) {
	proposal, err := evidence.Evidence.ChangeProposal(ctx)
	if err == nil && proposal.PublishedEarlier {
		proposal.Reported, err = evidence.coordinator.reported(ctx, evidence.item, proposal.Head)
	}
	if err != nil {
		return definition.ChangeProposalEvidence{}, err
	}
	evidence.proposal = &proposal
	return proposal, nil
}

// reported reports whether an accepted outcome of kind
// change_proposal_published, of any Attempt of item, verified head. The kind of
// an outcome is that of the Definition its Attempt runs, so neither a verdict
// that verified head nor a later Definition plays a part.
func (coordinator *Coordinator) reported(ctx context.Context, item repository.WorkItem, head string) (bool, error) {
	for _, attempt := range item.Attempts {
		for _, activation := range attempt.Activations {
			if activation.OutcomeHead != head {
				continue
			}
			restored, err := coordinator.restore(ctx, attempt.Definition)
			if err != nil {
				return false, err
			}
			stage, found := restored.Stage(activation.Stage)
			if !found {
				return false, fmt.Errorf("the Definition snapshot of Work Item %s Attempt %d has no Stage %s", item.ID, attempt.Number, activation.Stage)
			}
			declaration, err := declared(stage, activation)
			if err != nil {
				return false, err
			}
			if declaration.Kind == definition.KindChangeProposalPublished {
				return true, nil
			}
		}
	}
	return false, nil
}

// ObserveReview observes the review evidence of the Turn's declaration (Q5,
// UI-Q25): the Work Item's associated Change Proposal as it is now, and the
// Reviews of it that the Turn's activation submitted, as they are recorded. A
// Work Item without an association has no review evidence at all.
func (ports turnPorts) ObserveReview(ctx context.Context) (definition.ReviewEvidence, error) {
	coordinator := ports.coordinator
	item, err := coordinator.config.Repositories.WorkItems.Get(ctx, ports.turn.WorkItem)
	if err != nil {
		return definition.ReviewEvidence{}, fmt.Errorf("read Work Item %s: %w", ports.turn.WorkItem, err)
	}
	if len(item.ChangeProposal) == 0 {
		return definition.ReviewEvidence{}, nil
	}
	reads, err := coordinator.reads(ctx, "", coordinator.referenceOf(item))
	if err != nil {
		return definition.ReviewEvidence{}, err
	}
	proposal, err := reads.ChangeProposal(ctx, item.ChangeProposal)
	if err != nil || proposal.State == integration.ChangeProposalReplaced {
		return definition.ReviewEvidence{}, err
	}
	entries, err := coordinator.config.Repositories.Conversation.List(ctx, item.ID)
	if err != nil {
		return definition.ReviewEvidence{}, err
	}
	evidence := definition.ReviewEvidence{Associated: true, Open: proposal.State == integration.ChangeProposalOpen, Head: proposal.Head}
	for _, entry := range entries {
		if entry.Kind == repository.EntryReview && entry.Activation == ports.turn.Activation && entry.ChangeProposal == proposal.Number {
			evidence.Reviews = append(evidence.Reviews, definition.Review{Verdict: entry.Review.Verdict, Commit: entry.Review.Commit})
		}
	}
	return evidence, nil
}

// Recorded reads the declaration recorded on the Turn's activation, which
// reconciles a complete_stage operation of a lost execution.
func (ports turnPorts) Recorded(ctx context.Context) (completestage.Recorded, bool, error) {
	return ports.coordinator.recorded(ctx, ports.turn, ports.requestID)
}

// activation reads the Turn's activation.
func (ports turnPorts) activation(ctx context.Context) (activationState, error) {
	return ports.coordinator.turnActivation(ctx, ports.turn)
}

// turnActivation reads the activation of turn.
func (coordinator *Coordinator) turnActivation(ctx context.Context, turn Turn) (activationState, error) {
	return coordinator.activation(ctx, turn.WorkItem, func(activation repository.Activation) bool { return activation.ID == turn.Activation })
}

// recorded reads the declaration that the Turn request requestID recorded
// on the activation of turn, or that moved from it to the wait it began.
func (coordinator *Coordinator) recorded(ctx context.Context, turn Turn, requestID string) (completestage.Recorded, bool, error) {
	state, err := coordinator.turnActivation(ctx, turn)
	if err != nil {
		return completestage.Recorded{}, false, err
	}
	activation := *state.activation
	if index := slices.IndexFunc(state.item.Waits, func(wait repository.Wait) bool {
		return wait.Activation == activation.ID && wait.TurnRequestID == requestID
	}); index >= 0 {
		wait := state.item.Waits[index]
		activation.TurnRequestID, activation.Outcome, activation.OutcomeHead = requestID, wait.Outcome, ""
		activation.OutcomeSummary, activation.OutcomeOperation = wait.Summary, wait.Operation
	}
	if activation.TurnRequestID != requestID || activation.Outcome == "" {
		return completestage.Recorded{}, false, nil
	}
	declaration, err := declared(state.stage, activation)
	if err != nil {
		return completestage.Recorded{}, false, err
	}
	return completestage.Recorded{Declaration: declaration, Summary: activation.OutcomeSummary, OperationID: activation.OutcomeOperation}, true, nil
}

// declared is the declaration recorded on an activation of stage.
func declared(stage definition.Stage, activation repository.Activation) (definition.Declaration, error) {
	for _, outcome := range stage.Outcomes() {
		if outcome.Name == activation.Outcome {
			return definition.Declaration{Outcome: outcome.Name, Kind: outcome.Kind, Head: activation.OutcomeHead, EndsAttempt: outcome.EndsAttempt}, nil
		}
	}
	return definition.Declaration{}, fmt.Errorf("the Stage %s has no recorded outcome %s", stage.Name(), activation.Outcome)
}
