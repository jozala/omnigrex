package coordinator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/jozala/omnigrex/internal/coordinator/createworkitem"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/mcp"
)

// CreateWorkItem starts the Work Item of a create_work_item call of the
// Turn, whose Work Item is its Source Work Item (M7-Q13, Q22): it admits
// the call only while the Turn's activation runs it, and the Work Item is
// started with the Turn's secrets left out of what it publishes (LL3).
func (ports turnPorts) CreateWorkItem(ctx context.Context, request createworkitem.Request) (createworkitem.Started, error) {
	if err := ports.AdmitTurnMutation(ctx); err != nil {
		return createworkitem.Started{}, err
	}
	coordinator := ports.coordinator
	source, err := coordinator.config.Repositories.WorkItems.Get(ctx, ports.turn.WorkItem)
	if err != nil {
		return createworkitem.Started{}, fmt.Errorf("read Work Item %s: %w", ports.turn.WorkItem, err)
	}
	return coordinator.startWorkItem(ctx, source, request, ports.turnSecrets())
}

// StartedWorkItem returns the Work Item that the Turn's Work Item started
// and bound under the key of request.
func (ports turnPorts) StartedWorkItem(ctx context.Context, request createworkitem.Request) (createworkitem.Started, bool, error) {
	return ports.coordinator.startedWorkItem(ctx, ports.turn.WorkItem, request)
}

// StartedWorkItem returns the Work Item that the recovered Turn's Work Item
// started and bound under the key of request.
func (ports recoveryPorts) StartedWorkItem(ctx context.Context, request createworkitem.Request) (createworkitem.Started, bool, error) {
	return ports.coordinator.startedWorkItem(ctx, ports.turn.WorkItem, request)
}

