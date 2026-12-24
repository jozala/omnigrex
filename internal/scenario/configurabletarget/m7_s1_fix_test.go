package configurabletarget_test

// A create_work_item call whose answer the coordinator does not know, and its
// repetition (UI-Q31, M7-Q6): the creation of the Started Work Item is one write,
// so the call again finds it whole or creates it. The PostgreSQL part, which also
// shows mutation reconciliation of the cut call, is in
// m7_s1_fix_integration_test.go.

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// cutCreations reports an unknown commit outcome of the first creation of a Work
// Item from another one, after it was stored when stored, or without storing it.
type cutCreations struct {
	repository.WorkItems
	stored bool
	once   sync.Once
}

func (items *cutCreations) CreateFrom(ctx context.Context, creation repository.Creation) (item repository.WorkItem, created bool, err error) {
	cut := false
	items.once.Do(func() { cut = true })
	if !cut || items.stored {
		item, created, err = items.WorkItems.CreateFrom(ctx, creation)
	}
	if cut && err == nil {
		return repository.WorkItem{}, false, fmt.Errorf("commit Work Item %s: the connection was lost: %w", creation.Item.ID, repository.ErrOutcomeUnknown)
	}
	return item, created, err
}

// unresolvedCall matches the gateway's answer to a mutation whose outcome
// it does not know yet.
var unresolvedCall = regexp.MustCompile(`(?i)unresolved`)

// The call stays unresolved, and the agent's next call with the same key returns
// the one Started Work Item, whether or not the first one stored it.
func TestCreateWorkItemCutDuringItsCreationReturnsItOnRetry(t *testing.T) {
	t.Parallel()
	for name, stored := range map[string]bool{"after it was stored": true, "before it was stored": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repositories := repositorymemory.New()
			repositories.WorkItems = &cutCreations{WorkItems: repositories.WorkItems, stored: stored}
			run, maintainer, source := m7Run(t, observingMemory(repositories, new(*configurabletarget.Intake)), m7Files(startedBy(byMilestone), nil))
			run.Script(dispatcher,
				scriptedagent.Invoke(toolCreateWorkItem, withOperation("dispatch-s1", createArguments("S1", "slice", sliceTitle, sliceBody, sliceWorkLabel))),
				scriptedagent.Retry(),
				createSlice(),
				scriptedagent.Finish("dispatched", dispatchedSum),
			)
			run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented the slice."))
			startMilestone(t, run, maintainer, source)

			created := wantOneIssueCreatedAndLinked(t, run)
			wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, unresolvedCall, unresolvedCall, nil)
			wantSameStartedWorkItem(t, run, created.Number)
			wantIssueAdmissions(t, run, fmt.Sprintf("dispatch DISPATCHER #%d", source), fmt.Sprintf("implement DEVELOPER #%d", created.Number))
		})
	}
}

// unavailableCall matches the answer of a create_work_item call that could
// not finish now and is to be made again with the same key.
var unavailableCall = regexp.MustCompile(`(?i)could not run create_work_item now and created no Work Item.*same key`)

// observingMemory is the memory target over repositories whose Intake
// is recorded in observed.
func observingMemory(repositories repository.Repositories, observed **configurabletarget.Intake) newTarget {
	return func(_ testing.TB, intake *configurabletarget.Intake) scenario.TargetFactory {
		*observed = intake
		return configurabletarget.MemoryObserved(repositories, intake)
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

// M7 S1 fix round 2 (nit 4): a Started Work Item's texts are stored without the
// Turn's secrets, and neither its Issue nor a refusal that names the key's Work
// Item echoes a credential.
func TestChangedContentRefusalNeverEchoesACredential(t *testing.T) {
	t.Parallel()
	composed := &composition{}
	run, maintainer, source := composedRun(t, composed, m7Files(startedBy(byMilestone), nil))
	leaky := "S1: Use the key " + scenario.ProviderAPIKey
	run.Script(dispatcher,
		createWorkItem("S1", "slice", leaky, sliceBody+" The key is "+scenario.ProviderAPIKey+"."),
		createWorkItem("S1", "slice", "S1: Another title", sliceBody),
		scriptedagent.Finish("dispatched", dispatchedSum),
	)
	run.Script(baseline.Developer, scriptedagent.Finish("implemented", "Implemented S1."))
	startMilestone(t, run, maintainer, source)

	calls := wantToolAnswers(t, run, dispatcher, toolCreateWorkItem, nil, regexp.MustCompile("already names"))
	if strings.Contains(calls[1].Text, scenario.ProviderAPIKey) {
		t.Errorf("the refusal of changed content = %q, want it without the provider credential", calls[1].Text)
	}
	created := wantOneIssueCreatedAndLinked(t, run)
	if strings.Contains(created.Title+created.Body, scenario.ProviderAPIKey) {
		t.Errorf("the Started Work Item's Issue = %q with %q, want it without the provider credential", created.Title, created.Body)
	}
	stored, err := composed.items.readIssue(t.Context(), int(created.Number))
	if err != nil {
		t.Fatal(err)
	}
	if text := stored.Texts[0]; strings.Contains(text.Title+text.Description, scenario.ProviderAPIKey) || !strings.HasPrefix(text.Description, sliceBody+" The key is ") {
		t.Errorf("the Started Work Item = %q with %q, want what the agent wrote without the provider credential", text.Title, text.Description)
	}
}
