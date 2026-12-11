package coordinator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/githubsettings"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/github/webhook"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
	"github.com/jozala/omnigrex/internal/stepbudget"
)

// maxReportedReason bounds the reason a rejection report quotes.
const maxReportedReason = 2000

// identities derives the coordinator's identities as name-based UUIDs, so
// that a retried binding derives the same ones.
var identities = uuid.MustParse("4f6d6e69-6772-4578-8000-636f6f726469")

// Repository is a GitHub repository by identity and current name.
type Repository struct {
	ID    int64  `json:"id"`
	Owner string `json:"owner"`
	Name  string `json:"name"`
}

// Issue is the GitHub Issue of a Work Item.
type Issue struct {
	ID     int64 `json:"id"`
	Number int64 `json:"number"`
}

// subject is the GitHub integration's reference to a Work Item (Q21).
type subject struct {
	Integration string     `json:"integration"`
	Repository  Repository `json:"repository"`
	Issue       Issue      `json:"issue"`
}

func decodeSubject(raw json.RawMessage) (subject, error) {
	var decoded subject
	if err := json.Unmarshal(raw, &decoded); err != nil || decoded.Integration != "github" || decoded.Repository.ID <= 0 || decoded.Issue.Number <= 0 {
		return subject{}, fmt.Errorf("the Work Item subject %s is not a GitHub Issue", raw)
	}
	return decoded, nil
}

// workItemID is the provider-neutral identity of the Work Item of a GitHub
// Issue.
func workItemID(repository Repository, issue Issue) string {
	return uuid.NewSHA1(identities, fmt.Appendf(nil, "github:%d:issue:%d", repository.ID, issue.ID)).String()
}

// bindingEvent is the normalized event of a binding label added to an Issue.
type bindingEvent struct {
	deliveryID  string
	label       string
	workflow    string
	senderID    int64
	senderLogin string
	repository  Repository
	issue       Issue
}

var _ webhook.Coordinator = (*Coordinator)(nil)

// ApplyPending implements webhook.Coordinator. Complete applies every event
// before it completes the event's delivery, so the coordinator never leaves
// an event pending.
func (coordinator *Coordinator) ApplyPending(context.Context) (bool, error) { return false, nil }

// Complete implements webhook.Coordinator: it applies one normalized event
// and then completes its claimed delivery. A binding label added to an Issue
// binds it; the closure and the reopening of an Issue change its Work Item's
// lifecycle (Q12); a human event may fire a human trigger of the Work Item's
// Definition or resume it (applyHuman); every other event completes its
// delivery with no other effect. Every effect of a binding and of a
// lifecycle change is idempotent, so a delivery that is delivered again
// after an effect, because a failure was returned before its completion,
// applies once. A binding or lifecycle event that lacks its sender,
// repository, or Issue identity can never be applied and fails permanently.
func (coordinator *Coordinator) Complete(ctx context.Context, claim webhook.Claim, event webhook.NormalizedEvent, _ json.RawMessage) error {
	switch {
	case event.WorkflowBinding != nil:
		binding, err := decodeBinding(event)
		if err != nil {
			return webhook.Permanent(err)
		}
		if err := coordinator.applyBinding(ctx, binding); err != nil {
			return err
		}
	case event.EventName == "issues" && (event.Action == "closed" || event.Action == "reopened"):
		if event.Repository.ID <= 0 || event.Repository.Owner == "" || event.Repository.Name == "" || event.Issue == nil || event.Issue.ID <= 0 || event.Issue.Number <= 0 {
			return webhook.Permanent(fmt.Errorf("the %s event of delivery %s lacks its repository or Issue identity", event.Action, event.DeliveryID))
		}
		where := Repository{ID: event.Repository.ID, Owner: event.Repository.Owner, Name: event.Repository.Name}
		if err := coordinator.applyIssueState(ctx, where, Issue{ID: event.Issue.ID, Number: event.Issue.Number}); err != nil {
			return err
		}
	default:
		human, found, err := decodeHumanEvent(event)
		if err != nil {
			return webhook.Permanent(err)
		}
		if found {
			if err := coordinator.applyHuman(ctx, human); err != nil {
				return err
			}
		}
	}
	if err := coordinator.config.Deliveries.CompleteDelivery(ctx, claim.DeliveryID, claim.ClaimToken); err != nil {
		return fmt.Errorf("complete webhook delivery %s: %w", claim.DeliveryID, err)
	}
	return nil
}

