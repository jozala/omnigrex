package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/github/webhook"
)

// BranchPrefix starts the branches of Work Items (branch).
const BranchPrefix = "omnigrex/"

// Intake is the provider's webhook intake bound to a core: the webhook
// Processor's webhook.Coordinator, which decodes the normalized events into
// the core's neutral triggers, and the webhook.TriggerCommands of the Issue
// collaboration.
type Intake struct {
	provider *Integration
	core     integration.Core
}

var (
	_ webhook.Coordinator     = (*Intake)(nil)
	_ webhook.TriggerCommands = (*Intake)(nil)
)

// Intake returns the provider's webhook intake bound to core.
func (provider *Integration) Intake(core integration.Core) *Intake {
	return &Intake{provider: provider, core: core}
}

// ApplyPending implements webhook.Coordinator. Complete applies every event
// before it completes the event's delivery, so the intake never leaves an
// event pending.
func (intake *Intake) ApplyPending(context.Context) (bool, error) { return false, nil }

// apply delivers what event tells to the core.
func (intake *Intake) apply(ctx context.Context, event webhook.NormalizedEvent) error {
	if event.InstallationsChanged {
		return intake.core.FindRepositories(ctx)
	}
	trigger, found, err := intake.trigger(ctx, event)
	if err != nil || !found {
		return err
	}
	return intake.core.Receive(ctx, trigger)
}

// Complete implements webhook.Coordinator: it delivers the trigger of one
// normalized event to the core and then completes its claimed delivery. A
// binding label added to an Issue binds it (Q9); the closure and the
// reopening of an Issue change its Work Item's lifecycle (Q12); a label
// removed from a Work Item's Issue has its states presented again
// (presentation); a human's label, trigger command, review, or push may
// fire a human trigger of the Work Item's Definition or resume it; a change of
// the App's installations has the core find its repositories again; every
// other event completes its delivery with no trigger. Events of Omnigrex's own
// Apps never reach the core (Q16), except the closing and the reopening of an
// Issue (decision 0106), and the core receives the actor's repository role as
// the trigger's permission, which it resolves only when it needs it. The
// Developer App's credential is resolved once for the whole delivery
// (deliveryCredential). Every effect of a trigger is idempotent, so a
// delivery that is delivered again after an effect, because a failure was
// returned before its completion, applies once. An event that lacks its
// sender, repository, or Issue identity can never be applied and fails
// permanently.
func (intake *Intake) Complete(ctx context.Context, claim webhook.Claim, event webhook.NormalizedEvent, _ json.RawMessage) error {
	label, pullRequest := "", int64(0)
	switch {
	case event.EventName == "issues" && event.Action == "labeled":
		label = event.Label
	case event.EventName == "pull_request" && event.Action == "labeled" && event.PullRequest != nil:
		label, pullRequest = event.Label, event.PullRequest.Number
	}
	ctx = withDelivery(ctx, event.DeliveryID, repositoryOf(event), label, pullRequest)
	err := intake.apply(ctx, event)
	if errors.Is(err, integration.ErrInvalidTrigger) {
		return webhook.Permanent(err)
	}
	if err != nil {
		return err
	}
	if err := intake.provider.config.Deliveries.CompleteDelivery(ctx, claim.DeliveryID, claim.ClaimToken); err != nil {
		return fmt.Errorf("complete webhook delivery %s: %w", claim.DeliveryID, err)
	}
	return nil
}

// SubscribesTriggerCommand implements webhook.TriggerCommands: whether the
// Work Item's Workflow subscribes the trigger command name now, as the core
// decides it.
func (intake *Intake) SubscribesTriggerCommand(ctx context.Context, workItemID, name string) (bool, error) {
	return intake.core.Subscribes(ctx, workItemID, definition.TriggerAction, name)
}

