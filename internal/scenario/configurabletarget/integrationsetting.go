package configurabletarget

import (
	"errors"

	"github.com/jozala/omnigrex/internal/scenario"
)

// setGitHubCollaboration composes the coordinator and its GitHub provider with
// the GitHub collaboration integration on or off, as cmd/omnigrex does for
// OMNIGREX_GITHUB_COLLABORATION (M8 slice S9; M8 plan section 2.8; UI-Q13).
//
// It is the one stub of the M8 S9 acceptance scenarios (m8_s9_test.go), which
// the implementation fills in. Off must mean that Omnigrex treats every Work
// Item as one without a Linked Issue, while the stored link stays: it reads and
// writes no Issue, label, or comment of an Issue, ignores what happens there,
// and refuses to create or to link one. The Code Host is not concerned: pushes,
// checks, merges, pull requests, and Reviews count as before (UI-Q42, Q52). When
// the integration also needs something of the webhook Processor that start
// composes, start passes it.
func setGitHubCollaboration(_ *Composition, _ bool) {}

// Restart stops the coordinator that was composed over observed and starts
// another one over the same store and execution platform, with the deployment
// configuration as change leaves it, as an operator restarts cmd/omnigrex with
// another environment. Nothing of the former process survives but what is stored.
// A scenario calls it between its steps, never during one.
func (observed *Intake) Restart(change func(*scenario.Deployment)) error {
	observed.mutex.Lock()
	adapter := observed.adapter
	observed.mutex.Unlock()
	if adapter == nil {
		return errors.New("no coordinator is composed over the Intake")
	}
	change(&adapter.platform.Deployment)
	return adapter.start(adapter.platform.Deployment)
}