func decodeBinding(event webhook.NormalizedEvent) (bindingEvent, error) {
	if event.EventName != "issues" || event.Action != "labeled" || event.Sender == nil || event.Sender.ID <= 0 || event.Sender.Login == "" ||
		event.Repository.ID <= 0 || event.Repository.Owner == "" || event.Repository.Name == "" ||
		event.Issue == nil || event.Issue.ID <= 0 || event.Issue.Number <= 0 {
		return bindingEvent{}, fmt.Errorf("the binding event of delivery %s lacks its sender, repository, or Issue identity", event.DeliveryID)
	}
	return bindingEvent{
		deliveryID: event.DeliveryID, label: event.Label, workflow: event.WorkflowBinding.Workflow,
		senderID: event.Sender.ID, senderLogin: event.Sender.Login,
		repository: Repository{ID: event.Repository.ID, Owner: event.Repository.Owner, Name: event.Repository.Name},
		issue:      Issue{ID: event.Issue.ID, Number: event.Issue.Number},
	}, nil
}

// applyBinding applies the binding label of a human with write permission or
// above (Q9, Q16); any other actor's label has no effect at all.
func (coordinator *Coordinator) applyBinding(ctx context.Context, event bindingEvent) error {
	// Events of Omnigrex's own Apps never trigger (Q16), whatever
	// permission GitHub reports for the App.
	apps, err := coordinator.apps(ctx)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(apps, func(app string) bool { return strings.EqualFold(app, event.senderLogin) }) {
		return nil
	}
	credential, err := coordinator.credential(ctx, event.repository)
	if err != nil {
		return err
	}
	allowed, err := coordinator.config.GitHub.CanDecideWorkItem(ctx, credential, event.repository.Owner, event.repository.Name, event.senderLogin, event.senderID)
	if err != nil {
		return fmt.Errorf("check the binding actor's permission: %w", err)
	}
	if !allowed {
		return nil
	}
	return coordinator.bind(ctx, credential, event)
}

// bind binds the Issue's Work Item to the label's Workflow and starts its
// first Attempt, or rejects the label. A binding of a closed Issue starts
// nothing (Q12): the Issue's state is read when the binding applies, so a
// binding label added while the Issue is closed never starts a Work Item;
// the label is removed with a comment that explains why. The Workflow's
// Definitions and the
// repository's GitHub settings file must both load at the default branch
// (Q7). The Attempt starts with the activation of the Stage of
// workflow.started, whose start effects run at once. A Work Item bound to
// the same Workflow resumes its due effects, so a repeated binding is
// idempotent; one bound to another Workflow keeps its binding.
func (coordinator *Coordinator) bind(ctx context.Context, credential string, event bindingEvent) error {
	id := workItemID(event.repository, event.issue)
	item, err := coordinator.config.Repositories.WorkItems.Get(ctx, id)
	switch {
	case err == nil:
		return coordinator.rebind(ctx, credential, event, item)
	case !errors.Is(err, repository.ErrNotFound):
		return fmt.Errorf("read Work Item %s: %w", id, err)
	}
	if open, err := coordinator.issueOpen(ctx, credential, event.repository, event.issue); err != nil {
		return err
	} else if !open {
		// A closed Issue starts no work (Q12), and reopening it starts
		// none either, so the label is rejected like any binding that
		// does not bind.
		return coordinator.reject(ctx, credential, event, id, "the Issue is closed, and a closed Issue starts no work. Reopen it, then add the label again.")
	}
	started, rejection, err := coordinator.startAttempt(ctx, credential, event, id)
	if err != nil || rejection != "" {
		if rejection != "" {
			return coordinator.reject(ctx, credential, event, id, rejection)
		}
		return err
	}
	reference, err := json.Marshal(subject{Integration: "github", Repository: event.repository, Issue: event.issue})
	if err != nil {
		return err
	}
	item = repository.WorkItem{ID: id, Subject: reference, Workflow: event.workflow}
	started.begin(&item, coordinator.config.Now())
	created, err := coordinator.config.Repositories.WorkItems.Create(ctx, item)
	if errors.Is(err, repository.ErrExists) {
		return coordinator.rebind(ctx, credential, event, created)
	}
	if err != nil {
		return fmt.Errorf("create Work Item %s: %w", id, err)
	}
	coordinator.logChange(ctx, repository.WorkItem{}, created)
	return coordinator.drain(ctx, created.ID)
}

