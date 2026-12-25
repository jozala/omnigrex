package coordinator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// How people start work in Omnigrex: which Workflows they may start, and the
// Work Items that they create (UI-Q15, Q28, Q38, M9 slice U5).

// NewWorkItem is a Work Item as a person creates it: in the installed Repository,
// as owner/name, with the start of Workflow unless it is "", and with a new
// Linked Issue if Mirror.
type NewWorkItem struct {
	Repository, Title, Description string
	Workflow                       string
	Mirror                         bool
}

// CreatedWorkItem is what became of a NewWorkItem: whether there is a Work Item
// now, with its Reference, and what became of its Linked Issue and of its start,
// each nil when nobody asked for it. A Work Item stays without them.
type CreatedWorkItem struct {
	ActionResult
	Reference     string
	Mirror, Start *ActionResult
}

// CreateWorkItem creates the Work Item that the submission's person wants
// (UI-Q18). Its identity comes from the submission's key with all that is wanted,
// so a repeated submission finds it and does what the first one could not do, and
// the same key with anything else is another submission. The Issue and the start
// have the keys that the page of the new Work Item offers. Asking for the Issue
// comes first, so that the conversation on it tells of the start.
func (coordinator *Coordinator) CreateWorkItem(ctx context.Context, wanted NewWorkItem, submission Submission) (CreatedWorkItem, error) {
	submission, _, err := submission.checked("create")
	if err != nil {
		return CreatedWorkItem{}, err
	}
	item, repeated, err := coordinator.submittedWorkItem(ctx, wanted, submission)
	if err != nil {
		refused, err := resultOf(ActionResult{}, err)
		return CreatedWorkItem{ActionResult: refused}, err
	}
	created := CreatedWorkItem{ActionResult: ActionResult{Accepted: true, By: submission.By}, Reference: repository.WorkItemName(item.Number)}
	if repeated {
		created.ActionResult = repeatOf(item.Texts[0].Author, submission.By)
	}
	if wanted.Mirror {
		// Nobody asked for an Issue before its creation.
		submission.Key = linkKey(repository.WorkItem{})
		result, err := coordinator.CreateIssue(ctx, item.ID, submission)
		created.Mirror = coordinator.besideCreation(ctx, item, result, err)
	}
	if wanted.Workflow != "" {
		submission.Key = startOf(wanted.Workflow)
		result, err := coordinator.StartWorkflow(ctx, item.ID, wanted.Workflow, submission)
		created.Start = coordinator.besideCreation(ctx, item, result, err)
	}
	return created, nil
}

// submittedWorkItem is the Work Item that is wanted under the submission's key, which
// it creates if there is none. It reports whether an equal submission created it before.
func (coordinator *Coordinator) submittedWorkItem(ctx context.Context, wanted NewWorkItem, submission Submission) (repository.WorkItem, bool, error) {
	content, err := json.Marshal([]any{submission.Key, wanted})
	if err != nil {
		return repository.WorkItem{}, false, fmt.Errorf("tell the submitted Work Item from others: %w", err)
	}
	id := uuid.NewSHA1(integration.Identities, append([]byte("submitted-work-item:"), content...)).String()
	item, err := coordinator.config.Repositories.WorkItems.Get(ctx, id)
	if err == nil {
		return item, true, nil
	}
	if !errors.Is(err, repository.ErrNotFound) {
		return repository.WorkItem{}, false, fmt.Errorf("read Work Item %s: %w", id, err)
	}
	title := strings.TrimSpace(wanted.Title)
	if err := errors.Join(coordinator.checkTitle(title), checkDescription(wanted.Description)); err != nil {
		return repository.WorkItem{}, false, err
	}
	in, err := coordinator.installedRepository(ctx, wanted.Repository)
	if errors.Is(err, ErrNoRepository) {
		return repository.WorkItem{}, false, notInstalledOn(wanted.Repository)
	}
	if err != nil {
		return repository.WorkItem{}, false, err
	}
	stored, err := coordinator.config.Repositories.WorkItems.Create(ctx, repository.WorkItem{
		ID: id, Repository: in,
		Texts: []repository.TextRevision{{Title: title, Description: wanted.Description, Author: submission.By, At: coordinator.config.Now()}},
	})
	if errors.Is(err, repository.ErrExists) {
		// An equal submission came first.
		return stored, true, nil
	}
	if err != nil {
		return repository.WorkItem{}, false, fmt.Errorf("create Work Item %s: %w", id, err)
	}
	coordinator.config.Logger.InfoContext(ctx, "a person created a Work Item", "work_item", stored.ID)
	return stored, false, nil
}

