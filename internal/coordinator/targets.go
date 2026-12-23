package coordinator

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// saveChange stores a change of the Work Item that may have queued effects
// on its Change Proposal, once their targets are settled (settleTargets),
// and logs every action that it skipped for want of a Change Proposal.
func (coordinator *Coordinator) saveChange(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	skipped, err := coordinator.settleTargets(ctx, &item)
	if err != nil {
		return repository.WorkItem{}, err
	}
	saved, err := coordinator.config.Repositories.WorkItems.Save(ctx, item)
	if err == nil {
		coordinator.logSkipped(ctx, item.ID, skipped)
	}
	return saved, err
}

// settleTargets fixes the Change Proposal of every effect on the Change
// Proposal that the change queued without one, because the Work Item had no
// association (plan section 3.8, decided 2026-12-11): the Change Proposal
// that a resume would adopt, the one open Change Proposal of the Work
// Item's branch that its work opened (Reads.Branch), read once, so that the
// current Change Proposal is the one of triggers and resumes (decision
// 0021). Without one the effect ends SKIPPED as it is queued: it never
// runs, consumes no try, and never escalates, whatever its ignore_failure.
// It returns the skipped effects. A Work Item that is not created yet has no
// number and so no branch to read, and thus no Change Proposal.
func (coordinator *Coordinator) settleTargets(ctx context.Context, item *repository.WorkItem) ([]repository.Effect, error) {
	var skipped []repository.Effect
	var current json.RawMessage
	read := false
	for index := range item.Effects {
		effect := &item.Effects[index]
		if effect.State != repository.EffectPending || !effect.OnChangeProposal || len(effect.ChangeProposal) != 0 {
			continue
		}
		if !read && item.Number != 0 {
			reads, err := coordinator.reads(ctx, "", referenceOf(*item))
			if err != nil {
				return nil, err
			}
			branch, err := reads.Branch(ctx)
			if err != nil {
				return nil, fmt.Errorf("resolve the Change Proposal of effect %s: %w", effect.ID, err)
			}
			current, read = branch.Adoptable, true
		}
		if len(current) != 0 {
			effect.ChangeProposal = append(json.RawMessage(nil), current...)
			continue
		}
		effect.State = repository.EffectSkipped
		skipped = append(skipped, *effect)
	}
	return skipped, nil
}

// logSkipped logs each action skipped because the Work Item had no Change
// Proposal to act on.
func (coordinator *Coordinator) logSkipped(ctx context.Context, workItem string, skipped []repository.Effect) {
	for _, effect := range skipped {
		coordinator.config.Logger.InfoContext(ctx, "skipped an action on the Change Proposal: the Work Item has no Change Proposal",
			"work_item", workItem, "attempt", effect.Attempt, "effect", effect.ID, "kind", effect.Kind)
	}
}