// attemptStart is the first Attempt of a Work Item, loaded for its binding:
// the Workflow's Definition at the default branch, its snapshot, and the
// Stage that workflow.started activates.
type attemptStart struct {
	definition definition.Definition
	snapshot   definition.Snapshot
	stage      definition.Stage
	profile    string
	stepBudget stepbudget.Limit
	// completedLabel and handoffLabel are the COMPLETED and Human Handoff
	// labels of the GitHub settings the Attempt starts with (V5 r1).
	completedLabel, handoffLabel string
}

// begin appends the first Attempt to item, with the activation of the
// workflow.started Stage in a new Participant of its Agent Profile (Q22),
// and starts it at now.
func (start attemptStart) begin(item *repository.WorkItem, now time.Time) {
	participant := participantFor(item, start.profile)
	activationID := activationIdentity(item.ID, 1, 1)
	item.Attempts = append(item.Attempts, repository.Attempt{
		Number: 1, Definition: start.snapshot.Hash, SourceCommit: start.snapshot.SourceCommit, State: repository.AttemptActive,
		CompletedLabel: start.completedLabel, HandoffLabel: start.handoffLabel,
		Activations: []repository.Activation{{
			ID: activationID, Stage: start.stage.Name(), Trigger: definition.EventWorkflowStarted, State: repository.ActivationPending,
			Participant: participant.ID, TurnRequestID: activationID,
		}},
	})
	(&engine{item: item, definition: start.definition, stepBudget: start.stepBudget, now: now}).start(0)
}

// startAttempt loads the first Attempt that a binding starts on Work Item id: the
// Workflow's Definitions and the repository's GitHub settings file must
// both load at the default branch (Q7), and a Stage must be activated by
// workflow.started. It stores the Definition snapshot. A rejection is the
// reason the binding label is rejected for.
func (coordinator *Coordinator) startAttempt(ctx context.Context, credential string, event bindingEvent, id string) (attemptStart, string, error) {
	if !definition.ValidWorkflowName(event.workflow) {
		return attemptStart{}, fmt.Sprintf("`%s` is not a Workflow name.", event.workflow), nil
	}
	set, err := coordinator.definitions.Load(ctx, credential, event.repository.Owner, event.repository.Name)
	if errors.Is(err, definition.ErrInvalidDefinition) || errors.Is(err, definition.ErrInvalidCommitSHA) {
		return attemptStart{}, "the Workflow Definitions of the default branch do not load: " + err.Error(), nil
	}
	if err != nil {
		return attemptStart{}, "", fmt.Errorf("load the Workflow Definitions: %w", err)
	}
	loaded, found := set.Definition(event.workflow)
	if !found {
		return attemptStart{}, fmt.Sprintf("the default branch at %s defines no Workflow `%s` under %s.", set.CommitSHA(), event.workflow, definition.Directory), nil
	}
	stage, found := loaded.Activated(definition.EventWorkflowStarted)
	if !found {
		return attemptStart{}, fmt.Sprintf("no Stage of Workflow `%s` is activated by %s.", event.workflow, definition.EventWorkflowStarted), nil
	}
	settings, err := coordinator.settings(ctx, credential, event.repository, set.CommitSHA())
	if errors.Is(err, githubsettings.ErrInvalid) {
		return attemptStart{}, "the GitHub settings file of the default branch does not load: " + err.Error(), nil
	} else if err != nil {
		return attemptStart{}, "", err
	}
	if reason, conflict := projectedLabelConflict(set, settings); conflict {
		return attemptStart{}, "the Workflow Definitions of the default branch do not load: " + reason, nil
	}
	profile, _ := set.Profile(stage.Profile())
	snapshot, err := loaded.Snapshot(set.CommitSHA())
	if err != nil {
		return attemptStart{}, "", err
	}
	if err := coordinator.config.Repositories.Snapshots.Put(ctx, repository.DefinitionSnapshot{Hash: snapshot.Hash, Canonical: snapshot.Canonical}); err != nil {
		return attemptStart{}, "", fmt.Errorf("store the Definition snapshot: %w", err)
	}
	return attemptStart{
		definition: loaded, snapshot: snapshot, stage: stage, profile: string(profile.Name()), stepBudget: coordinator.config.StepBudget,
		completedLabel: settings.CompletedLabel, handoffLabel: settings.HumanHandoffLabel,
	}, "", nil
}