// WorkflowTriggerCommands implements webhook.TriggerCommands: every action of
// the Work Item's Workflow, which its command runs, with its Stage and its
// description, as the core lists them (M7-Q61, UI-Q11).
func (intake *Intake) WorkflowTriggerCommands(ctx context.Context, workItemID string) ([]collaboration.TriggerCommand, error) {
	subscriptions, err := intake.core.Subscriptions(ctx, workItemID, definition.TriggerAction)
	if err != nil {
		return nil, err
	}
	commands := make([]collaboration.TriggerCommand, 0, len(subscriptions))
	for _, subscription := range subscriptions {
		commands = append(commands, collaboration.TriggerCommand{Name: subscription.Trigger.Value, Stage: subscription.Stage, Description: subscription.Trigger.Description})
	}
	return commands, nil
}

// trigger decodes the trigger of a normalized event, if it has one. While
// GitHub collaboration is off, only the closing and reopening of an Issue is
// one of those on an Issue.
func (intake *Intake) trigger(ctx context.Context, event webhook.NormalizedEvent) (integration.Trigger, bool, error) {
	if intake.provider.config.CollaborationOff && event.Issue != nil && event.PullRequest == nil && event.Action != "closed" && event.Action != "reopened" {
		return integration.Trigger{}, false, nil
	}
	switch {
	case event.WorkflowBinding != nil:
		if event.EventName != "issues" || event.Action != "labeled" || event.Sender == nil || event.Sender.ID <= 0 || event.Sender.Login == "" ||
			!identified(event) || event.Issue == nil || event.Issue.ID <= 0 || event.Issue.Number <= 0 {
			return integration.Trigger{}, false, webhook.Permanent(fmt.Errorf("the binding event of delivery %s lacks its sender, repository, or Issue identity", event.DeliveryID))
		}
		trigger := integration.Trigger{Delivery: event.DeliveryID, Kind: integration.TriggerBinding, Value: event.WorkflowBinding.Workflow, Actor: humanActor(event.Sender)}
		return intake.human(ctx, trigger, *event.Sender, repositoryOf(event), func(context.Context, func() (string, error)) (integration.WorkItemReference, bool, error) {
			return issueWorkItem(event), true, nil
		})
	case event.EventName == "issues" && (event.Action == "closed" || event.Action == "reopened"):
		if !identified(event) || event.Issue == nil || event.Issue.ID <= 0 || event.Issue.Number <= 0 {
			return integration.Trigger{}, false, webhook.Permanent(fmt.Errorf("the %s event of delivery %s lacks its repository or Issue identity", event.Action, event.DeliveryID))
		}
		return integration.Trigger{Delivery: event.DeliveryID, Kind: integration.TriggerLifecycle, Value: event.Action, WorkItem: issueWorkItem(event), Actor: humanActor(event.Sender)}, true, nil
	case event.EventName == "issues" && event.Action == "unlabeled":
		return intake.presentation(ctx, event)
	case event.EventName == "pull_request" && (event.Action == "closed" || event.Action == "reopened"):
		if !identified(event) || event.PullRequest == nil || event.PullRequest.ID <= 0 || event.PullRequest.Number <= 0 {
			return integration.Trigger{}, false, webhook.Permanent(fmt.Errorf("the %s event of delivery %s lacks its repository or Pull Request identity", event.Action, event.DeliveryID))
		}
		associated, err := EncodePullRequest(PullRequest{ID: event.PullRequest.ID, Number: event.PullRequest.Number})
		if err != nil {
			return integration.Trigger{}, false, err
		}
		state := integration.ChangeProposalOpen
		switch {
		case event.PullRequest.Merged:
			state = integration.ChangeProposalMerged
		case event.Action == "closed":
			state = integration.ChangeProposalClosed
		}
		return integration.Trigger{
			Delivery: event.DeliveryID, Kind: integration.TriggerChangeProposal, Value: string(state), WorkItem: integration.WorkItemReference{Repository: repositoryOf(event)},
			Associated: associated, Actor: humanActor(event.Sender),
		}, true, nil
	}
	return intake.humanTrigger(ctx, event)
}