// startWorkItem starts the Work Item of request from source (M7 plan
// section 3.2). The same key with the same content is the same Started
// Work Item, and with other content the call is refused (M7-Q6). Before it
// creates anything, it checks the target Workflow on the default branch:
// one that is missing, whose started_by does not admit the source's
// Workflow, whose max_per_source the source reached, or for which the
// provider refuses the labels or the body is refused with the reason
// (M7-Q22, Q23, Q49). It then reserves the key, or records a call again
// on it (StartedWorkItems.Call), has the provider create the subject,
// records it on the link, links it from the source's subject as best it
// can (linkStarted), and binds the Work Item directly at the
// default-branch commit it checked, starting its first Attempt at the
// Stage of workflow.started (M7-Q13), unless its subject was closed by
// then (bindStarted). The reservation, and each call again before the
// subject is recorded, records the Pinned plans of the Started Work Item as
// the source's chain stands for that call, so the subject pins the chain
// of the latest call that may have created it, frozen once the link
// records it (pinsOf, M7-Q34, Q42). The binding
// passes through no label event, so Omnigrex still ignores the events it
// causes (M7-Q41). A call
// with a reserved key, retired or not, looks for the subject an earlier
// call created and finishes its binding, so a lost response never creates
// a second (M7-Q6); the effect worker completes a call that ended before
// it bound its Work Item (completeStarted). The reservation counts
// against max_per_source once. A call again of a link that records its
// Started Work Item binds it without a started_by or max_per_source check
// (M7-Q71), though the binding still loads the default branch's
// Definitions, so invalid Definitions or a Workflow the default branch no
// longer defines refuse it as pending; one whose Work Item exists or whose
// link is settled returns it as it is. A call of a reserved key whose
// subject is not recorded is checked again, started_by included (M7-Q49),
// and one that cannot go on, such as one whose Workflow the default branch
// no longer defines or no longer admits the source's, is a pending
// refusal: an earlier call may have created the subject, which the effect
// worker then binds, so the agent is told to call again with the same key
// once the reason is resolved, never that nothing exists. A call that
// loses the reservation of its key to a concurrent call creates nothing,
// since the winner may be creating the subject, and is unavailable, so it
// is made again.
func (coordinator *Coordinator) startWorkItem(ctx context.Context, source repository.WorkItem, request createworkitem.Request, secrets []string) (createworkitem.Started, error) {
	links := coordinator.config.Repositories.StartedWorkItems
	content, err := startContent(request)
	if err != nil {
		return createworkitem.Started{}, err
	}
	link, err := links.Get(ctx, source.ID, request.Key)
	reserved := err == nil
	if err != nil && !errors.Is(err, repository.ErrNotFound) {
		return createworkitem.Started{}, err
	}
	if reserved && (link.Workflow != request.Workflow || link.Content != content) {
		return createworkitem.Started{}, changedContent(link)
	}
	if link.Started() {
		if link.Settled != "" {
			return coordinator.started(link), nil
		}
		if _, err := coordinator.config.Repositories.WorkItems.Get(ctx, link.WorkItem); err == nil {
			return coordinator.started(coordinator.settleBound(ctx, referenceOf(source), link)), nil
		} else if !errors.Is(err, repository.ErrNotFound) {
			return createworkitem.Started{}, fmt.Errorf("read Work Item %s: %w", link.WorkItem, err)
		}
	}
	refuse := func(reason string) createworkitem.Refusal {
		return createworkitem.Refusal{Reason: reason, Pending: reserved}
	}
	dependencies, reason, err := coordinator.dependencies(ctx, referenceOf(source), request)
	if err != nil {
		return createworkitem.Started{}, err
	}
	if reason != "" {
		return createworkitem.Started{}, refuse(reason)
	}
	reads, err := coordinator.reads(ctx, "", referenceOf(source))
	if err != nil {
		return createworkitem.Started{}, err
	}
	set, err := coordinator.definitions.Load(ctx, reads)
	if errors.Is(err, definition.ErrInvalidDefinition) || errors.Is(err, definition.ErrInvalidCommitSHA) {
		return createworkitem.Started{}, refuse(definition.LoadFailure(err))
	}
	if err != nil {
		return createworkitem.Started{}, fmt.Errorf("load the Workflow Definitions: %w", err)
	}
	target, found := set.Definition(request.Workflow)
	if !found {
		return createworkitem.Started{}, refuse(fmt.Sprintf("the default branch at %s defines no Workflow `%s` under %s", set.CommitSHA(), request.Workflow, definition.Directory))
	}
	if !link.Started() {
		start := integration.WorkItemStart{
			Source: referenceOf(source), Key: request.Key, Definition: target, Labels: request.Labels, DependsOn: dependencies,
			Title: coordinator.redact(request.Title, secrets...), Body: coordinator.redact(request.Body, secrets...),
		}
		limit, admitted := target.MaxPerSource(source.Workflow)
		if !admitted {
			return createworkitem.Started{}, refuse(fmt.Sprintf(
				"the started_by of the Workflow `%s` does not admit the Workflow `%s`, so a Dispatcher of `%s` may not start it", request.Workflow, source.Workflow, source.Workflow))
		}
		if reason := coordinator.config.Provider.CheckStart(start); reason != "" {
			return createworkitem.Started{}, refuse(reason)
		}
		// The pins are the source's chain as it stands for this call, which
		// may create the subject (pinsOf).
		pins, err := coordinator.pinsOf(ctx, source)
		if err != nil {
			return createworkitem.Started{}, err
		}
		if !reserved {
			stored, first, err := links.Reserve(ctx, repository.StartedWorkItem{
				Source: source.ID, Key: request.Key, Workflow: request.Workflow, Title: start.Title, Content: content, DependsOn: request.DependsOn,
				Reserved: coordinator.config.Now(), Pins: pins,
			}, limit)
			if errors.Is(err, repository.ErrStartLimit) {
				return createworkitem.Started{}, createworkitem.Refusal{Reason: fmt.Sprintf(
					"this Work Item already started %d Work Items into the Workflow `%s`, the limit that max_per_source in its started_by sets", limit, request.Workflow)}
			}
			if err != nil {
				return createworkitem.Started{}, fmt.Errorf("reserve the Started Work Item %s: %w", request.Key, err)
			}
			if !first {
				// A concurrent call reserved the key first and may be
				// creating the subject now.
				if stored.Workflow != request.Workflow || stored.Content != content {
					return createworkitem.Started{}, changedContent(stored)
				}
				return createworkitem.Started{}, fmt.Errorf("a concurrent call reserved the Started Work Item %s first", request.Key)
			}
			link = stored
		} else {
			// A call again records itself, with its pins, before it creates
			// anything: that ends a retirement and holds back the effect
			// worker's lookup, and its retirement, until this call can no
			// longer be live, so an Issue it creates is never left unbound
			// and pins the source's chain as it stands now.
			if link, err = links.Call(ctx, source.ID, request.Key, coordinator.config.Now(), pins); err != nil {
				return createworkitem.Started{}, fmt.Errorf("record the call of the Started Work Item %s: %w", request.Key, err)
			}
			start.Reserved = link.Reserved
		}
		if !link.Started() {
			issue, err := coordinator.config.Provider.StartWorkItem(ctx, start)
			if err != nil {
				return createworkitem.Started{}, fmt.Errorf("start the Work Item %s: %w", request.Key, err)
			}
			if link, err = links.Start(ctx, source.ID, request.Key, uuid.NewString(), issue); err != nil {
				return createworkitem.Started{}, fmt.Errorf("record the Started Work Item %s: %w", request.Key, err)
			}
		}
	}
	if linked, err := coordinator.linkStarted(ctx, referenceOf(source), link); err != nil {
		coordinator.config.Logger.WarnContext(ctx, "the linking comment of a Started Work Item failed; the effect worker tries again",
			"source_work_item", link.Source, "key", link.Key, "work_item", link.WorkItem, "error", err)
	} else {
		link = linked
	}
	if link, err = coordinator.bindStarted(ctx, set, target, referenceOf(source), link); err != nil {
		if errors.Is(err, errStartedGone) {
			// GitHub can answer 404 for a moment right after it created
			// the Issue, so only the effect worker gives up on it.
			coordinator.config.Logger.WarnContext(ctx, "the Issue of a Started Work Item was not found for its binding; the effect worker binds it later",
				"work_item", link.WorkItem, "source_work_item", link.Source, "key", link.Key, "workflow", link.Workflow, "error", err)
		}
		return createworkitem.Started{}, err
	}
	return coordinator.started(link), nil
}

