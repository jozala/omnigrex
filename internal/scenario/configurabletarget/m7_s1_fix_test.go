package configurabletarget_test

// M7 S1 fix round 1 (I1, N2, N3): a create_work_item call cut off after it
// recorded the Started Work Item's link and before it bound the Work Item
// is not reported as a success. The call stays unresolved, and the agent's
// next call with the same key binds the Work Item the link records,
// without creating a second Issue. The PostgreSQL part, which also shows
// mutation reconciliation of the cut call, is in
// m7_s1_fix_integration_test.go. A call that loses its key's reservation,
// and a call of a reserved key that cannot go on, never claim that nothing
// was created.

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// cutWorkItems cuts off the creation of the second Work Item, the Started
// Work Item after the Source Work Item, once: the creation reports an
// unknown commit outcome without storing it, so the call that creates it
// stops after it recorded the link and before the binding.
type cutWorkItems struct {
	repository.WorkItems
	mutex   sync.Mutex
	creates int
}

func (items *cutWorkItems) Create(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	items.mutex.Lock()
	items.creates++
	cut := items.creates == 2
	items.mutex.Unlock()
	if cut {
		return repository.WorkItem{}, fmt.Errorf("commit Work Item %s: the connection was lost: %w", item.ID, repository.ErrOutcomeUnknown)
	}
	return items.WorkItems.Create(ctx, item)
}

func (items *cutWorkItems) createCount() int {
	items.mutex.Lock()
	defer items.mutex.Unlock()
	return items.creates
}

// unresolvedCall matches the gateway's answer to a mutation whose outcome
// it does not know yet.
var unresolvedCall = regexp.MustCompile(`(?i)unresolved`)

func TestCreateWorkItemCutBeforeBindingBindsOnRetry(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	cut := &cutWorkItems{WorkItems: repositories.WorkItems}
	repositories.WorkItems = cut
	target := func(_ testing.TB, observed *configurabletarget.Intake) scenario.TargetFactory {
		return configurabletarget.MemoryObserved(repositories, observed)
	}
	run, maintainer, source := m7Run(t, target, m7Files(startedBy(byMilestone), nil))
	run.Script(dispatcher,
		scriptedagent.Invoke(toolCreateWorkItem, withOperation("dispatch-s1", createArguments("S1", "slice", sliceTitle, sliceBody, sliceWorkLabel))),
		scriptedagent.Retry(),
		createSlice(),
		scriptedagent.Finish("dispatched", dispatchedSum),
	)
	run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
	startMilestone(t, run, maintainer, source)

	if creates := cut.createCount(); creates < 2 {
		t.Fatalf("Work Item creations = %d, want the Started Work Item's creation cut off", creates)
	}
	created := wantOneIssueCreatedAndLinked(t, run)
	calls := wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, unresolvedCall, unresolvedCall, nil)
	if !mentionsIssue(created.Number).MatchString(calls[2].Text) {
		t.Errorf("create_work_item for S1 again = %q, want the Started Work Item #%d", calls[2].Text, created.Number)
	}
	wantSameStartedWorkItem(t, run, created.Number)
	wantIssueAdmissions(t, run, fmt.Sprintf("dispatch DISPATCHER #%d", source), fmt.Sprintf("implement DEVELOPER #%d", created.Number))
}

// racedStartedWorkItems lets a concurrent call win the reservation of the
// first key reserved: it reserves the same link first, so the call's own
// reservation finds it reserved.
type racedStartedWorkItems struct {
	repository.StartedWorkItems
	mutex sync.Mutex
	raced bool
}

func (links *racedStartedWorkItems) Reserve(ctx context.Context, link repository.StartedWorkItem, limit int) (repository.StartedWorkItem, bool, error) {
	links.mutex.Lock()
	race := !links.raced
	links.raced = true
	links.mutex.Unlock()
	if race {
		if _, _, err := links.StartedWorkItems.Reserve(ctx, link, limit); err != nil {
			return repository.StartedWorkItem{}, false, err
		}
	}
	return links.StartedWorkItems.Reserve(ctx, link, limit)
}

// unavailableCall matches the answer of a create_work_item call that could
// not finish now and is to be made again with the same key.
var unavailableCall = regexp.MustCompile(`(?i)could not finish create_work_item now.*same key`)

