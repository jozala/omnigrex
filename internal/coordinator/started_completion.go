package coordinator

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

const (
	// startCompletionInterval is how often the effect worker looks for
	// Started Work Items that their create_work_item call left unbound,
	// besides once after every consumed Turn result (expedite).
	startCompletionInterval = time.Minute
	// startCompletionMargin is how long after the longest live
	// create_work_item call (the gateway's mutation operation timeout) the
	// coordinator looks for the subject of a reserved key itself, covering
	// the call's finalization and the clock skew between coordinator
	// processes, so the call that reserved the key has ended. The lookup is
	// safe whenever it runs, since it never creates a subject, though a
	// call again with the key can be live at any time; the margin is what
	// lets a miss mean that the reserving call created none.
	startCompletionMargin = 15 * time.Minute
	// maxCompletedStarts bounds the Started Work Items one run completes.
	maxCompletedStarts = 16
)

// startCompletion is the effect worker's state of the completion of
// Started Work Items: when it next looks for them, the backoff of each
// that it could not complete, and the reserved keys whose subject one
// lookup did not find, by Source Work Item and key.
type startCompletion struct {
	mutex   sync.Mutex
	next    time.Time
	backoff *resumptionBackoff
	missed  map[string]bool
}

// due reports whether a completion run is due at now and, if so, schedules
// the next one.
func (completion *startCompletion) due(now time.Time) bool {
	completion.mutex.Lock()
	defer completion.mutex.Unlock()
	if now.Before(completion.next) {
		return false
	}
	completion.next = now.Add(startCompletionInterval)
	return true
}

// expedite makes the next completion run due at once, as after a Turn
// ended, whose create_work_item calls may have left a Started Work Item
// unbound.
func (completion *startCompletion) expedite() {
	completion.mutex.Lock()
	defer completion.mutex.Unlock()
	completion.next = time.Time{}
}

// miss records a lookup of key that found no subject and reports whether
// an earlier lookup missed it too.
func (completion *startCompletion) miss(key string) bool {
	completion.mutex.Lock()
	defer completion.mutex.Unlock()
	again := completion.missed[key]
	completion.missed[key] = true
	return again
}

// done forgets the misses of a key whose link is settled.
func (completion *startCompletion) done(key string) {
	completion.mutex.Lock()
	defer completion.mutex.Unlock()
	delete(completion.missed, key)
}

// forget forgets the misses of every key but kept.
func (completion *startCompletion) forget(kept []string) {
	completion.mutex.Lock()
	defer completion.mutex.Unlock()
	for key := range completion.missed {
		if !slices.Contains(kept, key) {
			delete(completion.missed, key)
		}
	}
}

// completeStarted completes the Started Work Items that their
// create_work_item call left unbound, so every Issue the call created is
// bound without a further call (M7-Q6, Q13): a call can end after it
// recorded the subject and before it bound the Work Item, or after the
// provider created the subject and before it was recorded, and the agent
// may never call again. It reads only the links that are not settled. A
// link that records its Started Work Item is bound directly, or settled
// CLOSED when its subject was closed (bindStarted). A link of a reserved
// key that records none, whose reserving call has ended, is completed when
// the provider finds the subject that call created
// (Provider.FindStartedWorkItem), which never creates one. The subject is
// linked from the source's subject first, and a link that can never be
// made, as for a source subject that is gone, is logged and skipped, so it
// never holds the binding back. When a second lookup finds no subject
// either, the second allowing for a lagging list, the key is settled
// RETIRED, so it is no longer looked up, and it is logged once; a call
// again with the same key still creates and binds its subject. Both paths
// bind at the default branch's Definition of the link's Workflow, without
// a started_by check, since the call was admitted before it created the
// subject (M7-Q71). A link that cannot be completed now is backed off like
// a failed resumption. It reports whether it tried any.
func (coordinator *Coordinator) completeStarted(ctx context.Context) (bool, error) {
	now := coordinator.config.Now()
	if !coordinator.completion.due(now) {
		return false, nil
	}
	backoff := coordinator.completion.backoff
	limit := maxCompletedStarts + backoff.waiting(now)
	reservedBefore := now.Add(-coordinator.config.Gateway.MutationOperationTimeout() - startCompletionMargin)
	links, err := coordinator.config.Repositories.StartedWorkItems.Unbound(ctx, reservedBefore, limit)
	if err != nil {
		return false, err
	}
	keys := make([]string, 0, len(links))
	for _, link := range links {
		keys = append(keys, completionKey(link))
	}
	if len(links) < limit {
		backoff.retain(keys)
		coordinator.completion.forget(keys)
	}
	found, tried := false, 0
	var failures []error
	for index, link := range links {
		if tried == maxCompletedStarts {
			break
		}
		if !backoff.due(keys[index], now) {
			continue
		}
		found, tried = true, tried+1
		settled, err := coordinator.completeStart(ctx, link)
		switch {
		case err != nil:
			backoff.fail(keys[index], now)
			failures = append(failures, fmt.Errorf("complete the Started Work Item %s of Work Item %s: %w", link.Key, link.Source, err))
		case !settled:
			backoff.fail(keys[index], now)
		default:
			backoff.succeed(keys[index])
			coordinator.completion.done(keys[index])
		}
	}
	return found, errors.Join(failures...)
}

