package configurabletarget_test

import (
	"net/http"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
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
