package configurabletarget_test

// M7 slice S7 with S3: a repository_publish Stage's published outcome may
// send its event to the Source Work Item with to: source, as an outcome of
// every Stage kind may (M7-Q24, Q37; M7 plan section 3.5).

import (
	"strconv"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// s7ToSourceMilestone is the milestone of S6 whose dispatch Stage also
// wakes for slice.published from its Started Work Items, with the event as
// an optional input.
var s7ToSourceMilestone = strings.Replace(s6Milestone,
	"    inputs: [work_item]\n    max_activations_per_attempt: 5\n    triggers:\n      - omnigrex_action: dispatch\n        description: Runs dispatch.\n",
	"    inputs: [work_item, {event: {optional: true}}]\n    max_activations_per_attempt: 5\n    triggers:\n      - omnigrex_action: dispatch\n        description: Runs dispatch.\n"+fromStarted("slice.published"), 1)

// s7ToSourceSlice is the slice of S6 with a repository_publish Stage of its
// own plan, without merge, whose published outcome sends slice.published to
// the source.
const s7ToSourceSlice = s6Slice + `  publish_plan:
    kind: repository_publish
    document: plan
    path: docs/plans/slice-{work_item}.md
    message: "Add revision {revision} of the plan for {work_item}"
    triggers:
      - omnigrex_action: publish
        description: Runs publish.
    outcomes:
      published:
        actions:
          - omnigrex_event: slice.published
            to: source
`

// The milestone starts the slice, which plans P1. /omnigrex publish on the
// slice opens its Side Pull Request without a Turn and ends published,
// which sends slice.published to the milestone: its Dispatcher wakes with
// the event, which names the slice, its Workflow, the publish Stage, and
// the outcome (M7-Q24, Q54).
func TestPublishedOutcomeSendsItsEventToTheSource(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		files := s6Files()
		files[".omnigrex/workflows/milestone.yaml"] = s7ToSourceMilestone
		files[".omnigrex/workflows/slice.yaml"] = s7ToSourceSlice
		run, maintainer, source := m7Run(t, target, files)
		startMilestonePlanned(t, run, maintainer, source)

		run.Script(dispatcher, createWorkItem("S1", "slice", "S1: The greeting", "Write the greeting file."), scriptedagent.Finish("dispatched", dispatchedSum))
		run.Script(slicePlanner, planned(slicePlanOne))
		omnigrexCommand(run, maintainer, source, "dispatch")
		slice := createdNumber(t, run, "S1: The greeting")

		run.Script(dispatcher, scriptedagent.Finish("dispatched", wokenSum))
		omnigrexCommand(run, maintainer, slice, "publish")

		var opened bool
		for _, pull := range run.GitHub().Projection().PullRequests {
			opened = opened || pull.Head == "omnigrex/publish/w-"+strconv.Itoa(slice)+"/"+publishStage
		}
		if !opened {
			t.Fatalf("no Side Pull Request of the slice #%d; Omnigrex reported %q", slice, omnigrexCommentBodies(t, run))
		}
		wantSourceWoken(t, run, source, "slice.published", slice, "slice", publishStage, "published")
	})
}