// projectedLabelConflict reports a Definition of the set that names the
// COMPLETED or the Human Handoff label of the repository's GitHub settings,
// in any case, as a status label or in a label action, hooks included:
// those labels are Omnigrex's own labels of the repository (Q12, Q19, Q28),
// so such a Definition is invalid there, as any invalid Definition fails
// the whole load (Q7).
func projectedLabelConflict(set definition.Set, settings githubsettings.Settings) (string, bool) {
	projected := map[string]string{settings.CompletedLabel: "COMPLETED", settings.HumanHandoffLabel: "Human Handoff"}
	for _, name := range set.Names() {
		loaded, _ := set.Definition(name)
		for _, label := range githubprovider.Labels(loaded) {
			for _, own := range settings.Labels() {
				if githubsettings.SameLabel(label, own) {
					return fmt.Sprintf("the Workflow `%s` names the label `%s`, which is the %s label `%s` of %s.", name, label, projected[own], own, githubsettings.Path), true
				}
			}
		}
	}
	return "", false
}

// rebind handles a binding label of an already bound Work Item. A dormant
// Work Item, whose Issue was reopened after it was closed, starts its next
// Attempt at the Stage of workflow.started through the one path of every
// new Attempt (newAttempt, Q12): on the Change Proposal its earlier work
// opened, carried or adopted, in its own Participants and collaboration
// (Q22), once the Participant retention of the closure is released and the
// clarification rounds of its earlier Attempts are retired. A closed Issue
// (V7 r3 P2), merged work, or a Turn that the closure stopped and that is
// still finishing refuses the rebind with a comment, and the refused label
// stays on the Issue: the finishing refusal says to remove it and add it
// again (V7 r3 P7). A Work Item whose Issue was reopened after the closure,
// before the reopening applied, first applies it. Any other Work Item bound
// to the same Workflow resumes its due effects, so a repeated binding is
// idempotent; one bound to another Workflow keeps its binding.
func (coordinator *Coordinator) rebind(ctx context.Context, credential string, event bindingEvent, item repository.WorkItem) error {
	if item.Workflow != event.workflow {
		return coordinator.reject(ctx, credential, event, item.ID, fmt.Sprintf("this Issue is already bound to Workflow `%s`, and a binding never changes.", item.Workflow))
	}
	restart := humanEvent{
		delivery: event.deliveryID, repository: event.repository, kind: triggerBinding, value: event.workflow, issue: event.issue,
		actor: webhook.Actor{ID: event.senderID, Login: event.senderLogin, Type: "User"},
	}
	if !item.Closed && !item.Dormant {
		return coordinator.drain(ctx, item.ID)
	}
	open, err := coordinator.issueOpen(ctx, credential, event.repository, event.issue)
	if err != nil {
		return err
	}
	if !open {
		// A closed Issue starts no work (Q12), as for every other human
		// trigger (V7 r3 P2). The refused label stays on the Issue, so it
		// starts work only when it is added again (V7 r4 Q3).
		again := fmt.Sprintf("Reopen the Issue, then remove the label `%s` and add it again.", event.label)
		_, err := coordinator.refuseClosed(ctx, credential, restart, item, again)
		return err
	}
	if item.Closed {
		// The Issue's reopening has not applied yet: it applies now, as its
		// own delivery would, since the Issue state is level-based.
		if err := coordinator.applyIssueState(ctx, event.repository, event.issue); err != nil {
			return err
		}
		if item, err = coordinator.config.Repositories.WorkItems.Get(ctx, item.ID); err != nil {
			return fmt.Errorf("read Work Item %s: %w", item.ID, err)
		}
	}
	for range staleRetries {
		if !item.Dormant {
			return coordinator.drain(ctx, item.ID)
		}
		latest := item.Attempts[len(item.Attempts)-1]
		var outcome fired
		if unfinishedTurn(latest) {
			again := fmt.Sprintf("Remove the label `%s` and add it again once it has finished.", event.label)
			outcome, err = coordinator.refuseAttempt(ctx, credential, restart, item, finishingRefusal(latest, again))
		} else {
			outcome, err = coordinator.newAttempt(ctx, credential, restart, item, "", nil)
		}
		if errors.Is(err, repository.ErrStale) {
			if item, err = coordinator.config.Repositories.WorkItems.Get(ctx, item.ID); err != nil {
				return fmt.Errorf("read Work Item %s: %w", item.ID, err)
			}
			continue
		}
		if err != nil || outcome != changed {
			return err
		}
		return coordinator.drain(ctx, item.ID)
	}
	return fmt.Errorf("start the next Attempt of Work Item %s: %w", item.ID, repository.ErrStale)
}

