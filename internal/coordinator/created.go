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

// Work Items that a Workflow creates (UI-Q29, Q31, Q37, Q51): the action
// work_item_create creates one on which nothing runs yet, and a Dispatcher's
// create_work_item one on which a Workflow starts at once.

// creation is a Work Item to create from a Source Work Item (create).
type creation struct {
	// key names the action or the call within the source, so that a repeated one
	// names the same Work Item.
	key                string
	title, description string
	author             repository.Person
	labels             []string
	// start and link are the first Attempt and the link of a Work Item that a
	// Dispatcher starts, and limit is how many the source may start into its
	// Workflow; they are nil and 0 for one that nobody starts.
	start *attemptStart
	link  *repository.StartedWorkItem
	limit int
	// admit refuses the creation by the source as the write finds it, or is nil.
	admit func(source repository.WorkItem) error
}

// create creates the Work Item of made in the repository of source, with what
// tells of it in both conversations, in one write or not at all. A repeated
// creation returns the first Work Item and false.
//
// If source has a Linked Issue, the new Work Item asks for one too, as a person
// does with CreateIssue: the mirroring creates it with the labels and nests it,
// and nothing waits for that. An Issue that source gets later changes nothing
// for it.
func (coordinator *Coordinator) create(ctx context.Context, source repository.WorkItem, made creation) (repository.WorkItem, bool, error) {
	now := coordinator.config.Now()
	told, how := "Created %s.", "Created from %s."
	item := repository.WorkItem{
		ID: uuid.NewSHA1(integration.Identities, []byte("work-item:"+source.ID+":"+made.key)).String(), Repository: source.Repository,
		Texts: []repository.TextRevision{{Title: made.title, Description: made.description, Author: made.author, At: now}},
	}
	if parent := coordinator.issueOf(source); parent.ID != 0 {
		item.Mirror = repository.Mirror{Changes: 1, Asked: now, Parent: parent, NestWaits: true}
		item.IssueLabels = made.labels
	}
	if made.link != nil {
		workflow := made.start.definition.Name()
		told, how = "Started %s in the Workflow "+workflow+".", "Started from %s in the Workflow "+workflow+"."
		item.Workflow, made.link.Workflow, made.link.WorkItem = workflow, workflow, item.ID
		made.start.begin(&item, now)
	}
	entry := func(text string, number int64) repository.Entry {
		return repository.Entry{
			Kind: repository.EntryMessage, Author: repository.OmnigrexPerson, At: now,
			Text: fmt.Sprintf(text, repository.WorkItemName(number)), Operation: "created:" + item.ID,
		}
	}
	item.Entries = []repository.Entry{entry(how, source.Number)}
	stored, created, err := coordinator.config.Repositories.WorkItems.CreateFrom(ctx, repository.Creation{
		Source: source.ID, Item: item, Link: made.link, Limit: made.limit, Admit: made.admit,
		Entry: func(number int64) repository.Entry { return entry(told, number) },
	})
	if err != nil {
		return repository.WorkItem{}, false, fmt.Errorf("create a Work Item from Work Item %s: %w", source.ID, err)
	}
	if created {
		message, attributes := "a Workflow created a Work Item", []any{"work_item", stored.ID, "source_work_item", source.ID}
		if made.link != nil {
			message = "the coordinator started a Work Item from its Source Work Item"
			attributes = append(attributes, "key", made.link.Key, "workflow", stored.Workflow, "plan_pins", describePins(made.link.Pins))
		}
		coordinator.config.Logger.InfoContext(ctx, message, attributes...)
		coordinator.logChange(ctx, repository.WorkItem{}, stored)
	}
	return stored, created, nil
}

// runWorkItemAction runs request, a work_item_create or a
// work_item_description_update action on item, once under its key. Neither needs
// a Linked Issue.
func (coordinator *Coordinator) runWorkItemAction(ctx context.Context, item repository.WorkItem, request integration.ActionRequest) error {
	description := coordinator.descriptionOf(request)
	if request.Kind == definition.ActionWorkItemDescriptionUpdate {
		return coordinator.describe(ctx, item.ID, description, request.Key)
	}
	chosen, err := definition.DecodeCreationOptions(request.Options)
	if err != nil {
		return fmt.Errorf("%w: %w", errPermanent, err)
	}
	title := []rune(chosen.TitlePrefix + item.Texts[len(item.Texts)-1].Title)
	_, _, err = coordinator.create(ctx, item, creation{
		key: request.Key, title: string(title[:min(len(title), MaxTitle)]), description: description, author: repository.OmnigrexPerson, labels: chosen.Labels,
	})
	return err
}