// M7 S1 fix round 1 (N2): a call that loses the reservation of its key to
// a concurrent call creates no Issue, since the winner may be creating it,
// and is unavailable. The call again with the same key creates the one
// Issue and binds it.
func TestCreateWorkItemLosingTheReservationCreatesNothing(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	repositories.StartedWorkItems = &racedStartedWorkItems{StartedWorkItems: repositories.StartedWorkItems}
	target := func(_ testing.TB, observed *configurabletarget.Intake) scenario.TargetFactory {
		return configurabletarget.MemoryObserved(repositories, observed)
	}
	run, maintainer, source := m7Run(t, target, m7Files(startedBy(byMilestone), nil))
	var creationsAfterLoss int
	run.Script(dispatcher,
		createSlice(),
		scriptedagent.Hook(func(context.Context) error {
			creationsAfterLoss = len(issueCreations(run))
			return nil
		}),
		createSlice(),
		scriptedagent.Finish("dispatched", dispatchedSum),
	)
	run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
	startMilestone(t, run, maintainer, source)

	if creationsAfterLoss != 0 {
		t.Errorf("Issue creations after the lost reservation = %d, want none", creationsAfterLoss)
	}
	created := wantOneIssueCreatedAndLinked(t, run)
	wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, unavailableCall, nil)
	wantSameStartedWorkItem(t, run, created.Number)
	wantIssueAdmissions(t, run, fmt.Sprintf("dispatch DISPATCHER #%d", source), fmt.Sprintf("implement DEVELOPER #%d", created.Number))
}

// pendingCall matches the answer of a call of a reserved key that cannot
// go on now: it never says that nothing was created and tells the agent to
// call again with the same key.
var pendingCall = regexp.MustCompile(`(?is)did not finish the Work Item.*may already exist.*defines no Workflow ` + "`slice`" + `.*same key`)

// M7 S1 fix round 1 (N3): an earlier call reserved S1 and failed before
// GitHub created its Issue, and the default branch then lost the slice
// Workflow. A call again with the same key is refused as pending, never
// with "created no Work Item", since an earlier call of a reserved key may
// already have created its Issue. Once the Workflow is back, the call
// again creates the one Issue and binds it.
func TestCreateWorkItemOfAReservedKeyIsRefusedAsPending(t *testing.T) {
	t.Parallel()
	run, maintainer, source := m7Run(t, targets["memory"], m7Files(startedBy(byMilestone), nil))
	slicePath := ".omnigrex/workflows/slice.yaml"
	run.Script(dispatcher,
		scriptedagent.Hook(func(context.Context) error {
			run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPost, Path: issuesPath, Status: http.StatusBadGateway, Times: 1})
			return nil
		}),
		createSlice(),
		scriptedagent.Hook(func(context.Context) error {
			run.RemoveDefaultBranchFiles(maintainer, slicePath)
			return nil
		}),
		createSlice(),
		scriptedagent.Hook(func(context.Context) error {
			run.CommitDefaultBranch(maintainer, map[string]string{slicePath: sliceDefinition(startedBy(byMilestone))})
			return nil
		}),
		createSlice(),
		scriptedagent.Finish("dispatched", dispatchedSum),
	)
	run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
	startMilestone(t, run, maintainer, source)

	calls := wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, unavailableCall, pendingCall, nil)
	if strings.Contains(calls[1].Text, "created no Work Item") {
		t.Errorf("the pending refusal = %q, want no claim that nothing was created", calls[1].Text)
	}
	created := wantOneIssueCreatedAndLinked(t, run)
	wantSameStartedWorkItem(t, run, created.Number)
	wantIssueAdmissions(t, run, fmt.Sprintf("dispatch DISPATCHER #%d", source), fmt.Sprintf("implement DEVELOPER #%d", created.Number))
}

// M7 S1 fix round 2: the effect worker completes the Started Work Items
// that their create_work_item call left unbound, without any further call
// (M7-Q6, Q13). It looks for them after every consumed Turn result and
// once a minute, and for the subject of a reserved key only once the key's
// call can no longer be live: after the gateway's mutation operation
// timeout, two hours by default, and a margin.
const (
	completionLook = time.Minute
	reservedLookup = 3 * time.Hour
)

// observingMemory is the memory target over repositories whose Intake
// is recorded in observed.
func observingMemory(repositories repository.Repositories, observed **configurabletarget.Intake) newTarget {
	return func(_ testing.TB, intake *configurabletarget.Intake) scenario.TargetFactory {
		*observed = intake
		return configurabletarget.MemoryObserved(repositories, intake)
	}
}

