package configurabletarget_test

// M7 S1 fix round 4. A call again of a reserved key records itself before
// it creates anything: that ends a retirement and holds back the effect
// worker's lookup and retirement until the call can no longer be live, so
// an Issue that a cut call again created is always bound (M7-Q6, Q13). A
// closure that arrives while a Started Work Item is being bound ends it. A
// Started Work Item that fails on every try never fails the effect worker.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

const (
	unfinishedMessage = "the coordinator could not finish a Started Work Item; it tries again later"
	unappliedMessage  = "the state of a bound Started Work Item's Issue was not applied; the effect worker applies it before it settles the link"
	goneMessage       = "the Issue of a Started Work Item is gone; it starts no work"
	notFoundMessage   = "the Issue of a Started Work Item was not found; the coordinator reads it again before it gives up"
	missedMessage     = "the Issue of a Started Work Item was not found for its binding; the effect worker binds it later"
	boundGoneMessage  = "the Issue of a bound Started Work Item is gone; the coordinator settles its link as bound"
)

// calledLinks runs onCall after each call again records itself, while the
// call is live, and onGet once at the next read of a link once armed, as
// at the start of a call.
type calledLinks struct {
	repository.StartedWorkItems
	mutex  sync.Mutex
	onCall func(context.Context)
	onGet  func(context.Context)
}

func (links *calledLinks) Get(ctx context.Context, source, key string) (repository.StartedWorkItem, error) {
	links.mutex.Lock()
	onGet := links.onGet
	links.onGet = nil
	links.mutex.Unlock()
	if onGet != nil {
		onGet(ctx)
	}
	return links.StartedWorkItems.Get(ctx, source, key)
}

func (links *calledLinks) Call(ctx context.Context, source, key string, at time.Time, pins []repository.PlanPin) (repository.StartedWorkItem, error) {
	link, err := links.StartedWorkItems.Call(ctx, source, key, at, pins)
	links.mutex.Lock()
	onCall := links.onCall
	links.mutex.Unlock()
	if err == nil && onCall != nil {
		onCall(ctx)
	}
	return link, err
}

// failFirstIssue makes GitHub fail the Dispatcher's first Issue creation
// before it creates anything.
func failFirstIssue(run interface{ GitHub() *fakegithub.Server }) scriptedagent.Intent {
	return scriptedagent.Hook(func(context.Context) error {
		run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPost, Path: issuesPath, Status: http.StatusBadGateway, Times: 1})
		return nil
	})
}

// wantBoundAfterACutCallAgain checks that the effect worker bound the
// Issue that the cut call again created and settled its link.
func wantBoundAfterACutCallAgain(t *testing.T, links *recordedLinks, intake *configurabletarget.Intake) {
	t.Helper()
	if link, err := links.link(t, "S1"); err != nil || link.Settled != repository.StartBound || !link.Started() {
		t.Errorf("the link of S1 = (%+v, %v), want it BOUND", link, err)
	}
	wantCompletionLogged(t, intake, "S1")
}

// Scenario A: the key S1 was retired, since its first call failed before
// GitHub created the Issue. The Dispatcher's call again creates the Issue
// and is cut off before the link records it. Once that call can no longer
// be live, the effect worker finds the Issue and binds it with no further
// call.
func TestCoordinatorBindsTheIssueOfACutCallAgainOfARetiredKey(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	links := &recordedLinks{StartedWorkItems: &cutLinks{StartedWorkItems: repositories.StartedWorkItems}}
	repositories.StartedWorkItems = links
	var intake *configurabletarget.Intake
	run, maintainer, source := m7Run(t, observingMemory(repositories, &intake), m7Files(startedBy(byMilestone), nil))
	run.Script(dispatcher, failFirstIssue(run), createSlice(), scriptedagent.Finish("dispatched", dispatchedSum))
	startMilestone(t, run, maintainer, source)
	run.AdvanceClock(reservedLookup)
	run.Step()
	settle(run)
	if link, err := links.link(t, "S1"); err != nil || link.Settled != repository.StartRetired {
		t.Fatalf("the link of S1 = (%+v, %v), want it RETIRED", link, err)
	}

	run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
	redispatch(run, maintainer, source)
	wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, unavailableCall, unresolvedCall)
	if link, err := links.link(t, "S1"); err != nil || link.Settled != "" || link.Started() {
		t.Fatalf("the link of S1 after the cut call again = (%+v, %v), want it reserved and no longer retired", link, err)
	}

	run.AdvanceClock(reservedLookup)
	run.Step()
	settle(run)

	created := wantOneIssueCreatedAndLinked(t, run)
	wantIssueAdmissions(t, run,
		fmt.Sprintf("dispatch DISPATCHER #%d", source), fmt.Sprintf("dispatch DISPATCHER #%d", source),
		fmt.Sprintf("implement DEVELOPER #%d", created.Number))
	wantBoundAfterACutCallAgain(t, links, intake)
}