// presentation decodes the presentation trigger of a label that a GitHub
// User removed from an Issue when it is an indicator that presents one of
// the states of the Issue's Work Item now (Core.Presents), which the
// core's presentation then restores (plan section 3.11, decision 0069). As for a human trigger, only a GitHub User's
// removal is one, so the removals of the Omnigrex Apps, such as of a
// consumed trigger label or of an indicator whose state ended, cost no
// lookup and never reach the core (Q16). A removal on an Issue without a
// Work Item, or of a label that presents none of its states now, costs no
// GitHub read and no lookup either, so the App check comes last. One that
// lacks its sender, repository, Issue, or label identity can never be
// applied and fails permanently.
func (intake *Intake) presentation(ctx context.Context, event webhook.NormalizedEvent) (integration.Trigger, bool, error) {
	if event.Sender == nil || event.Sender.ID <= 0 || event.Sender.Login == "" || !identified(event) || event.Issue == nil || event.Issue.ID <= 0 || event.Issue.Number <= 0 || event.Label == "" {
		return integration.Trigger{}, false, webhook.Permanent(fmt.Errorf("the unlabeled event of delivery %s lacks its sender, repository, Issue, or label identity", event.DeliveryID))
	}
	if event.Sender.Type != "User" {
		return integration.Trigger{}, false, nil
	}
	trigger := integration.Trigger{Delivery: event.DeliveryID, Kind: integration.TriggerPresentation, WorkItem: issueWorkItem(event)}
	shown, err := intake.core.Presents(ctx, trigger)
	if err != nil {
		return integration.Trigger{}, false, err
	}
	if _, presents := shownLabels(shown).find(event.Label); !presents {
		return integration.Trigger{}, false, nil
	}
	if own, err := intake.own(ctx, *event.Sender); err != nil || own {
		return integration.Trigger{}, false, err
	}
	return trigger, true, nil
}

