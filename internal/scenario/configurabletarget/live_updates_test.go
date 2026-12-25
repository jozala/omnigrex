package configurabletarget_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// An Issue that a person asked for appears on the open page once it was created
// (UI-Q23, Q36).
func TestANewIssueAppearsOnTheOpenPage(t *testing.T) {
	t.Parallel()
	startScenario(t, "state-change-updates-open-page/a new Issue", conversationFiles(), "", func(t *testing.T, run *startRun) {
		run.creates(greeting, "W-1")
		open := run.opens()
		created := run.acted("W-1", "/mirror", nil)
		run.wantAccepted("asking for an Issue", &created, byAnn)
		open.wantCurrent("asking for an Issue")
		if mirror := run.shows("W-1").Mirror; mirror == nil || !mirror.Pending {
			t.Fatalf("the page has the mirror %s, want one that is being created", asJSON(mirror))
		}
		run.Step()
		open.wantCurrent("the new Issue")
		if mirror := run.shows("W-1").Mirror; mirror == nil || mirror.Name == "" || mirror.Pending {
			t.Errorf("the page has the mirror %s, want the new Issue", asJSON(mirror))
		}
	})
}

// The stored list lacks a repository that Omnigrex is installed on, since a webhook was
// lost. The open page stops saying that it is not installed as soon as the actions of
// that page, which it reads by itself, found the repository (UI-Q4, Q36).
func TestTheOpenPageCorrectsAWrongListOfRepositories(t *testing.T) {
	t.Parallel()
	startScenario(t, "installed-repository-offered/found while the page is open", conversationFiles(), "", func(t *testing.T, run *startRun) {
		run.Step()
		second := run.AddRepository(gadgets, run.files)
		run.restarts()
		inGadgets := greeting
		inGadgets.Repository = gadgetsName
		run.creates(inGadgets, "W-1")
		second.SetRepositoryInstalled(false)
		run.Step()
		second.SetRepositoryInstalled(true)
		run.GitHub().LoseDeliveries()
		if offer := run.mirrorOffer("W-1"); offer.Reason != "Omnigrex is not installed on "+gadgetsName+"." {
			t.Fatalf("the page offers the Issue %+v, want what the last list says", offer)
		}
		open := run.opens()
		var list any
		run.read(proxied, workItemsPath+"/W-1/actions", annSigned, &list)
		open.wantCurrent("finding the repository")
		if offer := run.mirrorOffer("W-1"); offer.Reason != "" || offer.Key == "" {
			t.Errorf("the page offers the Issue %+v, want it possible", offer)
		}
	})
}

// Omnigrex is removed from the repository of a Work Item, added again, and the repository
// gets another name. The open page follows each, and is left alone by a list that is the
// same as before, which is read every hour, as are the pages of other repositories (UI-Q4,
// Q36).
func TestTheOpenPageFollowsTheInstalledRepositories(t *testing.T) {
	t.Parallel()
	startScenario(t, "installed-repository-offered/changed while the page is open", conversationFiles(), "", func(t *testing.T, run *startRun) {
		run.Step()
		second := run.AddRepository(gadgets, run.files)
		run.restarts()
		inGadgets := greeting
		inGadgets.Repository = gadgetsName
		run.creates(inGadgets, "W-1")
		run.creates(greeting, "W-2")
		open := run.opens()
		wantOffer := func(what, reason string) {
			t.Helper()
			open.wantCurrent(what)
			if offer := run.mirrorOffer("W-1"); offer.Reason != reason || (offer.Key == "") != (reason != "") {
				t.Errorf("after %s the page offers the Issue %+v, want the reason %q", what, offer, reason)
			}
		}
		second.SetRepositoryInstalled(false)
		run.Step()
		wantOffer("the removal", "Omnigrex is not installed on "+gadgetsName+".")
		second.SetRepositoryInstalled(true)
		run.Step()
		wantOffer("the addition", "")
		second.RenameRepository("gizmos")
		// Any change of the installations has the whole list read again.
		run.GitHub().ChangeInstallation(fakegithub.InstallationUnsuspended)
		run.Step()
		wantOffer("the new name", "")
		run.wantOffered("after the new name", "acme/gizmos", widgetsName)

		told := func(reference string) int {
			open.mutex.Lock()
			defer open.mutex.Unlock()
			return open.changes[reference]
		}
		before := told("W-1")
		if others := told("W-2"); others != 0 {
			t.Errorf("the stream told %d changes of W-2, whose repository stayed as it was", others)
		}
		run.GitHub().ChangeInstallation(fakegithub.InstallationUnsuspended)
		run.Step()
		closed := run.acted("W-2", "/close", nil)
		run.wantAccepted("closing W-2", &closed, byAnn)
		if !eventually(func() bool { return told("W-2") > 0 }) {
			t.Fatal("the stream tells nothing of W-2, which was closed")
		}
		if after := told("W-1"); after != before {
			t.Errorf("the stream told %d changes of W-1 for a list that is the same as before", after-before)
		}
	})
}