// dependencies returns the references of the Started Work Items that the
// Started Work Item of request depends on, in the request's order: each key
// must name a Work Item that source already started, whose link records
// it (M7-Q40). A key that names the call's own key, a key source never
// reserved, as one another Source Work Item used, or a key whose Work Item
// was not created yet is returned as the reason for a refusal.
func (coordinator *Coordinator) dependencies(ctx context.Context, source integration.WorkItemReference, request createworkitem.Request) ([]integration.WorkItemReference, string, error) {
	var references []integration.WorkItemReference
	for _, key := range request.DependsOn {
		if key == request.Key {
			return nil, fmt.Sprintf("depends_on names `%s`, the key of this call: a Work Item cannot depend on itself", key), nil
		}
		link, err := coordinator.config.Repositories.StartedWorkItems.Get(ctx, source.ID, key)
		if errors.Is(err, repository.ErrNotFound) {
			return nil, fmt.Sprintf("depends_on names `%s`, which no Work Item that this Work Item started has as its key; "+
				"depends_on names only keys of Work Items that this Work Item already started", key), nil
		}
		if err != nil {
			return nil, "", fmt.Errorf("read the Started Work Item %s: %w", key, err)
		}
		if !link.Started() {
			return nil, fmt.Sprintf("depends_on names `%s`, whose Work Item was not created yet; "+
				"call create_work_item for `%s` again until it returns its Work Item, then start this one", key, key), nil
		}
		references = append(references, startedReference(source, link))
	}
	return references, "", nil
}

// errStartedGone is the failure of a binding whose Started Work Item's
// subject the provider reports as gone (integration.ErrPermanent), which
// only the effect worker settles, after a second such answer
// (settleGone).
var errStartedGone = errors.New("the subject of the Started Work Item is gone")

// startContent is the SHA-256 of the content of a Started Work Item, which
// a call again under its key must repeat (M7-Q6, Q40): its Workflow, title,
// body, labels, in any order and case, as GitHub compares labels, and with
// no labels the same whether they are omitted or empty, and the keys it
// depends on, in any order, which add nothing to the content without any.
func startContent(request createworkitem.Request) (string, error) {
	labels := make([]string, 0, len(request.Labels))
	for _, label := range request.Labels {
		labels = append(labels, strings.ToLower(label))
	}
	slices.Sort(labels)
	labels = slices.Compact(labels)
	dependsOn := slices.Compact(slices.Sorted(slices.Values(request.DependsOn)))
	encoded, err := json.Marshal(struct {
		Workflow  string   `json:"workflow"`
		Title     string   `json:"title"`
		Body      string   `json:"body"`
		Labels    []string `json:"labels"`
		DependsOn []string `json:"depends_on,omitempty"`
	}{request.Workflow, request.Title, request.Body, labels, dependsOn})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:]), nil
}

