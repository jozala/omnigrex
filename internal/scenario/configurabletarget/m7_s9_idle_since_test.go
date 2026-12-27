package configurabletarget_test

// list_work_items reports since when a Started Work Item is idle: when its
// last activation ended (M7-Q28, decision 0097 amendment of 2026-12-21). A
// slice that goes idle, runs again on a human's command, and goes idle
// again shows a later state_since the second time, through the engine and
// the store of each target.

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// idleSlice is a slice whose implement Stage, which workflow.started and
// /omnigrex implement activate, at most five times, declares paused, which
// leaves the Attempt idle.
var idleSlice = "version: 1\n" + startedBy("workflow: milestone\n    max_per_source: 10") + `states:
  idle: {github_label: ` + sliceIndicator + `}
stages:
  implement:
    profile: developer
    instructions: Implement the Issue.
    inputs: [work_item]
    max_activations_per_attempt: 5
    triggers:
      - omnigrex_event: workflow.started
      - omnigrex_action: implement
        description: Runs implement.
    outcomes:
      paused:
        kind: done
      blocked:
        kind: blocked
`

// listedIdleSince is the state and state_since of the slice key in the
// Dispatcher's latest list_work_items result, with state_since on the
// scenario's clock: a target that shifts its stored times
// (scenario.Run.ShiftsStoredTimes) shows it earlier by the time the
// scenario advanced since created, which it adds back.
func listedIdleSince(t *testing.T, run *scenario.Run, key string, created time.Time) (string, time.Time) {
	t.Helper()
	results := toolResults(run, dispatcher, toolListWorkItems)
	if len(results) == 0 {
		t.Fatalf("the Dispatcher never called %s", toolListWorkItems)
	}
	listed := listedWorkItems(t, results[len(results)-1].Text, []string{key})
	if len(listed) != 1 {
		t.Fatalf("%s lists %s %d times, want once:\n%s", toolListWorkItems, key, len(listed), results[len(results)-1].Text)
	}
	var item struct {
		Attempt struct {
			State      string `json:"state"`
			StateSince string `json:"state_since"`
		} `json:"attempt"`
	}
	if err := json.Unmarshal([]byte(listed[0].Object), &item); err != nil {
		t.Fatal(err)
	}
	if item.Attempt.StateSince == "" {
		return item.Attempt.State, time.Time{}
	}
	since, err := time.Parse(time.RFC3339Nano, item.Attempt.StateSince)
	if err != nil {
		t.Fatalf("state_since %q is no RFC 3339 time: %v", item.Attempt.StateSince, err)
	}
	if !strings.HasSuffix(item.Attempt.StateSince, "Z") {
		t.Errorf("state_since %q, want it in UTC", item.Attempt.StateSince)
	}
	if run.ShiftsStoredTimes() {
		since = since.Add(run.Now().Sub(created))
	}
	return item.Attempt.State, since
}

func TestListWorkItemsShowsSinceWhenASliceIsIdle(t *testing.T) {
	t.Parallel()
	onTargets(t, func(t *testing.T, target newTarget) {
		files := s2Files()
		files[".omnigrex/workflows/slice.yaml"] = idleSlice
		run, maintainer, source := m7Run(t, target, files)
		created := run.Now()

		run.Script(dispatcher, createWorkItem("S1", "slice", "S1: Add the greeting file", "Write the greeting file."), scriptedagent.Finish("dispatched", dispatchedSum))
		run.Script(baseline.Developer, scriptedagent.Finish("paused", "Paused for the maintainer."))
		startMilestone(t, run, maintainer, source)
		slice := createdNumber(t, run, "S1: Add the greeting file")
		dispatchAgain(run, maintainer, source, listWorkItems(), scriptedagent.Finish("dispatched", wokenSum))
		state, first := listedIdleSince(t, run, "S1", created)
		if state != "idle" || first.IsZero() {
			t.Fatalf("S1 listed %s since %s, want idle with its state_since", state, first)
		}

		// A human runs the slice again; it goes idle again later.
		run.Script(baseline.Developer, scriptedagent.Finish("paused", "Paused again."))
		run.Comment(maintainer, slice, "/omnigrex implement")
		run.Step()
		settle(run)
		dispatchAgain(run, maintainer, source, listWorkItems(), scriptedagent.Finish("dispatched", wokenSum))
		state, second := listedIdleSince(t, run, "S1", created)
		if state != "idle" || !second.After(first) {
			t.Errorf("S1 listed %s since %s after it ran again, want idle since later than %s", state, second, first)
		}
	})
}