// humanTrigger decodes the human trigger of a normalized event, if it is
// one: a label added to an Issue or a Pull Request, a trigger command on
// either, a submitted review in a trigger state, or a push to a Change
// Proposal branch, by a GitHub User. One that lacks the identities a
// trigger needs can never be applied and is a permanent error. The Work
// Item is the one of the Issue for a label or a command on it; for a label,
// a command, or a review on a Pull Request, the one whose Change Proposal the
// Pull Request is, or else the one whose Omnigrex marker it carries, which the
// core fires only on the Work Item's current Change Proposal (Q16, decision
// 0021); for a push, the one whose branch it updated.
func (intake *Intake) humanTrigger(ctx context.Context, event webhook.NormalizedEvent) (integration.Trigger, bool, error) {
	trigger := integration.Trigger{Delivery: event.DeliveryID}
	var actor webhook.Actor
	if event.Sender != nil {
		actor = *event.Sender
	}
	var issue Issue
	if event.Issue != nil {
		issue = Issue{ID: event.Issue.ID, Number: event.Issue.Number}
	}
	repository := repositoryOf(event)
	byIssue := false
	var proposal *ChangeProposalReference
	switch {
	case (event.EventName == "issues" || event.EventName == "pull_request" && event.PullRequest != nil) && event.Action == "labeled" && event.Label != "":
		trigger.Kind, trigger.Value, byIssue = TriggerLabel, event.Label, event.EventName == "issues"
		if sameLabel(event.Label, resumeLabel) {
			trigger.Kind, trigger.Value = integration.TriggerResume, ""
		}
		if !byIssue {
			proposal = &ChangeProposalReference{Repository: repository, ID: event.PullRequest.ID, Number: event.PullRequest.Number, HeadRef: event.PullRequest.HeadRef}
		}
	case event.EventName == "issue_comment" && event.Command != nil:
		trigger.Kind, trigger.Value, byIssue = definition.TriggerAction, event.Command.Name, event.PullRequest == nil
		trigger.Comment, trigger.Text = event.Command.Comment, event.Command.Text
		if !byIssue {
			// A comment names its Pull Request only by its number.
			proposal = &ChangeProposalReference{Repository: repository, Number: event.PullRequest.Number}
		}
	case event.EventName == "pull_request_review" && event.Review != nil && event.PullRequest != nil:
		if event.Review.State != definition.ReviewApproved && event.Review.State != definition.ReviewChangesRequested {
			return integration.Trigger{}, false, nil
		}
		trigger.Kind, trigger.Value, trigger.Revision = definition.TriggerReview, event.Review.State, event.Review.CommitID
		proposal = &ChangeProposalReference{Repository: repository, ID: event.PullRequest.ID, Number: event.PullRequest.Number, HeadRef: event.PullRequest.HeadRef}
		// The review was recorded when its delivery was ingested (IngestReview).
		input, err := json.Marshal(integration.TriggerInput{Review: reviewOperation(event.Review.ID)})
		if err != nil {
			return integration.Trigger{}, false, err
		}
		trigger.Input = input
		actor = webhook.Actor{}
		if event.Review.User != nil {
			actor = *event.Review.User
		}
	case event.EventName == "push" && event.Push != nil:
		trigger.Kind, trigger.Value, trigger.Revision = TriggerPush, PushChangeProposal, event.Push.After
		proposal = &ChangeProposalReference{Repository: repository, HeadRef: event.Push.Branch}
	default:
		return integration.Trigger{}, false, nil
	}
	if actor.ID <= 0 || actor.Login == "" || !identified(event) || byIssue && (issue.ID <= 0 || issue.Number <= 0) {
		return integration.Trigger{}, false, webhook.Permanent(fmt.Errorf("the human event of delivery %s lacks its actor, repository, or Issue identity", event.DeliveryID))
	}
	// Only a GitHub User's events trigger.
	if actor.Type != "User" {
		return integration.Trigger{}, false, nil
	}
	trigger.Actor = humanActor(&actor)
	if proposal != nil {
		// A label, a command, or the resume label made on a Pull Request
		// is made on the Change Proposal it may be.
		trigger.OnChangeProposal = trigger.Kind != definition.TriggerReview && trigger.Kind != TriggerPush
		if trigger.OnChangeProposal && proposal.Number <= 0 {
			return integration.Trigger{}, false, webhook.Permanent(fmt.Errorf("the human event of delivery %s lacks its Pull Request identity", event.DeliveryID))
		}
		encoded, err := json.Marshal(proposal)
		if err != nil {
			return integration.Trigger{}, false, err
		}
		trigger.ChangeProposal = encoded
		if proposal.Number > 0 {
			if trigger.Associated, err = numberedPullRequest(proposal.Number); err != nil {
				return integration.Trigger{}, false, err
			}
		}
	}
	return intake.human(ctx, trigger, actor, repository, func(ctx context.Context, credential func() (string, error)) (integration.WorkItemReference, bool, error) {
		switch {
		case trigger.Kind == TriggerPush:
			number, found := branchWorkItem(event.Push.Branch)
			return integration.WorkItemReference{Repository: repository, Number: number}, found, nil
		case !byIssue:
			return integration.WorkItemReference{ID: event.PullRequest.WorkflowMarkerID, Repository: repository}, true, nil
		}
		return issueWorkItem(event), true, nil
	})
}

// humanActor is the GitHub User actor as the author of an entry, or the zero
// Person for any other actor.
func humanActor(actor *webhook.Actor) repository.Person {
	if actor == nil || actor.Type != "User" || actor.Login == "" {
		return repository.Person{}
	}
	return repository.Person{Kind: repository.PersonGitHubUser, Name: actor.Login, ExternalID: strconv.FormatInt(actor.ID, 10)}
}

// issueWorkItem names the Work Item of an event's Issue by the Issue, which
// the core resolves (integration.Trigger.WorkItem).
func issueWorkItem(event webhook.NormalizedEvent) integration.WorkItemReference {
	return integration.WorkItemReference{Repository: repositoryOf(event), Issue: Issue{ID: event.Issue.ID, Number: event.Issue.Number}}
}

// branchWorkItem is the number of the Work Item whose branch name is, if it
// is one.
func branchWorkItem(name string) (int64, bool) {
	number, err := strconv.ParseInt(strings.TrimPrefix(name, BranchPrefix+"w-"), 10, 64)
	return number, err == nil && number > 0 && name == branch(integration.WorkItemReference{Number: number})
}

// identified reports whether an event names its repository.
func identified(event webhook.NormalizedEvent) bool {
	return event.Repository.ID > 0 && event.Repository.Owner != "" && event.Repository.Name != ""
}