// M7 S1 fix round 5: the key S1 was retired, since its first call failed
// before GitHub created the Issue. GitHub applies the Dispatcher's call
// again and loses every response, so the call fails after the Issue
// exists. The call again recorded itself before it created anything,
// which ended the retirement, so the effect worker finds the Issue and
// binds it with no further call.
func TestCoordinatorBindsTheIssueOfAFailedCallAgainOfARetiredKey(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	links := &recordedLinks{StartedWorkItems: repositories.StartedWorkItems}
	repositories.StartedWorkItems = links
	var intake *configurabletarget.Intake
	run, maintainer, source := m7Run(t, observingMemory(repositories, &intake), m7Files(startedBy(byMilestone), nil))
	run.Script(dispatcher, failFirstIssue(run), createSlice(), scriptedagent.Finish("dispatched", dispatchedSum))
	startMilestone(t, run, maintainer, source)
	run.AdvanceClock(reservedLookup)
	run.Step()
	settle(run)
	if link, err := links.link(t, "S1"); err != nil || link.Settled != repository.StartRetired {
		t.Fatalf("the link of S1 = (%+v, %v), want it RETIRED", link, err)
	}

	lost := run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPost, Path: issuesPath, Status: http.StatusBadGateway, AfterApply: true, Times: -1})
	run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
	redispatch(run, maintainer, source)
	if hits := lost(); hits == 0 {
		t.Fatal("lost Issue creation responses = 0, want the call again to create the Issue")
	}
	if link, err := links.link(t, "S1"); err != nil || link.Settled != "" || link.Started() {
		t.Fatalf("the link of S1 after the failed call again = (%+v, %v), want it reserved and no longer retired", link, err)
	}

	run.AdvanceClock(reservedLookup)
	run.Step()
	settle(run)

	created := onlyCreatedIssue(t, run)
	wantIssueAdmissions(t, run,
		fmt.Sprintf("dispatch DISPATCHER #%d", source), fmt.Sprintf("dispatch DISPATCHER #%d", source),
		fmt.Sprintf("implement DEVELOPER #%d", created.Number))
	wantBoundAfterACutCallAgain(t, links, intake)
}

// M7 S1 fix round 5: both the first call and the call again of S1 fail
// before GitHub created the Issue, and one lookup after the first call
// found none. A lookup after the call again is the first since that call,
// so it does not retire the key: a miss before a call again never counts.
// The effect worker also forgets that miss while the call again keeps the
// key out of its lookups, so TestStartCompletionCountsMissesSinceTheLatestCall
// pins the count by the latest call on its own.
func TestCoordinatorCountsLookupsFromTheLatestCall(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	links := &recordedLinks{StartedWorkItems: repositories.StartedWorkItems}
	repositories.StartedWorkItems = links
	var intake *configurabletarget.Intake
	run, maintainer, source := m7Run(t, observingMemory(repositories, &intake), m7Files(startedBy(byMilestone), nil))
	run.Script(dispatcher, failFirstIssue(run), createSlice(), scriptedagent.Finish("dispatched", dispatchedSum))
	startMilestone(t, run, maintainer, source)
	run.AdvanceClock(reservedLookup)
	run.Step()
	if link, err := links.link(t, "S1"); err != nil || link.Settled != "" {
		t.Fatalf("the link of S1 after one lookup = (%+v, %v), want it reserved", link, err)
	}

	run.Script(dispatcher, failFirstIssue(run), createSlice(), scriptedagent.Finish("dispatched", dispatchedSum))
	run.Comment(maintainer, source, "/omnigrex dispatch")
	run.Step()
	run.AdvanceClock(reservedLookup)
	run.Step()

	if link, err := links.link(t, "S1"); err != nil || link.Settled != "" {
		t.Errorf("the link of S1 after one lookup since the call again = (%+v, %v), want it reserved", link, err)
	}
	if records := logged(intake, retiredMessage, "S1"); len(records) != 0 {
		t.Errorf("coordinator log records %q of S1 = %+v, want none", retiredMessage, records)
	}
	if creations := issueCreations(run); len(creations) != 0 {
		t.Errorf("the Developer App's Issue creations = %+v, want none", creations)
	}
}

