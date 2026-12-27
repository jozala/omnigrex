package coordinator

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// quiet mirrors for a day and checks that the Code Host was asked for nothing.
func (run *mirroringRun) quiet(when string) {
	run.t.Helper()
	provider := run.provider
	before := []int{provider.posts, len(provider.writes), len(provider.created), len(provider.nestings)}
	for range 24 {
		run.drain()
		run.now = run.now.Add(time.Hour)
	}
	if after := []int{provider.posts, len(provider.writes), len(provider.created), len(provider.nestings)}; !slices.Equal(after, before) {
		run.t.Fatalf("posts, writes, creations, and nestings %s = %v, want still %v (UI-Q42)", when, after, before)
	}
}

// What waits when GitHub collaboration is turned off, also for a retry,
// and what happens then, is never written. What happens after it is on again is,
// with the texts as they are then (UI-Q42).
func TestNothingOfTheTimeWithTheCollaborationOffIsCaughtUp(t *testing.T) {
	run := mirroringOf(t, true)
	run.provider.fail = func(string) error { return errOutage }
	run.say("before")
	run.replace("Greet all", "Hello", 10)
	run.now = conversationStart.Add(time.Hour)
	run.drain()
	run.config.CollaborationOff, run.provider.fail = true, nil
	asked := run.item().Mirror.Changes
	run.say("meanwhile")
	run.replace("Greet all", "Hello to all", 7200)
	if changes := run.item().Mirror.Changes; changes != asked {
		t.Errorf("the Issue has %d changes to take over, want still %d: nothing asks for a write while it is off", changes, asked)
	}
	run.quiet("while it is off")

	run.config.CollaborationOff = false
	run.quiet("after it is on again")

	run.say("after")
	run.drain()
	run.wantPosted("after")
	if len(run.provider.writes) != 1 {
		t.Fatalf("the Issue was written %d times, want only by the try before", len(run.provider.writes))
	}
	run.now = run.now.Add(time.Hour)
	run.did(run.ReplaceTexts(t.Context(), run.reference.ID, new("Greet everybody"), new("Hello to all"), run.anew()))
	run.drain()
	run.wantAlike()
	run.wantRevisions("alice: Greet/Hello", "Ann: Greet all/Hello", "Ann: Greet all/Hello to all", "Ann: Greet everybody/Hello to all")
	if failures := run.failures(); len(failures) != 0 {
		t.Errorf("failures = %+v, want none", failures)
	}
}

// Ann edits the description and closes the Work Item while the collaboration is
// off. The first edit after it is on again, here one of alice on the Issue,
// brings the Issue to what Ann wrote, and leaves the states apart.
func TestTheNextEditBringsTheTextsTogether(t *testing.T) {
	run := mirroringOf(t, true)
	run.config.CollaborationOff = true
	run.replace("Greet", "Hello to all", 7200)
	run.did(run.Close(t.Context(), run.reference.ID, run.anew()))
	run.quiet("while it is off")
	run.config.CollaborationOff = false
	run.quiet("after it is on again")

	run.deliver(run.onIssue("Greet everybody", "", 200000))
	run.drain()
	run.wantAlike()
	run.wantRevisions("alice: Greet/Hello", "Ann: Greet/Hello to all", "alice: Greet everybody/Hello to all")
	run.wantApart("after alice's edit", true, false)
}

// wantApart checks that the Work Item and the Issue are closed or not as given,
// and that Omnigrex knows that they were left apart.
func (run *mirroringRun) wantApart(when string, workItem, issue bool) {
	run.t.Helper()
	item := run.item()
	if item.Closed != workItem || run.provider.closed != issue || !item.Mirror.LeftApart || item.Mirror.StateWaits {
		run.t.Errorf("%s, the Work Item is closed: %t, with %+v, and the Issue: %t, want %t and %t, left apart", when, item.Closed, item.Mirror, run.provider.closed, workItem, issue)
	}
}

// alice edits both texts on the Issue while the collaboration is off. Her edit
// of one of them after it is on again tells only that one, and Ann's next edit
// in Omnigrex, which writes the Issue, takes over the other (UI-Q42).
func TestAnEditOnTheIssueBringsOnlyItsOwnText(t *testing.T) {
	run := mirroringOf(t, true)
	run.onIssue("Greet all", "Hello to all", 7200)
	run.deliver(run.onIssue("", "Hello, everybody", 14400))
	run.drain()
	run.wantRevisions("alice: Greet/Hello", "alice: Greet/Hello, everybody")

	run.replace("Greet", "Hello, you", 20000)
	run.drain()
	run.wantAlike()
	run.wantRevisions("alice: Greet/Hello", "alice: Greet/Hello, everybody", "Ann: Greet/Hello, you", "unknown: Greet all/Hello, you")
}

