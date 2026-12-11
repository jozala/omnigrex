package coordinator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jozala/omnigrex/internal/agentinstructions"
	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/completestage"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/mcp/clarification"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/profilelaunch"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
	"github.com/jozala/omnigrex/internal/provider/github/identity"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
	"github.com/jozala/omnigrex/internal/runtime/session"
	"github.com/jozala/omnigrex/internal/runtime/turnlaunch"
	"github.com/jozala/omnigrex/internal/stepbudget"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// Turn is the logical intent of one agent Stage Turn request: references to
// the Work Item, its Attempt and activation, the Stage with its Agent
// Profile and Role, the Stage's input sources, the Change Proposal and the
// triggering event the Turn works on, if any, the human answers that ended
// the wait the Turn continues, if it continues one, and the step budget
// resolved when the Turn was requested. Every content the Turn launches with is read
// from these references at launch; the budget is fixed in the request, so a
// changed operator fallback never changes an admitted Turn. The intent
// derives from the Work Item's durable state, the immutable content of the
// Attempt's commit, and the Change Proposal head frozen with the request,
// so a submission retried after a restart requests the same Turn: what
// GitHub may change in the meantime, such as the branches of the Change
// Proposal, is read at launch. Only a Change Proposal that the request
// adopted is read again on a retry, at the frozen head (freezeGrant).
type Turn struct {
	WorkItem   string                    `json:"work_item"`
	Workflow   string                    `json:"workflow"`
	Attempt    int                       `json:"attempt"`
	Activation string                    `json:"activation"`
	Stage      string                    `json:"stage"`
	Profile    string                    `json:"profile"`
	Role       role.ID                   `json:"role"`
	Repository githubprovider.Repository `json:"repository"`
	Issue      githubprovider.Issue      `json:"issue"`
	Inputs     []string                  `json:"inputs"`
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
	// interrupted, for the first Turn of the resumed activation when its
	// Participant is a new identity whose fresh Agent Session holds none of
	// the interrupted work (decision 8 of the V5 tests); such a Turn also
	// receives the Change Proposal, whatever its Stage's inputs.
	Handoff *TurnHandoff `json:"handoff,omitempty"`
}

// TurnHandoff is the Human Handoff record of an earlier Attempt: its
// number, its cause, and its detail (Q12).
type TurnHandoff struct {
	Attempt int    `json:"attempt"`
	Cause   string `json:"cause"`
	Detail  string `json:"detail"`
}