// cutCallAgain runs the scenario B setup: the first call of S1 failed
// before GitHub created the Issue, and one lookup found none. The
// Dispatcher's call again of S1 is then cut off after GitHub created the
// Issue and before the link records it, and the effect worker runs while
// the call is live, through arm, when its second lookup and the retirement
// are due. Once that call can no longer be live, the effect worker must
// find the Issue and bind it with no further call. It returns the
// coordinator log.
func cutCallAgain(t *testing.T, arm func(called *calledLinks, step func(context.Context))) *configurabletarget.Intake {
	t.Helper()
	repositories := repositorymemory.New()
	called := &calledLinks{StartedWorkItems: &cutLinks{StartedWorkItems: repositories.StartedWorkItems}}
	links := &recordedLinks{StartedWorkItems: called}
	repositories.StartedWorkItems = links
	var intake *configurabletarget.Intake
	run, maintainer, source := m7Run(t, observingMemory(repositories, &intake), m7Files(startedBy(byMilestone), nil))
	run.Script(dispatcher, failFirstIssue(run), createSlice(), scriptedagent.Finish("dispatched", dispatchedSum))
	startMilestone(t, run, maintainer, source)
	run.AdvanceClock(reservedLookup)
	run.Step()
	if link, err := links.link(t, "S1"); err != nil || link.Settled != "" {
		t.Fatalf("the link of S1 after one lookup = (%+v, %v), want it reserved", link, err)
	}

	var stepped error
	run.Script(dispatcher,
		scriptedagent.Hook(func(context.Context) error {
			run.AdvanceClock(2 * completionLook)
			called.mutex.Lock()
			arm(called, func(ctx context.Context) { stepped = run.StepOthers(ctx) })
			called.mutex.Unlock()
			return nil
		}),
		createSlice(),
		scriptedagent.Finish("dispatched", dispatchedSum),
	)
	run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
	run.Comment(maintainer, source, "/omnigrex dispatch")
	run.Step()
	settle(run)
	if stepped != nil {
		t.Fatalf("the effect worker during the call again: %v", stepped)
	}
	wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, unavailableCall, unresolvedCall)

	run.AdvanceClock(reservedLookup)
	run.Step()
	settle(run)

	created := wantOneIssueCreatedAndLinked(t, run)
	wantIssueAdmissions(t, run,
		fmt.Sprintf("dispatch DISPATCHER #%d", source), fmt.Sprintf("dispatch DISPATCHER #%d", source),
		fmt.Sprintf("implement DEVELOPER #%d", created.Number))
	wantBoundAfterACutCallAgain(t, links, intake)
	return intake
}

// Scenario B: the effect worker's second lookup runs while the call again
// is live, before the call recorded itself, so it retires the key. The
// call again then ends the retirement before it creates the Issue, so the
// effect worker binds the Issue of the cut call.
func TestCoordinatorBindsTheIssueOfACallAgainLiveDuringARetirement(t *testing.T) {
	t.Parallel()
	intake := cutCallAgain(t, func(called *calledLinks, step func(context.Context)) { called.onGet = step })
	if records := logged(intake, retiredMessage, "S1"); len(records) != 1 {
		t.Errorf("coordinator log records %q of S1 = %+v, want the retirement during the call again", retiredMessage, records)
	}
}

