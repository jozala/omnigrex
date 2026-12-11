package coordinator

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/githubsettings"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

const (
	// effectLease is how long a claim of one effect holds: a worker that
	// is lost while it runs an effect leaves it to be claimed again.
	effectLease = time.Minute
	// effectLeaseMargin is the part of a claim's lease that its try leaves
	// for recording its result: a try is abandoned that much before the
	// lease ends.
	effectLeaseMargin = 10 * time.Second
	// maxEffectTries bounds the tries of one effect (Q14); a failed try
	// is retried after firstEffectRetry, doubled for every further try.
	maxEffectTries   = 8
	firstEffectRetry = time.Minute
	// maxDrainedEffects bounds the effects one drain runs.
	maxDrainedEffects = 64
	// maxResumed bounds the answered Work Items one run of the effect
	// worker continues.
	maxResumed = 16
	// maxResumptionRetry bounds the backoff of a Work Item whose
	// resumption keeps failing.
	maxResumptionRetry = time.Hour
	// maxRecordedError bounds the cause an effect records.
	maxRecordedError = 2000
)

// errPermanent marks the failure of an effect that no retry can cure, such
// as a Turn submission for a Change Proposal that was replaced (Q20): the
// effect FAILS at once, without its bounded retries.
var errPermanent = errors.New("the failure is permanent")

// ProcessEffects runs the effects and the projection job of at most one
// Work Item that is due, and then continues at most maxResumed Work Items
// whose waiting activation was answered, and reports whether it found any.
// Every call makes progress on both, and a Work Item whose continuation
// fails never holds up another's effects or continuation: the failure is
// reported after the others ran. An effect that fails is recorded with its
// retry, or FAILED once its retries are exhausted or its failure is
// permanent, and is no error of the worker; only a repository failure is.
func (coordinator *Coordinator) ProcessEffects(ctx context.Context) (bool, error) {
	found := false
	var failures []error
	due, err := coordinator.config.Repositories.WorkItems.DueEffects(ctx, coordinator.config.Now(), 1)
	if err != nil {
		failures = append(failures, err)
	} else if len(due) != 0 {
		found = true
		failures = append(failures, coordinator.drain(ctx, due[0]))
	}
	now := coordinator.config.Now()
	limit := maxResumed + coordinator.resumptions.waiting(now)
	answered, err := coordinator.config.Repositories.WorkItems.Answered(ctx, limit)
	if err != nil {
		return found, errors.Join(append(failures, err)...)
	}
	if len(answered) < limit {
		// Every answered Work Item is listed, so one that is not has no
		// answered wait any more, such as one whose wait closed.
		coordinator.resumptions.retain(answered)
	}
	resumed := 0
	for _, workItem := range answered {
		if resumed == maxResumed {
			break
		}
		if !coordinator.resumptions.due(workItem, now) {
			continue
		}
		found, resumed = true, resumed+1
		if err := coordinator.resume(ctx, workItem); err != nil {
			coordinator.resumptions.fail(workItem, now)
			failures = append(failures, err)
			continue
		}
		failures = append(failures, coordinator.drain(ctx, workItem))
	}
	return found, errors.Join(failures...)
}

// resumptionBackoff backs off, in the effect worker's memory, each Work
// Item whose resumption failed (D7): it is tried again after
// firstEffectRetry, doubled for every further failure up to
// maxResumptionRetry, while the other answered Work Items continue. The
// answer stays durable, so a restarted worker simply tries again.
type resumptionBackoff struct {
	mutex  sync.Mutex
	failed map[string]resumptionFailure
}

// resumptionFailure is the backoff of one Work Item: its consecutive
// failed resumptions and when it is due again.
type resumptionFailure struct {
	failures int
	due      time.Time
}

// due reports whether the Work Item's resumption may be tried at now.
func (backoff *resumptionBackoff) due(workItem string, now time.Time) bool {
	backoff.mutex.Lock()
	defer backoff.mutex.Unlock()
	failure, failed := backoff.failed[workItem]
	return !failed || !now.Before(failure.due)
}

// waiting counts the Work Items that are backed off at now, which an
// answered page skips.
func (backoff *resumptionBackoff) waiting(now time.Time) int {
	backoff.mutex.Lock()
	defer backoff.mutex.Unlock()
	count := 0
	for _, failure := range backoff.failed {
		if now.Before(failure.due) {
			count++
		}
	}
	return count
}