// changedContent refuses a call whose key names a Started Work Item of other
// content (M7-Q6).
func changedContent(link repository.StartedWorkItem) createworkitem.Refusal {
	return createworkitem.Refusal{Reason: fmt.Sprintf(
		"the key `%s` already names the Work Item \"%s\" started into the Workflow `%s` with another Workflow, title, body, labels, or depends_on; "+
			"call again with its original content to get it, or start other work under a new key", link.Key, link.Title, link.Workflow)}
}

// bindStarted binds the Started Work Item of link to target, a Definition
// of set, starting its first Attempt at the Stage of workflow.started
// (M7-Q13), and settles the link BOUND; a link whose Work Item exists is
// only settled. Its effects run with the effect worker, as those of any
// Work Item that a change left due. Its subject's state is read first, as
// a binding reads it: a closed subject starts no work (Q12), so the
// Started Work Item of a closed subject is never bound but settled CLOSED,
// and work_item.closed then reported to its source (closeStarted, M7-Q78), which the
// coordinator never binds later, and stays a closed Started Work Item of
// its source; a human's binding label starts it once its subject is
// reopened (restartsStarted). A subject that the provider reports as
// gone, deleted or transferred, fails the binding with errStartedGone and
// settles nothing, since GitHub can answer so for a moment; the effect
// worker settles it CLOSED only after a second such answer (settleGone).
// The state is read again once the Work Item exists, so a closure in
// between ends it (applyIssueState). It returns the link.
func (coordinator *Coordinator) bindStarted(ctx context.Context, set definition.Set, target definition.Definition, source integration.WorkItemReference, link repository.StartedWorkItem) (repository.StartedWorkItem, error) {
	if link.Settled != "" {
		return link, nil
	}
	workItems := coordinator.config.Repositories.WorkItems
	if _, err := workItems.Get(ctx, link.WorkItem); err == nil {
		return coordinator.settleBound(ctx, source, link), nil
	} else if !errors.Is(err, repository.ErrNotFound) {
		return link, fmt.Errorf("read Work Item %s: %w", link.WorkItem, err)
	}
	reads, err := coordinator.reads(ctx, "", startedReference(source, link))
	if err != nil {
		return link, err
	}
	open, texts, err := reads.Texts(ctx)
	if errors.Is(err, integration.ErrPermanent) {
		return link, fmt.Errorf("%w: read whether the Started Work Item %s is open: %w", errStartedGone, link.Key, err)
	}
	if err != nil {
		return link, fmt.Errorf("read whether the Started Work Item %s is open: %w", link.Key, err)
	}
	if !open {
		coordinator.config.Logger.InfoContext(ctx, "the Issue of a Started Work Item was closed before its binding; it starts no work",
			"work_item", link.WorkItem, "source_work_item", link.Source, "key", link.Key, "workflow", link.Workflow)
		return coordinator.closeStarted(ctx, link), nil
	}
	start, err := coordinator.firstAttempt(ctx, set, target)
	if err != nil {
		return link, err
	}
	item := newWorkItem(startedReference(source, link), texts, target.Name())
	start.begin(&item, coordinator.config.Now())
	skipped, err := coordinator.settleTargets(ctx, &item)
	if err != nil {
		return link, err
	}
	comments, err := reads.Comments(ctx)
	if err != nil {
		return link, fmt.Errorf("read the comments of the Started Work Item %s: %w", link.Key, err)
	}
	item.Entries = backfilled(comments)
	created, err := workItems.Create(ctx, item)
	if errors.Is(err, repository.ErrExists) {
		return coordinator.settleBound(ctx, source, link), nil
	}
	if errors.Is(err, repository.ErrOutcomeUnknown) {
		// The Work Item may have been created: the call stays unresolved
		// for reconciliation, which reads whether it exists.
		return link, mcp.OutcomeUnknown(fmt.Errorf("create Work Item %s: %w", item.ID, err))
	}
	if err != nil {
		return link, fmt.Errorf("create Work Item %s: %w", item.ID, err)
	}
	coordinator.config.Logger.InfoContext(ctx, "the coordinator started a Work Item from its Source Work Item",
		"work_item", created.ID, "source_work_item", link.Source, "key", link.Key, "workflow", created.Workflow, "plan_pins", describePins(link.Pins))
	coordinator.logSkipped(ctx, created.ID, skipped)
	coordinator.logChange(ctx, repository.WorkItem{}, created)
	return coordinator.settleBound(ctx, source, link), nil
}

