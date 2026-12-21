package configurabletarget_test

// M7 S1 fix round 3. A closed subject starts no work (Q12), also when the
// effect worker or a call again would bind a Started Work Item: one whose
// Issue a human closed before its binding is recorded as a closed Started
// Work Item, never bound, and never looked at again; a human who reopens
// the Issue starts it with its binding label, as a dormant Started Work
// Item. A Source Issue that can no longer carry the linking comment does
// not hold the binding back. The effect worker looks for unbound Started
// Work Items as soon as a Turn's result is consumed, without waiting for
// its once-a-minute look.

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

const (
	closedMessage       = "the Issue of a Started Work Item was closed before its binding; it starts no work"
	unlinkedMessage     = "a Started Work Item cannot be linked from its Source Work Item; the coordinator stops trying"
	linkRetryMessage    = "the linking comment of a Started Work Item failed; the effect worker tries again"
	linkingCommentMatch = "Omnigrex started #"
)

// recordedLinks records the Source Work Item of the links it reserves, so
// a test reads a link by its key.
type recordedLinks struct {
	repository.StartedWorkItems
	mutex  sync.Mutex
	source string
}

func (links *recordedLinks) Reserve(ctx context.Context, link repository.StartedWorkItem, limit int) (repository.StartedWorkItem, bool, error) {
	links.mutex.Lock()
	links.source = link.Source
	links.mutex.Unlock()
	return links.StartedWorkItems.Reserve(ctx, link, limit)
}

func (links *recordedLinks) link(t *testing.T, key string) (repository.StartedWorkItem, error) {
	t.Helper()
	links.mutex.Lock()
	source := links.source
	links.mutex.Unlock()
	return links.StartedWorkItems.Get(t.Context(), source, key)
}

// wantClosedStartedWorkItem checks that the link of S1 is settled CLOSED
// with its Issue, which no Turn ever worked on, that it is logged once,
// and that no completion is logged.
func wantClosedStartedWorkItem(t *testing.T, run *scenario.Run, links *recordedLinks, intake *configurabletarget.Intake, source int) {
	t.Helper()
	wantIssueAdmissions(t, run, fmt.Sprintf("dispatch DISPATCHER #%d", source))
	if link, err := links.link(t, "S1"); err != nil || link.Settled != repository.StartClosed || !link.Started() {
		t.Errorf("the link of S1 = (%+v, %v), want it CLOSED with its Issue", link, err)
	}
	if unbound, err := links.Unfinished(t.Context(), run.Now(), 10); err != nil || len(unbound) != 0 {
		t.Errorf("unbound Started Work Items = (%+v, %v), want none: a closed Started Work Item is never bound", unbound, err)
	}
	if records := logged(intake, closedMessage, "S1"); len(records) != 1 || records[0].Level != slog.LevelInfo {
		t.Errorf("coordinator log records %q of S1 = %+v, want one", closedMessage, records)
	}
	if records := logged(intake, completedMessage, "S1"); len(records) != 0 {
		t.Errorf("coordinator log records %q of S1 = %+v, want none", completedMessage, records)
	}
}

// The call is cut off after GitHub created the Issue and before the link
// recorded it, so it never posted the linking comment, and a human closes
// the Issue. Once the call can no longer be live, the effect worker finds
// the Issue, records it, links it from the Source Issue, and finds it
// closed: it records a closed Started Work Item and starts no Turn,
// then and a day later. A human who reopens the Issue and adds its binding
// label again starts it, although the slice Workflow admits no human
// binding, since a Dispatcher started it into that Workflow.
func TestCoordinatorRecordsAStartedWorkItemClosedBeforeItsLinkAsClosed(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	links := &recordedLinks{StartedWorkItems: &cutLinks{StartedWorkItems: repositories.StartedWorkItems}}
	repositories.StartedWorkItems = links
	var intake *configurabletarget.Intake
	run, maintainer, source := m7Run(t, observingMemory(repositories, &intake), m7Files(startedBy(byMilestone), nil))
	run.Script(dispatcher, createSlice(), scriptedagent.Finish("dispatched", dispatchedSum))
	startMilestone(t, run, maintainer, source)
	wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, unresolvedCall)
	if creations := issueCreations(run); len(creations) != 1 {
		t.Fatalf("the Developer App's Issue creations = %+v, want one", creations)
	}
	created := onlyCreatedIssue(t, run)

	run.CloseIssue(maintainer, created.Number)
	run.Step()
	run.AdvanceClock(reservedLookup)
	run.Step()
	settleForADay(run)

	wantClosedStartedWorkItem(t, run, links, intake, source)
	wantOneIssueCreatedAndLinked(t, run)

	run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
	run.ReopenIssue(maintainer, created.Number)
	run.Step()
	run.RemoveLabel(maintainer, created.Number, sliceLabel)
	run.Step()
	run.AddLabel(maintainer, created.Number, sliceLabel)
	run.Step()
	settle(run)
	wantIssueAdmissions(t, run, fmt.Sprintf("dispatch DISPATCHER #%d", source), fmt.Sprintf("implement DEVELOPER #%d", created.Number))
}

