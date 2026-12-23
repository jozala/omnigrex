package coordinator

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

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
// that it could not complete, and, by Source Work Item and key, the latest
// call of each reserved key whose subject one lookup did not find, and of
// each recorded Started Work Item whose subject one read found gone.
type startCompletion struct {
	mutex   sync.Mutex
	next    time.Time
	backoff *resumptionBackoff
	missed  map[string]time.Time
	gone    map[string]time.Time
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

// miss records a lookup of link that found no subject and reports whether
// an earlier lookup since the same latest call missed it too.
func (completion *startCompletion) miss(link repository.StartedWorkItem) bool {
	completion.mutex.Lock()
	defer completion.mutex.Unlock()
	return again(completion.missed, link)
}

// goneAgain records a read of link's subject that found it gone and
// reports whether an earlier read since the same latest call found it gone
// too.
func (completion *startCompletion) goneAgain(link repository.StartedWorkItem) bool {
	completion.mutex.Lock()
	defer completion.mutex.Unlock()
	return again(completion.gone, link)
}

// again records link in answers, by Source Work Item and key, and reports
// whether answers held it since the same latest call.
func again(answers map[string]time.Time, link repository.StartedWorkItem) bool {
	key := completionKey(link)
	called, found := answers[key]
	answers[key] = link.Called
	return found && called.Equal(link.Called)
}

// done forgets the answers about a key whose link is finished.
func (completion *startCompletion) done(key string) {
	completion.mutex.Lock()
	defer completion.mutex.Unlock()
	delete(completion.missed, key)
	delete(completion.gone, key)
}

// forget forgets the answers about every key but kept.
func (completion *startCompletion) forget(kept []string) {
	completion.mutex.Lock()
	defer completion.mutex.Unlock()
	for _, answers := range []map[string]time.Time{completion.missed, completion.gone} {
		for key := range answers {
			if !slices.Contains(kept, key) {
				delete(answers, key)
			}
		}
	}
}

// completeStarted finishes the Started Work Items that their
// create_work_item call left unfinished, so every Issue a call created is
// bound without a further call (M7-Q6, Q13): a call can end after it
// recorded the subject and before it bound the Work Item, or after the
// provider created the subject and before it was recorded, and the agent
// may never call again. It reads only the links it has yet to finish
// (StartedWorkItems.Unfinished). A link that records its Started Work Item
// is bound directly, or settled CLOSED when its subject was closed
// (bindStarted), or gone, deleted or transferred, which takes a second
// read that finds it gone since the latest call, both once that call can
// no longer be live, as for a retirement (settleGone). A CLOSED link that
// has not reported its closure delivers work_item.closed to its source
// first, without reading its subject again (reportClosed). A link of a
// reserved key that records none, whose latest
// call has ended, is completed when the provider finds the subject that
// call created (Provider.FindStartedWorkItem), which never creates one.
// When a second lookup since the same latest call finds no subject either,
// the second allowing for a lagging list, the key is settled RETIRED,
// unless a call again began meanwhile, so it is no longer looked up, and
// it is logged once; a call again with the same key ends the retirement
// before it creates anything. Both paths bind at the default branch's
// Definition of the link's Workflow, without a started_by check, since the
// call was admitted before it created the subject (M7-Q71). A recorded
// Started Work Item without its linking comment is linked from the
// source's subject first, as best it can (linkStarted), and linked again
// after a transient failure without holding the binding back. A link that
// cannot be finished now is logged as a warning and backed off like a
// failed resumption, never failing the run, so it holds no other Work
// Item's effects back. It reports whether it tried any, and fails only
// when it cannot read the links.
func (coordinator *Coordinator) completeStarted(ctx context.Context) (bool, error) {
	now := coordinator.config.Now()
	if !coordinator.completion.due(now) {
		return false, nil
	}
	backoff := coordinator.completion.backoff
	limit := maxCompletedStarts + backoff.waiting(now)
	calledBefore := now.Add(-coordinator.callLiveness())
	links, err := coordinator.config.Repositories.StartedWorkItems.Unfinished(ctx, calledBefore, limit)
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
	for index, link := range links {
		if tried == maxCompletedStarts {
			break
		}
		if !backoff.due(keys[index], now) {
			continue
		}
		found, tried = true, tried+1
		finished, err := coordinator.completeStart(ctx, link)
		switch {
		case err != nil:
			backoff.fail(keys[index], now)
			coordinator.config.Logger.WarnContext(ctx, "the coordinator could not finish a Started Work Item; it tries again later",
				"source_work_item", link.Source, "key", link.Key, "workflow", link.Workflow, "work_item", link.WorkItem, "error", err)
		case !finished:
			backoff.fail(keys[index], now)
		default:
			backoff.succeed(keys[index])
			coordinator.completion.done(keys[index])
		}
	}
	return found, nil
}

// callLiveness is how long after its start a create_work_item call can
// still be live, as far as the coordinator can tell: the gateway's
// mutation operation timeout and startCompletionMargin.
func (coordinator *Coordinator) callLiveness() time.Duration {
	return coordinator.config.Gateway.MutationOperationTimeout() + startCompletionMargin
}

// completionKey names a link in the completion's backoff.
func completionKey(link repository.StartedWorkItem) string { return link.Source + "\x00" + link.Key }

// completeStart finishes the Started Work Item of link, finding its
// subject first when the link records none, and reports whether the link
// is finished: settled, a CLOSED one with its closure reported to its
// source (reportClosed), and, when it records its Started Work Item, with
// its linking comment's state recorded.
func (coordinator *Coordinator) completeStart(ctx context.Context, link repository.StartedWorkItem) (bool, error) {
	logger := coordinator.config.Logger.With("source_work_item", link.Source, "key", link.Key, "workflow", link.Workflow)
	source, err := coordinator.config.Repositories.WorkItems.Get(ctx, link.Source)
	if err != nil {
		return false, fmt.Errorf("read Work Item %s: %w", link.Source, err)
	}
	if link.Started() && link.Settled == "" {
		// A binding that stopped before it settled its link.
		if _, err := coordinator.config.Repositories.WorkItems.Get(ctx, link.WorkItem); err == nil {
			if link = coordinator.settleBound(ctx, referenceOf(source), link); link.Settled == "" {
				return false, nil
			}
		} else if !errors.Is(err, repository.ErrNotFound) {
			return false, fmt.Errorf("read Work Item %s: %w", link.WorkItem, err)
		}
	}
	if link.Settled != "" {
		// Only the report of its closure and its linking comment are left.
		link = coordinator.reportClosed(ctx, link)
		link, err = coordinator.linkStarted(ctx, referenceOf(source), link)
		return err == nil && link.Finished(), err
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
		issue, found, err := coordinator.config.Provider.FindStartedWorkItem(ctx, start)
		if err != nil {
			return false, fmt.Errorf("find the subject of the Started Work Item %s: %w", link.Key, err)
		}
		if !found {
			return coordinator.retireStart(ctx, logger, link), nil
		}
		if link, err = coordinator.config.Repositories.StartedWorkItems.Start(ctx, link.Source, link.Key, uuid.NewString(), issue); err != nil {
			return false, fmt.Errorf("record the Started Work Item %s: %w", link.Key, err)
		}
	}
	link, linkFailure := coordinator.linkStarted(ctx, referenceOf(source), link)
	link, err = coordinator.bindStarted(ctx, set, target, referenceOf(source), link)
	if errors.Is(err, errStartedGone) {
		return coordinator.settleGone(ctx, logger, link, err), linkFailure
	}
	if err != nil {
		return false, errors.Join(err, linkFailure)
	}
	if link.Settled != repository.StartClosed {
		logger.InfoContext(ctx, "the coordinator completed a Started Work Item that its create_work_item call left unbound", "work_item", link.WorkItem)
	}
	return linkFailure == nil && link.Finished(), linkFailure
}

// settleGone settles CLOSED the link of a recorded Started Work Item whose
// subject the provider reported as gone (errStartedGone), deleted or
// transferred, once a second read since its latest call found it gone
// too, both after that call can no longer be live (callLiveness), and then
// reports the closure to its source (closeStarted, M7-Q78), and reports
// whether it finished the link, logging the settlement once. GitHub can answer 404
// for a moment right after it created an Issue, or while its installation
// briefly loses the repository, and 410 while the repository's Issues are
// disabled, so an earlier answer only logs a warning and the link is read
// again later.
func (coordinator *Coordinator) settleGone(ctx context.Context, logger *slog.Logger, link repository.StartedWorkItem, failure error) bool {
	if coordinator.config.Now().Before(link.Called.Add(coordinator.callLiveness())) || !coordinator.completion.goneAgain(link) {
		logger.WarnContext(ctx, "the Issue of a Started Work Item was not found; the coordinator reads it again before it gives up",
			"work_item", link.WorkItem, "called", link.Called, "error", failure)
		return false
	}
	closed := coordinator.closeStarted(ctx, link)
	if closed.Settled == repository.StartClosed {
		logger.WarnContext(ctx, "the Issue of a Started Work Item is gone; it starts no work", "work_item", link.WorkItem, "error", failure)
	}
	return closed.Finished()
}

// retireStart settles RETIRED the link of a reserved key whose subject a
// second lookup since its latest call did not find either, logging it
// once, and reports whether it settled it; a call again since the link was
// read keeps it unsettled.
func (coordinator *Coordinator) retireStart(ctx context.Context, logger *slog.Logger, link repository.StartedWorkItem) bool {
	if !coordinator.completion.miss(link) {
		logger.DebugContext(ctx, "a reserved Started Work Item has no subject yet; the coordinator looks once more", "reserved", link.Reserved, "called", link.Called)
		return false
	}
	retired := coordinator.settleStarted(ctx, link, repository.StartRetired)
	if retired.Settled == repository.StartRetired {
		logger.WarnContext(ctx, "a reserved Started Work Item has no subject; the coordinator stops looking, and a create_work_item call again with the same key still starts it",
			"reserved", link.Reserved, "called", link.Called)
	}
	return retired.Settled != ""
}