// fail backs the Work Item off after a failed resumption at now.
func (backoff *resumptionBackoff) fail(workItem string, now time.Time) {
	backoff.mutex.Lock()
	defer backoff.mutex.Unlock()
	failure := backoff.failed[workItem]
	failure.failures++
	failure.due = now.Add(min(firstEffectRetry<<min(failure.failures-1, 16), maxResumptionRetry))
	backoff.failed[workItem] = failure
}

// retain forgets the backoff of every Work Item but answered.
func (backoff *resumptionBackoff) retain(answered []string) {
	backoff.mutex.Lock()
	defer backoff.mutex.Unlock()
	for workItem := range backoff.failed {
		if !slices.Contains(answered, workItem) {
			delete(backoff.failed, workItem)
		}
	}
}

// succeed forgets the backoff of a Work Item that resumed.
func (backoff *resumptionBackoff) succeed(workItem string) {
	backoff.mutex.Lock()
	defer backoff.mutex.Unlock()
	delete(backoff.failed, workItem)
}

// drain runs the Work Item's due projection job and its due effects in
// queue order, and then the due poll of its github_checks activation (Q10),
// until nothing is due. The projection runs first whenever it
// is due, so the Issue shows a change before the effects that follow it,
// such as the next Turn's submission, take effect. The binding and the
// result consumption drain what they queued at once, so the next Turn is
// submitted without waiting for the effect worker.
func (coordinator *Coordinator) drain(ctx context.Context, workItem string) error {
	for range maxDrainedEffects {
		projected, err := coordinator.runProjection(ctx, workItem)
		if err != nil {
			return err
		}
		ran, err := coordinator.runNextEffect(ctx, workItem)
		if err != nil {
			return err
		}
		if ran || projected {
			continue
		}
		polled, err := coordinator.runPoll(ctx, workItem)
		if err != nil || !polled {
			return err
		}
	}
	return nil
}

// runNextEffect claims the Work Item's next effect if it is due, runs it,
// and records its result. ran reports whether it claimed one.
func (coordinator *Coordinator) runNextEffect(ctx context.Context, workItem string) (bool, error) {
	item, effect, claimed, err := coordinator.claimEffect(ctx, workItem)
	if err != nil || !claimed {
		return false, err
	}
	failure := coordinator.tryClaimed(ctx, effect.ID, effect.ClaimedUntil, func(ctx context.Context) error {
		return coordinator.runEffect(ctx, item, effect)
	})
	if err := coordinator.finishEffect(ctx, workItem, effect, failure); err != nil {
		return false, err
	}
	return true, nil
}

// tryClaimed runs one try of a claimed job under a deadline that ends
// before the claim's lease does, measured on the coordinator's clock: a try
// that outlived its lease would run at the same time as the next claim of
// the job by a concurrent drain.
func (coordinator *Coordinator) tryClaimed(ctx context.Context, job string, claimedUntil time.Time, try func(context.Context) error) error {
	left := claimedUntil.Sub(coordinator.config.Now()) - effectLeaseMargin
	if left <= 0 {
		return fmt.Errorf("the claim of %s ended before its try started", job)
	}
	tryCtx, cancel := context.WithTimeout(ctx, left)
	defer cancel()
	return try(tryCtx)
}

// claimEffect claims the Work Item's next effect when it is due: its try
// is counted and a lease holds it, so a concurrent drain never runs it at
// the same time.
func (coordinator *Coordinator) claimEffect(ctx context.Context, workItem string) (repository.WorkItem, repository.Effect, bool, error) {
	for range staleRetries {
		item, err := coordinator.config.Repositories.WorkItems.Get(ctx, workItem)
		if err != nil {
			return repository.WorkItem{}, repository.Effect{}, false, fmt.Errorf("read Work Item %s: %w", workItem, err)
		}
		now := coordinator.config.Now()
		index, due := item.NextDueEffect(now)
		if !due {
			return repository.WorkItem{}, repository.Effect{}, false, nil
		}
		effect := &item.Effects[index]
		effect.Tries++
		effect.ClaimedUntil = now.Add(effectLease)
		saved, err := coordinator.config.Repositories.WorkItems.Save(ctx, item)
		if errors.Is(err, repository.ErrStale) {
			continue
		}
		if err != nil {
			return repository.WorkItem{}, repository.Effect{}, false, fmt.Errorf("claim effect %s: %w", effect.ID, err)
		}
		return saved, saved.Effects[index], true, nil
	}
	return repository.WorkItem{}, repository.Effect{}, false, nil
}