// Scenario B, once the call again recorded itself: the effect worker's
// second lookup runs while the call is live, and the call held the lookup
// and the retirement back, so the key is never retired.
func TestCoordinatorNeverRetiresAKeyUnderALiveCallAgain(t *testing.T) {
	t.Parallel()
	intake := cutCallAgain(t, func(called *calledLinks, step func(context.Context)) { called.onCall = step })
	if records := logged(intake, retiredMessage, "S1"); len(records) != 0 {
		t.Errorf("coordinator log records %q of S1 = %+v, want none: a live call again holds the retirement back", retiredMessage, records)
	}
}

// closingWorkItems closes the Issue of the second Work Item, the Started
// Work Item after the Source Work Item, just before its creation, and lets
// the coordinator take the closure's delivery, which changes nothing while
// no Work Item exists: the binding read the Issue open before.
type closingWorkItems struct {
	repository.WorkItems
	mutex   sync.Mutex
	creates int
	close   func(context.Context)
}

func (items *closingWorkItems) Create(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	items.mutex.Lock()
	items.creates++
	closing := items.creates == 2
	items.mutex.Unlock()
	if closing {
		items.close(ctx)
	}
	return items.WorkItems.Create(ctx, item)
}

// N4: a human closes the Started Work Item's Issue after the call read it
// open and before the Work Item exists, and the closure's delivery
// arrives in between. The binding reads the Issue again once the Work Item
// exists, so the closure ends it and no Turn runs on it.
func TestCreateWorkItemEndsAStartedWorkItemClosedDuringItsBinding(t *testing.T) {
	t.Parallel()
	for _, read := range []struct {
		name string
		// fails makes the read again after the creation fail once, so the
		// call leaves the link unsettled and the effect worker reads the
		// state again and applies the closure before it settles it (fix
		// round 5). The Work Item's first Turn may be admitted meanwhile,
		// as for any closure that arrives after a binding, and the closure
		// then ends it.
		fails      bool
		admissions []string
	}{
		{name: "read again"},
		{name: "read again fails", fails: true, admissions: []string{"implement DEVELOPER #2"}},
	} {
		t.Run(read.name, func(t *testing.T) {
			t.Parallel()
			repositories := repositorymemory.New()
			closing := &closingWorkItems{WorkItems: repositories.WorkItems}
			repositories.WorkItems = closing
			links := &recordedLinks{StartedWorkItems: repositories.StartedWorkItems}
			repositories.StartedWorkItems = links
			var intake *configurabletarget.Intake
			run, maintainer, source := m7Run(t, observingMemory(repositories, &intake), m7Files(startedBy(byMilestone), nil))
			var stepped error
			var failed func() int
			closing.close = func(ctx context.Context) {
				run.CloseIssue(maintainer, source+1)
				stepped = run.StepOthers(ctx)
				if read.fails {
					failed = run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: issuesPath + "/" + strconv.Itoa(source+1), Status: http.StatusBadGateway, Times: 1})
				}
			}
			run.Script(dispatcher, createSlice(), scriptedagent.Finish("dispatched", dispatchedSum))
			run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
			startMilestone(t, run, maintainer, source)
			settleForADay(run)

			if stepped != nil {
				t.Fatalf("the coordinator during the binding: %v", stepped)
			}
			wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, nil)
			wantIssueAdmissions(t, run, append([]string{fmt.Sprintf("dispatch DISPATCHER #%d", source)}, read.admissions...)...)
			link, err := links.link(t, "S1")
			if err != nil || link.Settled != repository.StartBound {
				t.Fatalf("the link of S1 = (%+v, %v), want it BOUND", link, err)
			}
			if item, err := repositories.WorkItems.Get(t.Context(), link.WorkItem); err != nil || !item.Closed {
				t.Errorf("the Started Work Item = (closed %t, %v), want it closed", item.Closed, err)
			}
			if !read.fails {
				return
			}
			if hits := failed(); hits != 1 {
				t.Errorf("failed reads of the Started Work Item's Issue = %d, want one", hits)
			}
			if records := logged(intake, unappliedMessage, "S1"); len(records) != 1 || records[0].Level != slog.LevelWarn {
				t.Errorf("coordinator log records %q of S1 = %+v, want one warning", unappliedMessage, records)
			}
		})
	}
}

