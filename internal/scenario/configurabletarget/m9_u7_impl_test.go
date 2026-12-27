package configurabletarget_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// The usage of a Work Item stays when it is closed and reopened, grows with the
// next Attempt, and sums a Stage by its name over the Workflows. A Work Item that
// nobody started has none, and is not on the usage page. The inbox tells no usage.
func TestUsageGoesOnWithItsWorkItem(t *testing.T) {
	t.Parallel()
	files := audits()
	files[".omnigrex/workflows/recheck.yaml"] = files[".omnigrex/workflows/audit.yaml"]
	pageScenario(t, "usage-goes-on-with-its-work-item", files, func(t *testing.T, run *pageRun) {
		run.create()
		idle := run.creates(ann, "Look at the docs")
		start := func(workflow, cost string) {
			run.Script(baseline.Developer, finished("call-1", solModel, cost, tokens{Input: 100, Output: 10}), scriptedagent.Finish("noted", "Looked at it."))
			run.acts(configurabletarget.ActionStart, workflow, "")
		}
		wantLook := func(state, cost string, used tokens) {
			t.Helper()
			want := ofOneModel(solModel, cost, used)
			run.wantItemUsage("W-1", state, want, map[string]shownUsage{"look": want})
		}

		start("audit", "0.1")
		wantLook("idle", "0.1", tokens{Input: 100, Output: 10})
		run.must(run.core.Close(t.Context(), ann, "W-1"))
		run.Step()
		wantLook("closed", "0.1", tokens{Input: 100, Output: 10})
		run.must(run.core.Reopen(t.Context(), ann, "W-1"))
		run.Step()
		wantLook("dormant", "0.1", tokens{Input: 100, Output: 10})
		start("audit", "0.2")
		wantLook("idle", "0.3", tokens{Input: 200, Output: 20})
		run.must(run.core.Close(t.Context(), ann, "W-1"))
		run.must(run.core.Reopen(t.Context(), ann, "W-1"))
		start("recheck", "0.4")
		run.attemptsIn(repository.AttemptCancelled, repository.AttemptCancelled, repository.AttemptActive)
		wantLook("idle", "0.7", tokens{Input: 300, Output: 30})

		if used, stages, served := run.usageOf(idle, "not_started"); served && (used != nil || len(stages) != 0) {
			t.Errorf("%s, which nobody started, has the usage %+v and that of the Stages %+v, want none", idle, used, stages)
		}
		var listed struct {
			Repositories []struct {
				WorkItems []struct {
					Reference string `json:"reference"`
				} `json:"work_items"`
			} `json:"repositories"`
		}
		if run.read(proxied, usagePath, annSigned, &listed) && (len(listed.Repositories) != 1 || len(listed.Repositories[0].WorkItems) != 1 || listed.Repositories[0].WorkItems[0].Reference != "W-1") {
			t.Errorf("the usage lists %+v, want W-1 alone", listed.Repositories)
		}
		var inbox struct {
			Entries []struct {
				WorkItem struct {
					Reference string      `json:"reference"`
					Usage     *shownUsage `json:"usage"`
				} `json:"work_item"`
			} `json:"entries"`
		}
		if run.read(proxied, inboxPath, annSigned, &inbox) && (len(inbox.Entries) != 1 || inbox.Entries[0].WorkItem.Reference != "W-1" || inbox.Entries[0].WorkItem.Usage != nil) {
			t.Errorf("the inbox lists %+v, want W-1 without its usage, as the contract says", inbox.Entries)
		}
	})
}

// The single-user mode serves the usage at Omnigrex's own hosts alone, as
// everything else, and refuses it as the contract says.
func TestTheUsageIsServedAtOwnHostsAlone(t *testing.T) {
	t.Parallel()
	single := proxied
	single.SingleUser = "sam"
	uiScenario(t, "the-usage-is-served-at-own-hosts-alone", audits(), func(t *testing.T, run *uiRun) {
		for host, status := range map[string]int{"evil.example": http.StatusForbidden, "localhost:8082": http.StatusOK} {
			response := httptest.NewRecorder()
			run.core.UI(single, nil).ServeHTTP(response, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+host+usagePath, nil))
			if response.Code != status {
				t.Errorf("GET %s at the host %s = %d, want %d", usagePath, host, response.Code, status)
				continue
			}
			run.wantContract(usagePath, response)
		}
	})
}