// completionKey names a link in the completion's backoff.
func completionKey(link repository.StartedWorkItem) string { return link.Source + "\x00" + link.Key }

// completeStart completes the Started Work Item of link, finding its
// subject first when the link records none, and reports whether it settled
// the link.
func (coordinator *Coordinator) completeStart(ctx context.Context, link repository.StartedWorkItem) (bool, error) {
	logger := coordinator.config.Logger.With("source_work_item", link.Source, "key", link.Key, "workflow", link.Workflow)
	if link.Started() {
		// A binding that stopped before it settled its link.
		if _, err := coordinator.config.Repositories.WorkItems.Get(ctx, link.WorkItem); err == nil {
			return coordinator.settleStarted(ctx, link, repository.StartBound).Settled != "", nil
		} else if !errors.Is(err, repository.ErrNotFound) {
			return false, fmt.Errorf("read Work Item %s: %w", link.WorkItem, err)
		}
	}
	source, err := coordinator.config.Repositories.WorkItems.Get(ctx, link.Source)
	if err != nil {
		return false, fmt.Errorf("read Work Item %s: %w", link.Source, err)
	}
	reads, err := coordinator.reads(ctx, "", referenceOf(source))
	if err != nil {
		return false, err
	}
	set, err := coordinator.definitions.Load(ctx, reads)
	if errors.Is(err, definition.ErrInvalidDefinition) || errors.Is(err, definition.ErrInvalidCommitSHA) {
		logger.WarnContext(ctx, "a Started Work Item that its create_work_item call left unbound cannot be bound now; the coordinator tries again",
			"work_item", link.WorkItem, "reason", definition.LoadFailure(err))
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("load the Workflow Definitions: %w", err)
	}
	target, found := set.Definition(link.Workflow)
	if !found {
		logger.WarnContext(ctx, "a Started Work Item that its create_work_item call left unbound cannot be bound now; the coordinator tries again",
			"work_item", link.WorkItem, "reason", fmt.Sprintf("the default branch at %s defines no Workflow `%s`", set.CommitSHA(), link.Workflow))
		return false, nil
	}
	if !link.Started() {
		start := integration.WorkItemStart{Source: referenceOf(source), Key: link.Key, Definition: target, Title: link.Title, Reserved: link.Reserved}
		reference, found, err := coordinator.config.Provider.FindStartedWorkItem(ctx, start)
		if err != nil {
			return false, fmt.Errorf("find the subject of the Started Work Item %s: %w", link.Key, err)
		}
		if !found {
			return coordinator.retireStart(ctx, logger, link), nil
		}
		if err := coordinator.config.Provider.LinkStartedWorkItem(ctx, start, reference); errors.Is(err, integration.ErrPermanent) {
			logger.WarnContext(ctx, "a Started Work Item cannot be linked from its Source Work Item; the coordinator binds it without the link",
				"work_item", reference.ID, "error", err)
		} else if err != nil {
			return false, fmt.Errorf("link the Started Work Item %s from its Source Work Item: %w", link.Key, err)
		}
		if link, err = coordinator.config.Repositories.StartedWorkItems.Start(ctx, link.Source, link.Key, reference.ID, reference.Subject); err != nil {
			return false, fmt.Errorf("record the Started Work Item %s: %w", link.Key, err)
		}
	}
	if link, err = coordinator.bindStarted(ctx, set, target, link); err != nil {
		return false, err
	}
	if link.Settled != repository.StartClosed {
		logger.InfoContext(ctx, "the coordinator completed a Started Work Item that its create_work_item call left unbound", "work_item", link.WorkItem)
	}
	return link.Settled != "", nil
}

// retireStart settles RETIRED the link of a reserved key whose subject a
// second lookup did not find either, logging it once, and reports whether
// it settled it.
func (coordinator *Coordinator) retireStart(ctx context.Context, logger *slog.Logger, link repository.StartedWorkItem) bool {
	if !coordinator.completion.miss(completionKey(link)) {
		logger.DebugContext(ctx, "a reserved Started Work Item has no subject yet; the coordinator looks once more", "reserved", link.Reserved)
		return false
	}
	retired := coordinator.settleStarted(ctx, link, repository.StartRetired)
	if retired.Settled == repository.StartRetired {
		logger.WarnContext(ctx, "a reserved Started Work Item has no subject; the coordinator stops looking, and a create_work_item call again with the same key still starts it",
			"reserved", link.Reserved)
	}
	return retired.Settled != ""
}
