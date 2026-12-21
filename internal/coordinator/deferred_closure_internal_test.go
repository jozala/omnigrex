package coordinator

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// M7 slice S3 fix round 2 (M7-Q78, Q12, Q25): a Human Handoff that ends an
// active github_merge activation other than by its poll queues the Issue's
// state to be applied again, since a closure may wait for that poll, which
// no longer runs; the poll's own Handoff read the Issue itself and queues
// none.
func TestAHandoffOfAPollingMergeQueuesTheIssueStateUnlessItsPollHandsOff(t *testing.T) {
	merge := parsed(t, "merge", `version: 1
stages:
  review:
    profile: reviewer
    instructions: Review the Change Proposal.
    inputs: [issue, {change_proposal: {optional: true}}]
    max_activations_per_attempt: 2
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      approved:
        kind: review_approved
        actions:
          - omnigrex_event: review.approved
  merge:
    kind: github_merge
    method: squash
    deadline: 2h
    triggers:
      - omnigrex_event: review.approved
    outcomes:
      merged:
        ends_attempt: true
      conflicted:
        ends_attempt: true
`)
	for name, tc := range map[string]struct {
		polled bool
		queued int
	}{
		"a failed effect hands off": {queued: 1},
		"its poll hands off":        {polled: true},
	} {
		t.Run(name, func(t *testing.T) {
			now := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
			activation := activationIdentity("item-1", 1, 1)
			item := repository.WorkItem{
				ID: "item-1", Subject: json.RawMessage(`{"number":1}`), Workflow: "merge",
				Attempts: []repository.Attempt{{
					Number: 1, Definition: strings.Repeat("a", 64), SourceCommit: strings.Repeat("b", 40), State: repository.AttemptActive,
					Activations: []repository.Activation{{
						ID: activation, Stage: "merge", Trigger: "review.approved", State: repository.ActivationActive,
						Checks: &repository.ChecksEvaluation{Head: strings.Repeat("c", 40), Started: now, Deadline: now.Add(2 * time.Hour), NextPoll: now},
					}},
				}},
			}
			changed := newEngine(&item, merge)
			changed.polled = tc.polled
			changed.handOff(repository.Handoff{Cause: repository.HandoffEffectFailed, Activation: activation}, nil)

			queued := 0
			for _, effect := range item.Effects {
				if effect.Kind == effectApplyIssueState && effect.Activation == activation && effect.State == repository.EffectPending {
					queued++
				}
			}
			if queued != tc.queued {
				t.Errorf("queued applications of the Issue's state = %d, want %d; effects %+v", queued, tc.queued, item.Effects)
			}
		})
	}
}