// finishEffect records the result of a claimed effect's try: DONE, a retry
// with backoff, or FAILED once its tries are exhausted or its failure is
// permanent (Q14). An effect that FAILED in an active Attempt moves the
// Attempt to Human Handoff in the same write (Q12), unless its action
// ignores its failure; in an Attempt that is already final, the escalation
// already happened, so it causes no second handoff and the effects after it
// still run in order, as they do after an ignored failure. A Participant
// retention that a Turn of the Work Item keeps busy is retried after
// firstEffectRetry for as long as it is busy: the Turn ends, so its retries
// are never exhausted. Either way the
// failure stays recorded and is logged. The
// Attempt's completion completes the Attempt in the write that records it
// DONE (Q28). A claim that another drain took over after its lease records
// nothing.
func (coordinator *Coordinator) finishEffect(ctx context.Context, workItem string, claimed repository.Effect, failure error) error {
	for range staleRetries {
		stored, err := coordinator.config.Repositories.WorkItems.Get(ctx, workItem)
		if err != nil {
			return fmt.Errorf("read Work Item %s: %w", workItem, err)
		}
		index := slices.IndexFunc(stored.Effects, func(effect repository.Effect) bool { return effect.ID == claimed.ID })
		if index < 0 || stored.Effects[index].State != repository.EffectPending || stored.Effects[index].Tries != claimed.Tries {
			return nil
		}
		item := stored.Clone()
		now := coordinator.config.Now()
		effect := &item.Effects[index]
		attempt := &item.Attempts[effect.Attempt-1]
		effect.ClaimedUntil = time.Time{}
		switch {
		case failure == nil:
			effect.State, effect.FinishedAt = repository.EffectDone, now
			if effect.Kind == effectCompleteAttempt && attempt.State == repository.AttemptActive {
				attempt.State = repository.AttemptCompleted
				requestProjection(&item)
			}
		case errors.Is(failure, ErrRetentionBusy):
			effect.NotBefore, effect.LastError = now.Add(firstEffectRetry), recordedError(failure)
		case effect.Tries >= maxEffectTries || errors.Is(failure, errPermanent):
			effect.State, effect.FinishedAt, effect.LastError = repository.EffectFailed, now, recordedError(failure)
			if attempt.State == repository.AttemptActive && !effect.IgnoreFailure {
				restored, err := coordinator.restore(ctx, attempt.Definition)
				if err != nil {
					return err
				}
				failed := *effect
				(&engine{item: &item, attempt: failed.Attempt - 1, definition: restored, stepBudget: coordinator.config.StepBudget, now: now}).handOff(effectFailure(failed, failure), nil)
			}
		default:
			effect.NotBefore, effect.LastError = now.Add(firstEffectRetry<<(effect.Tries-1)), recordedError(failure)
		}
		_, err = coordinator.config.Repositories.WorkItems.Save(ctx, item)
		if errors.Is(err, repository.ErrStale) {
			continue
		}
		if err != nil {
			return fmt.Errorf("record the result of effect %s: %w", claimed.ID, err)
		}
		if failed := item.Effects[index]; failed.State == repository.EffectFailed {
			coordinator.config.Logger.ErrorContext(ctx, "an effect of a Work Item failed for good",
				"work_item", workItem, "attempt", failed.Attempt, "effect", failed.ID, "kind", failed.Kind, "tries", failed.Tries,
				"error", failed.LastError, "attempt_state", string(stored.Attempts[failed.Attempt-1].State), "ignore_failure", failed.IgnoreFailure)
		}
		coordinator.logChange(ctx, stored, item)
		return nil
	}
	return fmt.Errorf("record the result of effect %s: %w", claimed.ID, repository.ErrStale)
}

func recordedError(err error) string {
	text := err.Error()
	if runes := []rune(text); len(runes) > maxRecordedError {
		text = string(runes[:maxRecordedError]) + "..."
	}
	return text
}