// logged returns the coordinator's log records with message whose key
// attribute is key.
func logged(intake *configurabletarget.Intake, message, key string) []configurabletarget.LogRecord {
	var found []configurabletarget.LogRecord
	for _, record := range intake.CoordinatorLogs() {
		if record.Message == message && record.Attrs["key"] == key {
			found = append(found, record)
		}
	}
	return found
}

const (
	completedMessage  = "the coordinator completed a Started Work Item that its create_work_item call left unbound"
	retiredMessage    = "a reserved Started Work Item has no subject; the coordinator stops looking, and a create_work_item call again with the same key still starts it"
	completionWarning = "a Started Work Item that its create_work_item call left unbound cannot be bound now; the coordinator tries again"
)

func wantCompletionLogged(t *testing.T, intake *configurabletarget.Intake, key string) {
	t.Helper()
	if records := logged(intake, completedMessage, key); len(records) != 1 {
		t.Errorf("coordinator log records %q of %s = %+v, want one", completedMessage, key, records)
	}
}

// cutLinks cuts off, once, the first record of a Started Work Item on its
// link: the provider created and linked the Issue, and the call stops
// before the link records it.
type cutLinks struct {
	repository.StartedWorkItems
	mutex sync.Mutex
	cut   bool
}

func (links *cutLinks) Start(ctx context.Context, source, key, workItem string, subject json.RawMessage) (repository.StartedWorkItem, error) {
	links.mutex.Lock()
	cut := !links.cut
	links.cut = true
	links.mutex.Unlock()
	if cut {
		return repository.StartedWorkItem{}, fmt.Errorf("the coordinator stopped: %w", context.Canceled)
	}
	return links.StartedWorkItems.Start(ctx, source, key, workItem, subject)
}

// The call is cut off after it recorded the link and before the binding,
// and the Dispatcher never calls again: the effect worker binds the Work
// Item that the link records and starts its first Stage.
func TestCoordinatorBindsAStartedWorkItemCutBeforeItsBinding(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	repositories.WorkItems = &cutWorkItems{WorkItems: repositories.WorkItems}
	var intake *configurabletarget.Intake
	run, maintainer, source := m7Run(t, observingMemory(repositories, &intake), m7Files(startedBy(byMilestone), nil))
	run.Script(dispatcher, createSlice(), scriptedagent.Finish("dispatched", dispatchedSum))
	run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
	startMilestone(t, run, maintainer, source)
	wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, unresolvedCall)

	created := wantOneIssueCreatedAndLinked(t, run)
	wantIssueAdmissions(t, run, fmt.Sprintf("dispatch DISPATCHER #%d", source), fmt.Sprintf("implement DEVELOPER #%d", created.Number))
	wantCompletionLogged(t, intake, "S1")
}

// The call is cut off after GitHub created and linked the Issue and before
// the link recorded it, and the Dispatcher never calls again: once the
// call can no longer be live, the effect worker finds the Issue by its
// marker, never creating one, records it on the link, binds it, and starts
// its first Stage.
func TestCoordinatorFindsAndBindsAStartedWorkItemCutBeforeItsLink(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	repositories.StartedWorkItems = &cutLinks{StartedWorkItems: repositories.StartedWorkItems}
	var intake *configurabletarget.Intake
	run, maintainer, source := m7Run(t, observingMemory(repositories, &intake), m7Files(startedBy(byMilestone), nil))
	run.Script(dispatcher, createSlice(), scriptedagent.Finish("dispatched", dispatchedSum))
	run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
	startMilestone(t, run, maintainer, source)
	wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, unresolvedCall)

	// A look before the call can have ended leaves the reserved key alone.
	run.AdvanceClock(completionLook)
	run.Step()
	settle(run)
	wantIssueAdmissions(t, run, fmt.Sprintf("dispatch DISPATCHER #%d", source))

	run.AdvanceClock(reservedLookup)
	run.Step()
	settle(run)

	created := wantOneIssueCreatedAndLinked(t, run)
	wantIssueAdmissions(t, run, fmt.Sprintf("dispatch DISPATCHER #%d", source), fmt.Sprintf("implement DEVELOPER #%d", created.Number))
	if unbound, err := repositories.StartedWorkItems.Unfinished(t.Context(), run.Now(), 10); err != nil || len(unbound) != 0 {
		t.Errorf("unbound Started Work Items = (%+v, %v), want none: the link of S1 records its bound Work Item", unbound, err)
	}
	wantCompletionLogged(t, intake, "S1")
}