// descriptionOf is the description that request writes, with the deployment's
// secrets when the action keeps them (redact: false), which mirroring leaves out
// of the Issue. A secret that quoting changed would not be found there, so then
// the description has none.
func (coordinator *Coordinator) descriptionOf(request integration.ActionRequest) string {
	description := request.Description(coordinator.config.Provider)
	if !request.Unredacted {
		return description
	}
	context := &request.Context
	context.HandoffDetail, context.AgentOutput, context.Output = coordinator.redact(context.HandoffDetail), coordinator.redact(context.AgentOutput), coordinator.redact(context.Output)
	if public := request.Description(coordinator.config.Provider); public != coordinator.redact(description) {
		return public
	}
	return description
}

// describe makes description the Work Item's, with a revision by Omnigrex that
// keeps key, so that a try after it leaves what somebody wrote since. When the
// Work Item says the same already, that revision repeats the one that said it
// first, with its author. An empty description, such as that of an on_handoff
// hook without an agent's output, changes nothing.
func (coordinator *Coordinator) describe(ctx context.Context, workItem, description, key string) error {
	_, err := coordinator.change(ctx, workItem, func(item *repository.WorkItem) error {
		latest := item.Texts[len(item.Texts)-1]
		if strings.TrimSpace(description) == "" ||
			slices.ContainsFunc(item.Texts, func(revision repository.TextRevision) bool { return revision.Operation == key }) {
			return errUnchanged
		}
		revision := repository.TextRevision{Description: description, Author: repository.OmnigrexPerson, At: coordinator.config.Now()}
		if latest.Description == description {
			revision = describedBy(item.Texts)
		}
		revision.Title, revision.Operation = latest.Title, key
		item.Texts = append(item.Texts, revision)
		coordinator.requestIssueWrite(item)
		return nil
	})
	return err
}

// CreateWorkItem starts the Work Item of a create_work_item call of the
// Turn, whose Work Item is its Source Work Item (M7-Q13, Q22): it admits
// the call only while the Turn's activation runs it, and the Work Item is
// started with the Turn's secrets left out of its texts (LL3).
func (ports turnPorts) CreateWorkItem(ctx context.Context, request createworkitem.Request) (createworkitem.Started, error) {
	if err := ports.AdmitTurnMutation(ctx); err != nil {
		return createworkitem.Started{}, err
	}
	coordinator := ports.coordinator
	source, err := coordinator.config.Repositories.WorkItems.Get(ctx, ports.turn.WorkItem)
	if err != nil {
		return createworkitem.Started{}, fmt.Errorf("read Work Item %s: %w", ports.turn.WorkItem, err)
	}
	started, err := ports.startWorkItem(ctx, source, request)
	var refusal createworkitem.Refusal
	var rejection *mcp.CallRejection
	if err != nil && !errors.As(err, &refusal) && !errors.As(err, &rejection) {
		// The agent reads only that the call failed.
		coordinator.config.Logger.WarnContext(ctx, "create_work_item failed; a call again with its key finds the Work Item or creates it",
			"source_work_item", source.ID, "key", request.Key, "workflow", request.Workflow, "error", coordinator.redact(err.Error(), ports.turnSecrets()...))
	}
	return started, err
}

// StartedWorkItem returns the Work Item that the Turn's Work Item started
// under the key of request.
func (ports turnPorts) StartedWorkItem(ctx context.Context, request createworkitem.Request) (createworkitem.Started, bool, error) {
	return ports.coordinator.startedWorkItem(ctx, ports.turn.WorkItem, request)
}

// StartedWorkItem returns the Work Item that the recovered Turn's Work Item
// started under the key of request.
func (ports recoveryPorts) StartedWorkItem(ctx context.Context, request createworkitem.Request) (createworkitem.Started, bool, error) {
	return ports.coordinator.startedWorkItem(ctx, ports.turn.WorkItem, request)
}

