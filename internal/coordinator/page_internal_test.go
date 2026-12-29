package coordinator

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// The engine ends a Stage and starts the next one at one moment, and may do more
// then, so the timeline tells what happened together in the order in which one
// led to the other (UI-Q7). A Stage that never started and a time that was not
// recorded have no entry.
func TestTheTimelineTellsWhatHappenedTogetherInItsOrder(t *testing.T) {
	began := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	then := began.Add(time.Hour)
	item := repository.WorkItem{Attempts: []repository.Attempt{
		{Number: 1, State: repository.AttemptCompleted, Activations: []repository.Activation{
			{ID: "a1", Stage: "unrecorded", State: repository.ActivationEnded, Ended: began},
		}},
		{Number: 2, State: repository.AttemptHumanHandoff, Started: began, Handoff: &repository.Handoff{Cause: repository.HandoffNoOutcome, At: then}, Activations: []repository.Activation{
			{ID: "a2", Stage: "develop", State: repository.ActivationEnded, Started: began, Ended: then},
			{ID: "a3", Stage: "superseded", State: repository.ActivationEnded, Ended: then, Dropped: repository.DropSuperseded},
			{ID: "a4", Stage: "review", State: repository.ActivationEnded, Started: then, Ended: then},
		}},
		{Number: 3, State: repository.AttemptCancelled, Started: then, Ended: then, Activations: []repository.Activation{
			{ID: "a5", Stage: "develop", State: repository.ActivationEnded, Started: then, Ended: then},
		}},
	}}
	entry := func(kind repository.EntryKind, activation, text string, at time.Time) said {
		return said{Entry: repository.Entry{Kind: kind, Activation: activation, At: at}, text: text}
	}
	handoff := entry(repository.EntryHandoff, "a4", "", then)
	handoff.Attempt = 2
	var got []string
	for _, told := range (&Coordinator{}).timeline(item, []said{
		entry(repository.EntryHumanAction, "", "Resumed.", began),
		entry(repository.EntryMessage, "", "Written earlier, and read later.", began.Add(-time.Hour)),
		entry(repository.EntryOutcome, "a2", "Developed.", then.Add(123)),
		entry(repository.EntryOutcome, "a4", "Reviewed.", then),
		handoff,
		entry(repository.EntryHumanAction, "", "Resumed again.", then),
	}, nil) {
		got = append(got, strings.TrimSpace(string(told.Kind)+" "+told.Stage+told.Text))
	}
	want := []string{
		"message Written earlier, and read later.",
		"human_action Resumed.", "attempt_started", "stage_started develop",
		"human_action Resumed again.", "outcome develop" + "Developed.", "stage_ended develop",
		"stage_started review", "outcome review" + "Reviewed.", "stage_ended review", "human_handoff",
		"attempt_started", "stage_started develop", "stage_ended develop", "attempt_cancelled",
	}
	if !slices.Equal(got, want) {
		t.Errorf("the timeline is\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// An Attempt records when a merge ended it, at once or with the closing of the
// Work Item that the merge caused, as it does for every other end.
func TestAMergeRecordsWhenItEndedTheAttempt(t *testing.T) {
	merging := func(closes string) definition.Definition {
		return parsed(t, "merge", "version: 1\n"+closes+`stages:
  review:
    profile: reviewer
    instructions: Review the Change Proposal.
    inputs: [work_item, {change_proposal: {optional: true}}]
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
	}
	for name, tc := range map[string]struct {
		definition definition.Definition
		closed     bool
	}{
		"at once":          {definition: merging("")},
		"with the closing": {definition: merging("close_on_merge: false\n"), closed: true},
	} {
		t.Run(name, func(t *testing.T) {
			item := activeItem("item-1", "merge", "merge")
			activation := &item.Attempts[0].Activations[0]
			activation.TurnRequestID, activation.Checks = "", &repository.ChecksEvaluation{}
			activation.Outcome = "merged"
			changed := newEngine(&item, tc.definition)
			changed.now = endingNow
			changed.end(0, &definition.Declaration{Outcome: "merged", EndsAttempt: true}, handoffEnding{})
			if tc.closed {
				changed.closeAttempt(reasonMerged)
			}
			if attempt := item.Attempts[0]; attempt.State != repository.AttemptCompleted || !attempt.Ended.Equal(endedAtNow) {
				t.Errorf("the Attempt is %s and ended at %s, want it completed at %s", attempt.State, attempt.Ended, endedAtNow)
			}
		})
	}
}

// pageSnapshots can also represent missing or damaged historical storage. Such
// content must not prevent the rest of the conversation from being readable.
type pageSnapshots struct {
	repository.DefinitionSnapshots
	stored map[string]repository.DefinitionSnapshot
	read   map[string]int
	err    error
}

func (snapshots *pageSnapshots) Get(_ context.Context, hash string) (repository.DefinitionSnapshot, error) {
	snapshots.read[hash]++
	if snapshots.err != nil {
		return repository.DefinitionSnapshot{}, snapshots.err
	}
	if snapshot, found := snapshots.stored[hash]; found {
		return snapshot, nil
	}
	return repository.DefinitionSnapshot{}, repository.ErrNotFound
}

func TestTimelineOutcomeKindsComeFromEachOwningSnapshotIncludingWaits(t *testing.T) {
	snapshots := &pageSnapshots{stored: map[string]repository.DefinitionSnapshot{}, read: map[string]int{}}
	store := func(kind string) string {
		parsed := parsed(t, "x", `version: 1
stages:
  develop:
    profile: developer
    instructions: Implement it.
    inputs: [work_item]
    triggers: [{omnigrex_event: workflow.started}]
    outcomes:
      custom: {kind: `+kind+`}
      ask: {kind: needs_human_input}
`)
		snapshot, err := parsed.Snapshot(strings.Repeat("c", 40))
		if err != nil {
			t.Fatal(err)
		}
		snapshots.stored[snapshot.Hash] = repository.DefinitionSnapshot{Hash: snapshot.Hash, Canonical: snapshot.Canonical}
		return snapshot.Hash
	}
	first, second := store("blocked"), store("done")
	snapshots.stored["damaged"] = repository.DefinitionSnapshot{Hash: "damaged", Canonical: []byte(`secret stored content`)}
	activation := func(id, stage, outcome string) repository.Activation {
		return repository.Activation{ID: id, Stage: stage, Outcome: outcome, OutcomeOperation: id, OutcomeSummary: "Readable " + id}
	}
	item := repository.WorkItem{ID: "item", Attempts: []repository.Attempt{
		{Number: 1, Definition: first, Activations: []repository.Activation{
			activation("a1", "develop", "custom"), activation("a2", "develop", "custom"),
			activation("no-stage", "removed", "custom"), activation("no-outcome", "develop", "removed"),
		}},
		{Number: 2, Definition: second, Activations: []repository.Activation{activation("a3", "develop", "custom")}},
		{Number: 3, Definition: "missing", Activations: []repository.Activation{
			activation("a4", "develop", "custom"), activation("a5", "develop", "custom"),
		}},
		{Number: 4, Definition: "damaged", Activations: []repository.Activation{
			activation("a6", "develop", "custom"), activation("a7", "develop", "custom"),
		}},
		{Number: 5, Activations: []repository.Activation{activation("a8", "develop", "custom")}},
	}, Waits: []repository.Wait{{Activation: "a1", Operation: "wait", Outcome: "ask", Summary: "Which option?", Closed: true}}}
	operations := []string{"wait", "a1", "a2", "no-stage", "no-outcome", "a3", "a4", "a5", "a6", "a7", "a8"}
	var conversation []said
	for index, operation := range operations {
		declared, found := item.Declaration(operation)
		if !found {
			t.Fatalf("no declaration %s", operation)
		}
		conversation = append(conversation, said{
			Entry:    repository.Entry{Kind: repository.EntryOutcome, Activation: declared.Activation, At: endedAtNow.Add(time.Duration(index) * time.Second)},
			declared: declared, text: declared.Summary,
		})
	}
	// An output names the outcome too, but is not a declaration of its own.
	output := conversation[1]
	output.Kind = repository.EntryStageOutput
	conversation = append(conversation, output)
	// Missing activation metadata keeps the declaration itself readable.
	unknown := conversation[1]
	unknown.Activation = "lost-activation"
	conversation = append(conversation, unknown)
	var log strings.Builder
	coordinator := &Coordinator{config: Config{
		Repositories: repository.Repositories{Snapshots: snapshots}, Logger: slog.New(slog.NewTextHandler(&log, nil)),
	}}
	restore := coordinator.pageDefinitions()
	// Other sections of the same page can read a snapshot before enrichment.
	if _, err := restore(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	stages, err := coordinator.outcomeStages(t.Context(), item, conversation, restore)
	if err != nil {
		t.Fatal(err)
	}
	got := coordinator.timeline(item, conversation, stages)
	wantKinds := map[string]string{"Which option?": "needs_human_input", "Readable a1": "blocked", "Readable a2": "blocked", "Readable a3": "done"}
	if len(got) != len(conversation) {
		t.Fatalf("got %d entries, want %d", len(got), len(conversation))
	}
	for _, entry := range got {
		want := wantKinds[entry.Text]
		if entry.Kind != TimelineOutcome || entry.Stage == "" {
			want = ""
		}
		if entry.OutcomeKind != want || entry.Outcome == "" || entry.Text == "" {
			t.Errorf("entry = %+v, want kind %q and its recorded name and text", entry, want)
		}
	}
	// A later page section must reuse both successful and failed restores.
	for _, hash := range []string{first, second, "missing", "damaged"} {
		_, _ = restore(t.Context(), hash)
	}
	if len(snapshots.read) != 4 {
		t.Errorf("read %v, want only the four required snapshots", snapshots.read)
	}
	for hash, count := range snapshots.read {
		if count != 1 {
			t.Errorf("snapshot %s read %d times, want once even when unreadable", hash, count)
		}
	}
	if warned := log.String(); strings.Count(warned, "level=WARN") != 2 || strings.Contains(warned, "secret stored content") {
		t.Errorf("want two bounded snapshot warnings without stored content, got %q", warned)
	}
}

func TestOutcomeKindEnrichmentDoesNotSuppressCancellation(t *testing.T) {
	item := repository.WorkItem{Attempts: []repository.Attempt{{Definition: "snapshot", Activations: []repository.Activation{{ID: "a", Stage: "develop"}}}}}
	conversation := []said{{Entry: repository.Entry{Kind: repository.EntryOutcome, Activation: "a"}}}
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
		snapshots := &pageSnapshots{read: map[string]int{}, err: fmt.Errorf("read interrupted: %w", cause)}
		coordinator := &Coordinator{config: Config{Repositories: repository.Repositories{Snapshots: snapshots}}}
		if _, err := coordinator.outcomeStages(t.Context(), item, conversation, coordinator.pageDefinitions()); !errors.Is(err, cause) {
			t.Errorf("got %v, want %v", err, cause)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := (&Coordinator{}).outcomeStages(ctx, item, conversation, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v, want cancelled before any snapshot read", err)
	}
}
