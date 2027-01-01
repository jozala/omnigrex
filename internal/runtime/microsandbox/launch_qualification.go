package microsandbox

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/jozala/omnigrex/internal/runtime/profile"
)

// A Backend owns one fixed native runtime/configuration. Qualifications never
// cross Backend instances or process restarts, and never enter the journal.
// Exact inventory bytes deliberately prefer a redundant probe over a false hit.
type launchQualificationKey struct {
	image     string
	platform  profile.Platform
	runtime   string
	resources string
}

type launchQualification struct {
	done chan struct{}
	err  error
}

type launchQualifications struct {
	mutex   sync.Mutex
	entries map[launchQualificationKey]*launchQualification
}

func (cache *launchQualifications) ensure(ctx context.Context, contract profile.Contract, qualify func() error) error {
	key := launchQualificationKey{contract.Image, contract.Platform, contract.Name, string(contract.GoldenResourceContract)}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		cache.mutex.Lock()
		if entry, ok := cache.entries[key]; ok {
			cache.mutex.Unlock()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-entry.done:
				// The failed entry was removed before done closed. A live waiter
				// can now lead or join another attempt using its own context,
				// rather than inheriting another Turn's cancellation or deadline.
				if errors.Is(entry.err, context.Canceled) || errors.Is(entry.err, context.DeadlineExceeded) {
					continue
				}
				return entry.err
			}
		}
		if cache.entries == nil {
			cache.entries = make(map[launchQualificationKey]*launchQualification)
		}
		entry := &launchQualification{done: make(chan struct{})}
		cache.entries[key] = entry
		cache.mutex.Unlock()

		// Waiters may abandon this probe independently. If this caller is
		// cancelled, live waiters retry; other qualification failures are shared.
		err := qualify()
		cache.mutex.Lock()
		entry.err = err
		if err != nil {
			delete(cache.entries, key)
		}
		close(entry.done)
		cache.mutex.Unlock()
		return err
	}
}

func (backend *Backend) qualifyLaunch(ctx context.Context, contract profile.Contract) error {
	return backend.qualifications.ensure(ctx, contract, func() error {
		probe, err := backend.diagnosticContract(ctx, contract, contract.Image, 256<<20, false)
		if err != nil {
			return err
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if err := probe.Remove(cleanup); err != nil {
			return err
		}
		// Cancellation is not remembered as successful qualification, even when
		// the independent cleanup budget allowed the disposable VM to be removed.
		return ctx.Err()
	})
}
