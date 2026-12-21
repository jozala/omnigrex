package repositorytest

import (
	"errors"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// runPublishedRevision checks the plan revision a repository_publish
// activation published (M7-Q43, Q68, decision 0101): it is recorded with
// the activation's decided outcome as part of its immutable declaration,
// on an evaluated activation only, and names one of the Work Item's own
// plan revisions.
func runPublishedRevision(t *testing.T, binding Binding) {
	t.Run("SaveStoresThePublishedRevision", func(t *testing.T) {
		repositories := binding.Open(t)
		item := publishedRevision(repositories, t, create(t, repositories, "work-item-1"))
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantChecks(t, "Get() of a published plan revision", got.Attempts[0].Activations[1], item.Attempts[0].Activations[1].Checks)
		wantWorkItem(t, "Get() of a published plan revision", withoutChecks(got), withoutChecks(item))
		if publish := got.Attempts[0].Activations[1]; publish.PublishedRevision != 1 {
			t.Errorf("stored published revision = P%d, want P1", publish.PublishedRevision)
		}
		if planning := got.Attempts[0].Activations[0]; planning.PublishedRevision != 0 {
			t.Errorf("stored published revision of the planning activation = P%d, want none", planning.PublishedRevision)
		}
	})
	for _, tc := range []struct {
		name   string
		start  func(repository.Repositories, *testing.T, repository.WorkItem) repository.WorkItem
		change func(*repository.WorkItem)
	}{
		{"AChangedPublishedRevision", publishedRevision, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].PublishedRevision = 2
		}},
		{"ARemovedPublishedRevision", publishedRevision, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].PublishedRevision = 0
		}},
		{"APublishedRevisionTheWorkItemDoesNotHold", activePublish, func(item *repository.WorkItem) {
			endPublish(item, 2)
		}},
		{"ANegativePublishedRevision", activePublish, func(item *repository.WorkItem) {
			endPublish(item, -1)
		}},
		{"APublishedRevisionWithoutAnOutcome", activePublish, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[1].PublishedRevision = 1
		}},
		{"APublishedRevisionOfATurn", activeAttempt, func(item *repository.WorkItem) {
			declare(&item.Attempts[0].Activations[0])
			item.Attempts[0].Activations[0].PublishedRevision = 1
		}},
		{"APublishedRevisionOfAPlanRevision", planPublished, func(item *repository.WorkItem) {
			item.Attempts[0].Activations[0].PublishedRevision = 1
		}},
	} {
		t.Run("SaveRejects"+tc.name, func(t *testing.T) {
			repositories := binding.Open(t)
			item := tc.start(repositories, t, create(t, repositories, "work-item-1"))
			before := cloneWorkItem(item)
			changed := cloneWorkItem(item)
			tc.change(&changed)
			if _, err := repositories.WorkItems.Save(t.Context(), changed); !errors.Is(err, repository.ErrInvalid) {
				t.Fatalf("Save() error = %v, want ErrInvalid", err)
			}
			got, err := repositories.WorkItems.Get(t.Context(), item.ID)
			if err != nil {
				t.Fatal(err)
			}
			wantWorkItem(t, "Get() after a rejected Save()", withoutChecks(got), withoutChecks(before))
		})
	}
}

// activePublish stores Attempt 1, active, whose planning activation-1
// declared plan revision P1 and ended, and whose publish activation-2,
// which runs no Turn, is ACTIVE with the head it pushed.
func activePublish(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
	item = planPublished(repositories, t, item)
	item.Attempts[0].Activations[0].State = repository.ActivationEnded
	evaluation := checksEvaluation()
	item.Attempts[0].Activations = append(item.Attempts[0].Activations, repository.Activation{
		ID: "activation-2", Stage: "publish", Trigger: "publish", State: repository.ActivationActive, Checks: &evaluation,
	})
	return saved(t, repositories, item)
}

// publishedRevision stores activePublish with its publish activation ended
// with published, which published P1.
func publishedRevision(repositories repository.Repositories, t *testing.T, item repository.WorkItem) repository.WorkItem {
	item = activePublish(repositories, t, item)
	endPublish(&item, 1)
	return saved(t, repositories, item)
}

// endPublish ends the publish activation of item's Attempt 1 with published,
// which published the plan revision revision.
func endPublish(item *repository.WorkItem, revision int) {
	publish := &item.Attempts[0].Activations[1]
	checks := *publish.Checks
	checks.ClaimedUntil = time.Time{}
	publish.Checks = &checks
	publish.State = repository.ActivationEnded
	publish.Outcome, publish.OutcomeHead = "published", checks.Head
	publish.OutcomeSummary = "Opened Side Pull Request #2 with revision P1 of the plan; a human merges it."
	publish.OutcomeOperation = "checks-activation-2"
	publish.PublishedRevision = revision
}

// withoutChecks is item without the checks evaluations of its activations,
// which wantChecks compares field by field, since a binding may read their
// times back in another location.
func withoutChecks(item repository.WorkItem) repository.WorkItem {
	item = cloneWorkItem(item)
	for attempt := range item.Attempts {
		for activation := range item.Attempts[attempt].Activations {
			item.Attempts[attempt].Activations[activation].Checks = nil
		}
	}
	return item
}
