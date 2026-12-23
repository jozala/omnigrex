package coordinator

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/listworkitems"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// ListWorkItems returns the Work Items that the Turn's Work Item started
// (listStarted); a failure is logged, since the agent reads only that the
// list is unavailable now.
func (ports turnPorts) ListWorkItems(ctx context.Context) ([]listworkitems.WorkItem, error) {
	listed, err := ports.coordinator.listStarted(ctx, ports.turn.WorkItem)
	if err != nil {
		ports.coordinator.config.Logger.WarnContext(ctx, "list_work_items could not read the Started Work Items of a Work Item",
			"work_item", ports.turn.WorkItem, "error", err)
	}
	return listed, err
}

// listStarted returns, newest first, each Work Item that source started
// whose link records it (M7-Q28, Q40, M7 plan section 3.4): its key, the
// provider's name of its subject, its title, its Workflow, which a human's
// rebinding may have changed (M7-Q77), the keys it depends on, whether its
// subject is open, as the coordinator recorded it, the state of its latest
// Attempt with its active Stage or its Human Handoff's cause, and its
// Change Proposal, whose number, head, and state the provider reads now,
// since the coordinator records no merge or closure of it. A link whose
// Work Item is not bound yet shows no Attempt, and its subject is closed
// only when the link was settled CLOSED. Nothing it returns is a comment,
// a body, or an agent's output (M7-Q28).
func (coordinator *Coordinator) listStarted(ctx context.Context, source string) ([]listworkitems.WorkItem, error) {
	links, err := coordinator.config.Repositories.StartedWorkItems.List(ctx, source)
	if err != nil {
		return nil, fmt.Errorf("read the Started Work Items: %w", err)
	}
	var reads integration.Reads
	changeProposal := func(reference []byte) (integration.ChangeProposal, error) {
		if reads == nil {
			item, err := coordinator.config.Repositories.WorkItems.Get(ctx, source)
			if err != nil {
				return integration.ChangeProposal{}, fmt.Errorf("read Work Item %s: %w", source, err)
			}
			// A Started Work Item is in its source's repository (M7-Q12).
			if reads, err = coordinator.reads(ctx, "", referenceOf(item)); err != nil {
				return integration.ChangeProposal{}, err
			}
		}
		return reads.ChangeProposal(ctx, reference)
	}
	listed := []listworkitems.WorkItem{}
	for _, link := range links {
		if !link.Started() {
			continue
		}
		started := listworkitems.WorkItem{
			Key: link.Key, WorkItem: coordinator.config.Provider.NameSubject(link.Issue), Title: link.Title, Workflow: link.Workflow, DependsOn: append([]string{}, link.DependsOn...),
			IssueState: listworkitems.IssueOpen,
		}
		item, err := coordinator.config.Repositories.WorkItems.Get(ctx, link.WorkItem)
		switch {
		case errors.Is(err, repository.ErrNotFound):
			if link.Settled == repository.StartClosed {
				started.IssueState = listworkitems.IssueClosed
			}
			listed = append(listed, started)
			continue
		case err != nil:
			return nil, fmt.Errorf("read Work Item %s: %w", link.WorkItem, err)
		}
		started.Workflow = item.Workflow
		if item.Closed {
			started.IssueState = listworkitems.IssueClosed
		}
		started.Attempt = latestAttempt(item)
		if len(item.ChangeProposal) != 0 {
			read, err := changeProposal(item.ChangeProposal)
			if err != nil {
				return nil, fmt.Errorf("read the Change Proposal of the Started Work Item %s: %w", link.Key, err)
			}
			started.ChangeProposal = &listworkitems.ChangeProposal{Number: read.Number, Head: read.Head, HeadBranch: read.HeadBranch, State: string(read.State)}
		}
		listed = append(listed, started)
	}
	return listed, nil
}

// latestAttempt is the latest Attempt of item as list_work_items reports
// it, nil for a Work Item without one: an ACTIVE Attempt is waiting for
// input while an active activation waits for a human answer, idle with no
// activation active or queued and no completion pending, as its
// presentation shows it (presentedAttempt), and active otherwise; its
// active Stage is that of its active activation, or else of its first
// queued one, and in Human Handoff the one that a resume restarts
// (resumedStage). It reports since when the Attempt waits, from when its
// open wait began, is in Human Handoff, from the Handoff's time, or is
// idle, from when its last activation ended, when the coordinator recorded
// that time.
func latestAttempt(item repository.WorkItem) *listworkitems.Attempt {
	if len(item.Attempts) == 0 {
		return nil
	}
	attempt := item.Attempts[len(item.Attempts)-1]
	switch attempt.State {
	case repository.AttemptCompleted:
		return &listworkitems.Attempt{State: listworkitems.AttemptCompleted}
	case repository.AttemptCancelled:
		return &listworkitems.Attempt{State: listworkitems.AttemptCancelled}
	case repository.AttemptHumanHandoff:
		listed := &listworkitems.Attempt{State: listworkitems.AttemptHumanHandoff}
		if attempt.Handoff != nil {
			listed.HandoffCause, listed.ActiveStage = string(attempt.Handoff.Cause), resumedStage(attempt)
			listed.StateSince = stateSince(attempt.Handoff.At)
		}
		return listed
	}
	listed := &listworkitems.Attempt{State: listworkitems.AttemptIdle}
	if completing(item, attempt.Number) {
		listed.State = listworkitems.AttemptActive
	}
	queued := ""
	for _, activation := range attempt.Activations {
		switch activation.State {
		case repository.ActivationActive:
			listed.State, listed.ActiveStage = listworkitems.AttemptActive, activation.Stage
			if wait, waiting := item.Waiting(activation.ID); waiting {
				listed.State, listed.StateSince = listworkitems.AttemptWaitingForInput, stateSince(wait.Began)
			}
			return listed
		case repository.ActivationPending:
			if queued == "" {
				queued = activation.Stage
			}
		}
	}
	if queued != "" {
		listed.State, listed.ActiveStage = listworkitems.AttemptActive, queued
	}
	if listed.State == listworkitems.AttemptIdle {
		// An idle Attempt went idle when its last activation ended.
		var ended time.Time
		for _, activation := range attempt.Activations {
			if activation.Ended.After(ended) {
				ended = activation.Ended
			}
		}
		listed.StateSince = stateSince(ended)
	}
	return listed
}

