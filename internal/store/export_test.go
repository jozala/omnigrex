package store

import "github.com/jozala/omnigrex/internal/turnexecution"

// StaleRuntimeStopForTest binds the stop platform to an already claimed
// stale-runtime stop job lease, exactly as ClaimStaleRuntimeStop does.
func StaleRuntimeStopForTest(store *Store, lease JobLease) turnexecution.StopJob {
	return &staleRuntimeStop{store: store, lease: lease}
}
