package configurabletarget_test

import "testing"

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