// settleBound settles BOUND the link of a Started Work Item whose Work Item
// exists, once it read the subject again and recorded what changed after the
// binding read it and before the Work Item existed, since an event delivered
// in between concerned no Work Item: comments and an edit (catchUp), and a
// closure (applyIssueState). A failed read or record is logged as a warning
// and leaves the link unsettled, so the effect worker reads the subject again
// before it settles it (completeStarted). A subject that is gone is settled
// BOUND as it is, with a warning: its Work Item exists, and nothing is left to
// bind.
func (coordinator *Coordinator) settleBound(ctx context.Context, source integration.WorkItemReference, link repository.StartedWorkItem) repository.StartedWorkItem {
	reference := startedReference(source, link)
	err := func() error {
		reads, err := coordinator.reads(ctx, "", reference)
		if err != nil {
			return err
		}
		open, texts, err := reads.Texts(ctx)
		if err != nil {
			return err
		}
		if err := coordinator.catchUp(ctx, reads, reference, open, texts); err != nil || open {
			return err
		}
		return coordinator.applyIssueState(ctx, reference, integration.Trigger{})
	}()
	if errors.Is(err, integration.ErrPermanent) {
		coordinator.config.Logger.WarnContext(ctx, "the Issue of a bound Started Work Item is gone; the coordinator settles its link as bound",
			"work_item", link.WorkItem, "source_work_item", link.Source, "key", link.Key, "error", err)
	} else if err != nil {
		coordinator.config.Logger.WarnContext(ctx, "the state of a bound Started Work Item's Issue was not applied; the effect worker applies it before it settles the link",
			"work_item", link.WorkItem, "source_work_item", link.Source, "key", link.Key, "error", err)
		return link
	}
	return coordinator.settleStarted(ctx, link, repository.StartBound)
}

// unknownPerson is who edited a subject when only the edit is known.
var unknownPerson = repository.Person{Kind: repository.PersonGitHubUser, Name: "unknown"}

// catchUp records the comments of the subject of workItem, and texts, its
// title and description now if it is open, as far as the conversation and the
// revisions do not hold them, and a comment that the binding read and that is
// gone by now as deleted. Nothing here tells who edited the texts. The edit's
// own event does (EditTexts), unless it came before the Work Item existed, or
// something else changed the subject after the edit: then the author stays
// unknown, which is accepted (UI-Q42). A comment recorded here is not marked
// as backfilled: its own event, when it still comes, may give a command.
func (coordinator *Coordinator) catchUp(ctx context.Context, reads integration.Reads, workItem integration.WorkItemReference, open bool, texts repository.TextRevision) error {
	comments, err := reads.Comments(ctx)
	if err != nil {
		return err
	}
	read := map[int64]bool{}
	for _, comment := range comments {
		read[comment.Entry.CommentID] = true
		comment.WorkItem = workItem
		if _, _, err := coordinator.Ingest(ctx, comment); err != nil {
			return err
		}
	}
	entries, err := coordinator.config.Repositories.Conversation.List(ctx, workItem.ID)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.Backfilled || entry.Deleted || read[entry.CommentID] {
			continue
		}
		entry.Deleted, entry.Text = true, ""
		if _, err := coordinator.config.Repositories.Conversation.Record(ctx, workItem.ID, entry); err != nil {
			return err
		}
	}
	if !open {
		return nil
	}
	return coordinator.takeOverTexts(ctx, workItem.ID, integration.IssueTexts{
		Title: &texts.Title, Description: &texts.Description, Author: unknownPerson, Updated: texts.Updated,
	}, true)
}

// settleStarted settles link now and returns it. A failure leaves the link
// unsettled, which the effect worker settles later (completeStarted), so
// it is logged and the link returned as it was.
func (coordinator *Coordinator) settleStarted(ctx context.Context, link repository.StartedWorkItem, settlement repository.StartSettlement) repository.StartedWorkItem {
	settled, err := coordinator.config.Repositories.StartedWorkItems.Settle(ctx, link, settlement, coordinator.config.Now())
	if err != nil {
		coordinator.config.Logger.WarnContext(ctx, "the link of a Started Work Item was not settled; the effect worker settles it",
			"source_work_item", link.Source, "key", link.Key, "settlement", settlement, "error", err)
		return link
	}
	return settled
}