// runEffect runs one try of an effect against GitHub or the execution
// platform. Every effect is idempotent, so a try whose result was lost is
// run again safely: a label is added or removed only when the Issue needs
// it, a comment carries the Omnigrex marker of its idempotency key and is
// never posted twice, and a Turn request is submitted under its fixed ID.
func (coordinator *Coordinator) runEffect(ctx context.Context, item repository.WorkItem, effect repository.Effect) error {
	switch effect.Kind {
	case effectCompleteAttempt:
		// The completion takes effect in the write that records it.
		return nil
	case effectStopTurn:
		return coordinator.stopTurn(ctx, item.ID, effect)
	case effectReleaseRetention:
		return coordinator.releaseRetention(ctx, item.ID, effect)
	case effectRetainParticipants:
		return coordinator.retainParticipants(ctx, item, effect)
	case effectRetireRounds:
		return coordinator.config.Repositories.Collaboration.Retire(ctx, item.ID)
	}
	reference, err := decodeSubject(item.Subject)
	if err != nil {
		return err
	}
	credential, err := coordinator.credential(ctx, reference.Repository)
	if err != nil {
		return err
	}
	issue := issueOf{coordinator: coordinator, credential: credential, reference: reference}
	switch effect.Kind {
	case githubprovider.ActionLabelAdd:
		return issue.addLabel(ctx, effect.Value)
	case githubprovider.ActionLabelRemove:
		return issue.removeLabel(ctx, effect.Value)
	case githubprovider.ActionComment:
		return issue.comment(ctx, item.ID, effect.ID, effect.Value)
	case effectSubmitTurn:
		return coordinator.submit(ctx, credential, item, effect)
	}
	return fmt.Errorf("the effect kind %s is unknown", effect.Kind)
}

// labelNames are label names, which name GitHub labels in any case.
type labelNames []string

// find returns the name in names of the label that label names.
func (names labelNames) find(label string) (string, bool) {
	index := slices.IndexFunc(names, func(name string) bool { return githubsettings.SameLabel(name, label) })
	if index < 0 {
		return "", false
	}
	return names[index], true
}

// settings loads the repository's GitHub settings file at commit; a
// commit without one has the default settings. As the Agent Profile loader
// does for its optional files, it reads the file only when the .omnigrex
// directory of the commit lists it.
func (coordinator *Coordinator) settings(ctx context.Context, credential string, repository Repository, commit string) (githubsettings.Settings, error) {
	source := contentSource{github: coordinator.config.GitHub}
	files, err := source.ListRepositoryDirectoryFiles(ctx, credential, repository.Owner, repository.Name, path.Dir(githubsettings.Path), commit)
	if err != nil {
		return githubsettings.Settings{}, fmt.Errorf("list %s at %s: %w", path.Dir(githubsettings.Path), commit, err)
	}
	if !slices.Contains(files, githubsettings.Path) {
		return githubsettings.Default(), nil
	}
	content, err := source.FetchRepositoryFile(ctx, credential, repository.Owner, repository.Name, githubsettings.Path, commit)
	if err != nil {
		return githubsettings.Settings{}, fmt.Errorf("read %s at %s: %w", githubsettings.Path, commit, err)
	}
	return githubsettings.Parse(content)
}

// issueOf is the Work Item's Issue as the Developer App changes it.
type issueOf struct {
	coordinator *Coordinator
	credential  string
	reference   subject
}

// labels returns the Issue's labels, spelt as GitHub reports them.
func (issue issueOf) labels(ctx context.Context) (labelNames, error) {
	repository := issue.reference.Repository
	labels, err := issue.coordinator.config.GitHub.ListIssueLabels(ctx, issue.credential, repository.Owner, repository.Name, int(issue.reference.Issue.Number))
	if err != nil {
		return nil, fmt.Errorf("read the Issue labels: %w", err)
	}
	present := make(labelNames, 0, len(labels))
	for _, label := range labels {
		present = append(present, label.Name)
	}
	return present, nil
}

func (issue issueOf) add(ctx context.Context, label string) error {
	repository := issue.reference.Repository
	if _, err := issue.coordinator.config.GitHub.AddIssueLabels(ctx, issue.credential, repository.Owner, repository.Name, int(issue.reference.Issue.Number), []string{label}); err != nil {
		return fmt.Errorf("add the label %s to the Issue: %w", label, err)
	}
	return nil
}

// remove removes a label; a label the Issue no longer has is removed.
func (issue issueOf) remove(ctx context.Context, label string) error {
	repository := issue.reference.Repository
	err := issue.coordinator.config.GitHub.RemoveIssueLabel(ctx, issue.credential, repository.Owner, repository.Name, int(issue.reference.Issue.Number), label)
	if err != nil && !notFound(err) {
		return fmt.Errorf("remove the label %s from the Issue: %w", label, err)
	}
	return nil
}

