package definition_test

// M7 slice S3 (plan docs/plans/m7-dispatcher.md, section 3.5; M7-Q16, Q24,
// Q37, Q38, Q39, Q63, Q67, Q78): an omnigrex_event action may send its event
// to the Source Work Item with to: source, and a trigger subscribes to the
// events of Started Work Items with from: started. The scenarios of
// internal/scenario/configurabletarget/m7_s3_test.go cover the rules a
// repository meets; these cover the edges below them.

import (
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
)

// sourceAndSender is a Definition whose dispatch Stage subscribes to
// slice.finished and work_item.closed from its Started Work Items, and
// whose work Stage sends slice.finished to its own source.
const sourceAndSender = `version: 1
stages:
  dispatch:
    profile: dispatcher
    instructions: Start the Work Items that can start now.
    inputs: [work_item, {event: {optional: true}}]
    max_activations_per_attempt: 5
    triggers:
      - omnigrex_event: workflow.started
      - omnigrex_event: slice.finished
        from: started
      - omnigrex_event: work_item.closed
        from: started
    outcomes:
      dispatched:
        kind: done
        actions:
          - omnigrex_event: slice.finished
            to: source
`

func TestParseReadsEventsToAndFromStartedWorkItems(t *testing.T) {
	parsed := mustParse(t, definitionX, sourceAndSender)
	for _, event := range []string{"slice.finished", definition.EventWorkItemClosed} {
		if stage, found := parsed.ActivatedFromStarted(event); !found || stage.Name() != "dispatch" {
			t.Errorf("ActivatedFromStarted(%s) = %q, %v, want dispatch", event, stage.Name(), found)
		}
		if _, found := parsed.Activated(event); found {
			t.Errorf("Activated(%s) found a Stage, want none: a from: started trigger matches no event of its own Work Item", event)
		}
	}
	dispatch, _ := parsed.Stage("dispatch")
	if actions := dispatch.OutcomeActions("dispatched"); len(actions) != 1 || !actions[0].ToSource {
		t.Errorf("OutcomeActions(dispatched) = %+v, want slice.finished with to: source", actions)
	}
}

// A Definition without to or from keeps its snapshot, and one with them
// keeps them through a restore.
func TestSnapshotsKeepEventsToAndFromStartedWorkItems(t *testing.T) {
	snapshot, err := mustParse(t, definitionX, sourceAndSender).Snapshot(strings.Repeat("a", 40))
	if err != nil {
		t.Fatal(err)
	}
	for _, member := range []string{`"to":"source"`, `"from":"started"`} {
		if !strings.Contains(string(snapshot.Canonical), member) {
			t.Errorf("snapshot %s lacks %s", snapshot.Canonical, member)
		}
	}
	restored, err := definition.Restore(snapshot.Hash, snapshot.Canonical)
	if err != nil {
		t.Fatal(err)
	}
	if stage, found := restored.ActivatedFromStarted("slice.finished"); !found || stage.Name() != "dispatch" {
		t.Errorf("the restored ActivatedFromStarted(slice.finished) = %q, %v, want dispatch", stage.Name(), found)
	}
	plain, err := mustParse(t, definitionX, reviewLoop).Snapshot(strings.Repeat("a", 40))
	if err != nil {
		t.Fatal(err)
	}
	for _, member := range []string{`"to"`, `"from"`} {
		if strings.Contains(string(plain.Canonical), member) {
			t.Errorf("the snapshot of a Definition without %s names it: %s", member, plain.Canonical)
		}
	}
}

func TestParseRejectsInvalidEventsToAndFromStartedWorkItems(t *testing.T) {
	sender := func(from, to string) string { return v3Replace(t, sourceAndSender, from, to) }
	wantRefused(t, map[string]struct{ content, want string }{
		"to: source in on_start": {
			content: sender("    outcomes:\n", "    on_start:\n      - omnigrex_event: dispatch.started\n        to: source\n    outcomes:\n"),
			want:    "to the Source Work Item",
		},
		"to: source in on_limit_exhausted": {
			content: sender("    outcomes:\n", "    on_limit_exhausted:\n      - omnigrex_event: dispatch.limited\n        to: source\n    outcomes:\n"),
			want:    "to the Source Work Item",
		},
		"sending the built-in work_item.closed": {
			content: sender("          - omnigrex_event: slice.finished\n            to: source\n",
				"          - omnigrex_event: work_item.closed\n            to: source\n"),
			want: "work_item.closed",
		},
		"subscribing to work_item.closed within the Work Item": {
			content: sender("      - omnigrex_event: work_item.closed\n        from: started\n", "      - omnigrex_event: work_item.closed\n"),
			want:    "from: started",
		},
		"two Stages subscribing to the same event from Started Work Items": {
			content: sourceAndSender + `  watch:
    profile: dispatcher
    instructions: Watch the slices.
    inputs: [work_item, event]
    triggers:
      - omnigrex_event: slice.finished
        from: started
    outcomes:
      watched:
        kind: done
`,
			want: "at most one Stage",
		},
		"from: started on workflow.started": {
			content: sender("      - omnigrex_event: workflow.started\n", "      - omnigrex_event: workflow.started\n        from: started\n"),
			want:    "workflow.started",
		},
		"from: started on a label trigger": {
			content: sender("      - omnigrex_event: work_item.closed\n        from: started\n", "      - github_label: work:go\n        from: started\n"),
			want:    "from",
		},
	})
}

// A same-Work-Item trigger and a from: started trigger of the same name are
// separate subscriptions, which two Stages may hold.
func TestParseAcceptsSeparateSubscriptionsOfOneEventName(t *testing.T) {
	content := v3Replace(t, sourceAndSender, "        actions:\n          - omnigrex_event: slice.finished\n            to: source\n",
		"        actions:\n          - omnigrex_event: slice.finished\n") + `  review:
    profile: reviewer
    instructions: Review the dispatch.
    inputs: [work_item, event]
    triggers:
      - omnigrex_event: slice.finished
    outcomes:
      reviewed:
        kind: done
        ends_attempt: true
`
	parsed := mustParse(t, definitionX, content)
	own, _ := parsed.Activated("slice.finished")
	started, _ := parsed.ActivatedFromStarted("slice.finished")
	if own.Name() != "review" || started.Name() != "dispatch" {
		t.Errorf("Activated = %q, ActivatedFromStarted = %q, want review and dispatch", own.Name(), started.Name())
	}
}