// The open page and the overview show what the agent used while its Turn runs, also when
// nothing else of the Work Item changes, and many calls are told together (UI-Q34, Q36).
func TestTheUsageGrowsOnTheOpenPage(t *testing.T) {
	t.Parallel()
	const calls = 200
	pageScenario(t, "state-change-updates-open-page/usage of the running Turn", audits(), func(t *testing.T, run *pageRun) {
		run.create()
		var open *openApplication
		script := []scriptedagent.Intent{
			whileLive(func() { open = run.opens() }),
			finished("first", solModel, "0.1", tokens{Input: 100}),
			whileLive(func() {
				// It is stored beside the Turn.
				if !eventually(func() bool { return strings.Contains(open.answers(workItemsPath)[workItemsPath], `"usage"`) }) {
					t.Fatal("the overview tells no usage of the running Turn")
				}
				open.wantCurrent("the first call")
			}),
		}
		for call := range calls {
			script = append(script, finished(fmt.Sprint(call), solModel, "0.1", tokens{Input: 1}))
		}
		run.Script(baseline.Developer, append(script, scriptedagent.Finish("noted", "Looked at it."))...)
		run.acts(configurabletarget.ActionStart, "audit", "")
		open.wantCurrent("the end of the Turn")
		want := ofOneModel(solModel, "20.1", tokens{Input: 100 + calls})
		run.wantItemUsage("W-1", "idle", want, map[string]shownUsage{"look": want})
		open.mutex.Lock()
		defer open.mutex.Unlock()
		if told := open.changes["W-1"]; told > calls/2 {
			t.Errorf("the stream told %d changes of W-1 for %d calls, want many calls in one", told, calls)
		}
	})
}

// hookedModelCalls runs before and after around each call that it stores.
type hookedModelCalls struct {
	repository.ModelCalls
	before, after func()
}

func (calls hookedModelCalls) Record(ctx context.Context, call repository.ModelCall) error {
	calls.before()
	defer calls.after()
	return calls.ModelCalls.Record(ctx, call)
}

// The last calls of a Turn can be stored after its end, when nothing of the Turn is
// shown any more. They are told all the same.
func TestCallsThatAreStoredAfterTheTurnAreTold(t *testing.T) {
	t.Parallel()
	composed := &composition{}
	var listener *coordinator.Listener
	take := func() (changed []string, running []coordinator.RunningTurn) {
		changed, running, err := listener.Take(t.Context())
		if err != nil {
			t.Error(err)
		}
		return changed, running
	}
	ended, told := false, false
	composed.configure = func(config *configurabletarget.Composition) {
		config.Core.Repositories.ModelCalls = hookedModelCalls{config.Core.Repositories.ModelCalls, func() {
			// The worker waits for five seconds at most.
			for end := time.Now().Add(4 * time.Second); !ended && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
				_, running := take()
				ended = len(running) == 0
			}
		}, func() {
			changed, _ := take()
			told = slices.Contains(changed, "W-1")
		}}
	}
	run, maintainer, issue := composedRun(t, composed, actionFiles())
	listener = composed.coordinator().Listen()
	defer listener.Leave()
	run.Script(baseline.Developer, finished("last", solModel, "0.1", tokens{Input: 1}), scriptedagent.Finish("looked", "Looked at the greeting."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	if !ended || !told {
		t.Errorf("the Turn ended before its call was stored: %t, and the call was told: %t, want both", ended, told)
	}
	sums, err := composed.repositories.ModelCalls.Sum(t.Context(), []int64{1})
	if err != nil || len(sums) != 1 {
		t.Errorf("Sum() = %+v, %v, want the last call", sums, err)
	}
}
