package coordinator

import (
	"context"
	"errors"
	"fmt"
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
	// coordinator looks for the subject of a reserved key itself: it
	// covers the call's finalization and the clock skew between
	// coordinator processes, so the lookup never races a live call.
	startCompletionMargin = 15 * time.Minute
	// maxCompletedStarts bounds the Started Work Items one run completes.
	maxCompletedStarts = 16
)

// startCompletion is the effect worker's state of the completion of
// Started Work Items: when it next looks for them, and the backoff of each
// that it could not complete, by its Source Work Item and key.
type startCompletion struct {
	mutex   sync.Mutex
	next    time.Time
	backoff *resumptionBackoff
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

// completeStarted completes the Started Work Items that their
// create_work_item call left unbound, so every Issue the call created is
// bound without a further call (M7-Q6, Q13): a call can end after it
// recorded the subject and before it bound the Work Item, or after the
// provider created the subject and before it was recorded, and the agent
// may never call again. A link that records its Started Work Item is bound
// directly. A link of a reserved key that records none, whose call can no
// longer be live, is completed when the provider finds the subject that
// call created (Provider.FindStartedWorkItem), which never creates one;
// when it finds none, the key stays reserved, for a call again with the
// same key, and it is logged. Both bind at the default branch's Definition
// of the link's Workflow, without a started_by check, since the call was
// admitted before it created the subject (M7-Q71). A link that cannot be
// completed now is backed off like a failed resumption. It reports whether
// it tried any.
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
		bound, err := coordinator.completeStart(ctx, link)
		switch {
		case err != nil:
			backoff.fail(keys[index], now)
			failures = append(failures, fmt.Errorf("complete the Started Work Item %s of Work Item %s: %w", link.Key, link.Source, err))
		case !bound:
			backoff.fail(keys[index], now)
		default:
			backoff.succeed(keys[index])
		}
	}
	return found, errors.Join(failures...)
}

// completionKey names a link in the completion's backoff.
func completionKey(link repository.StartedWorkItem) string { return link.Source + "\x00" + link.Key }

// completeStart binds the Started Work Item of link, finding its subject
// first when the link records none, and reports whether it bound it.
func (coordinator *Coordinator) completeStart(ctx context.Context, link repository.StartedWorkItem) (bool, error) {
	logger := coordinator.config.Logger.With("source_work_item", link.Source, "key", link.Key, "workflow", link.Workflow)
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
		reference, found, err := coordinator.config.Provider.FindStartedWorkItem(ctx, integration.WorkItemStart{
			Source: referenceOf(source), Key: link.Key, Definition: target, Title: link.Title, Reserved: link.Reserved,
		})
		if err != nil {
			return false, fmt.Errorf("find the subject of the Started Work Item %s: %w", link.Key, err)
		}
		if !found {
			logger.WarnContext(ctx, "a reserved Started Work Item has no subject; its key stays reserved for a create_work_item call again with the same key",
				"reserved", link.Reserved)
			return false, nil
		}
		if link, err = coordinator.config.Repositories.StartedWorkItems.Start(ctx, link.Source, link.Key, string(reference.ID), reference.Subject); err != nil {
			return false, fmt.Errorf("record the Started Work Item %s: %w", link.Key, err)
		}
	}
	if err := coordinator.bindStarted(ctx, set, target, link); err != nil {
		return false, err
	}
	logger.InfoContext(ctx, "the coordinator completed a Started Work Item that its create_work_item call left unbound", "work_item", link.WorkItem)
	return true, nil
}