// repositoryOf is the repository of an event.
func repositoryOf(event webhook.NormalizedEvent) Repository {
	return Repository{ID: event.Repository.ID, Owner: event.Repository.Owner, Name: event.Repository.Name}
}

// own reports whether an Omnigrex App is the actor: its occurrences never
// trigger (Q16), whatever permission GitHub reports for the App.
func (intake *Intake) own(ctx context.Context, actor webhook.Actor) (bool, error) {
	apps, err := intake.provider.apps(ctx)
	if err != nil {
		return false, err
	}
	return ownLogin(apps, actor.Login), nil
}

// ownLogin reports whether login is one of apps, the Omnigrex Apps' bot
// logins.
func ownLogin(apps []string, login string) bool {
	return slices.ContainsFunc(apps, func(app string) bool { return strings.EqualFold(app, login) })
}

// human completes the trigger of a human's occurrence: the occurrence of an
// Omnigrex App is no trigger (own), nor is one that concerns no Work Item
// (workItem, Core.Concerns). The trigger carries the Work Item reference and
// the actor's repository role as a permission that the core resolves only
// once the occurrence matched; for a binding it is write if the actor may
// decide the Work Item and none otherwise. As before the provider boundary,
// a binding filters the Apps first, and any other occurrence after the core
// found its Work Item.
func (intake *Intake) human(ctx context.Context, trigger integration.Trigger, actor webhook.Actor, repository Repository, workItem func(context.Context, func() (string, error)) (integration.WorkItemReference, bool, error)) (integration.Trigger, bool, error) {
	binding := trigger.Kind == integration.TriggerBinding
	if binding {
		if own, err := intake.own(ctx, actor); err != nil || own {
			return integration.Trigger{}, false, err
		}
	}
	resolve := func() (string, error) {
		return intake.provider.deliveryCredential(ctx, trigger.Delivery, repository)
	}
	reference, found, err := workItem(ctx, resolve)
	if err != nil || !found {
		return integration.Trigger{}, false, err
	}
	trigger.WorkItem = reference
	trigger.Permission = &permission{provider: intake.provider, delivery: trigger.Delivery, repository: repository, actor: actor, binding: binding}
	if !binding {
		// Nothing more is read for an occurrence that concerns no Work
		// Item (V5 r1 nit).
		if concerns, err := intake.core.Concerns(ctx, trigger); err != nil || !concerns {
			return integration.Trigger{}, false, err
		}
		if own, err := intake.own(ctx, actor); err != nil || own {
			return integration.Trigger{}, false, err
		}
	}
	return trigger, true, nil
}

// permission is the repository role of a trigger's actor, which it reads
// once, when the core first resolves it, with the delivery's credential. A
// binding's is write if the actor may decide the Work Item (Q9) and none
// otherwise.
type permission struct {
	provider   *Integration
	delivery   string
	repository Repository
	actor      webhook.Actor
	binding    bool

	mutex sync.Mutex
	level string
}

// Resolve implements integration.Permission.
func (permission *permission) Resolve(ctx context.Context) (string, error) {
	permission.mutex.Lock()
	defer permission.mutex.Unlock()
	if permission.level != "" {
		return permission.level, nil
	}
	credential, err := permission.provider.deliveryCredential(ctx, permission.delivery, permission.repository)
	if err != nil {
		return "", err
	}
	github, repository, actor := permission.provider.config.GitHub, permission.repository, permission.actor
	if permission.binding {
		allowed, err := github.CanDecideWorkItem(ctx, credential, repository.Owner, repository.Name, actor.Login, actor.ID)
		if err != nil {
			return "", err
		}
		permission.level = githubapi.RoleNone
		if allowed {
			permission.level = githubapi.RoleWrite
		}
		return permission.level, nil
	}
	role, err := github.RepositoryRole(ctx, credential, repository.Owner, repository.Name, actor.Login, actor.ID)
	if err != nil {
		return "", fmt.Errorf("check the repository role of %s: %w", actor.Login, err)
	}
	permission.level = role
	return role, nil
}