// TurnChangeProposal is the Pull Request of the Work Item's Change Proposal
// a Turn works on: its identity, the verified head the Turn checks out and
// reviews, and the head and base branches and the base repository of its
// reference: the association's, or, for a Change Proposal the Turn adopted
// because the Work Item associated none, those of the GitHub read that
// adopted it, which a declaration that publishes it associates (decision
// D2, V5 r4 K1).
type TurnChangeProposal struct {
	ID               int64  `json:"id"`
	Number           int64  `json:"number"`
	Head             string `json:"head"`
	HeadRef          string `json:"head_ref,omitempty"`
	BaseRef          string `json:"base_ref,omitempty"`
	BaseRepositoryID int64  `json:"base_repository_id,omitempty"`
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

// branch is the Change Proposal branch of the Work Item's Issue.
func (turn Turn) branch() string { return fmt.Sprintf("omnigrex/issue-%d", turn.Issue.Number) }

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
func (coordinator *Coordinator) profile(ctx context.Context, credential string, repository githubprovider.Repository, commit, name string) (agentprofile.Profile, role.Policy, error) {
	profiles, err := coordinator.profiles.Profiles(ctx, credential, repository.Owner, repository.Name, commit)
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

// submit opens the Work Item's collaboration on its Issue, provisions the
// Session, and submits the current Turn request of the active activation of
// a submit_turn effect, with the step budget fallback the effect recorded,
// the tool grant frozen on the activation, and the answers of the wait the
// request continues; an activation that is no longer active, or that waits,
// submits nothing. All are idempotent, and the request derives only from
// durable state, so a submission retried after a lost response or a restart
// submits the Turn once, even when a binary upgrade changed the Role Policy
// in between. A continuation is a new Turn request of the same activation,
// <activation>.<n>, which no activation identity equals, so it never
// collides with a resubmission of an earlier request, and it requests the
// grant frozen at the activation's first submission.
func (coordinator *Coordinator) submit(ctx context.Context, credential string, item repository.WorkItem, effect repository.Effect) error {
	fallback, err := stepbudget.Parse(effect.Value)
	if err != nil {
		return fmt.Errorf("effect %s records no step budget fallback: %w", effect.ID, err)
	}
	state, err := coordinator.activation(ctx, item.ID, func(activation repository.Activation) bool { return activation.ID == effect.Activation })
	if err != nil {
		return err
	}
	if _, waiting := state.item.Waiting(state.activation.ID); state.activation.State != repository.ActivationActive || waiting {
		return nil
	}
	reference, err := githubprovider.DecodeSubject(state.item.Subject)
	if err != nil {
		return err
	}
	participantIndex := slices.IndexFunc(state.item.Participants, func(participant repository.Participant) bool { return participant.ID == state.activation.Participant })
	if participantIndex < 0 {
		return fmt.Errorf("work Item %s has no Participant %s", state.item.ID, state.activation.Participant)
	}
	participant := state.item.Participants[participantIndex]
	profile, policy, err := coordinator.profile(ctx, credential, reference.Repository, state.attempt.SourceCommit, participant.Profile)
	if err != nil {
		return err
	}
	turn := Turn{
		WorkItem: state.item.ID, Workflow: state.item.Workflow, Attempt: state.attempt.Number, Activation: state.activation.ID,
		Stage: state.stage.Name(), Profile: string(profile.Name()), Role: profile.Role(),
		Repository: reference.Repository, Issue: reference.Issue, Inputs: state.stage.Inputs(),
		StepBudget: stepbudget.Resolve(profile.MaxSteps(), fallback),
	}
	for _, wait := range state.item.Waits {
		if wait.Activation == state.activation.ID && wait.Continuation == repository.RetriedRequest(state.activation.TurnRequestID) {
			for _, answer := range wait.Answers {
				turn.Answers = append(turn.Answers, TurnAnswer(answer))
			}
		}
	}
	frozen, err := coordinator.freezeGrant(ctx, credential, state.item.ID, state.activation.TurnRequestID, turn, policy.MCPTools)
	if err != nil {
		return err
	}
	if err := coordinator.turnInputs(ctx, credential, state, frozen, &turn); err != nil {
		return err
	}
	channel, err := identity.IssueChannel(reference.Repository.ID, reference.Issue.ID)
	if err != nil {
		return fmt.Errorf("open the collaboration of Work Item %s: %w", state.item.ID, err)
	}
	if err := coordinator.config.Repositories.Collaboration.Open(ctx, state.item.ID, channel); err != nil {
		return fmt.Errorf("open the collaboration of Work Item %s: %w", state.item.ID, err)
	}
	if err := coordinator.config.Sessions.ProvisionSession(ctx, ParticipantSession{WorkItem: state.item.ID, Participant: participant.ID, Session: participant.SessionID}); err != nil {
		return fmt.Errorf("provision the Agent Session of Participant %s: %w", participant.ID, err)
	}
	intent, err := json.Marshal(turn)
	if err != nil {
		return err
	}
	// A retry names the request it retries directly, so its Turn
	// continues the operation lineage of the failed Turn (Q11).
	_, err = coordinator.config.Turns.Submit(ctx, turnexecution.TurnRequest{
		ID: state.activation.TurnRequestID, SessionID: participant.SessionID, Intent: intent,
		Capabilities: frozen.grant, Route: coordinator.config.Route, RetryOf: repository.PreviousRequest(state.activation.TurnRequestID),
	})
	if err != nil {
		return fmt.Errorf("submit the Turn of activation %s: %w", state.activation.ID, err)
	}
	return nil
}

// frozenRequest is what the first submission of a Turn request froze, as
// every retried submission of the request finds it again: the activation's
// tool grant, the Change Proposal head the request works on, or "" for
// none, and, for a Work Item without an association, the Change Proposal
// that the request adopted at that head (V5 r3 N3, r4 K2).
type frozenRequest struct {
	grant   []string
	head    string
	adopted *completestage.PullRequest
}

// freezeGrant returns what an activation's Turn request froze: the tool
// grant recorded on the activation, or, before its first submission, the
// Role Policy's tools, which it records first, so that every submission of
// every Turn request of the activation, its continuations included,
// requests the grant of its first. With the grant it records the
// activation's review watermark from the Work Item's associated Change
// Proposal, if it has one, whatever triggered the activation: the Change
// Proposal and the greatest ID of a native review of it, so that only a
// review submitted after the activation started is evidence of its
// declaration (Q5). With every Turn request's first submission it records
// the Change Proposal head the request works on (V5 r1 D6): for the
// activation's first request the revision its request carries, and
// otherwise the associated Change Proposal's head then, so a continuation
// works on the head an earlier Turn of the activation pushed; a retried
// submission of the same request reuses it. A Change Proposal that is no
// longer open is worked on by no Turn: the submission fails for good,
// which hands the Attempt off.
//
// A request of a Work Item without an association adopts the one open Pull
// Request that the Developer App opened from the Work Item's branch with
// its marker (branchProposals), at its head then, which it freezes as any
// head, so its scope, its prompt, and open_pr agree (V5 r3 N3, r4 K2). The
// adopted reference carries the refs of that read, which a declaration that
// publishes it associates (V5 r4 K1). A retried submission reads the
// adoption's identity and refs again with the frozen head; if they changed
// in between, the retry is not the accepted request, and the platform
// refuses it as a conflict, which hands the Attempt off.
func (coordinator *Coordinator) freezeGrant(ctx context.Context, credential, workItem, requestID string, turn Turn, tools []string) (frozenRequest, error) {
	for range staleRetries {
		item, err := coordinator.config.Repositories.WorkItems.Get(ctx, workItem)
		if err != nil {
			return frozenRequest{}, fmt.Errorf("read Work Item %s: %w", workItem, err)
		}
		recorded := findActivation(&item, turn.Activation)
		if recorded == nil {
			return frozenRequest{}, fmt.Errorf("work Item %s has no activation %s: %w", workItem, turn.Activation, repository.ErrNotFound)
		}
		var association completestage.PullRequest
		if len(item.ChangeProposal) != 0 {
			if association, err = completestage.DecodePullRequest(item.ChangeProposal); err != nil {
				return frozenRequest{}, err
			}
		}
		if recorded.Capabilities != nil && recorded.HeadRequest == repository.RetriedRequest(requestID) {
			frozen := frozenRequest{grant: slices.Clone(recorded.Capabilities), head: recorded.Head}
			if association.ID == 0 && recorded.Head != "" {
				proposals, err := coordinator.branchProposals(ctx, credential, turn.Repository, turn.Issue.Number, workItem)
				if err != nil {
					return frozenRequest{}, err
				}
				if frozen.adopted = proposals.adoptable; frozen.adopted == nil {
					return frozenRequest{}, changedProposalError{fmt.Sprintf("The Change Proposal that Turn request %s adopted at head %s is no longer the one open Pull Request of the branch %s.",
						requestID, recorded.Head, turn.branch())}
				}
			}
			return frozen, nil
		}
		if recorded.Capabilities == nil && association.ID != 0 {
			reviews, err := coordinator.reads.GitHub.ListPullRequestReviews(ctx, credential, turn.Repository.Owner, turn.Repository.Name, int(association.Number))
			if err != nil {
				return frozenRequest{}, fmt.Errorf("read the Change Proposal's reviews: %w", err)
			}
			recorded.ReviewWatermarkProposal = association.ID
			for _, review := range reviews {
				recorded.ReviewWatermark = max(recorded.ReviewWatermark, review.ID)
			}
		}
		head := ""
		var adopted *completestage.PullRequest
		if association.ID != 0 {
			pullRequest, err := coordinator.changeProposal(ctx, credential, turn.Repository, association.ID, association.Number)
			if errors.Is(err, errChangeProposalReplaced) {
				return frozenRequest{}, fmt.Errorf("%w: %w", errPermanent, err)
			} else if err != nil {
				return frozenRequest{}, err
			}
			if pullRequest.Merged {
				return frozenRequest{}, changedProposalError{fmt.Sprintf("Pull Request #%d was merged.", association.Number)}
			}
			if pullRequest.State != "open" {
				return frozenRequest{}, changedProposalError{fmt.Sprintf("Pull Request #%d was closed.", association.Number)}
			}
			head = pullRequest.Head.SHA
		} else {
			proposals, err := coordinator.branchProposals(ctx, credential, turn.Repository, turn.Issue.Number, workItem)
			if err != nil {
				return frozenRequest{}, err
			}
			if adopted = proposals.adoptable; adopted != nil {
				head = proposals.head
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
// which must still be the Pull Request of its identity, since a replaced
// Change Proposal fails the submission for good (Q20), or else the Change
// Proposal the request adopted. Either carries its refs, so a declaration
// that publishes an adopted one associates it with them (V5 r4 K1). A
// Stage input that the activation cannot provide fails the submission,
// except the Change Proposal of a resumed activation, which then works on
// none (V5 r2 E5). The first Turn of a resumed activation on a new
// Participant identity receives the Human Handoff record of the interrupted
// Attempt (decision 8 of the V5 tests).
func (coordinator *Coordinator) turnInputs(ctx context.Context, credential string, state activationState, frozen frozenRequest, turn *Turn) error {
	event, triggered := triggeringEvent(state.item, state.activation.ID)
	if triggered {
		turn.Event = &TurnEvent{Name: event.Name, SourceStage: event.SourceStage, Revision: event.Revision, Payload: event.Payload}
	}
	if handoff, fresh := resumedHandoff(state.item, *state.attempt, *state.activation); fresh && repository.RetriedRequest(state.activation.TurnRequestID) == state.activation.ID {
		turn.Handoff = &TurnHandoff{Attempt: state.attempt.Number - 1, Cause: string(handoff.Cause), Detail: handoff.Detail}
	}
	switch {
	case frozen.head != "" && len(state.item.ChangeProposal) != 0:
		association, err := completestage.DecodePullRequest(state.item.ChangeProposal)
		if err != nil {
			return err
		}
		if _, err := coordinator.changeProposal(ctx, credential, turn.Repository, association.ID, association.Number); errors.Is(err, errChangeProposalReplaced) {
			return fmt.Errorf("%w: %w", errPermanent, err)
		} else if err != nil {
			return err
		}
		turn.ChangeProposal = turnChangeProposal(association, frozen.head)
	case frozen.adopted != nil:
		turn.ChangeProposal = turnChangeProposal(*frozen.adopted, frozen.head)
	}
	for _, input := range turn.Inputs {
		switch {
		case input == definition.InputChangeProposal && turn.ChangeProposal == nil && state.activation.Trigger != triggerResume:
			// A resume, which no trigger of the Stage carries, restarts the
			// Stage on the Work Item as it is: with no open Change Proposal,
			// the Turn opens one (V5 r2 E5). Otherwise no retry provides
			// the input, so the submission fails for good and the Attempt
			// moves to Human Handoff (V5 r3 F3).
			return changedProposalError{fmt.Sprintf("Activation %s has no open Change Proposal for its %s input.", state.activation.ID, input)}
		case input == definition.InputEvent && turn.Event == nil:
			return fmt.Errorf("activation %s has no triggering event for its %s input", state.activation.ID, input)
		}
	}
	return nil
}

// turnChangeProposal is the Change Proposal of reference that a Turn works
// on at head.
func turnChangeProposal(reference completestage.PullRequest, head string) *TurnChangeProposal {
	return &TurnChangeProposal{
		ID: reference.ID, Number: reference.Number, Head: head,
		HeadRef: reference.HeadRef, BaseRef: reference.BaseRef, BaseRepositoryID: reference.BaseRepositoryID,
	}
}

// changedProposalError is a permanent failure of a Turn submission whose
// Change Proposal was closed or merged, which hands the Attempt off with
// cause CHANGE_PROPOSAL_CHANGED, as a CI gate does (V5 r1, after V4). A
// replaced Pull Request stays an effect that FAILED (V3).
type changedProposalError struct{ detail string }

func (failure changedProposalError) Error() string { return failure.detail }

func (changedProposalError) Is(target error) bool { return target == errPermanent }

// errChangeProposalReplaced reports a Pull Request that no longer has the
// identity of the Work Item's Change Proposal.
var errChangeProposalReplaced = errors.New("the Pull Request is no longer the Work Item's Change Proposal")

// changeProposal reads the Pull Request of a Change Proposal, which must
// still have the association's identity.
func (coordinator *Coordinator) changeProposal(ctx context.Context, credential string, repository githubprovider.Repository, id, number int64) (githubapi.PullRequest, error) {
	pullRequest, err := coordinator.reads.GitHub.GetPullRequest(ctx, credential, repository.Owner, repository.Name, int(number))
	if err != nil {
		return githubapi.PullRequest{}, fmt.Errorf("read the Change Proposal: %w", err)
	}
	if pullRequest.ID != id {
		return githubapi.PullRequest{}, fmt.Errorf("%w: Pull Request #%d", errChangeProposalReplaced, number)
	}
	return pullRequest, nil
}

// ClaimedTurn is one claimed Turn execution as the execution platform binds
// it to the coordinator.
type ClaimedTurn struct {
	Request turnexecution.TurnRequest
	Key     execution.Key
	Runtime runtimeprofile.Binding
	// Ledger is the registration-bound mutation ledger of the execution.
	Ledger mcp.Ledger
	// Ports is the platform's capability view of Ledger, which backs the
	// GitHub group's publication-bound reads, snapshot installation, review
	// history, and replay sources; nil on a platform that serves none.
	Ports mcp.TurnPorts
	// Session is a fenced read of the current durable Session.
	Session func(context.Context) (session.Record, error)
}

// BindTurn binds the trusted application hooks of one claimed Turn.
func (coordinator *Coordinator) BindTurn(claimed ClaimedTurn) (turnexecution.TurnApplication, error) {
	turn, err := DecodeTurn(claimed.Request.Intent)
	if err != nil {
		return nil, err
	}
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

	mutex    sync.Mutex
	revision string
	branch   string
	launch   *launchState
}

// launchState is what Launch resolved for the hooks of the launch: the
// Agent Profile, its Role Policy, the Stage, and the head and base branches
// of the Change Proposal the Turn works on, if any.
type launchState struct {
	profile          agentprofile.Profile
	policy           role.Policy
	stage            definition.Stage
	headRef, baseRef string
	// branchHead is the head of the Work Item's branch when the Turn works
	// on no Change Proposal and the branch exists, such as after the Pull
	// Request of earlier work was closed: the Turn works on it (V5 r2 E5),
	// with closed the numbers of the Work Item's Pull Requests from it that
	// were closed without being merged.
	branchHead string
	closed     []int64
}

func (application *application) Describe(context.Context) (turnexecution.Description, error) {
	return turnexecution.Description{Role: string(application.turn.Role)}, nil
}

// Prerequisites resolves the repository of the launch. The request's grant,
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
	credential, err := application.coordinator.credential(ctx, turn.Repository)
	if err != nil {
		return turnexecution.Repository{}, err
	}
	redact(credential)
	branch, err := application.coordinator.reads.GitHub.ResolveDefaultBranch(ctx, credential, turn.Repository.Owner, turn.Repository.Name)
	if err != nil {
		return turnexecution.Repository{}, fmt.Errorf("resolve the default branch: %w", err)
	}
	url, err := application.coordinator.config.RemoteBase.RepositoryURL(turn.Repository.Owner, turn.Repository.Name)
	if err != nil {
		return turnexecution.Repository{}, err
	}
	application.mutex.Lock()
	application.revision, application.branch = branch.CommitSHA, branch.Name
	application.mutex.Unlock()
	return turnexecution.Repository{
		URL: url, Credential: credential, DefaultBranch: branch.Name, DefaultRevision: branch.CommitSHA, InitialBranch: turn.branch(),
	}, nil
}

// Launch revalidates the Turn against the Work Item: its activation must
// still be active with this request, and its Participant's Session must be
// the claimed one. It resolves the Stage from the Attempt's snapshot, the
// Agent Profile and the repository Turn configuration from the snapshot's
// commit, and the current branches of the Change Proposal the Turn works on,
// which must still be the Pull Request of the Turn's identity.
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
	credential, err := coordinator.credential(ctx, turn.Repository)
	if err != nil {
		return turnexecution.LaunchIntent{}, err
	}
	profile, policy, err := coordinator.profile(ctx, credential, turn.Repository, state.attempt.SourceCommit, turn.Profile)
	if err != nil {
		return turnexecution.LaunchIntent{}, err
	}
	if profile.Role() != turn.Role {
		return turnexecution.LaunchIntent{}, fmt.Errorf("%w: the Agent Profile %s no longer serves Role %s", turnexecution.ErrRuntimeBinding, turn.Profile, turn.Role)
	}
	configuration, err := coordinator.profiles.TurnConfiguration(ctx, credential, turn.Repository.Owner, turn.Repository.Name, state.attempt.SourceCommit)
	if err != nil {
		return turnexecution.LaunchIntent{}, fmt.Errorf("load the Turn configuration at %s: %w", state.attempt.SourceCommit, err)
	}
	launch := &launchState{profile: profile, policy: policy, stage: state.stage}
	if proposal := turn.ChangeProposal; proposal != nil {
		pullRequest, err := coordinator.changeProposal(ctx, credential, turn.Repository, proposal.ID, proposal.Number)
		if errors.Is(err, errChangeProposalReplaced) {
			return turnexecution.LaunchIntent{}, fmt.Errorf("%w: %w", turnexecution.ErrRuntimeBinding, err)
		}
		if err != nil {
			return turnexecution.LaunchIntent{}, err
		}
		launch.headRef, launch.baseRef = pullRequest.Head.Ref, pullRequest.Base.Ref
	} else if launch.branchHead, launch.closed, err = coordinator.existingBranch(ctx, credential, turn); err != nil {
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
// launched.
func (application *application) Refresh(ctx context.Context, _ turnexecution.PromptRefresh) (turnexecution.PromptRenderer, error) {
	turn := application.turn
	state, err := application.coordinator.activation(ctx, turn.WorkItem, func(activation repository.Activation) bool { return activation.ID == turn.Activation })
	if err != nil {
		return nil, err
	}
	key := application.claimed.Key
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
	rendered := prompt{turn: turn, stage: state.stage, delivered: delivered}
	if launch != nil && launch.branchHead != "" {
		rendered.branch = &existing{name: turn.branch(), head: launch.branchHead, closed: launch.closed}
	}
	return rendered, nil
}

// prompt renders the Turn's prompt: the Stage, its input references, the
// human input delivered to it, and the outcomes it can complete with.
// Larger context is retrieved through MCP tools (Q17).
type prompt struct {
	turn      Turn
	stage     definition.Stage
	delivered delivered
	branch    *existing
}

// existing is the Work Item's existing branch that a Turn without a Change
// Proposal works on (V5 r2 E5): its name, its head, and the Work Item's
// Pull Requests from it that were closed without being merged.
type existing struct {
	name, head string
	closed     []int64
}

// delivered is the human input batch of a Turn as its collaboration
// projection shows it: the count of delivered inputs, and the inputs and
// the rounds they answer when the projection inlines them.
type delivered struct {
	count  int
	inputs []collaboration.Input
	rounds []collaboration.Round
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
	if err := json.Unmarshal(projection["clarification_history"], &batch.rounds); err != nil {
		return delivered{}, fmt.Errorf("read the clarification history: %w", err)
	}
	return batch, nil
}

func (prompt prompt) Render() (string, error) {
	turn := prompt.turn
	var text strings.Builder
	fmt.Fprintf(&text, "Work on Stage %s of Workflow %s for Issue #%d of %s/%s.\n", turn.Stage, turn.Workflow, turn.Issue.Number, turn.Repository.Owner, turn.Repository.Name)
	if len(turn.Inputs) != 0 {
		text.WriteString("\nInputs:\n")
		for _, input := range turn.Inputs {
			if err := prompt.renderInput(&text, input); err != nil {
				return "", err
			}
		}
	}
	prompt.renderHandoff(&text)
	prompt.renderChangeProposal(&text)
	prompt.renderBranch(&text)
	prompt.renderDelivered(&text)
	text.WriteString("\nWhen the Stage is done, call complete_stage with one of these outcomes:\n")
	for _, outcome := range prompt.stage.Outcomes() {
		fmt.Fprintf(&text, "- %s (%s)\n", outcome.Name, outcome.Kind)
	}
	return text.String(), nil
}

// renderHandoff renders the Human Handoff record that a Turn resumed on a
// new Participant identity receives (decision 8 of the V5 tests).
func (prompt prompt) renderHandoff(text *strings.Builder) {
	turn := prompt.turn
	if turn.Handoff == nil {
		return
	}
	// The detail is diagnostic text, which may quote what a person or a
	// service wrote: it is quoted as reported text, as an event summary is,
	// so none of it becomes a line or a control sequence of the prompt (V5
	// r1 D8).
	fmt.Fprintf(text, "\nThis Stage resumes Attempt %d of the Work Item, which moved to Human Handoff (%s) with the reported detail %q.\n", turn.Handoff.Attempt, turn.Handoff.Cause, turn.Handoff.Detail)
	text.WriteString("Your Agent Session is new and holds none of that work; read the Issue and its comments to pick it up.\n")
}

// renderChangeProposal renders the Change Proposal that a Turn whose Stage
// does not take change_proposal works on, so the agent knows what it
// continues: the one the interrupted work left, for a resumed Turn that
// received the Human Handoff record, or else the Work Item's open one, such
// as the one that a continuation of a Work Item without an association
// adopted (V5 r3 N3, r4 K4).
func (prompt prompt) renderChangeProposal(text *strings.Builder) {
	turn := prompt.turn
	if turn.ChangeProposal == nil || slices.Contains(turn.Inputs, definition.InputChangeProposal) {
		return
	}
	if turn.Handoff != nil {
		fmt.Fprintf(text, "The interrupted work left the Change Proposal: Pull Request #%d at head %s.\n", turn.ChangeProposal.Number, turn.ChangeProposal.Head)
		return
	}
	fmt.Fprintf(text, "\nThis Turn works on the Work Item's open Change Proposal: Pull Request #%d at head %s.\n", turn.ChangeProposal.Number, turn.ChangeProposal.Head)
}

// renderBranch renders the existing branch a Turn without a Change
// Proposal works on (V5 r2 E5), with the closed Pull Requests of earlier
// work, so the agent knows what it builds on and keeps only what it should.
func (prompt prompt) renderBranch(text *strings.Builder) {
	branch := prompt.branch
	if branch == nil {
		return
	}
	fmt.Fprintf(text, "\nThe Work Item's branch %s already exists at head %s, from earlier work; this Turn works on it, and the Work Item has no open Change Proposal.\n", branch.name, branch.head)
	for _, number := range branch.closed {
		fmt.Fprintf(text, "Pull Request #%d from it was closed without being merged; review that history and revert what should not be kept before you open a new Change Proposal.\n", number)
	}
}

// renderDelivered renders the human input delivered to the Turn (decision
// 0062): where to read it, that every input needs an assessment before any
// outcome, and each inlined input with the round and questions it answers.
func (prompt prompt) renderDelivered(text *strings.Builder) {
	if prompt.delivered.count == 0 {
		return
	}
	fmt.Fprintf(text, "\nHuman input delivered to this Turn: %d. Read every record with get_collaboration_record (collection human_input, from index 0), "+
		"assess each input with assess_human_input, and resolve the questions it answers with resolve_clarification before you call complete_stage.\n", prompt.delivered.count)
	for _, input := range prompt.delivered.inputs {
		fmt.Fprintf(text, "- Human input %s (id %s)", input.Reference, input.ID)
		index := slices.IndexFunc(prompt.delivered.rounds, func(round collaboration.Round) bool { return round.ID == input.RoundID })
		if index >= 0 {
			round := prompt.delivered.rounds[index]
			questions := make([]string, 0, len(round.Questions))
			for _, question := range round.Questions {
				questions = append(questions, question.ID)
			}
			fmt.Fprintf(text, " answers round %s (id %s, questions %s)", round.Reference, round.ID, strings.Join(questions, ", "))
		}
		text.WriteString(".\n")
	}
}

// renderInput renders one input source reference (Q17): the Issue, the
// Change Proposal at the head the Turn works on, or the triggering event
// with its provenance and payload, whose summary is quoted as reported text.
func (prompt prompt) renderInput(text *strings.Builder, input string) error {
	turn := prompt.turn
	switch {
	case input == definition.InputIssue:
		fmt.Fprintf(text, "- Issue #%d: read it with get_issue.\n", turn.Issue.Number)
	case input == definition.InputChangeProposal && turn.ChangeProposal != nil:
		fmt.Fprintf(text, "- Change Proposal: Pull Request #%d at head %s.\n", turn.ChangeProposal.Number, turn.ChangeProposal.Head)
	case input == definition.InputChangeProposal:
		text.WriteString("- Change Proposal: the Work Item has no open Change Proposal; open one with open_pr if the Stage calls for one.\n")
	case input == definition.InputEvent && turn.Event != nil:
		fmt.Fprintf(text, "- Event %s from Stage %s", turn.Event.Name, turn.Event.SourceStage)
		if turn.Event.Revision != "" {
			fmt.Fprintf(text, " at head %s", turn.Event.Revision)
		}
		var payload eventPayload
		if json.Unmarshal(turn.Event.Payload, &payload) == nil && payload.Outcome != "" {
			fmt.Fprintf(text, ", after outcome %s with the summary %q", payload.Outcome, payload.Summary)
		}
		text.WriteString(".\n")
	default:
		return fmt.Errorf("the input source %s is not rendered by this coordinator", input)
	}
	return nil
}

// existingBranch returns the head of the Work Item's branch, which a Turn
// without a Change Proposal works on when it exists (V5 r2 E5), and the
// numbers of the Work Item's Pull Requests from it that the Developer App
// opened and that were closed without being merged. It returns "" when the
// branch does not exist. The head is read live at each Launch, so a Turn
// works on the branch as it is when it starts, whoever pushed to it last;
// a branch that was renamed is reported as such (V5 r3 N5).
func (coordinator *Coordinator) existingBranch(ctx context.Context, credential string, turn Turn) (string, []int64, error) {
	branch := turn.branch()
	head, err := coordinator.reads.GitHub.ResolveBranchHead(ctx, credential, turn.Repository.Owner, turn.Repository.Name, branch)
	if githubprovider.NotFound(err) {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, fmt.Errorf("read the branch %s: %w", branch, err)
	}
	proposals, err := coordinator.branchProposals(ctx, credential, turn.Repository, turn.Issue.Number, turn.WorkItem)
	if err != nil {
		return "", nil, err
	}
	return head, proposals.closed, nil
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
// the execution's ledger and the GitHub capability context of the Issue.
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
	scope := mcpgithub.Scope{
		WorkflowID: turn.WorkItem, Role: turn.Role, AgentProfileName: turn.Profile, RoleDisplayName: metadata.DisplayName,
		Repository: mcpgithub.RepositoryScope{ID: turn.Repository.ID, Owner: turn.Repository.Owner, Name: turn.Repository.Name},
		Issue:      mcpgithub.IssueScope{ID: turn.Issue.ID, Number: turn.Issue.Number},
		Branch:     turn.branch(), DefaultBranch: defaultBranch, HeadSHA: revision, TurnCreatedAt: coordinator.config.Now(),
	}
	if proposal := turn.ChangeProposal; proposal != nil {
		scope.PullRequest = &mcpgithub.PullRequestScope{ID: proposal.ID, Number: proposal.Number}
		scope.Branch, scope.BranchExists, scope.HeadSHA = launch.headRef, true, proposal.Head
	} else if launch.branchHead != "" {
		// The Turn works on the Work Item's existing branch, so its
		// publications continue it (V5 r2 E5).
		scope.BranchExists, scope.HeadSHA = true, launch.branchHead
	}
	registration, err := coordinator.config.Gateway.Register(mcp.TokenScope{
		Ledger: application.claimed.Ledger, AllowedTools: grant, ExpiresAt: expiresAt,
		Context: turnContext{github: scope},
		Ports: turnPorts{
			fence: application.claimed.Ledger, platform: application.claimed.Ports, coordinator: coordinator, turn: turn, requestID: application.claimed.Request.ID,
		},
	})
	return turnexecution.CapabilityRegistration{Registration: registration, Grant: grant}, err
}

func (hooks hooks) RepositoryCredential(ctx context.Context) (string, error) {
	return hooks.application.coordinator.credential(ctx, hooks.application.turn.Repository)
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

// turnContext is the capability context of a Turn: its GitHub Scope, whose
// Work Item owns the Turn's collaboration records and whose head is the
// revision its questions are asked against.
type turnContext struct{ github mcpgithub.Scope }

func (context turnContext) CloneCapabilityContext() mcp.CapabilityContext {
	return turnContext{github: context.github.Clone()}
}

func (context turnContext) GitHubScope() mcpgithub.Scope { return context.github.Clone() }

func (context turnContext) ClarificationScope() clarification.Scope {
	return clarification.Scope{WorkflowID: context.github.WorkflowID, HeadSHA: context.github.HeadSHA}
}

// turnPorts are the registration-bound ports of one Turn. fence is the
// authority of the Turn's execution, which fences every record the Turn's
// tools make; platform is the execution platform's capability view of the
// Turn's ledger, through which the GitHub group reads what the execution
// published.
type turnPorts struct {
	fence       execution.AuthorityFence
	platform    mcp.TurnPorts
	coordinator *Coordinator
	turn        Turn
	requestID   string
}

var (
	_ mcpgithub.PublicationReadPorts       = turnPorts{}
	_ mcpgithub.PublicationTipPorts        = turnPorts{}
	_ mcpgithub.SnapshotInstallationPorts  = turnPorts{}
	_ mcpgithub.ReviewHistoryPorts         = turnPorts{}
	_ mcpgithub.ReplaySourcePorts          = turnPorts{}
	_ mcpgithub.TurnMutationAdmissionPorts = turnPorts{}
	_ completestage.ReviewPorts            = turnPorts{}
	_ completestage.ClarificationPorts     = turnPorts{}
	_ completestage.BoundPorts             = turnPorts{}
	_ clarification.RequestPorts           = turnPorts{}
	_ clarification.TurnAdmissionPorts     = turnPorts{}
	_ clarification.ResolutionPorts        = turnPorts{}
	_ clarification.AssessmentPorts        = turnPorts{}
	_ clarification.RecordPorts            = turnPorts{}
	_ clarification.ArtifactPorts          = turnPorts{}
)

func (ports turnPorts) Authority() execution.TurnAuthority { return ports.fence.Authority() }

// ListPublicationReads returns the execution's publication evidence from the
// platform; a platform that keeps none serves no publication-bound read.
func (ports turnPorts) ListPublicationReads(ctx context.Context, includeReplays bool) ([]mcpgithub.PublicationRecord, error) {
	reads, ok := ports.platform.(mcpgithub.PublicationReadPorts)
	if !ok {
		return nil, mcp.ErrToolDependency
	}
	return reads.ListPublicationReads(ctx, includeReplays)
}

// WithSnapshotInstallationFence holds the execution's live authority on the
// platform while a default-branch snapshot is installed.
func (ports turnPorts) WithSnapshotInstallationFence(ctx context.Context, key execution.Key, apply func(context.Context) error) error {
	fence, ok := ports.platform.(mcpgithub.SnapshotInstallationPorts)
	if !ok {
		return mcp.ErrToolDependency
	}
	return fence.WithSnapshotInstallationFence(ctx, key, apply)
}

// HasPriorSuccessfulReview reports from the platform whether the Turn
// already submitted a review.
func (ports turnPorts) HasPriorSuccessfulReview(ctx context.Context) (bool, error) {
	history, ok := ports.platform.(mcpgithub.ReviewHistoryPorts)
	if !ok {
		return false, mcp.ErrToolDependency
	}
	return history.HasPriorSuccessfulReview(ctx)
}

// ReplaySource returns the publication record of a reservation that the
// platform's ledger returned to this registration. A platform that keeps no
// publication evidence beyond its reservations (mcp.ReplayReservationPorts),
// such as the memory platform, supplies the reservation alone.
func (ports turnPorts) ReplaySource(id string) (mcpgithub.PublicationRecord, bool) {
	switch sources := ports.platform.(type) {
	case mcpgithub.ReplaySourcePorts:
		return sources.ReplaySource(id)
	case mcp.ReplayReservationPorts:
		reservation, found := sources.ReplayReservation(id)
		return mcpgithub.PublicationRecord{MutationReservation: reservation}, found
	}
	return mcpgithub.PublicationRecord{}, false
}

// The clarification group's ports record and read the Work Item's
// collaboration, every record fenced by the execution's authority.

func (ports turnPorts) RequestClarification(ctx context.Context, operationID string, questions []collaboration.Question, preflight func(collaboration.Round) error) (collaboration.Round, error) {
	return ports.coordinator.config.Repositories.Collaboration.Request(ctx, ports.fence, ports.turn.WorkItem, operationID, questions, preflight)
}

func (ports turnPorts) ConfirmClarificationPublication(ctx context.Context, workflowID, roundID string, source collaboration.Source) error {
	return ports.coordinator.config.Repositories.Collaboration.ConfirmPublication(ctx, workflowID, roundID, source)
}

func (ports turnPorts) SaveCollaborationArtifact(ctx context.Context, id string, artifact collaboration.RenderedPublication) error {
	return ports.coordinator.config.Repositories.Collaboration.SaveArtifact(ctx, ports.fence, ports.turn.WorkItem, id, artifact)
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
// nothing.
func (ports turnPorts) AdmitReview(ctx context.Context) error {
	evidence, err := ports.ObserveClarification(ctx)
	if err != nil {
		return err
	}
	fenced := evidence.FenceVerdict("submitting a review")
	if fenced == nil {
		return nil
	}
	message, refused := completestage.HumanInputRefusal(fenced)
	if !refused {
		return fenced
	}
	return &mcp.CallRejection{Message: message}
}

// BoundChangeProposal is the reference of the Change Proposal the Turn is
// bound to, with the refs its Turn request carries: the association's, or
// those of the GitHub read that adopted it (V5 r4 K1).
func (ports turnPorts) BoundChangeProposal() (completestage.PullRequest, bool) {
	proposal := ports.turn.ChangeProposal
	if proposal == nil {
		return completestage.PullRequest{}, false
	}
	return completestage.PullRequest{
		ID: proposal.ID, Number: proposal.Number,
		HeadRef: proposal.HeadRef, BaseRef: proposal.BaseRef, BaseRepositoryID: proposal.BaseRepositoryID,
	}, true
}

// AdmitTurnMutation refuses every new GitHub mutation and clarification
// request of a Turn whose activation no longer runs it: one that a Human
// Handoff or the Attempt's completion ended, or that moved on to a later
// Turn request (V5 r1 D5, V5 r2 E2).
func (ports turnPorts) AdmitTurnMutation(ctx context.Context) error {
	state, err := ports.activation(ctx)
	if err != nil {
		return err
	}
	if state.activation.State == repository.ActivationActive && state.activation.TurnRequestID == ports.requestID {
		return nil
	}
	return &mcp.CallRejection{Message: "This Turn's activation has ended, so Omnigrex admits no further GitHub mutation or clarification request of it: " +
		"the Work Item moved to Human Handoff or its Attempt ended. Stop working and end the Turn."}
}

// RecordProposedPublicationTip records the proposed Git tip of a
// publish_changes reservation through the platform, which binds it to the
// claimed execution's own lease before the push, so recovery can reconcile
// the push; a platform that keeps no publication evidence serves no
// publication.
func (ports turnPorts) RecordProposedPublicationTip(ctx context.Context, mutationID, tip string) error {
	tips, ok := ports.platform.(mcpgithub.PublicationTipPorts)
	if !ok {
		return mcp.ErrToolDependency
	}
	return tips.RecordProposedPublicationTip(ctx, mutationID, tip)
}

// CompleteStage resolves the outcome the Turn declares against the Stage of
// the Attempt's snapshot and the Turn's Role, and records the declaration on
// the activation with its verified head, summary, and operation; the
// activation ends with it when the Turn's result is consumed. The record is
// fenced by the execution's authority, so an execution that lost it records
// nothing. Declaring the recorded outcome again returns it again.
func (ports turnPorts) CompleteStage(ctx context.Context, request completestage.Request, evidence definition.Evidence) (definition.Declaration, error) {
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
			return declared(state.stage, *state.activation)
		}
		observed := &observedEvidence{Evidence: evidence}
		declaration, err := state.stage.Declare(ctx, ports.turn.Role, request.Outcome, observed)
		if err != nil {
			return definition.Declaration{}, err
		}
		state.activation.Outcome, state.activation.OutcomeHead = declaration.Outcome, declaration.Head
		state.activation.OutcomeSummary, state.activation.OutcomeOperation = request.Summary, request.OperationID
		// A verified Change Proposal becomes the Work Item's association
		// (Q20) in the same write, so a later Stage finds it. The
		// association of the Pull Request it already records stays as
		// recorded at publication, with its refs (decision D2).
		if observed.proposal != nil && len(observed.proposal.Reference) != 0 && !sameChangeProposal(state.item.ChangeProposal, observed.proposal.Reference) {
			state.item.ChangeProposal = json.RawMessage(observed.proposal.Reference)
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
		return declaration, nil
	}
	return definition.Declaration{}, fmt.Errorf("record the declared outcome: %w", repository.ErrStale)
}

// observedEvidence remembers the Change Proposal evidence a declaration
// observed.
type observedEvidence struct {
	definition.Evidence
	proposal *definition.ChangeProposalEvidence
}

func (evidence *observedEvidence) ChangeProposal(ctx context.Context) (definition.ChangeProposalEvidence, error) {
	proposal, err := evidence.Evidence.ChangeProposal(ctx)
	if err == nil {
		evidence.proposal = &proposal
	}
	return proposal, err
}

// ObserveReview observes the review evidence of the Turn's declaration (Q5)
// on GitHub through the Reviewer App's credential: the Work Item's
// associated Change Proposal, whether it is open, its current head, and
// the native reviews whose author is the Reviewer App, in submission order.
// Only a review submitted after the activation started, one whose ID is
// greater than the activation's review watermark, is evidence of its
// declaration: a review of an earlier Turn never stands in for this one's.
// An activation without a watermark of the associated Change Proposal,
// because the Work Item had no Change Proposal or another one when its Turn
// was first submitted, has no review evidence at all.
func (ports turnPorts) ObserveReview(ctx context.Context) (definition.ReviewEvidence, error) {
	coordinator, repository := ports.coordinator, ports.turn.Repository
	item, err := coordinator.config.Repositories.WorkItems.Get(ctx, ports.turn.WorkItem)
	if err != nil {
		return definition.ReviewEvidence{}, fmt.Errorf("read Work Item %s: %w", ports.turn.WorkItem, err)
	}
	if len(item.ChangeProposal) == 0 {
		return definition.ReviewEvidence{}, nil
	}
	association, err := completestage.DecodePullRequest(item.ChangeProposal)
	if err != nil {
		return definition.ReviewEvidence{}, err
	}
	activation := findActivation(&item, ports.turn.Activation)
	if activation == nil {
		return definition.ReviewEvidence{}, fmt.Errorf("work Item %s has no activation %s", item.ID, ports.turn.Activation)
	}
	if activation.ReviewWatermarkProposal != association.ID {
		return definition.ReviewEvidence{}, fmt.Errorf("%w: the activation recorded no review watermark of the Work Item's associated Change Proposal, so no review of it is evidence of this activation",
			definition.ErrOutcomeEvidence)
	}
	reviewer, err := coordinator.reads.ReviewerLogin(ctx)
	if err != nil {
		return definition.ReviewEvidence{}, err
	}
	credential, err := coordinator.reads.ReviewerCredential(ctx, repository)
	if err != nil {
		return definition.ReviewEvidence{}, err
	}
	github := coordinator.reads.GitHub
	pullRequest, err := github.GetPullRequest(ctx, credential, repository.Owner, repository.Name, int(association.Number))
	if err != nil {
		return definition.ReviewEvidence{}, fmt.Errorf("read the Change Proposal: %w", err)
	}
	if pullRequest.ID != association.ID {
		return definition.ReviewEvidence{}, nil
	}
	evidence := definition.ReviewEvidence{Associated: true, Open: pullRequest.State == "open" && !pullRequest.Merged, Head: pullRequest.Head.SHA}
	reviews, err := github.ListPullRequestReviews(ctx, credential, repository.Owner, repository.Name, int(association.Number))
	if err != nil {
		return definition.ReviewEvidence{}, fmt.Errorf("read the Change Proposal's reviews: %w", err)
	}
	for _, review := range reviews {
		if strings.EqualFold(review.User.Login, reviewer) && review.ID > activation.ReviewWatermark {
			evidence.Reviews = append(evidence.Reviews, definition.NativeReview{State: review.State, Commit: review.CommitID})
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

// sameChangeProposal reports whether two Change Proposal references name the
// same Pull Request.
func sameChangeProposal(recorded, observed []byte) bool {
	if len(recorded) == 0 {
		return false
	}
	left, err := completestage.DecodePullRequest(recorded)
	if err != nil {
		return false
	}
	right, err := completestage.DecodePullRequest(observed)
	return err == nil && left.ID == right.ID && left.Number == right.Number
}
