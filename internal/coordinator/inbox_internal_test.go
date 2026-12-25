package coordinator

import (
	"context"
	"encoding/json"
	"testing"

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
// last.
func TestTheInboxListsAWorkItemThatGoesOnOnce(t *testing.T) {
	proposal := json.RawMessage(`"1"`)
	items := movingItems{standingItems{listed: map[repository.Standing]repository.ListedWorkItem{
		repository.Standing(repository.AttemptActive):    {ID: "work-item-1", Number: 1, ChangeProposal: proposal},
		repository.Standing(repository.AttemptCompleted): {ID: "work-item-1", Number: 1, ChangeProposal: proposal},
	}}}
	coordinator := &Coordinator{config: Config{Provider: unnamedProposals{}, Repositories: repository.Repositories{WorkItems: items}}}
	inbox, err := coordinator.Inbox(t.Context(), "")
	if err != nil || len(inbox) != 1 || inbox[0].WorkItem.State != StateCompleted {
		t.Errorf("Inbox() = (%+v, %v), want W-1 once, completed", inbox, err)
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