// startWorkItem creates the Work Item of request, which the Turn's agent wrote,
// from source, and starts its Workflow (M7 plan section 3.2). A key that already
// names a Work Item returns it, whatever the default branch says by now, and is
// refused with other content (M7-Q6). A call is refused with the reason before
// anything is created when a key that it depends on names no Work Item that
// source started, when the default branch defines no such Workflow, when the
// Workflow's started_by does not admit the Workflow of source or its
// max_per_source is reached, and when the provider could not publish the Work
// Item (M7-Q22, Q23, Q40, Q49).
//
// The first Attempt starts at the default-branch commit that was checked, and
// the Pinned plans are the chain of source as it stands now (pinsOf). All of it
// is one write (create), which also refuses a call whose Turn's activation ended
// since the call was admitted. The effect worker then runs the effects.
func (ports turnPorts) startWorkItem(ctx context.Context, source repository.WorkItem, request createworkitem.Request) (createworkitem.Started, error) {
	coordinator, secrets := ports.coordinator, ports.turnSecrets()
	var none createworkitem.Started
	if started, found, err := coordinator.startedWorkItem(ctx, source.ID, request); found || err != nil {
		return started, err
	}
	refuse := func(format string, arguments ...any) (createworkitem.Started, error) {
		return none, createworkitem.Refusal{Reason: fmt.Sprintf(format, arguments...)}
	}
	for _, key := range request.DependsOn {
		if key == request.Key {
			return refuse("depends_on names `%s`, the key of this call: a Work Item cannot depend on itself", key)
		}
		_, err := coordinator.config.Repositories.StartedWorkItems.Get(ctx, source.ID, key)
		if errors.Is(err, repository.ErrNotFound) {
			return refuse("depends_on names `%s`, which no Work Item that this Work Item started has as its key; "+
				"depends_on names only keys of Work Items that this Work Item already started", key)
		}
		if err != nil {
			return none, err
		}
	}
	reads, err := coordinator.reads(ctx, "", coordinator.referenceOf(source))
	if err != nil {
		return none, err
	}
	set, err := coordinator.definitions.Load(ctx, reads)
	if errors.Is(err, definition.ErrInvalidDefinition) || errors.Is(err, definition.ErrInvalidCommitSHA) {
		// The reason quotes the Definitions, which people wrote, so the log alone has it.
		coordinator.config.Logger.WarnContext(ctx, "create_work_item was refused, because the Workflow Definitions of the default branch do not load",
			"source_work_item", source.ID, "key", request.Key, "workflow", request.Workflow, "error", coordinator.redact(err.Error(), secrets...))
		return refuse("the Workflow `%s` cannot start, because the Workflow Definitions of the default branch do not load; a person has to repair them there", request.Workflow)
	}
	if err != nil {
		return none, fmt.Errorf("load the Workflow Definitions: %w", err)
	}
	target, found := set.Definition(request.Workflow)
	if !found {
		return refuse("the default branch at %s defines no Workflow `%s` under %s", set.CommitSHA(), request.Workflow, definition.Directory)
	}
	limit, admitted := target.MaxPerSource(source.Workflow)
	if !admitted {
		return refuse("the started_by of the Workflow `%s` does not admit the Workflow `%s`, so a Dispatcher of `%s` may not start it", request.Workflow, source.Workflow, source.Workflow)
	}
	title, body := coordinator.redact(request.Title, secrets...), coordinator.redact(request.Body, secrets...)
	if reason := coordinator.config.Provider.CheckStart(integration.WorkItemStart{Definition: target, Title: title, Body: body, Labels: request.Labels}); reason != "" {
		return refuse("%s", reason)
	}
	pins, err := coordinator.pinsOf(ctx, source)
	if err != nil {
		return none, err
	}
	content, err := startContent(request)
	if err != nil {
		return none, err
	}
	start, err := coordinator.firstAttempt(ctx, set, target)
	if err != nil {
		return none, err
	}
	created, first, err := coordinator.create(ctx, source, creation{
		key: "started:" + request.Key, title: title, description: body, labels: request.Labels, start: &start, limit: limit, admit: ports.admits,
		author: repository.Person{Kind: repository.PersonAgent, Name: ports.turn.Profile},
		link:   &repository.StartedWorkItem{Source: source.ID, Key: request.Key, Content: content, DependsOn: request.DependsOn, Pins: pins},
	})
	switch {
	case errors.Is(err, repository.ErrStartLimit):
		return refuse("this Work Item already started %d Work Items into the Workflow `%s`, the limit that max_per_source in its started_by sets", limit, request.Workflow)
	case errors.Is(err, repository.ErrOutcomeUnknown):
		// The call stays unresolved for reconciliation, which reads whether the
		// Work Item exists.
		return none, mcp.OutcomeUnknown(err)
	case err != nil:
		return none, err
	case !first:
		// Another call with the key came first.
		started, _, err := coordinator.startedWorkItem(ctx, source.ID, request)
		return started, err
	}
	return createworkitem.Started{Key: request.Key, Workflow: request.Workflow, WorkItem: repository.WorkItemName(created.Number)}, nil
}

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

// startedWorkItem returns the Work Item that source started under the key of
// request, if any. A key that names other content is refused (M7-Q6).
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
	item, err := coordinator.config.Repositories.WorkItems.Get(ctx, link.WorkItem)
	if err != nil {
		return createworkitem.Started{}, false, fmt.Errorf("read Work Item %s: %w", link.WorkItem, err)
	}
	name := repository.WorkItemName(item.Number)
	if link.Workflow != request.Workflow || link.Content != content {
		return createworkitem.Started{}, false, createworkitem.Refusal{Reason: fmt.Sprintf(
			"the key `%s` already names %s, started into the Workflow `%s` with another Workflow, title, body, labels, or depends_on; "+
				"call again with its original content to get it, or start other work under a new key", link.Key, name, link.Workflow)}
	}
	return createworkitem.Started{Key: link.Key, Workflow: link.Workflow, WorkItem: name}, true, nil
}