// Ann and later alice change the title, each on their side, while the
// collaboration is off. When Ann's next edit writes the Issue, the later title
// wins, and hers stays in the history (UI-Q42).
func TestTheLaterOfTwoMissedEditsWins(t *testing.T) {
	run := mirroringOf(t, true)
	run.config.CollaborationOff = true
	run.replace("Greet all", "Hello", 7200)
	run.onIssue("Greet everybody", "", 14400)
	run.quiet("while it is off")
	run.config.CollaborationOff = false
	run.quiet("after it is on again")

	run.replace("Greet all", "Hello, you", 200000)
	run.drain()
	run.wantAlike()
	run.wantRevisions("alice: Greet/Hello", "Ann: Greet all/Hello", "Ann: Greet all/Hello, you", "unknown: Greet everybody/Hello, you")
}

// A Work Item without an Issue that was closed and reopened, when a new Issue
// waited to be created, is not left apart from the Issue that it gets later.
func TestALaterIssueIsNotLeftApart(t *testing.T) {
	for name, get := range map[string]func(run *mirroringRun) (ActionResult, error){
		"created": func(run *mirroringRun) (ActionResult, error) {
			return run.CreateIssue(t.Context(), run.reference.ID, run.anew())
		},
		"linked": func(run *mirroringRun) (ActionResult, error) {
			run.provider.existing = integration.ExistingIssue{Issue: repository.LinkedIssue{ID: 70, Number: 7}}
			return run.LinkIssue(t.Context(), run.reference.ID, 7, run.anew())
		},
	} {
		run := mirroringOf(t, false)
		run.provider.fail = func(string) error { return errOutage }
		run.did(run.CreateIssue(t.Context(), run.reference.ID, run.anew()))
		run.did(run.Close(t.Context(), run.reference.ID, run.anew()))
		run.did(run.Reopen(t.Context(), run.reference.ID, run.anew()))
		run.drain()
		run.config.CollaborationOff, run.provider.fail = true, nil
		run.quiet("while it is off")
		run.config.CollaborationOff = false
		run.did(get(run))
		run.drain()
		if item := run.item(); item.Issue.Number != 7 || item.Mirror.LeftApart || item.Mirror.StateWaits {
			t.Errorf("%s: the Work Item has the Issue #%d and %+v, want #7 and nothing left apart", name, item.Issue.Number, item.Mirror)
		}
	}
}

// A state that a Human Handoff left to apply is nobody's act on the Issue, so it
// leaves the states apart, and Ann's closing ends that at once (UI-Q42).
func TestOnlyAnActEndsThatTheStatesAreApart(t *testing.T) {
	run := mirroringOf(t, true)
	run.config.CollaborationOff, run.provider.closed = true, true
	_, err := run.recordIssueState(t.Context(), run.reference, integration.Trigger{Value: "closed", Actor: conversationAuthor, Delivery: "delivery-1"})
	run.must(err)
	run.config.CollaborationOff = false
	run.must(run.runEffect(t.Context(), run.item(), repository.Effect{Kind: effectApplyIssueState}))
	run.wantApart("after the deferred state", false, true)

	run.did(run.Close(t.Context(), run.reference.ID, run.anew()))
	if mirror := run.item().Mirror; mirror.LeftApart || !mirror.StateWaits {
		t.Errorf("after Ann's closing, the Mirror = %+v, want a state that waits to be written", mirror)
	}
}

// While the actions of a merge run, the Work Item counts as closed, and the open
// Issue of one that was left apart, which is not even read, reopens nothing.
func TestAMergeThatEndsIsNotUndoneByAStart(t *testing.T) {
	run := mirroringOf(t, true)
	item := run.item()
	item.Closed, item.Mirror.LeftApart = true, true
	item.Attempts = []repository.Attempt{{Number: 1, State: repository.AttemptCompleted}}
	item.Effects = []repository.Effect{{Attempt: 1, Kind: effectCloseWorkItem, State: repository.EffectPending}}
	if closed, err := run.closedTo(t.Context(), nil, humanEvent{kind: triggerResume, workItem: run.reference}, &item); err != nil || !closed || !item.Closed {
		t.Errorf("closedTo() = %t, %v, want the Work Item closed to the start", closed, err)
	}
}