// M7 S1 fix rounds 5 and 6: the call is cut off after it recorded the
// Started Work Item and before it bound it, and the Issue is then deleted
// or transferred, so GitHub answers 404 to its state for good. GitHub can
// also answer so for a moment, so the effect worker only warns until the
// call can no longer be live, and settles the link CLOSED, with one
// warning, at the second read after that, instead of reading it forever.
func TestCoordinatorSettlesAStartedWorkItemWhoseIssueIsGone(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	repositories.WorkItems = &cutWorkItems{WorkItems: repositories.WorkItems}
	links := &recordedLinks{StartedWorkItems: repositories.StartedWorkItems}
	repositories.StartedWorkItems = links
	var intake *configurabletarget.Intake
	run, maintainer, source := m7Run(t, observingMemory(repositories, &intake), m7Files(startedBy(byMilestone), nil))
	var gone func() int
	run.Script(dispatcher,
		createSlice(),
		scriptedagent.Hook(func(context.Context) error {
			gone = run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: issuesPath + "/" + strconv.Itoa(source+1), Status: http.StatusNotFound, Times: -1})
			return nil
		}),
		scriptedagent.Finish("dispatched", dispatchedSum),
	)
	startMilestone(t, run, maintainer, source)
	wantUnsettled := func(when string) {
		t.Helper()
		if link, err := links.link(t, "S1"); err != nil || link.Settled != "" {
			t.Fatalf("the link of S1 %s = (%+v, %v), want it unsettled", when, link, err)
		}
	}
	wantUnsettled("before the call can no longer be live")
	if hits := gone(); hits == 0 {
		t.Fatal("reads of the gone Issue = 0, want the effect worker to read it")
	}
	if records := logged(intake, notFoundMessage, "S1"); len(records) == 0 || records[0].Level != slog.LevelWarn {
		t.Errorf("coordinator log records %q of S1 = %+v, want warnings", notFoundMessage, records)
	}
	run.AdvanceClock(reservedLookup)
	run.Step()
	wantUnsettled("after one read since the call can no longer be live")

	settleForADay(run)

	wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, unresolvedCall)
	wantIssueAdmissions(t, run, fmt.Sprintf("dispatch DISPATCHER #%d", source))
	link, err := links.link(t, "S1")
	if err != nil || link.Settled != repository.StartClosed {
		t.Fatalf("the link of S1 = (%+v, %v), want it CLOSED", link, err)
	}
	reads := gone()
	settleForADay(run)
	if hits := gone(); hits != reads {
		t.Errorf("reads of the gone Issue after its settlement = %d, want none", hits-reads)
	}
	if records := logged(intake, goneMessage, "S1"); len(records) != 1 || records[0].Level != slog.LevelWarn {
		t.Errorf("coordinator log records %q of S1 = %+v, want one warning", goneMessage, records)
	}
	if _, err := repositories.WorkItems.Get(t.Context(), link.WorkItem); !errors.Is(err, repository.ErrNotFound) {
		t.Errorf("the Started Work Item error = %v, want none bound", err)
	}
}

// M7 S1 fix round 6: GitHub answers 404 once to the call's read of the
// Issue it just created, as a lagging replica does. The call fails as
// unavailable and settles nothing, and the effect worker binds the Issue.
func TestCoordinatorBindsAStartedWorkItemThatGitHubMissedOnce(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	links := &recordedLinks{StartedWorkItems: repositories.StartedWorkItems}
	repositories.StartedWorkItems = links
	var intake *configurabletarget.Intake
	run, maintainer, source := m7Run(t, observingMemory(repositories, &intake), m7Files(startedBy(byMilestone), nil))
	var missed func() int
	run.Script(dispatcher,
		scriptedagent.Hook(func(context.Context) error {
			missed = run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: issuesPath + "/" + strconv.Itoa(source+1), Status: http.StatusNotFound, Times: 1})
			return nil
		}),
		createSlice(),
		scriptedagent.Finish("dispatched", dispatchedSum),
	)
	run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
	startMilestone(t, run, maintainer, source)
	settleForADay(run)

	if hits := missed(); hits != 1 {
		t.Errorf("missed reads of the Started Work Item's Issue = %d, want one", hits)
	}
	wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, unavailableCall)
	if records := logged(intake, missedMessage, "S1"); len(records) != 1 || records[0].Level != slog.LevelWarn {
		t.Errorf("coordinator log records %q of S1 = %+v, want one warning", missedMessage, records)
	}
	created := wantOneIssueCreatedAndLinked(t, run)
	wantIssueAdmissions(t, run, fmt.Sprintf("dispatch DISPATCHER #%d", source), fmt.Sprintf("implement DEVELOPER #%d", created.Number))
	link, err := links.link(t, "S1")
	if err != nil || link.Settled != repository.StartBound {
		t.Fatalf("the link of S1 = (%+v, %v), want it BOUND", link, err)
	}
	if _, err := repositories.WorkItems.Get(t.Context(), link.WorkItem); err != nil {
		t.Errorf("the Started Work Item error = %v, want it bound", err)
	}
}