// addLabel adds a label the Issue does not have in any case.
func (issue issueOf) addLabel(ctx context.Context, label string) error {
	present, err := issue.labels(ctx)
	if err != nil {
		return err
	}
	if _, found := present.find(label); found {
		return nil
	}
	return issue.add(ctx, label)
}

// removeLabel removes the Issue's label of that name in any case, by the
// name GitHub reports for it.
func (issue issueOf) removeLabel(ctx context.Context, label string) error {
	present, err := issue.labels(ctx)
	if err != nil {
		return err
	}
	name, found := present.find(label)
	if !found {
		return nil
	}
	return issue.remove(ctx, name)
}

// comment posts text on the Issue once, with the Omnigrex marker of the
// Work Item and the operation: a comment of the Developer App that already
// carries the marker was posted by an earlier try whose response was lost.
// Anyone can copy a marker into a comment of their own, so only the
// Developer App's comments count.
func (issue issueOf) comment(ctx context.Context, workItem, operation, text string) error {
	repository := issue.reference.Repository
	github, number := issue.coordinator.config.GitHub, int(issue.reference.Issue.Number)
	developer, err := issue.coordinator.developerLogin(ctx)
	if err != nil {
		return err
	}
	comments, err := github.ListIssueComments(ctx, issue.credential, repository.Owner, repository.Name, number)
	if err != nil {
		return fmt.Errorf("read the Issue comments: %w", err)
	}
	for _, comment := range comments {
		if strings.EqualFold(comment.User.Login, developer) && slices.ContainsFunc(githubapi.ParseMarkers(comment.Body), func(marker githubapi.Marker) bool {
			return marker.WorkflowID == workItem && marker.OperationID == operation
		}) {
			return nil
		}
	}
	marker, err := githubapi.RenderMarker(githubapi.Marker{WorkflowID: workItem, OperationID: operation})
	if err != nil {
		return err
	}
	if _, err := github.CreateIssueComment(ctx, issue.credential, repository.Owner, repository.Name, number, githubapi.CommentRequest{Body: text, Marker: marker}); err != nil {
		return fmt.Errorf("comment on the Issue: %w", err)
	}
	return nil
}

// stopTurn requests the cancellation of the unfinished Turn of an activation
// that a Human Handoff, or the closure of its Issue (Q12), ended (V5 r1 D5). The platform stops it, or publishes
// its cancelled result at once when its execution was never claimed; its
// result, when consumed, finishes the activation's stopping. A request the
// platform does not know runs no Turn, so the activation stops at once,
// unless a submission of it is still in flight, which the platform may yet
// accept: the stop then tries again (V5 r3 F1).
func (coordinator *Coordinator) stopTurn(ctx context.Context, workItem string, effect repository.Effect) error {
	_, err := coordinator.config.Turns.Cancel(ctx, effect.Value)
	if errors.Is(err, turnexecution.ErrTurnRequestInvalid) {
		return coordinator.finishUnsubmittedStopping(ctx, workItem, effect)
	}
	if err != nil {
		return fmt.Errorf("stop Turn request %s: %w", effect.Value, err)
	}
	return nil
}

// finishUnsubmittedStopping clears the stopping mark of the activation of
// stop, whose Turn request the platform does not know, once no submission
// of it can still be accepted: none is PENDING under a claim that holds
// (V5 r3 F1).
func (coordinator *Coordinator) finishUnsubmittedStopping(ctx context.Context, workItem string, stop repository.Effect) error {
	item, err := coordinator.config.Repositories.WorkItems.Get(ctx, workItem)
	if err != nil {
		return fmt.Errorf("read Work Item %s: %w", workItem, err)
	}
	if item.SubmissionInFlight(stop, coordinator.config.Now()) {
		return fmt.Errorf("stop Turn request %s: its submission is still in flight", stop.Value)
	}
	return coordinator.finishStopping(ctx, workItem, stop.Value)
}

// finishStopping clears the stopping mark of the ended activation whose
// Turn request is requestID: its Turn is finished.
func (coordinator *Coordinator) finishStopping(ctx context.Context, workItem, requestID string) error {
	for range staleRetries {
		item, err := coordinator.config.Repositories.WorkItems.Get(ctx, workItem)
		if err != nil {
			return fmt.Errorf("read Work Item %s: %w", workItem, err)
		}
		activation := stoppingActivation(&item, requestID)
		if activation == nil {
			return nil
		}
		activation.Stopping = false
		if _, err := coordinator.config.Repositories.WorkItems.Save(ctx, item); errors.Is(err, repository.ErrStale) {
			continue
		} else if err != nil {
			return fmt.Errorf("finish stopping Turn request %s: %w", requestID, err)
		}
		return nil
	}
	return fmt.Errorf("finish stopping Turn request %s: %w", requestID, repository.ErrStale)
}

