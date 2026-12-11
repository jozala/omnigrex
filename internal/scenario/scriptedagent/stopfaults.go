package scriptedagent

import (
	"errors"
	"strings"
)

// ErrStopFailed is the failure of an exact-key Runtime Process stop that
// FailRuntimeStops injects, as a backend whose daemon keeps refusing the
// stop request answers it.
var ErrStopFailed = errors.New("scriptedagent: the backend refused to stop the Runtime Process")

// FailRuntimeStops makes every exact-key stop of a Runtime Process
// (Runtime.EnsureKeyStopped), such as the one of a stale-runtime stop Job,
// fail with ErrStopFailed while failing is true, so a scenario can exhaust
// the platform's stop Jobs (decision 0074); false lets stops succeed again.
// The live prompt of a stopped key is not stopped while stops fail.
func (agent *Agent) FailRuntimeStops(failing bool) {
	agent.mutex.Lock()
	defer agent.mutex.Unlock()
	agent.stopsFail = failing
}

// StopFailures returns how many exact-key stops FailRuntimeStops failed so
// far.
func (agent *Agent) StopFailures() int {
	agent.mutex.Lock()
	defer agent.mutex.Unlock()
	return agent.stopFailures
}

// failStop reports whether the next exact-key stop fails, counting it.
func (agent *Agent) failStop() bool {
	agent.mutex.Lock()
	defer agent.mutex.Unlock()
	if agent.stopsFail {
		agent.stopFailures++
	}
	return agent.stopsFail
}

// OnlyScriptedStopFailure reports whether err, a stale Runtime Process stop
// worker's error, is the stop failure that FailRuntimeStops injected and
// nothing else: the worker acknowledged the failed attempt, so the failure
// is the platform's to retry, not a target failure. A worker that also
// failed to acknowledge joins that failure into its error, which then
// renders on more than one line.
func OnlyScriptedStopFailure(err error) bool {
	return err != nil && errors.Is(err, ErrStopFailed) && !strings.Contains(err.Error(), "\n")
}