// M7 S1 fix round 6: GitHub answers 404 to the read of the Issue again
// right after the binding created its Work Item. The Work Item exists and
// nothing is left to bind, so the binding settles the link BOUND with a
// warning instead of reading it again.
func TestCreateWorkItemSettlesABoundStartedWorkItemWhoseIssueIsGone(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	closing := &closingWorkItems{WorkItems: repositories.WorkItems}
	repositories.WorkItems = closing
	links := &recordedLinks{StartedWorkItems: repositories.StartedWorkItems}
	repositories.StartedWorkItems = links
	var intake *configurabletarget.Intake
	run, maintainer, source := m7Run(t, observingMemory(repositories, &intake), m7Files(startedBy(byMilestone), nil))
	var gone func() int
	closing.close = func(context.Context) {
		gone = run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: issuesPath + "/" + strconv.Itoa(source+1), Status: http.StatusNotFound, Times: 1})
	}
	run.Script(dispatcher, createSlice(), scriptedagent.Finish("dispatched", dispatchedSum))
	run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
	startMilestone(t, run, maintainer, source)
	settleForADay(run)

	if hits := gone(); hits != 1 {
		t.Errorf("gone reads of the Started Work Item's Issue = %d, want one", hits)
	}
	wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, nil)
	if link, err := links.link(t, "S1"); err != nil || link.Settled != repository.StartBound {
		t.Errorf("the link of S1 = (%+v, %v), want it BOUND", link, err)
	}
	if records := logged(intake, boundGoneMessage, "S1"); len(records) != 1 || records[0].Level != slog.LevelWarn {
		t.Errorf("coordinator log records %q of S1 = %+v, want one warning", boundGoneMessage, records)
	}
	if records := logged(intake, unappliedMessage, "S1"); len(records) != 0 {
		t.Errorf("coordinator log records %q of S1 = %+v, want none", unappliedMessage, records)
	}
}

// N9: GitHub fails every lookup of a reserved key's Issue. The effect
// worker logs each failure as a warning and backs the key off, never
// failing its run, so other Work Items' effects go on: the Dispatcher's
// next Turn runs.
func TestCoordinatorKeepsRunningEffectsWhileAStartedWorkItemFails(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	var intake *configurabletarget.Intake
	run, maintainer, source := m7Run(t, observingMemory(repositories, &intake), m7Files(startedBy(byMilestone), nil))
	run.Script(dispatcher, failFirstIssue(run), createSlice(), scriptedagent.Finish("dispatched", dispatchedSum))
	startMilestone(t, run, maintainer, source)

	run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodGet, Path: issuesPath, Status: http.StatusBadGateway, Times: -1})
	run.AdvanceClock(reservedLookup)
	run.Step()
	settle(run)

	records := logged(intake, unfinishedMessage, "S1")
	if len(records) == 0 {
		t.Fatalf("coordinator log records %q of S1 = none, want warnings", unfinishedMessage)
	}
	for _, record := range records {
		if record.Level != slog.LevelWarn {
			t.Errorf("coordinator log record %+v, want a warning", record)
		}
	}
	run.Script(dispatcher, scriptedagent.Finish("dispatched", dispatchedSum))
	run.Comment(maintainer, source, "/omnigrex dispatch")
	run.Step()
	settle(run)
	wantIssueAdmissions(t, run, fmt.Sprintf("dispatch DISPATCHER #%d", source), fmt.Sprintf("dispatch DISPATCHER #%d", source))
}