// stateSince is the RFC 3339 form of a recorded time, "" for a time that
// was not recorded.
func stateSince(at time.Time) string {
	if at.IsZero() {
		return ""
	}
	return at.UTC().Format(time.RFC3339Nano)
}

// queueStartedReport queues, on the latest activation of the Work Item that
// changed closes, the report of its Started Work Items that stay open
// (reportOpenStarted), when it started any Work Item whose link records it:
// closing a Source Work Item's subject cancels only its own Attempt, and
// its Started Work Items continue (M7-Q17, Q72). It is queued whatever the
// state of the Attempt and whatever its Definition says, before the
// Participant retention, which a running Turn may hold back.
func (coordinator *Coordinator) queueStartedReport(ctx context.Context, changed *engine) error {
	item := changed.item
	activations := changed.current().Activations
	if len(activations) == 0 {
		return nil
	}
	links, err := coordinator.config.Repositories.StartedWorkItems.List(ctx, item.ID)
	if err != nil {
		return fmt.Errorf("read the Started Work Items of Work Item %s: %w", item.ID, err)
	}
	if !slices.ContainsFunc(links, repository.StartedWorkItem.Started) {
		return nil
	}
	reports := 0
	for _, effect := range item.Effects {
		if effect.Kind == effectReportStarted {
			reports++
		}
	}
	changed.enqueue(activations[len(activations)-1].ID, fmt.Sprintf(listReportStarted, reports+1), 0, effectReportStarted, "")
	// The report is presentation only, so it ignores its failure. The
	// closure ends the Attempt that it is queued on, which a failed effect
	// therefore never moves to Human Handoff anyway; the flag records that
	// the report never holds back or hands off its Work Item.
	changed.item.Effects[len(changed.item.Effects)-1].IgnoreFailure = true
	return nil
}

// reportOpenStarted runs the report that the closure of a Source Work
// Item's subject queued (queueStartedReport): it comments on the source's
// subject, once under the effect's key, with the Started Work Items that
// are open now, oldest first, and says they stay open; with none open, it
// posts nothing (M7-Q72). A Started Work Item is open unless the
// coordinator recorded its subject closed, or settled its link CLOSED
// before a Work Item existed. A failure that no retry cures, such as a
// subject that refuses comments, fails the report at once; it never hands
// off, since the closure ended the source's Attempt.
func (coordinator *Coordinator) reportOpenStarted(ctx context.Context, item repository.WorkItem, effect repository.Effect) error {
	links, err := coordinator.config.Repositories.StartedWorkItems.List(ctx, item.ID)
	if err != nil {
		return fmt.Errorf("read the Started Work Items of Work Item %s: %w", item.ID, err)
	}
	var open []integration.StartedLink
	for _, link := range slices.Backward(links) {
		if !link.Started() {
			continue
		}
		workflow := link.Workflow
		started, err := coordinator.config.Repositories.WorkItems.Get(ctx, link.WorkItem)
		switch {
		case errors.Is(err, repository.ErrNotFound):
			if link.Settled == repository.StartClosed {
				continue
			}
		case err != nil:
			return fmt.Errorf("read Work Item %s: %w", link.WorkItem, err)
		case started.Closed:
			continue
		default:
			workflow = started.Workflow
		}
		open = append(open, integration.StartedLink{
			Source: referenceOf(item), Key: link.Key, Workflow: workflow, Started: startedReference(referenceOf(item), link),
		})
	}
	if len(open) == 0 {
		return nil
	}
	text, err := coordinator.config.Provider.ReportOpenStarted(ctx, integration.OpenStartedReport{Key: effect.ID, Source: referenceOf(item), Open: open})
	if errors.Is(err, integration.ErrPermanent) {
		return fmt.Errorf("%w: %w", errPermanent, err)
	}
	if err != nil {
		return err
	}
	return coordinator.recordPosted(ctx, item.ID, effect.ID, text, 0)
}
