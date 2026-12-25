package configurabletarget_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// Omnigrex starts while GitHub is down and offers the repositories that it knew
// (UI-Q4). The next list has the others too.
func TestTheKnownRepositoriesStayWhileGitHubIsDown(t *testing.T) {
	t.Parallel()
	startScenario(t, "installed-repository-offered/while GitHub is down", conversationFiles(), "", func(t *testing.T, run *startRun) {
		run.Step()
		run.AddRepository(gadgets, run.files)
		end := run.GitHub().InjectOutage(fakegithub.Fault{Method: http.MethodGet, Path: "/installation/repositories", Status: http.StatusServiceUnavailable})
		run.restarts()
		run.wantOffered("after a start while GitHub is down", widgetsName)
		end()
		run.restarts()
		run.wantOffered("after the next list", gadgetsName, widgetsName)
	})
}

// An empty list says that Omnigrex is installed nowhere only when it was read
// (UI-Q4).
func TestAnEmptyListIsKnownOnceItWasRead(t *testing.T) {
	t.Parallel()
	startScenario(t, "installed-repository-offered/installed nowhere", conversationFiles(), "", func(t *testing.T, run *startRun) {
		run.Step()
		run.GitHub().ChangeInstallation(fakegithub.InstallationDeleted)
		run.Step()
		wantUnknown := func(when string, want bool) {
			t.Helper()
			var list struct {
				Repositories []any `json:"repositories"`
				Unknown      bool  `json:"unknown"`
			}
			if run.read(proxied, repositoriesPath, annSigned, &list) && (len(list.Repositories) != 0 || list.Unknown != want) {
				t.Errorf("%s the repositories are %+v, want none, unknown: %t", when, list, want)
			}
		}
		wantUnknown("after the uninstallation", false)
		end := run.GitHub().InjectOutage(fakegithub.Fault{Method: http.MethodGet, Path: "/installation/repositories", Status: http.StatusServiceUnavailable})
		run.GitHub().ChangeInstallation(fakegithub.InstallationCreated)
		run.GitHub().LoseDeliveries()
		run.restarts()
		wantUnknown("after a start while GitHub is down", true)
		end()
		run.restarts()
		run.wantOffered("after the next list", widgetsName)
	})
}

// A Work Item stays when Omnigrex is uninstalled from its repository, and its page
// says that nothing can be started or linked for that reason (UI-Q4, Q12).
func TestAWorkItemOfAnUninstalledRepositoryTellsSo(t *testing.T) {
	t.Parallel()
	startScenario(t, "installed-repository-offered/uninstalled from a Work Item's", conversationFiles(), "", func(t *testing.T, run *startRun) {
		run.Step()
		second := run.AddRepository(gadgets, run.files)
		run.restarts()
		item := greeting
		item.Repository = gadgetsName
		run.creates(item, "W-1")
		second.SetRepositoryInstalled(false)
		run.Step()

		const reason = "Omnigrex is not installed on " + gadgetsName + "."
		var list struct {
			Workflows  []any  `json:"workflows"`
			Unreadable string `json:"unreadable"`
		}
		if run.read(proxied, workItemsPath+"/W-1/workflows", annSigned, &list); len(list.Workflows) != 0 || list.Unreadable != reason {
			t.Errorf("W-1 offers %+v, want no Workflow because %q", list, reason)
		}
		for path, body := range map[string]any{"/start": map[string]string{"workflow": "x"}, "/mirror/link": map[string]int{"number": 1}} {
			if refused := run.acted("W-1", path, body); refused.Accepted || refused.Reason != reason {
				t.Errorf("%s = %+v, want it refused because %q", path, refused, reason)
			}
		}
	})
}

// Nor can anything else be done there that needs GitHub: the page of a Work Item in
// Human Handoff says why for a new Issue, for the resume, for the actions of its
// Workflow, and for a Review, and tells nobody to try again. What Omnigrex does alone
// works.
func TestWhatNeedsAnUninstalledRepositoryTellsSo(t *testing.T) {
	t.Parallel()
	startScenario(t, "installed-repository-offered/uninstalled during a Human Handoff", movingFiles(actionsWorkflow), "", func(t *testing.T, run *startRun) {
		run.Step()
		second := run.AddRepository(gadgets, run.files)
		run.restarts()
		item := greeting
		item.Repository, item.Workflow = gadgetsName, "delivery"
		run.Script(baseline.Developer, scriptedagent.Finish(baseline.OutcomeBlocked, "The file name needs a decision."))
		run.creates(item, "W-1")
		run.Step()
		moving := &movingRun{run.pageRun}
		moving.inState("human_handoff")
		resume := moving.sees("resume")
		if offer := run.mirrorOffer("W-1"); !resume.Admissible || offer.Key == "" {
			t.Fatalf("before the uninstallation the page offers %+v and the Issue %+v, want both possible", resume, offer)
		}
		second.SetRepositoryInstalled(false)
		run.Step()

		const reason = "Omnigrex is not installed on " + gadgetsName + "."
		if listed := moving.offered(); listed.Unavailable != reason || listed.ReviewUnavailable != reason || moving.sees("resume").Reason != reason {
			t.Errorf("the API lists %+v, want that the resume, the declared actions, and a Review are not possible because %q", listed, reason)
		}
		if offer := run.mirrorOffer("W-1"); offer.Reason != reason || offer.Key != "" {
			t.Errorf("the page offers the Issue %+v, want none because %q", offer, reason)
		}
		moving.wantNothingFrom("what needs the repository", func() {
			for path, body := range map[string]any{
				"/mirror": nil, "/resume": map[string]string{"note": "Call it greeting.md."}, "/actions/revisit": map[string]string{"text": "Again."},
				"/reviews": givenReview{Verdict: "approved"},
			} {
				if refused := run.acted("W-1", path, body); refused.Accepted || refused.Reason != reason {
					t.Errorf("%s = %+v, want it refused because %q", path, refused, reason)
				}
			}
		})
		closing := run.acted("W-1", "/close", nil)
		run.wantAccepted("closing", &closing, byAnn)
	})
}

// An Issue that does not exist is refused in plain words. A missing permission is
// no refusal, and what GitHub said of it is only in the log (decision 0111).
func TestALinkThatFailsForGoodIsNoRefusal(t *testing.T) {
	t.Parallel()
	startScenario(t, "ui-born-work-item-gets-issue/without a permission", conversationFiles(), "", func(t *testing.T, run *startRun) {
		run.creates(greeting, "W-1")
		if missing := run.acted("W-1", "/mirror/link", map[string]int{"number": 99}); missing.Reason != "Issue #99 does not exist in "+widgetsName+"." {
			t.Errorf("linking an Issue that does not exist = %+v, want why in plain words", missing)
		}
		existing := run.OpenIssue(run.bob, "Greeting?", "We never greet anyone.")
		run.GitHub().InjectOutage(fakegithub.Fault{Method: http.MethodGet, Path: issuePathOf(existing), Status: http.StatusForbidden, Message: "Resource not accessible by integration"})
		link := workItemsPath + "/W-1/mirror/link"
		failed := run.post(link, "a", annSigned, map[string]int{"number": existing})
		run.wantStatus("linking without the permission", http.MethodPost, link, failed, http.StatusInternalServerError)
		if said := failed.Body.String(); strings.Contains(said, "integration") || !strings.Contains(said, "Whoever runs Omnigrex has to check") {
			t.Errorf("the failure says %s, want who has to act, and nothing of GitHub's", said)
		}
	})
}
