//go:build browser

package configurabletarget_test

import (
	"net"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/ui"
)

// TestServesTheUIToABrowser serves the built application over Omnigrex itself, with
// scripted agents, at the address that ui/playwright.program.config.ts waits for. It is
// no test of its own: ui/program/delivery.spec.ts starts it, uses the UI as Ann, and
// ends it.
//
// The Developer asks a round, is blocked, and publishes. As soon as there is a Change
// Proposal its CI passes, and the Reviewer approves it. As soon as Ann gave a Review,
// bob merges.
func TestServesTheUIToABrowser(t *testing.T) {
	t.Parallel()
	startScenario(t, "browser", shippedFiles(t), "http://127.0.0.1:4197", func(t *testing.T, run *startRun) {
		run.must(run.observed.Restart(func(deployment *scenario.Deployment) { deployment.GitHubCollaborationOff = true }))
		run.Step()
		run.Script(baseline.Developer, askRound(t, greetingRound), scriptedagent.Finish("needs_input", "Asked about the greeting."))
		run.Script(baseline.Developer, scriptedagent.AssessInputUnresolved("Read the answer."), scriptedagent.Finish("blocked", "The licence needs a decision."))
		run.Script(baseline.Developer, scriptedagent.OpenChangeProposal("Add the greeting", "Adds what was asked."), scriptedagent.Finish("published", "Added the greeting."))
		run.Script(baseline.Reviewer, scriptedagent.Finish("approved", "The greeting is right."))

		listener, err := net.Listen("tcp", "127.0.0.1:4197")
		run.must(err)
		server := &http.Server{Handler: run.core.UI(ui.Identity{SingleUser: ann.Name}, ui.EmbeddedApplication()), ReadHeaderTimeout: time.Second}
		served := make(chan error, 1)
		go func() { served <- server.Serve(listener) }()

		checked, merged := false, false
		for {
			// Time goes by, so that the timeline has an order.
			run.AdvanceClock(time.Second)
			run.Step()
			if pulls := run.pullRequestsOf(run.GitHub(), scenario.Repository); len(pulls) != 0 {
				if !checked {
					checked = true
					run.decideCI(pulls[0], "success")
				}
				if !merged && slices.ContainsFunc(run.shows("W-1").Timeline, func(entry timelineEntry) bool { return entry.Kind == "review" && *entry.Author == *byAnn }) {
					merged = true
					run.must(run.GitHub().MergePullRequest(run.bob, pulls[0].Number))
				}
			}
			select {
			case err := <-served:
				t.Fatalf("the UI is not served any more: %v", err)
			case <-time.After(100 * time.Millisecond):
			}
		}
	})
}