// stoppingActivation returns the stopping activation whose Turn request is
// requestID, if any.
func stoppingActivation(item *repository.WorkItem, requestID string) *repository.Activation {
	for attempt := range item.Attempts {
		for index := range item.Attempts[attempt].Activations {
			if activation := &item.Attempts[attempt].Activations[index]; activation.Stopping && activation.TurnRequestID == requestID {
				return activation
			}
		}
	}
	return nil
}

// unfinishedTurn reports whether a Turn of the Attempt that a Human Handoff
// ended is still being stopped (V5 r1 D5).
func unfinishedTurn(attempt repository.Attempt) bool {
	return slices.ContainsFunc(attempt.Activations, func(activation repository.Activation) bool { return activation.Stopping })
}

// retainParticipants schedules the Participant retention that the closure
// of the Work Item's Issue queued (Q12), with the collection deadline its
// effect records, under the effect's ID as the retention token, when it can
// succeed once the effects queued before it ended (retainable): otherwise
// it schedules nothing, which is no failure (V7 r3 P5).
func (coordinator *Coordinator) retainParticipants(ctx context.Context, item repository.WorkItem, effect repository.Effect) error {
	deadline, err := time.Parse(time.RFC3339Nano, effect.Value)
	if err != nil {
		return fmt.Errorf("%w: effect %s records no retention deadline: %w", errPermanent, effect.ID, err)
	}
	index := slices.IndexFunc(item.Effects, func(queued repository.Effect) bool { return queued.ID == effect.ID })
	if !retainable(item, item.Effects[:index]) {
		coordinator.config.Logger.InfoContext(ctx, "a closure's Participant retention scheduled nothing: a retention is live, or no Participant is",
			"work_item", item.ID, "effect", effect.ID)
		return nil
	}
	return coordinator.config.Retention.ScheduleRetention(ctx, item.ID, effect.ID, deadline)
}

// releaseRetention cancels the Work Item's scheduled Participant retention
// as the first effect of an Attempt after the first, so the cancellation
// takes effect only with the Attempt that committed (V5 r1 D7), before any
// of its Turns provisions an Agent Session. A Participant whose retained
// state the platform already collected can never run again: it retires,
// and the Attempt's activations that would run it, none of which was
// submitted yet, run its Agent Profile on a new Participant with a fresh
// Agent Session instead (decision 8 of the V5 tests). A failed cancellation
// is retried like any effect; one that fails for good hands the Attempt
// off, from which a resume tries again.
func (coordinator *Coordinator) releaseRetention(ctx context.Context, workItem string, effect repository.Effect) error {
	collected, err := coordinator.config.Retention.Reactivate(ctx, workItem)
	if err != nil {
		return fmt.Errorf("cancel the Participant retention of Work Item %s: %w", workItem, err)
	}
	for range staleRetries {
		item, err := coordinator.config.Repositories.WorkItems.Get(ctx, workItem)
		if err != nil {
			return fmt.Errorf("read Work Item %s: %w", workItem, err)
		}
		attempt := &item.Attempts[effect.Attempt-1]
		retired := false
		for index := range item.Participants {
			participant := &item.Participants[index]
			if participant.Retired || !slices.Contains(collected, participant.ID) {
				continue
			}
			participant.Retired, retired = true, true
			profile := participant.Profile
			for position := range attempt.Activations {
				activation := &attempt.Activations[position]
				if activation.State == repository.ActivationEnded || activation.Participant != item.Participants[index].ID {
					continue
				}
				if activation.Capabilities != nil {
					return fmt.Errorf("%w: activation %s already runs Participant %s, whose retained state the platform collected", errPermanent, activation.ID, activation.Participant)
				}
				activation.Participant = participantFor(&item, profile).ID
			}
		}
		if !retired {
			return nil
		}
		if _, err := coordinator.config.Repositories.WorkItems.Save(ctx, item); errors.Is(err, repository.ErrStale) {
			continue
		} else if err != nil {
			return fmt.Errorf("retire the collected Participants of Work Item %s: %w", workItem, err)
		}
		return nil
	}
	return fmt.Errorf("retire the collected Participants of Work Item %s: %w", workItem, repository.ErrStale)
}