// The call is cut off after it recorded the link and before the binding,
// and a human closes the Issue before the Turn ends. The effect worker
// finds the Started Work Item closed: it records a closed Started Work Item
// and starts no Turn.
func TestCoordinatorRecordsAStartedWorkItemClosedBeforeItsBindingAsClosed(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	repositories.WorkItems = &cutWorkItems{WorkItems: repositories.WorkItems}
	links := &recordedLinks{StartedWorkItems: repositories.StartedWorkItems}
	repositories.StartedWorkItems = links
	var intake *configurabletarget.Intake
	run, maintainer, source := m7Run(t, observingMemory(repositories, &intake), m7Files(startedBy(byMilestone), nil))
	run.Script(dispatcher,
		createSlice(),
		scriptedagent.Hook(func(context.Context) error {
			run.CloseIssue(maintainer, source+1)
			return nil
		}),
		scriptedagent.Finish("dispatched", dispatchedSum),
	)
	startMilestone(t, run, maintainer, source)
	settleForADay(run)

	wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, unresolvedCall)
	if created := wantOneIssueCreatedAndLinked(t, run); created.Number != source+1 {
		t.Fatalf("the Started Work Item's Issue = #%d, want #%d", created.Number, source+1)
	}
	wantClosedStartedWorkItem(t, run, links, intake, source)
}

// M7 S1 fix rounds 4 and 5 (N1): the call records the Issue before it
// links it, and GitHub refuses the linking comment for good, as on a
// locked conversation (422) or a Source Issue that was deleted or
// transferred (404). The call still succeeds and binds the Work Item; the
// coordinator logs that it cannot link it, records that it gave up, and
// never tries again.
func TestCreateWorkItemBindsAStartedWorkItemThatCannotBeLinked(t *testing.T) {
	t.Parallel()
	for _, refusal := range []struct {
		name    string
		status  int
		message string
	}{
		{name: "locked", status: http.StatusUnprocessableEntity, message: "Unable to create comment because issue is locked."},
		{name: "gone", status: http.StatusNotFound, message: "Not Found"},
	} {
		t.Run(refusal.name, func(t *testing.T) {
			t.Parallel()
			repositories := repositorymemory.New()
			links := &recordedLinks{StartedWorkItems: repositories.StartedWorkItems}
			repositories.StartedWorkItems = links
			var intake *configurabletarget.Intake
			run, maintainer, source := m7Run(t, observingMemory(repositories, &intake), m7Files(startedBy(byMilestone), nil))
			comments := issuesPath + "/" + strconv.Itoa(source) + "/comments"
			var refused func() int
			run.Script(dispatcher,
				scriptedagent.Hook(func(context.Context) error {
					refused = run.GitHub().InjectFault(fakegithub.Fault{
						Method: http.MethodPost, Path: comments, Body: linkingCommentMatch, Status: refusal.status, Message: refusal.message, Times: -1,
					})
					return nil
				}),
				createSlice(),
				scriptedagent.Finish("dispatched", dispatchedSum),
			)
			run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
			startMilestone(t, run, maintainer, source)
			run.AdvanceClock(reservedLookup)
			run.Step()
			settleForADay(run)

			created := onlyCreatedIssue(t, run)
			calls := wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, nil)
			if !mentionsIssue(created.Number).MatchString(calls[0].Text) {
				t.Errorf("create_work_item for S1 = %q, want the Started Work Item #%d", calls[0].Text, created.Number)
			}
			wantIssueAdmissions(t, run, fmt.Sprintf("dispatch DISPATCHER #%d", source), fmt.Sprintf("implement DEVELOPER #%d", created.Number))
			if backLinks := backLinks(t, run, created.Number); len(backLinks) != 0 {
				t.Errorf("the Source Issue's comments that link to #%d = %q, want none", created.Number, backLinks)
			}
			if hits := refused(); hits != 1 {
				t.Errorf("refused linking comments = %d, want one: the coordinator never tries again", hits)
			}
			if records := logged(intake, unlinkedMessage, "S1"); len(records) != 1 || records[0].Level != slog.LevelWarn {
				t.Errorf("coordinator log records %q of S1 = %+v, want one warning", unlinkedMessage, records)
			}
			if records := logged(intake, linkRetryMessage, "S1"); len(records) != 0 {
				t.Errorf("coordinator log records %q of S1 = %+v, want none", linkRetryMessage, records)
			}
			if link, err := links.link(t, "S1"); err != nil || link.Settled != repository.StartBound || link.Linked != repository.StartUnlinkable {
				t.Errorf("the link of S1 = (%+v, %v), want it BOUND and ABANDONED", link, err)
			}
		})
	}
}

