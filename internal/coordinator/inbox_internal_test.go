package coordinator

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// movingItems lists the Work Item W-1 as active and idle, and, since it completes
// after that, once more as completed.
type movingItems struct{ standingItems }

func (movingItems) Needs(context.Context, []string) (map[string][]repository.Need, error) {
	return nil, nil
}

// A Work Item that goes on while the inbox is read is in it once, as it was read
// last, or not at all when it needs nobody any more.
func TestTheInboxListsAWorkItemThatGoesOnOnce(t *testing.T) {
	proposal := json.RawMessage(`"1"`)
	for _, ended := range []bool{false, true} {
		active := repository.ListedWorkItem{ID: "work-item-1", Number: 1, ChangeProposal: proposal}
		completed := active
		if ended {
			completed.ChangeProposalEnd.ChangeProposal = proposal
		}
		items := movingItems{standingItems{listed: map[repository.Standing]repository.ListedWorkItem{
			repository.Standing(repository.AttemptActive): active, repository.Standing(repository.AttemptCompleted): completed,
		}}}
		coordinator := &Coordinator{config: Config{Provider: unnamedProposals{}, Repositories: repository.Repositories{WorkItems: items}}}
		inbox, err := coordinator.Inbox(t.Context(), "")
		if once := len(inbox) == 1 && inbox[0].WorkItem.State == StateCompleted; err != nil || once == ended || ended && len(inbox) != 0 {
			t.Errorf("Inbox() = (%+v, %v), want W-1 once, completed, unless its Change Proposal ended: %t", inbox, err, ended)
		}
	}
}

// The page of a Work Item whose Definition cannot be restored shows the work, and
// the log tells why it says nothing of refusals, or of what the merge does.
func TestThePageNeedsNoDefinition(t *testing.T) {
	run := mirroringOf(t, false)
	run.start()
	page, err := run.Page(t.Context(), "W-1")
	if err != nil || page.WorkItem.State == "" || page.SteeringRefusal != "" || !strings.Contains(run.log.String(), "level=WARN") {
		t.Errorf("Page() = (%+v, %v) with the log %q, want the work without refusals and a warning", page, err, run.log.String())
	}
	run.config.Provider = unnamedProposals{run.provider}
	run.alter(func(item *repository.WorkItem) {
		item.ChangeProposal = json.RawMessage(`{"number":1}`)
		item.Attempts[0].State = repository.AttemptCompleted
		for index := range item.Attempts[0].Activations {
			item.Attempts[0].Activations[index].State = repository.ActivationEnded
		}
	})
	page, err = run.Page(t.Context(), "W-1")
	if err != nil || page.WorkItem.State != StateCompleted || page.AfterMerge != "" || !strings.Contains(run.log.String(), "what the merge does") {
		t.Errorf("Page() of completed work = (%+v, %v) with the log %q, want the work without what the merge does and a warning", page, err, run.log.String())
	}
}

// replacedMeanwhile are Work Items of which another Change Proposal replaces the
// one that is looked for right after it was found.
type replacedMeanwhile struct {
	repository.WorkItems
	replace func()
}

func (items replacedMeanwhile) WithChangeProposal(ctx context.Context, repositoryID int64, members json.RawMessage) (string, error) {
	id, err := items.WorkItems.WithChangeProposal(ctx, repositoryID, members)
	items.replace()
	return id, err
}

// The end of a Change Proposal is none of the one that replaced it meanwhile.
func TestTheEndOfAReplacedChangeProposalIsNotThatOfTheNext(t *testing.T) {
	first, second := json.RawMessage(`{"number":1}`), json.RawMessage(`{"number":2}`)
	for name, replaced := range map[string]bool{"replaced": true, "still there": false} {
		run := mirroringOf(t, false)
		run.config.Provider = unnamedProposals{run.provider}
		run.alter(func(item *repository.WorkItem) { item.ChangeProposal = first })
		stored := run.config.Repositories.WorkItems
		run.config.Repositories.WorkItems = replacedMeanwhile{stored, func() {
			if replaced {
				run.alter(func(item *repository.WorkItem) { item.ChangeProposal = second })
			}
		}}
		run.must(run.applyChangeProposal(t.Context(), integration.Trigger{
			Delivery: "delivery-1", Kind: integration.TriggerChangeProposal, Value: string(integration.ChangeProposalClosed),
			WorkItem: integration.WorkItemReference{Repository: run.reference.Repository}, Associated: first,
		}))
		if ended := run.item().ChangeProposalEnd.State != ""; ended == replaced {
			t.Errorf("%s: the Change Proposal of the Work Item has an end: %t, want %t", name, ended, !replaced)
		}
	}
}

// Of an Attempt from the time when Omnigrex recorded no starts, nobody can tell which
// Stage never started.
func TestAStageWithoutARecordedStartIsNotTakenForOneThatNeverStarted(t *testing.T) {
	ended := repository.Activation{State: repository.ActivationEnded, Ended: time.Unix(2, 0)}
	for started, want := range map[time.Time]bool{{}: false, time.Unix(1, 0): true} {
		if got := neverStarted(repository.Attempt{State: repository.AttemptCompleted, Started: started}, ended); got != want {
			t.Errorf("neverStarted() = %t for an Attempt that started at %v, want %t", got, started, want)
		}
	}
}