// issueOpen reads whether the Issue is open now.
func (coordinator *Coordinator) issueOpen(ctx context.Context, credential string, repository Repository, issue Issue) (bool, error) {
	read, err := coordinator.config.GitHub.GetIssue(ctx, credential, repository.Owner, repository.Name, int(issue.Number))
	if err != nil {
		return false, fmt.Errorf("read the state of Issue #%d: %w", issue.Number, err)
	}
	if read.ID != issue.ID {
		return false, fmt.Errorf("issue #%d is no longer the Issue %d", issue.Number, issue.ID)
	}
	return read.State == "open", nil
}

// applyIssueState brings the Work Item of an Issue that was closed or
// reopened to the Issue's state when the event applies, read from GitHub,
// so that a replayed or reordered delivery applies the current state (Q12).
// An Issue without a Work Item changes nothing.
//
// The closure ends the Work Item: its ACTIVE Attempt, if any, is cancelled
// (engine.cancel), and the retention of its Participants is scheduled once
// per closure, if the platform keeps retention and the retention can
// succeed (retainable); a COMPLETED or handed-off Attempt stays as it is.
// The reopening leaves the closed Work Item dormant: nothing runs until a
// binding (rebind) or a human trigger (fire) starts its next Attempt.
func (coordinator *Coordinator) applyIssueState(ctx context.Context, where Repository, issue Issue) error {
	id := workItemID(where, issue)
	if _, err := coordinator.config.Repositories.WorkItems.Get(ctx, id); errors.Is(err, repository.ErrNotFound) {
		return nil
	} else if err != nil {
		return fmt.Errorf("read Work Item %s: %w", id, err)
	}
	credential, err := coordinator.credential(ctx, where)
	if err != nil {
		return err
	}
	open, err := coordinator.issueOpen(ctx, credential, where, issue)
	if err != nil {
		return err
	}
	for range staleRetries {
		item, err := coordinator.config.Repositories.WorkItems.Get(ctx, id)
		if err != nil {
			return fmt.Errorf("read Work Item %s: %w", id, err)
		}
		next := item.Clone()
		switch {
		case !open && !item.Closed:
			if err := coordinator.close(ctx, &next); err != nil {
				return err
			}
		case open && item.Closed:
			next.Closed, next.Dormant = false, true
		default:
			return coordinator.drain(ctx, id)
		}
		saved, err := coordinator.config.Repositories.WorkItems.Save(ctx, next)
		if errors.Is(err, repository.ErrStale) {
			continue
		}
		if err != nil {
			return fmt.Errorf("record the Issue state of Work Item %s: %w", id, err)
		}
		coordinator.logChange(ctx, item, saved)
		if saved.Closed {
			cancelled := len(saved.Attempts) > 0 && saved.Attempts[len(saved.Attempts)-1].State == repository.AttemptCancelled && item.Attempts[len(item.Attempts)-1].State == repository.AttemptActive
			coordinator.config.Logger.InfoContext(ctx, "an Issue was closed; its Work Item ended", "work_item", id, "attempt", saved.Attempts[len(saved.Attempts)-1].Number, "cancelled", cancelled)
		} else {
			coordinator.config.Logger.InfoContext(ctx, "an Issue was reopened; its Work Item is dormant until a binding or a human trigger starts its next Attempt", "work_item", id)
		}
		return coordinator.drain(ctx, id)
	}
	return fmt.Errorf("record the Issue state of Work Item %s: %w", id, repository.ErrStale)
}

// close ends the Work Item of a closed Issue (Q12).
func (coordinator *Coordinator) close(ctx context.Context, item *repository.WorkItem) error {
	item.Closed, item.Dormant = true, false
	latest := len(item.Attempts) - 1
	restored, err := coordinator.restore(ctx, item.Attempts[latest].Definition)
	if err != nil {
		return err
	}
	changed := &engine{item: item, attempt: latest, definition: restored, stepBudget: coordinator.config.StepBudget, now: coordinator.config.Now()}
	if _, active := item.ActiveAttempt(); active {
		changed.cancel()
	}
	if coordinator.config.Retention == nil || !retainable(*item, item.Effects) {
		return nil
	}
	closures := 0
	for _, effect := range item.Effects {
		if effect.Kind == effectRetainParticipants {
			closures++
		}
	}
	activations := item.Attempts[latest].Activations
	deadline := coordinator.config.Now().Add(coordinator.config.ParticipantRetention).UTC().Truncate(time.Microsecond)
	changed.enqueue(activations[len(activations)-1].ID, fmt.Sprintf(listRetain, closures+1), 0, effectRetainParticipants, deadline.Format(time.RFC3339Nano))
	return nil
}