// M7 S1 fix round 4 (N1): the linking comment fails once, transiently. The
// call still succeeds and binds the Work Item, and the effect worker posts
// the comment later.
func TestCoordinatorLinksAStartedWorkItemAfterATransientFailure(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	links := &recordedLinks{StartedWorkItems: repositories.StartedWorkItems}
	repositories.StartedWorkItems = links
	var intake *configurabletarget.Intake
	run, maintainer, source := m7Run(t, observingMemory(repositories, &intake), m7Files(startedBy(byMilestone), nil))
	comments := issuesPath + "/" + strconv.Itoa(source) + "/comments"
	run.Script(dispatcher,
		scriptedagent.Hook(func(context.Context) error {
			run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPost, Path: comments, Body: linkingCommentMatch, Status: http.StatusBadGateway, Times: 1})
			return nil
		}),
		createSlice(),
		scriptedagent.Finish("dispatched", dispatchedSum),
	)
	run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
	startMilestone(t, run, maintainer, source)

	created := wantOneIssueCreatedAndLinked(t, run)
	wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, nil)
	wantIssueAdmissions(t, run, fmt.Sprintf("dispatch DISPATCHER #%d", source), fmt.Sprintf("implement DEVELOPER #%d", created.Number))
	if records := logged(intake, linkRetryMessage, "S1"); len(records) != 1 || records[0].Level != slog.LevelWarn {
		t.Errorf("coordinator log records %q of S1 = %+v, want one warning", linkRetryMessage, records)
	}
	if link, err := links.link(t, "S1"); err != nil || link.Settled != repository.StartBound || link.Linked != repository.StartLinked {
		t.Errorf("the link of S1 = (%+v, %v), want it BOUND and POSTED", link, err)
	}
}

// failedWorkItems fails the creation of the second Work Item, the Started
// Work Item after the Source Work Item, once, with a known outcome: nothing
// is stored, so the call that creates it fails after it recorded the link
// and before the binding, and its Turn ends at once.
type failedWorkItems struct {
	repository.WorkItems
	mutex   sync.Mutex
	creates int
}

func (items *failedWorkItems) Create(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	items.mutex.Lock()
	items.creates++
	fail := items.creates == 2
	items.mutex.Unlock()
	if fail {
		return repository.WorkItem{}, fmt.Errorf("commit Work Item %s: the database refused it", item.ID)
	}
	return items.WorkItems.Create(ctx, item)
}

// The call fails after it recorded the link and before the binding, and
// the Dispatcher never calls again: the effect worker binds the Work Item
// as soon as the Dispatcher's Turn result is consumed, while the
// coordinator's clock stands still, so without waiting for its
// once-a-minute look, which ran before the Turn.
func TestCoordinatorBindsAStartedWorkItemRightAfterTheTurn(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	repositories.WorkItems = &failedWorkItems{WorkItems: repositories.WorkItems}
	var intake *configurabletarget.Intake
	run, maintainer, source := m7Run(t, observingMemory(repositories, &intake), m7Files(startedBy(byMilestone), nil))
	run.Script(dispatcher, createSlice(), scriptedagent.Finish("dispatched", dispatchedSum))
	run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
	started := run.Now()
	run.AddLabel(maintainer, source, milestoneLabel)
	run.Step()

	if now := run.Now(); !now.Equal(started) {
		t.Fatalf("the coordinator's clock moved from %s to %s, want it to stand still", started, now)
	}
	wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, unavailableCall)
	wantIssueAdmissions(t, run, fmt.Sprintf("dispatch DISPATCHER #%d", source), fmt.Sprintf("implement DEVELOPER #%d", source+1))
	wantCompletionLogged(t, intake, "S1")
}