// Ann's closing still waits to be written when the collaboration is turned off,
// and before the worker retired it, she reopens the Work Item, or alice closes
// the Issue too. The two agree then, so nothing is left apart.
func TestActsBeforeTheRetirementCountWhatWaited(t *testing.T) {
	for name, act := range map[string]func(run *mirroringRun){
		"Ann reopens the Work Item": func(run *mirroringRun) {
			run.did(run.Reopen(t.Context(), run.reference.ID, run.anew()))
		},
		"alice closes the Issue": func(run *mirroringRun) {
			run.provider.closed = true
			_, err := run.recordIssueState(t.Context(), run.reference, integration.Trigger{Value: "closed", Actor: conversationAuthor, Delivery: "delivery-1"})
			run.must(err)
		},
	} {
		run := mirroringOf(t, true)
		run.did(run.Close(t.Context(), run.reference.ID, run.anew()))
		run.config.CollaborationOff = true
		act(run)
		run.quiet("while it is off")
		if item := run.item(); item.Closed != run.provider.closed || item.Mirror.LeftApart || item.Mirror.StateWaits {
			t.Errorf("%s: the Work Item is closed: %t, and the Issue: %t, with %+v, want them alike and nothing left apart", name, item.Closed, run.provider.closed, item.Mirror)
		}
	}
}

// Ann closes the Work Item while GitHub fails, and then the collaboration is
// turned off, before the closing is written or after it was given up. It is not
// written later either, and alice's next act on the Issue counts (UI-Q42).
func TestAStateThatWaitedToBeWrittenIsLeftApart(t *testing.T) {
	for name, waited := range map[string]time.Duration{"waiting": 0, "given up": 24 * time.Hour} {
		run := mirroringOf(t, true)
		run.provider.fail = func(string) error { return errOutage }
		run.did(run.Close(t.Context(), run.reference.ID, run.anew()))
		for range maxEffectTries {
			run.drain()
			run.now = run.now.Add(waited)
		}
		run.config.CollaborationOff, run.provider.fail = true, nil
		run.quiet("while it is off")
		run.config.CollaborationOff = false
		run.quiet("after it is on again")
		run.did(run.ReplaceTexts(t.Context(), run.reference.ID, new("Greet all"), new("Hello"), run.anew()))
		run.drain()
		run.wantAlike()
		run.wantApart(name+": after Ann's edit", true, false)
	}
}

// An Issue that somebody asked for and that was not created yet is not created
// later either. Once somebody asks again, its conversation starts there.
func TestAnIssueAskedForBeforeTheCollaborationIsOffIsNotCreatedLater(t *testing.T) {
	run := mirroringOf(t, false)
	run.provider.fail = func(string) error { return errOutage }
	run.did(run.CreateIssue(t.Context(), run.reference.ID, run.anew()))
	run.drain()
	run.config.CollaborationOff, run.provider.fail = true, nil
	run.say("meanwhile")
	run.quiet("while it is off")
	run.config.CollaborationOff = false
	run.quiet("after it is on again")

	run.provider.created = nil
	run.did(run.CreateIssue(t.Context(), run.reference.ID, run.anew()))
	run.drain()
	if item := run.item(); item.Issue.Number != 7 || len(run.provider.created) != 1 {
		t.Errorf("the Issue is #%d after %d creations, want #7 after one", item.Issue.Number, len(run.provider.created))
	}
	run.wantPosted("Asked for a Linked Issue.")
}

// Neither an Issue is created nor one linked while GitHub collaboration
// is off, and the refusal says why in a person's words (UI-Q13).
func TestNoIssueIsLinkedWhileTheCollaborationIsOff(t *testing.T) {
	const reason = "GitHub collaboration is turned off for this Omnigrex installation, so no Issue can be created or linked."
	run := mirroringOf(t, false)
	run.config.CollaborationOff = true
	created, err := run.CreateIssue(t.Context(), run.reference.ID, run.anew())
	run.must(err)
	linked, err := run.LinkIssue(t.Context(), run.reference.ID, 7, run.anew())
	run.must(err)
	if want := (ActionResult{Reason: reason}); created != want || linked != want {
		t.Errorf("CreateIssue() = %+v and LinkIssue() = %+v, want both %+v", created, linked, want)
	}
}