// besideCreation is the result of what a person asked for with the creation of
// item. Its failure is a refusal, since the Work Item is there.
func (coordinator *Coordinator) besideCreation(ctx context.Context, item repository.WorkItem, result ActionResult, err error) *ActionResult {
	if err != nil {
		result = ActionResult{Reason: "Omnigrex failed to do it. Try it again."}
		if integration.Unreachable(err) {
			result.Reason = "the Code Host cannot be reached now. Try it again later."
		}
		coordinator.config.Logger.WarnContext(ctx, "a Work Item was created without all that was asked for", "work_item", item.ID, "error", err)
	}
	return &result
}

// OfferedWorkflows are the Workflows that a person may start in a repository, by
// name. Unreadable is why the default branch defines none that Omnigrex can run,
// for a person to read, or "".
type OfferedWorkflows struct {
	Names      []string
	Unreadable string
}

// Workflows are the Workflows that a person may start in the installed repository
// name, for a new Work Item, or ErrNoRepository. One that only another Workflow
// starts is none of them (UI-Q38).
func (coordinator *Coordinator) Workflows(ctx context.Context, name string) (OfferedWorkflows, error) {
	in, err := coordinator.installedRepository(ctx, name)
	if err != nil {
		return OfferedWorkflows{}, err
	}
	reads, err := coordinator.reads(ctx, "", integration.WorkItemReference{Repository: in})
	if err != nil {
		return OfferedWorkflows{}, err
	}
	set, unreadable, err := coordinator.loadDefinitions(ctx, reads)
	if err != nil {
		return OfferedWorkflows{}, err
	}
	offered := OfferedWorkflows{Unreadable: coordinator.redact(unreadable)}
	for _, name := range set.Names() {
		if loaded, _ := set.Definition(name); loaded.AdmitsHuman() {
			offered.Names = append(offered.Names, name)
		}
	}
	return offered, nil
}

// WorkflowStarts are the starts that a Work Item offers to people, by the name of
// the Workflow, and Unreadable as in OfferedWorkflows.
type WorkflowStarts struct {
	Starts     []AvailableAction
	Unreadable string
}

// WorkflowStarts returns the starts of the Work Item as it is now: each Workflow
// that a person may start on it, with the reason when that is not possible now.
// One that only another Workflow starts is left out, unless a Dispatcher started
// the Work Item into it and a person may start it over (M7-Q71).
func (coordinator *Coordinator) WorkflowStarts(ctx context.Context, workItem string) (WorkflowStarts, error) {
	item, err := coordinator.config.Repositories.WorkItems.Get(ctx, workItem)
	if err != nil {
		return WorkflowStarts{}, fmt.Errorf("read Work Item %s: %w", workItem, err)
	}
	reads, err := coordinator.reads(ctx, "", coordinator.referenceOf(item))
	if err != nil {
		return coordinator.withoutStarts(ctx, item.ID, err)
	}
	reads = readingOnce(reads)
	set, unreadable, err := coordinator.loadDefinitions(ctx, reads)
	if err != nil {
		return coordinator.withoutStarts(ctx, item.ID, err)
	}
	offered := WorkflowStarts{Unreadable: coordinator.redact(unreadable)}
	for _, name := range set.Names() {
		loaded, _ := set.Definition(name)
		if !loaded.AdmitsHuman() {
			if restarts, err := coordinator.restartsStarted(ctx, item.ID, name); err != nil {
				return WorkflowStarts{}, err
			} else if !restarts {
				continue
			}
		}
		start := AvailableAction{Name: ActionStart, Workflow: name, Key: actionKey(item, startOf(name))}
		admitted, err := coordinator.admit(ctx, reads, humanEvent{kind: triggerBinding, value: name, delivery: start.Key, asked: true}, item, &governing{definition: loaded, set: set})
		if err != nil {
			return WorkflowStarts{}, err
		}
		if start.Admissible = admitted.admits(); !start.Admissible {
			start.Reason = admitted.reason
		}
		offered.Starts = append(offered.Starts, start)
	}
	return offered, nil
}

// withoutStarts are the starts of a Work Item whose Workflows cannot be read
// because of err: none, for the reason that Omnigrex is not installed on its
// repository, or else the failure (unlessInstalled).
func (coordinator *Coordinator) withoutStarts(ctx context.Context, workItem string, err error) (WorkflowStarts, error) {
	refused, err := resultOf(ActionResult{}, coordinator.unlessInstalled(ctx, workItem, err))
	return WorkflowStarts{Unreadable: refused.Reason}, err
}

// loadDefinitions loads the Definitions of the current default branch, or tells
// why that branch cannot run any.
func (coordinator *Coordinator) loadDefinitions(ctx context.Context, reads integration.Reads) (definition.Set, string, error) {
	set, err := coordinator.definitions.Load(ctx, reads)
	if errors.Is(err, definition.ErrInvalidDefinition) || errors.Is(err, definition.ErrInvalidCommitSHA) {
		return definition.Set{}, definition.LoadFailure(err), nil
	}
	if err != nil {
		return definition.Set{}, "", fmt.Errorf("load the Workflow Definitions: %w", err)
	}
	return set, "", nil
}
