package coordinator

import (
	"bytes"
	"context"
	"fmt"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// settleTargets fixes the Change Proposal of every pending effect on the Change
// Proposal that was queued without one, because the Work Item had no
// association (plan section 3.8, decided 2026-12-11): the Change Proposal
// that a resume would adopt, the one open Change Proposal of the Work
// Item's branch that its work opened (Reads.Branch), read once, so that the
// current Change Proposal is the one of triggers and resumes (decision
// 0021). Without one the effect ends SKIPPED: it never runs, consumes no try,
// and never escalates, whatever its ignore_failure. A Work Item without a
// Linked Issue takes no action on its Change Proposal (runEffect), so every
// such effect ends SKIPPED without a read. It returns the skipped effects. The
// effect worker calls it when such an effect comes next (claimEffect), and not
// the change that queues it, so that no change waits for the Code Host
// (UI-Q41).
func (coordinator *Coordinator) settleTargets(ctx context.Context, item *repository.WorkItem) ([]repository.Effect, error) {
	var branch integration.Branch
	if coordinator.issueOf(*item).ID != 0 {
		reads, err := coordinator.reads(ctx, "", coordinator.referenceOf(*item))
		if err != nil {
			return nil, err
		}
		if branch, err = reads.Branch(ctx); err != nil {
			return nil, fmt.Errorf("resolve the Change Proposal of the next effect: %w", err)
		}
	}
	var skipped []repository.Effect
	for index := range item.Effects {
		effect := &item.Effects[index]
		switch {
		case effect.State != repository.EffectPending || !unsettled(*effect):
		case len(branch.Adoptable) != 0:
			effect.ChangeProposal = bytes.Clone(branch.Adoptable)
		default:
			effect.State = repository.EffectSkipped
			skipped = append(skipped, *effect)
		}
	}
	return skipped, nil
}

// unsettled reports whether it is not known yet on which Change Proposal effect
// acts.
func unsettled(effect repository.Effect) bool {
	return effect.OnChangeProposal && len(effect.ChangeProposal) == 0
}

// logSkipped logs each action of item skipped because the Work Item has no
// Linked Issue, or else no Change Proposal to act on.
func (coordinator *Coordinator) logSkipped(ctx context.Context, item repository.WorkItem, skipped []repository.Effect) {
	message := "skipped an action on the Change Proposal: the Work Item has no Change Proposal"
	if coordinator.issueOf(item).ID == 0 {
		message = "skipped an action: " + coordinator.withoutIssue()
	}
	for _, effect := range skipped {
		coordinator.config.Logger.InfoContext(ctx, message,
			"work_item", item.ID, "attempt", effect.Attempt, "effect", effect.ID, "kind", effect.Kind)
	}
}