// Whatever is closed and reopened on either side while GitHub
// collaboration is off, in any order and also told twice, changes only that side and
// reads no Issue. Omnigrex knows whether the two differ then, so that it takes
// none of it for a closing or a reopening later: only what alice does on the
// Issue after it is on again reaches the Work Item, also when a webhook was
// missed (UI-Q42).
func TestStatesChangedWithTheCollaborationOffStayApart(t *testing.T) {
	const inOmnigrex, onIssue, twice, missed = "in Omnigrex", "on the Issue", "on the Issue, told twice", "on the Issue, not told"
	orders := [][]string{nil}
	for from := 0; len(orders[from]) < 4; from++ {
		for _, side := range []string{inOmnigrex, onIssue, twice, missed} {
			orders = append(orders, append(slices.Clone(orders[from]), side))
		}
	}
	for _, order := range orders {
		t.Run(strings.Join(order, ", "), func(t *testing.T) {
			run := mirroringOf(t, true)
			run.config.CollaborationOff = true
			run.provider.reading = func() { t.Error("Omnigrex read the Issue while GitHub collaboration is off") }
			hear := func(times int) {
				cause := integration.Trigger{Value: "reopened", Actor: conversationAuthor, Delivery: fmt.Sprintf("delivery-%d", run.now.Unix())}
				if run.now = run.now.Add(time.Second); run.provider.closed {
					cause.Value = "closed"
				}
				for range times {
					_, err := run.recordIssueState(t.Context(), run.reference, cause)
					run.must(err)
				}
			}
			closed := false
			for _, side := range order {
				if side != inOmnigrex {
					run.provider.closed = !run.provider.closed
					hear(map[string]int{onIssue: 1, twice: 2}[side])
					continue
				}
				act := run.Close
				if closed {
					act = run.Reopen
				}
				closed = !closed
				run.did(act(t.Context(), run.reference.ID, run.anew()))
			}
			run.quiet("while it is off")
			run.config.CollaborationOff, run.provider.reading = false, nil
			run.quiet("after it is on again")
			item, shown := run.item(), run.provider.closed
			if item.Closed != closed || item.Mirror.StateWaits || !slices.Contains(order, missed) && item.Mirror.LeftApart != (closed != shown) {
				t.Fatalf("the Work Item is closed: %t, with %+v, and the Issue: %t, want it closed: %t, and known whether they differ", item.Closed, item.Mirror, shown, closed)
			}

			run.provider.closed = !shown
			hear(1)
			run.drain()
			if item := run.item(); item.Closed != !shown || run.provider.closed != !shown || item.Mirror.StateWaits || item.Mirror.LeftApart {
				t.Errorf("the Work Item is closed: %t, and the Issue: %t, want alice's new act on both: %t", item.Closed, run.provider.closed, !shown)
			}
		})
	}
}

// While GitHub collaboration is off, the core treats a linked Work Item as
// one without an Issue also where it neither acts nor mirrors: a Work Item that
// is created from it asks for no Issue, an agent reads of none, and the state of
// the Issue that a Human Handoff left to apply is not applied.
func TestALinkedWorkItemHasNoIssueWhileTheCollaborationIsOff(t *testing.T) {
	run := mirroringOf(t, true)
	run.config.CollaborationOff = true
	run.alter(func(item *repository.WorkItem) { item.Mirror.LeftApart = true })
	item := run.item()

	created, _, err := run.create(t.Context(), item, creation{key: "planned-1", title: "Plan: Greet", description: "The plan.", author: repository.OmnigrexPerson, labels: []string{"plan"}})
	if run.must(err); created.Mirror != (repository.Mirror{}) || len(created.IssueLabels) != 0 {
		t.Errorf("the created Work Item has %+v and the labels %q, want it to ask for no Issue", created.Mirror, created.IssueLabels)
	}
	shown, err := turnPorts{coordinator: run.Coordinator, turn: Turn{WorkItem: item.ID}}.WorkItem(t.Context())
	if run.must(err); shown.LinkedIssue != 0 {
		t.Errorf("an agent reads of the Linked Issue #%d, want of none", shown.LinkedIssue)
	}
	run.must(run.runEffect(t.Context(), item, repository.Effect{Kind: effectApplyIssueState}))
	if after := run.item(); after.Closed || !after.Mirror.LeftApart || after.Issue != item.Issue {
		t.Errorf("the Work Item is closed: %t, with %+v and the Issue %+v, want it as it was", after.Closed, after.Mirror, after.Issue)
	}
}

// overtakingEntries is a mirroring in which record runs once the lanes were
// retired and before the due ones are read.
type overtakingEntries struct {
	repository.Mirroring
	record func()
}

func (mirroring *overtakingEntries) Retire(ctx context.Context) error {
	err := mirroring.Mirroring.Retire(ctx)
	if record := mirroring.record; record != nil {
		mirroring.record = nil
		record()
	}
	return err
}

// An entry that is recorded while the worker looks for what is due is not
// posted either.
func TestAnEntryThatOvertakesTheRetirementIsNotPosted(t *testing.T) {
	run := mirroringOf(t, true)
	run.config.CollaborationOff = true
	run.config.Repositories.Mirroring = &overtakingEntries{Mirroring: run.config.Repositories.Mirroring, record: func() { run.say("overtaking") }}
	run.quiet("while it is off")
	run.config.CollaborationOff = false
	run.quiet("after it is on again")
}

// A failure to retire what waits is one of the worker, which tries again.
func TestAFailedRetirementIsAnErrorOfTheWorker(t *testing.T) {
	run := mirroringOf(t, true)
	run.config.CollaborationOff = true
	run.config.Repositories.Mirroring = failingRetirement{run.config.Repositories.Mirroring}
	if handled, err := run.Mirror(t.Context()); handled || !errors.Is(err, errStore) {
		t.Errorf("Mirror() = %t, %v, want the failure of the store", handled, err)
	}
}

type failingRetirement struct{ repository.Mirroring }

func (failingRetirement) Retire(context.Context) error { return errStore }