// M7 S1 fix round 3 (item 2): the call failed before GitHub created the
// Issue. Once the call can no longer be live, the effect worker looks for
// the Issue, creates none, and after a second lookup also finds none, the
// second allowing for a lagging list, it retires the key durably and logs
// it once: it looks no more. The Dispatcher's call again with the same key
// later still creates the one Issue and binds it.
func TestCoordinatorRetiresAReservedKeyWithoutAnIssue(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	links := &recordedLinks{StartedWorkItems: repositories.StartedWorkItems}
	repositories.StartedWorkItems = links
	var intake *configurabletarget.Intake
	run, maintainer, source := m7Run(t, observingMemory(repositories, &intake), m7Files(startedBy(byMilestone), nil))
	run.Script(dispatcher,
		scriptedagent.Hook(func(context.Context) error {
			run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPost, Path: issuesPath, Status: http.StatusBadGateway, Times: 1})
			return nil
		}),
		createSlice(),
		scriptedagent.Finish("dispatched", dispatchedSum),
	)
	startMilestone(t, run, maintainer, source)
	wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, unavailableCall)

	// The first lookup finds no Issue and retires nothing.
	run.AdvanceClock(reservedLookup)
	run.Step()
	if link, err := links.link(t, "S1"); err != nil || link.Settled != "" {
		t.Fatalf("the link of S1 after one lookup = (%+v, %v), want it reserved", link, err)
	}
	settleForADay(run)

	if creations := issueCreations(run); len(creations) != 0 {
		t.Errorf("the Developer App's Issue creations = %+v, want none: the coordinator never creates an Issue", creations)
	}
	if link, err := links.link(t, "S1"); err != nil || link.Settled != repository.StartRetired || link.Started() {
		t.Errorf("the link of S1 = (%+v, %v), want it RETIRED", link, err)
	}
	if unbound, err := repositories.StartedWorkItems.Unfinished(t.Context(), run.Now(), 10); err != nil || len(unbound) != 0 {
		t.Errorf("unbound Started Work Items = (%+v, %v), want none: a retired key is looked up no more", unbound, err)
	}
	if records := logged(intake, retiredMessage, "S1"); len(records) != 1 || records[0].Level != slog.LevelWarn {
		t.Errorf("coordinator log records %q of S1 = %+v, want one warning", retiredMessage, records)
	}
	if records := logged(intake, completedMessage, "S1"); len(records) != 0 {
		t.Errorf("coordinator log records %q of S1 = %+v, want none", completedMessage, records)
	}
	wantIssueAdmissions(t, run, fmt.Sprintf("dispatch DISPATCHER #%d", source))

	run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
	redispatch(run, maintainer, source)

	created := wantOneIssueCreatedAndLinked(t, run)
	calls := wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, unavailableCall, nil)
	if !mentionsIssue(created.Number).MatchString(calls[1].Text) {
		t.Errorf("create_work_item for S1 again = %q, want the Started Work Item #%d", calls[1].Text, created.Number)
	}
	wantIssueAdmissions(t, run,
		fmt.Sprintf("dispatch DISPATCHER #%d", source), fmt.Sprintf("dispatch DISPATCHER #%d", source),
		fmt.Sprintf("implement DEVELOPER #%d", created.Number))
	if link, err := links.link(t, "S1"); err != nil || link.Settled != repository.StartBound {
		t.Errorf("the link of S1 after the call again = (%+v, %v), want it BOUND", link, err)
	}
}