// live reports whether the platform holds the Participant (V7 r4 Q2): it is
// not retired because the platform collected it, and a Turn submission of
// an activation running it, which provisions its Agent Session first, was
// tried. A Participant that an Attempt appended, or re-pointed an
// activation to, whose first Turn submission was never tried, is not live.
func live(item repository.WorkItem, participant repository.Participant) bool {
	return !participant.Retired && slices.ContainsFunc(item.Effects, func(effect repository.Effect) bool {
		if effect.Kind != effectSubmitTurn || effect.State != repository.EffectDone && effect.Tries == 0 {
			return false
		}
		activation := findActivation(&item, effect.Activation)
		return activation != nil && activation.Participant == participant.ID
	})
}

// retainable reports whether a Participant retention of the Work Item,
// queued after effects, can succeed (V7 r3 P5): one of its Participants is
// live on the platform (live), and no retention is live after effects
// (liveRetention), since the platform refuses to schedule a retention
// beside a live one, or for a Work Item without a live Participant. A
// closure queues the retention only when it is retainable, and the
// retention schedules nothing when it is no longer retainable once the
// effects before it ended (runEffect): a release that was still running
// when the closure queued it may have failed for good, or retired every
// Participant as collected, since.
func retainable(item repository.WorkItem, effects []repository.Effect) bool {
	return !liveRetention(effects) &&
		slices.ContainsFunc(item.Participants, func(participant repository.Participant) bool { return live(item, participant) })
}

// liveRetention reports whether effects leave a Participant retention of the
// Work Item live: the latest retention or release of the retention among
// them is a retention that a closure queued, or a release that failed for
// good and so left the retention it could not release live. A release that
// is DONE, or PENDING, which runs to its end before anything queued after
// it, releases the retention (V7 r3 P1). A release that a closure SKIPPED
// was never tried (engine.cancelSkips), so it never took effect, and the
// retention it would have released is still live (V7 r2 M14).
func liveRetention(effects []repository.Effect) bool {
	for index := len(effects) - 1; index >= 0; index-- {
		switch effect := effects[index]; effect.Kind {
		case effectReleaseRetention:
			if effect.State != repository.EffectSkipped {
				return effect.State == repository.EffectFailed
			}
		case effectRetainParticipants:
			return true
		}
	}
	return false
}

// participantOf is the Participant of a Work Item's Workflow for an Agent
// Profile, with its Agent Session (Q22): the generation of the Profile's
// Participants that retired before it, from 0, names a new identity.
func participantOf(workItem, profile string, generation int) repository.Participant {
	suffix := ""
	if generation > 0 {
		suffix = fmt.Sprintf(":%d", generation)
	}
	return repository.Participant{
		ID:        uuid.NewSHA1(identities, []byte(workItem+":participant:"+profile+suffix)).String(),
		Profile:   profile,
		SessionID: uuid.NewSHA1(identities, []byte(workItem+":session:"+profile+suffix)).String(),
	}
}

// activationIdentity is the identity of an Attempt's activation, which is
// also the identity of its Turn request. It starts with the Work Item ID.
func activationIdentity(workItem string, attempt, activation int) string {
	return fmt.Sprintf("%s.%d.%d", workItem, attempt, activation)
}

// workItemOfRequest returns the Work Item ID a Turn request identity starts
// with.
func workItemOfRequest(requestID string) string {
	id, _, _ := strings.Cut(requestID, ".")
	return id
}

// reject removes a binding label that does not bind and reports why in one
// Omnigrex comment on the Issue. Both effects are level-based, so a retried
// delivery repeats neither.
func (coordinator *Coordinator) reject(ctx context.Context, credential string, event bindingEvent, workItem, reason string) error {
	issue := issueOf{coordinator: coordinator, credential: credential, reference: subject{Repository: event.repository, Issue: event.issue}}
	if err := issue.remove(ctx, event.label); err != nil {
		return fmt.Errorf("remove the rejected binding label: %w", err)
	}
	if runes := []rune(reason); len(runes) > maxReportedReason {
		reason = string(runes[:maxReportedReason]) + "..."
	}
	body := fmt.Sprintf("Omnigrex did not bind this Issue to Workflow `%s` and removed the label `%s`: %s", event.workflow, event.label, reason)
	if err := issue.comment(ctx, workItem, "binding-rejected-"+event.deliveryID, body); err != nil {
		return fmt.Errorf("report the rejected binding: %w", err)
	}
	return nil
}