// linkStarted links the recorded Started Work Item of link from its source's
// subject, unless the state of its linking comment is recorded, and
// records the state: POSTED, or ABANDONED, with a warning, after a failure
// that no retry cures, such as a source subject that is gone or refuses
// comments. A transient failure records nothing, so the effect worker
// tries again (completeStarted), and is returned with the link unchanged.
// The caller whose write recorded the state then shows the Started Work
// Item under its source's subject, as a GitHub sub-issue (M7-Q64): at most
// once, since that is presentation only, so a failure is logged as a
// warning and neither retried nor handed off, and a crash between the two
// leaves it shown as no sub-issue; the coordinator's link stays the
// authority. It never holds the binding back.
func (coordinator *Coordinator) linkStarted(ctx context.Context, source integration.WorkItemReference, link repository.StartedWorkItem) (repository.StartedWorkItem, error) {
	if !link.Started() || link.Linked != "" {
		return link, nil
	}
	state := repository.StartLinked
	text, err := coordinator.config.Provider.LinkStartedWorkItem(ctx, integration.StartedLink{
		Source: source, Key: link.Key, Workflow: link.Workflow, Started: startedReference(source, link),
	})
	if errors.Is(err, integration.ErrPermanent) {
		coordinator.config.Logger.WarnContext(ctx, "a Started Work Item cannot be linked from its Source Work Item; the coordinator stops trying",
			"source_work_item", link.Source, "key", link.Key, "workflow", link.Workflow, "work_item", link.WorkItem, "error", err)
		state = repository.StartUnlinkable
	} else if err != nil {
		return link, fmt.Errorf("link the Started Work Item %s from its Source Work Item: %w", link.Key, err)
	}
	if err := coordinator.recordPosted(ctx, source.ID, "started:"+link.Key, text, 0); err != nil {
		return link, err
	}
	recorded, wrote, err := coordinator.config.Repositories.StartedWorkItems.Link(ctx, link.Source, link.Key, state)
	if err != nil {
		return link, fmt.Errorf("record the linking comment of the Started Work Item %s: %w", link.Key, err)
	}
	if !wrote {
		return recorded, nil
	}
	if err := coordinator.config.Provider.NestStartedWorkItem(ctx, integration.StartedLink{
		Source: source, Key: link.Key, Workflow: link.Workflow, Started: startedReference(source, link),
	}); err != nil {
		coordinator.config.Logger.WarnContext(ctx, "a Started Work Item was not shown as a sub-issue of its Source Work Item; the link stays recorded and nothing hands off",
			"source_work_item", link.Source, "key", link.Key, "workflow", link.Workflow, "work_item", link.WorkItem, "error", err)
	}
	return recorded, nil
}

// started reports the Started Work Item of link.
func (coordinator *Coordinator) started(link repository.StartedWorkItem) createworkitem.Started {
	return createworkitem.Started{Key: link.Key, Workflow: link.Workflow, WorkItem: coordinator.config.Provider.NameSubject(link.Issue)}
}

// startedReference is the reference of the Started Work Item that link
// records, in the repository of source, its Source Work Item (M7-Q12).
func startedReference(source integration.WorkItemReference, link repository.StartedWorkItem) integration.WorkItemReference {
	return integration.WorkItemReference{ID: link.WorkItem, Repository: source.Repository, Issue: link.Issue}
}

// startedWorkItem returns the Work Item that source started under the key
// of request, once it is bound, or once its link is settled CLOSED: a link
// that records its Started Work Item whose Work Item does not exist yet,
// as after a call cut off between the two writes, is not found, so the
// call is made again and binds it. A key that names other content is the
// refusal of changed content.
func (coordinator *Coordinator) startedWorkItem(ctx context.Context, source string, request createworkitem.Request) (createworkitem.Started, bool, error) {
	content, err := startContent(request)
	if err != nil {
		return createworkitem.Started{}, false, err
	}
	link, err := coordinator.config.Repositories.StartedWorkItems.Get(ctx, source, request.Key)
	if errors.Is(err, repository.ErrNotFound) {
		return createworkitem.Started{}, false, nil
	}
	if err != nil {
		return createworkitem.Started{}, false, err
	}
	if link.Workflow != request.Workflow || link.Content != content {
		return createworkitem.Started{}, false, changedContent(link)
	}
	if !link.Started() {
		return createworkitem.Started{}, false, nil
	}
	if link.Settled == repository.StartClosed {
		return coordinator.started(link), true, nil
	}
	if _, err := coordinator.config.Repositories.WorkItems.Get(ctx, link.WorkItem); errors.Is(err, repository.ErrNotFound) {
		return createworkitem.Started{}, false, nil
	} else if err != nil {
		return createworkitem.Started{}, false, fmt.Errorf("read Work Item %s: %w", link.WorkItem, err)
	}
	return coordinator.started(link), true, nil
}
