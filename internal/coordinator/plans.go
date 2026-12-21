package coordinator

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jozala/omnigrex/internal/coordinator/getplan"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// Pinned plans (M7 plan section 3.8, M7-Q29, Q34, Q35, Q42, decision 0100).
// A plan revision is the Stage output of a plan_published declaration,
// recorded on its activation with its number and the commit its Turn
// investigated (M6-Q6). A Started Work Item references, from its
// creation, its Source Work Item's current plan and every plan the source
// pinned (pinsOf). Its link records the references of the latest
// create_work_item call that may create its subject, before that call
// creates anything, and never changes them once it records the subject.
// Which call created a subject that a later call or the effect worker finds
// by its marker is not known, so such a subject pins the chain of the
// latest call; the effect worker never changes the pins.
// Plan revisions and pins are kept as long as their Work Item's records,
// which the coordinator never deletes: there is no plan-specific retention
// (M7-Q35).

// Plans returns the plan revisions of the Turn's Work Item and the Pinned
// plans it was started under (get_plan).
func (ports turnPorts) Plans(ctx context.Context) (getplan.Plans, error) {
	return ports.coordinator.plans(ctx, ports.turn.WorkItem, ports.turnSecrets()...)
}

// planRevisions returns the plan revisions of item, newest first: the
// activations of all its Attempts that recorded one (M6-Q6).
func planRevisions(item repository.WorkItem) []repository.Activation {
	var revisions []repository.Activation
	for _, attempt := range item.Attempts {
		for _, activation := range attempt.Activations {
			if activation.PlanRevision != 0 {
				revisions = append(revisions, activation)
			}
		}
	}
	slices.SortFunc(revisions, func(left, right repository.Activation) int { return right.PlanRevision - left.PlanRevision })
	return revisions
}

// currentPlanRevision is the number of the Work Item's current plan, or 0
// when it has none: its latest plan revision (M7-Q34, Q42). Pins take a
// source's current plan, and get_plan returns the text of the Work Item's
// current plan by default.
func currentPlanRevision(item repository.WorkItem) int {
	return nextPlanRevision(item) - 1
}

// pinsOf returns the Pinned plans of a Work Item that source starts now,
// as a create_work_item call that may create its subject records them,
// nearest source first (M7-Q34, Q42): source's current plan, if any, and
// every plan source pinned, to the root, at the revisions source pinned; a
// source without a plan of its own passes its pins on unchanged, and one
// that no Dispatcher started pins nothing further.
func (coordinator *Coordinator) pinsOf(ctx context.Context, source repository.WorkItem) ([]repository.PlanPin, error) {
	var pins []repository.PlanPin
	if revision := currentPlanRevision(source); revision != 0 {
		pins = append(pins, repository.PlanPin{WorkItem: source.ID, Revision: revision})
	}
	link, err := coordinator.config.Repositories.StartedWorkItems.Source(ctx, source.ID)
	if errors.Is(err, repository.ErrNotFound) {
		return pins, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the Pinned plans of Work Item %s: %w", source.ID, err)
	}
	return append(pins, link.Pins...), nil
}

// describePins names pins for a log line, nearest source first, such as
// "P2 of work-item-1, P1 of work-item-0", or "none".
func describePins(pins []repository.PlanPin) string {
	if len(pins) == 0 {
		return "none"
	}
	described := make([]string, 0, len(pins))
	for _, pin := range pins {
		described = append(described, fmt.Sprintf("P%d of %s", pin.Revision, pin.WorkItem))
	}
	return strings.Join(described, ", ")
}

// plans returns the plan revisions of the Work Item id, newest first, and
// its Pinned plans, nearest source first, each with the provider's name of
// its Work Item's subject, its commit, and its text without the
// deployment's credentials (LL3): the copy redacted when it was declared,
// redacted again as the deployment's secrets and secrets, such as the
// reading Turn's credentials, stand now. A pin whose revision its Work Item
// no longer holds is an error: plan revisions are never removed.
func (coordinator *Coordinator) plans(ctx context.Context, id string, secrets ...string) (getplan.Plans, error) {
	workItems := coordinator.config.Repositories.WorkItems
	item, err := workItems.Get(ctx, id)
	if err != nil {
		return getplan.Plans{}, fmt.Errorf("read Work Item %s: %w", id, err)
	}
	issue, err := coordinator.config.Provider.NameSubject(item.Subject)
	if err != nil {
		return getplan.Plans{}, err
	}
	var plans getplan.Plans
	current := currentPlanRevision(item)
	for _, activation := range planRevisions(item) {
		plan := coordinator.planOf(issue, activation, secrets)
		plan.Current = activation.PlanRevision == current
		plans.Own = append(plans.Own, plan)
	}
	link, err := coordinator.config.Repositories.StartedWorkItems.Source(ctx, id)
	if errors.Is(err, repository.ErrNotFound) {
		return plans, nil
	}
	if err != nil {
		return getplan.Plans{}, fmt.Errorf("read the Pinned plans of Work Item %s: %w", id, err)
	}
	for _, pin := range link.Pins {
		pinned, err := workItems.Get(ctx, pin.WorkItem)
		if err != nil {
			return getplan.Plans{}, fmt.Errorf("read Work Item %s, whose plan Work Item %s pins: %w", pin.WorkItem, id, err)
		}
		revisions := planRevisions(pinned)
		index := slices.IndexFunc(revisions, func(activation repository.Activation) bool { return activation.PlanRevision == pin.Revision })
		if index < 0 {
			return getplan.Plans{}, fmt.Errorf("Work Item %s holds no plan revision P%d, which Work Item %s pins", pin.WorkItem, pin.Revision, id)
		}
		issue, err := coordinator.config.Provider.NameSubject(pinned.Subject)
		if err != nil {
			return getplan.Plans{}, err
		}
		plans.Pinned = append(plans.Pinned, coordinator.planOf(issue, revisions[index], secrets))
	}
	return plans, nil
}

// planOf is the plan revision that activation recorded, of the Work Item
// whose subject the provider names issue, with its text without secrets.
func (coordinator *Coordinator) planOf(issue string, activation repository.Activation, secrets []string) getplan.Plan {
	return getplan.Plan{
		Issue: issue, Revision: activation.PlanRevision, Commit: activation.InvestigatedCommit,
		Text: coordinator.redact(repository.Redacted(activation.OutcomeOutput, activation.RedactedOutcomeOutput), secrets...),
	}
}
