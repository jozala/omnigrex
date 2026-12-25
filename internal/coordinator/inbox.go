package coordinator

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// InboxItem is a Work Item that waits for a person (UI-Q22). Needed are the
// entries of its timeline that tell what for: the open question rounds, the
// Human Handoff, or the last outcome of the idle or completed Attempt.
type InboxItem struct {
	WorkItem OverviewItem
	Needed   []TimelineEntry
}

// neededKinds are what a Work Item of the inbox needs, by its state, and so the
// states of the inbox. A completed one is in it while its Change Proposal is
// open.
var neededKinds = map[WorkItemState]repository.EntryKind{
	StateWaitingForInput: repository.EntryQuestions, StateIdle: repository.EntryOutcome,
	StateHumanHandoff: repository.EntryHandoff, StateCompleted: repository.EntryOutcome,
}

// Inbox returns the Work Items of all repositories that wait for a person, the
// one that waits longest first, from what Omnigrex recorded alone. Unless
// involving is "", it returns only those that involve the person in Omnigrex of
// that ID (repository.ListFilter). It reads no usage.
func (coordinator *Coordinator) Inbox(ctx context.Context, involving string) ([]InboxItem, error) {
	// A Work Item that goes on between two of the lists is in both, and the later
	// one is right.
	rows := map[string]OverviewItem{}
	var ids []string
	for _, attempt := range []repository.AttemptState{repository.AttemptActive, repository.AttemptHumanHandoff, repository.AttemptCompleted} {
		standing := repository.Standing(attempt)
		listed, err := coordinator.config.Repositories.WorkItems.List(ctx, repository.ListFilter{Standing: standing, Involving: involving})
		if err != nil {
			return nil, fmt.Errorf("read the inbox: %w", err)
		}
		for _, item := range listed {
			row := coordinator.overviewItem(standing, item, nil)
			if _, before := rows[item.ID]; !before {
				ids = append(ids, item.ID)
			}
			if row.State == StateCompleted && !coordinator.changeProposalOpen(item) {
				row.State = ""
			}
			rows[item.ID] = row
		}
	}
	ids = slices.DeleteFunc(ids, func(id string) bool { return neededKinds[rows[id].State] == "" })
	needs, err := coordinator.config.Repositories.WorkItems.Needs(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("read the inbox: %w", err)
	}
	inbox := make([]InboxItem, 0, len(ids))
	for _, id := range ids {
		row := rows[id]
		needed := coordinator.needed(neededKinds[row.State], needs[id], !row.Merged)
		// Somebody answered what it waits for, and only its next Turn is missing.
		if row.State == StateWaitingForInput && len(needed) == 0 {
			continue
		}
		inbox = append(inbox, InboxItem{WorkItem: row, Needed: needed})
	}
	slices.SortStableFunc(inbox, func(left, right InboxItem) int { return left.since().Compare(right.since()) })
	return inbox, nil
}

// since is when the Work Item began to wait for a person.
func (item InboxItem) since() time.Time {
	if len(item.Needed) != 0 {
		return item.Needed[0].At
	}
	return item.WorkItem.Started
}

// changeProposalOpen reports whether item has a Change Proposal that nobody
// merged or closed, as far as Omnigrex knows.
func (coordinator *Coordinator) changeProposalOpen(item repository.ListedWorkItem) bool {
	// The one that ended may be one that this one replaced.
	return len(item.ChangeProposal) != 0 &&
		!coordinator.config.Provider.SameChangeProposal(item.ChangeProposalEnd.ChangeProposal, item.ChangeProposal)
}

// needed are the entries of kind of needs as the timeline shows them: every
// question round, which is open when answers are, and the last one of any other kind.
func (coordinator *Coordinator) needed(kind repository.EntryKind, needs []repository.Need, answers bool) []TimelineEntry {
	entries := []TimelineEntry{}
	for _, need := range needs {
		if need.Entry.Kind != kind {
			continue
		}
		spoken, stage := said{Entry: need.Entry, round: need.Round, open: answers}, ""
		if kind != repository.EntryQuestions {
			entries = entries[:0]
		}
		if kind == repository.EntryOutcome {
			activation := need.Attempt.Activations[0]
			stage, spoken.declared.Outcome = activation.Stage, activation.Outcome
			spoken.text = repository.Redacted(activation.OutcomeSummary, activation.RedactedOutcomeSummary)
		}
		entry := coordinator.timelineEntry(spoken, stage, need.Attempt)
		entry.At = entry.At.Truncate(time.Microsecond)
		entries = append(entries, entry)
	}
	return entries
}
