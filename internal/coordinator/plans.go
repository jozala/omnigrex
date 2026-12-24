package coordinator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/getplan"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// Pinned plans (M7 plan section 3.8, M7-Q29, Q34, Q35, Q42, decision 0100).
// A plan revision is the Stage output of a plan_published declaration,
// recorded on its activation with its number and the commit its Turn
// investigated (M6-Q6). A Work Item's current plan is its latest revision
// that a Stage publishing its own plan published, or its latest revision
// when none was published (M7-Q68). A Started Work Item references, from its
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
// when it has none: its latest plan revision that a Stage publishing its own
// plan published, or its latest plan revision when none was published
// (M7-Q34, Q42, Q68). Pins take a source's current plan, and get_plan
// returns the text of the Work Item's current plan by default.
func currentPlanRevision(item repository.WorkItem) int {
	if published := publishedRevisions(item); len(published) != 0 {
		return slices.Max(slices.Collect(maps.Keys(published)))
	}
	return nextPlanRevision(item) - 1
}

// publishedRevisions are the numbers of the Work Item's own plan revisions
// that the decided outcome of a Stage publishing its own plan published,
// such as a repository_publish Stage with document: plan (M7-Q68).
func publishedRevisions(item repository.WorkItem) map[int]bool {
	published := map[int]bool{}
	for _, attempt := range item.Attempts {
		for _, activation := range attempt.Activations {
			if activation.PublishedRevision != 0 {
				published[activation.PublishedRevision] = true
			}
		}
	}
	return published
}

// publicationFor is the Omnigrex-held plan that the evaluated Stage stage of
// the snapshot publishes (definition.Stage.Publishes, M7-Q43, Q54), or nil
// for a Stage that publishes none and for a Work Item that holds no such
// plan: for definition.DocumentPlan the Work Item's own latest plan
// revision, and for definition.DocumentPinnedPlan its nearest Pinned plan,
// each with its text without the deployment's credentials, as get_plan
// returns it (LL3), with the Work Item's Source Work Item,
// if a Dispatcher started it, and with the heads that the Work Item's
// activations of the Stage recorded, which are the heads it pushed.
func (coordinator *Coordinator) publicationFor(ctx context.Context, item repository.WorkItem, snapshot definition.Definition, stage string) (*integration.Publication, error) {
	publishing, found := snapshot.Stage(stage)
	if !found || publishing.Publishes() == "" {
		return nil, nil
	}
	workItems := coordinator.config.Repositories.WorkItems
	link, err := coordinator.config.Repositories.StartedWorkItems.Source(ctx, item.ID)
	started := err == nil
	if err != nil && !errors.Is(err, repository.ErrNotFound) {
		return nil, fmt.Errorf("read the Source Work Item of Work Item %s: %w", item.ID, err)
	}
	publication := &integration.Publication{}
	if started {
		source, err := workItems.Get(ctx, link.Source)
		if err != nil {
			return nil, fmt.Errorf("read Work Item %s, the Source Work Item of Work Item %s: %w", link.Source, item.ID, err)
		}
		publication.Source = referenceOf(source)
	}
	var revision repository.Activation
	switch publishing.Publishes() {
	case definition.DocumentPlan:
		revisions := planRevisions(item)
		if len(revisions) == 0 {
			return nil, nil
		}
		revision = revisions[0]
	case definition.DocumentPinnedPlan:
		if !started || len(link.Pins) == 0 {
			return nil, nil
		}
		pin := link.Pins[0]
		pinned, err := workItems.Get(ctx, pin.WorkItem)
		if err != nil {
			return nil, fmt.Errorf("read Work Item %s, whose plan Work Item %s pins: %w", pin.WorkItem, item.ID, err)
		}
		revisions := planRevisions(pinned)
		index := slices.IndexFunc(revisions, func(activation repository.Activation) bool { return activation.PlanRevision == pin.Revision })
		if index < 0 {
			return nil, fmt.Errorf("Work Item %s holds no plan revision P%d, which Work Item %s pins", pin.WorkItem, pin.Revision, item.ID)
		}
		revision = revisions[index]
	default:
		return nil, fmt.Errorf("the Stage %s publishes %q, which is no plan the coordinator holds", stage, publishing.Publishes())
	}
	if publication.Pushed, publication.States, err = coordinator.pushedHeads(ctx, item, stage); err != nil {
		return nil, err
	}
	publication.Revision = revision.PlanRevision
	publication.Text = coordinator.redact(repository.Redacted(revision.OutcomeOutput, revision.RedactedOutcomeOutput))
	return publication, nil
}

// pushedHeads are the heads that the Work Item's activations of the Stage
// stage recorded in any Attempt whose Definition snapshot makes stage a
// Stage that publishes, such as repository_publish: the heads that Stage
// pushed (M7-Q54), and the evaluation states those activations recorded,
// which the core passes on without reading them, so the provider also
// trusts a commit that an activation recorded but ended before it saw the
// branch point at it. An activation of a Stage of another kind by the same
// name in an earlier snapshot pushed nothing.
func (coordinator *Coordinator) pushedHeads(ctx context.Context, item repository.WorkItem, stage string) ([]string, []json.RawMessage, error) {
	publishes := map[string]bool{}
	var heads []string
	var states []json.RawMessage
	for _, attempt := range item.Attempts {
		known, read := publishes[attempt.Definition]
		if !read {
			snapshot, err := coordinator.restore(ctx, attempt.Definition)
			if err != nil {
				return nil, nil, fmt.Errorf("read the Definition snapshot of Attempt %d of Work Item %s: %w", attempt.Number, item.ID, err)
			}
			publishing, found := snapshot.Stage(stage)
			known = found && publishing.Publishes() != ""
			publishes[attempt.Definition] = known
		}
		if !known {
			continue
		}
		for _, activation := range attempt.Activations {
			if activation.Stage != stage || activation.Checks == nil {
				continue
			}
			if activation.Checks.Head != "" {
				heads = append(heads, activation.Checks.Head)
			}
			if len(activation.Checks.State) != 0 {
				states = append(states, slices.Clone(activation.Checks.State))
			}
		}
	}
	return heads, states, nil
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
	issue := coordinator.nameOf(item)
	var plans getplan.Plans
	current, published := currentPlanRevision(item), publishedRevisions(item)
	for _, activation := range planRevisions(item) {
		plan := coordinator.planOf(issue, activation, secrets)
		plan.Current, plan.Published = activation.PlanRevision == current, published[activation.PlanRevision]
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
		plans.Pinned = append(plans.Pinned, coordinator.planOf(coordinator.nameOf(pinned), revisions[index], secrets))
	}
	return plans, nil
}

// nameOf names a Work Item for its agents: as its provider names its Linked
// Issue, or by its own name without one.
func (coordinator *Coordinator) nameOf(item repository.WorkItem) string {
	if item.Issue.ID == 0 {
		return repository.WorkItemName(item.Number)
	}
	return coordinator.config.Provider.NameSubject(item.Issue)
}

// planOf is the plan revision that activation recorded, of the Work Item
// whose subject the provider names issue, with its text without secrets.
func (coordinator *Coordinator) planOf(issue string, activation repository.Activation, secrets []string) getplan.Plan {
	return getplan.Plan{
		Issue: issue, Revision: activation.PlanRevision, Commit: activation.InvestigatedCommit,
		Text: coordinator.redact(repository.Redacted(activation.OutcomeOutput, activation.RedactedOutcomeOutput), secrets...),
	}
}