// M7 S1 fix round 2 (nit 2, M7-Q49): an earlier call reserved S1 and failed
// before GitHub created its Issue, and the slice Workflow's started_by then
// stopped admitting milestone. A call again with the same key is checked
// against started_by again and refused as pending, since its Issue may
// exist, which Omnigrex would bind by itself (round 3), and creates
// nothing.
func TestCreateWorkItemOfAReservedKeyRechecksStartedBy(t *testing.T) {
	t.Parallel()
	run, maintainer, source := m7Run(t, targets["memory"], m7Files(startedBy(byMilestone), nil))
	run.Script(dispatcher,
		scriptedagent.Hook(func(context.Context) error {
			run.GitHub().InjectFault(fakegithub.Fault{Method: http.MethodPost, Path: issuesPath, Status: http.StatusBadGateway, Times: 1})
			return nil
		}),
		createSlice(),
		scriptedagent.Hook(func(context.Context) error {
			run.CommitDefaultBranch(maintainer, map[string]string{".omnigrex/workflows/slice.yaml": sliceDefinition(startedBy("github_label"))})
			return nil
		}),
		createSlice(),
		scriptedagent.Finish("dispatched", dispatchedSum),
	)
	startMilestone(t, run, maintainer, source)

	revoked := regexp.MustCompile(`(?is)did not finish the Work Item.*may already exist.*started_by of the Workflow ` + "`slice`" + ` does not admit.*` +
		`if the earlier call already created the Issue, Omnigrex binds it by itself.*same key`)
	wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, unavailableCall, revoked)
	if creations := issueCreations(run); len(creations) != 0 {
		t.Errorf("the Developer App's Issue creations = %+v, want none", creations)
	}
}

// M7 S1 fix round 2 (nit 3) and round 3: the content of a key compares
// labels in any case, as one label however often a call repeats it in
// another case, and omitted labels the same as an empty list, so each of
// these calls again returns its key's Started Work Item.
func TestCreateWorkItemComparesLabelsWithoutCase(t *testing.T) {
	t.Parallel()
	run, maintainer, source := m7Run(t, targets["memory"], m7Files(startedBy(byMilestone), nil))
	withLabels := func(key, title, body string, labels []any) scriptedagent.Intent {
		arguments := createArguments(key, "slice", title, body)
		arguments["labels"] = labels
		return scriptedagent.Invoke(toolCreateWorkItem, arguments)
	}
	run.Script(dispatcher,
		createSlice(),
		withLabels("S1", sliceTitle, sliceBody, []any{"Slice-Work"}),
		withLabels("S1", sliceTitle, sliceBody, []any{"slice-work", "SLICE-WORK"}),
		createWorkItem("S2", "slice", "S2: Link the greeting", "Link the greeting from the README."),
		withLabels("S2", "S2: Link the greeting", "Link the greeting from the README.", []any{}),
		scriptedagent.Finish("dispatched", dispatchedSum),
	)
	run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented S1."))
	run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented S2."))
	startMilestone(t, run, maintainer, source)

	calls := wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, nil, nil, nil, nil, nil)
	if calls[0].Text != calls[1].Text || calls[0].Text != calls[2].Text || calls[3].Text != calls[4].Text || calls[0].Text == calls[3].Text {
		t.Errorf("create_work_item answers = %q, want each call again to return its first call's Started Work Item",
			[]string{calls[0].Text, calls[1].Text, calls[2].Text, calls[3].Text, calls[4].Text})
	}
	if creations := issueCreations(run); len(creations) != 2 {
		t.Errorf("the Developer App's Issue creations = %+v, want S1 and S2 only", creations)
	}
}

// M7 S1 fix round 2 (nit 4): the link of a Started Work Item records its
// title without the Turn's secrets, as its Issue publishes it, so a
// refusal that names the key's Work Item never echoes a credential.
func TestChangedContentRefusalNeverEchoesACredential(t *testing.T) {
	t.Parallel()
	run, maintainer, source := m7Run(t, targets["memory"], m7Files(startedBy(byMilestone), nil))
	leaky := "S1: Use the key " + scenario.ProviderAPIKey
	run.Script(dispatcher,
		createWorkItem("S1", "slice", leaky, sliceBody),
		createWorkItem("S1", "slice", "S1: Another title", sliceBody),
		scriptedagent.Finish("dispatched", dispatchedSum),
	)
	run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented S1."))
	startMilestone(t, run, maintainer, source)

	calls := wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, nil, regexp.MustCompile("already names"))
	if strings.Contains(calls[1].Text, scenario.ProviderAPIKey) {
		t.Errorf("the refusal of changed content = %q, want it without the provider credential", calls[1].Text)
	}
	if created := wantOneIssueCreatedAndLinked(t, run); strings.Contains(created.Title, scenario.ProviderAPIKey) {
		t.Errorf("the Started Work Item's title = %q, want it without the provider credential", created.Title)
	}
}
