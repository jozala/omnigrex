package coordinator

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// M7 S6 fix round 1: get_plan reads plans through plans(), which redacts
// each text again as the deployment's secrets stand when it answers, and
// fails when a pin names a plan revision that its Work Item does not hold,
// since plan revisions are never removed.

// planWorkItems serves Get from items.
type planWorkItems struct {
	repository.WorkItems
	items map[string]repository.WorkItem
}

func (store planWorkItems) Get(_ context.Context, id string) (repository.WorkItem, error) {
	item, found := store.items[id]
	if !found {
		return repository.WorkItem{}, fmt.Errorf("Work Item %s: %w", id, repository.ErrNotFound)
	}
	return item, nil
}

// planLinks serves Source from links, by Started Work Item.
type planLinks struct {
	repository.StartedWorkItems
	links map[string]repository.StartedWorkItem
}

func (store planLinks) Source(_ context.Context, workItem string) (repository.StartedWorkItem, error) {
	link, found := store.links[workItem]
	if !found {
		return repository.StartedWorkItem{}, fmt.Errorf("the source of %s: %w", workItem, repository.ErrNotFound)
	}
	return link, nil
}

// subjectNames names a subject by its number member.
type subjectNames struct{ integration.Provider }

func (subjectNames) NameSubject(raw json.RawMessage) (string, error) {
	var subject struct{ Number int }
	if err := json.Unmarshal(raw, &subject); err != nil {
		return "", err
	}
	return fmt.Sprintf("Issue #%d", subject.Number), nil
}

// planned is a Work Item whose one activation recorded the plan revision
// P1 with output.
func planned(id string, number int, output string) repository.WorkItem {
	return repository.WorkItem{
		ID: id, Subject: json.RawMessage(fmt.Sprintf(`{"number":%d}`, number)),
		Attempts: []repository.Attempt{{Activations: []repository.Activation{{
			Stage: "planning", Outcome: "planned", OutcomeOutput: output, PlanRevision: 1, InvestigatedCommit: "commit-" + id,
		}}}},
	}
}

func planCoordinator(items map[string]repository.WorkItem, links map[string]repository.StartedWorkItem, redact func(string) string) *Coordinator {
	return &Coordinator{config: Config{
		Repositories: repository.Repositories{WorkItems: planWorkItems{items: items}, StartedWorkItems: planLinks{links: links}},
		Provider:     subjectNames{}, Redact: redact,
	}}
}

func TestPlansRedactTheTextsAsTheSecretsStandWhenTheyAreRead(t *testing.T) {
	items := map[string]repository.WorkItem{
		"milestone": planned("milestone", 1, "Milestone plan with the key rotated-key."),
		"slice":     planned("slice", 2, "Slice plan with the Turn's token turn-token and rotated-key."),
	}
	links := map[string]repository.StartedWorkItem{"slice": {Source: "milestone", Pins: []repository.PlanPin{{WorkItem: "milestone", Revision: 1}}}}
	// The deployment learned the key after the plans were declared, so
	// neither recorded a redacted copy.
	coordinator := planCoordinator(items, links, func(text string) string { return strings.ReplaceAll(text, "rotated-key", "[REDACTED]") })
	plans, err := coordinator.plans(t.Context(), "slice", "turn-token")
	if err != nil {
		t.Fatal(err)
	}
	if len(plans.Own) != 1 || plans.Own[0].Text != "Slice plan with the Turn's token [REDACTED] and [REDACTED]." || !plans.Own[0].Current {
		t.Errorf("own plans = %+v, want the current P1 without the key and the Turn's token", plans.Own)
	}
	if len(plans.Pinned) != 1 || plans.Pinned[0].Text != "Milestone plan with the key [REDACTED]." || plans.Pinned[0].Issue != "Issue #1" || plans.Pinned[0].Commit != "commit-milestone" {
		t.Errorf("pinned plans = %+v, want the milestone's P1 without the key", plans.Pinned)
	}
}

func TestPlansFailForAPinOfARevisionItsWorkItemDoesNotHold(t *testing.T) {
	items := map[string]repository.WorkItem{"milestone": planned("milestone", 1, "Milestone plan."), "slice": planned("slice", 2, "Slice plan.")}
	links := map[string]repository.StartedWorkItem{"slice": {Source: "milestone", Pins: []repository.PlanPin{{WorkItem: "milestone", Revision: 2}}}}
	_, err := planCoordinator(items, links, nil).plans(t.Context(), "slice")
	if err == nil || !strings.Contains(err.Error(), "holds no plan revision P2") {
		t.Errorf("plans() of a pin of a revision that is not held error = %v, want it named", err)
	}
}
