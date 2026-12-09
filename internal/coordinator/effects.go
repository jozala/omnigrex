package coordinator

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/githubsettings"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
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
	// maxRecordedError bounds the cause an effect records.
	maxRecordedError = 2000
)

// ProcessEffects runs the effects of at most one Work Item whose next effect
// is due, in queue order, and then continues at most maxResumed Work Items
// whose waiting activation was answered, and reports whether it found any.
// Every call makes progress on both, and a Work Item whose continuation
// fails never holds up another's effects or continuation: the failure is
// reported after the others ran. An effect that fails is recorded with its
// retry, or FAILED once its retries are exhausted, and is no error of the
// worker; only a repository failure is.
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
	answered, err := coordinator.config.Repositories.WorkItems.Answered(ctx, maxResumed)
	if err != nil {
		return found, errors.Join(append(failures, err)...)
	}
	for _, workItem := range answered {
		found = true
		if err := coordinator.resume(ctx, workItem); err != nil {
			failures = append(failures, err)
			continue
		}
		failures = append(failures, coordinator.drain(ctx, workItem))
	}
	return found, errors.Join(failures...)
}

// drain runs the Work Item's due effects in queue order until one fails,
// none is due, or the queue is empty. The binding and the result
// consumption drain the effects they queued at once, so the next Turn is
// submitted without waiting for the effect worker.
func (coordinator *Coordinator) drain(ctx context.Context, workItem string) error {
	for range maxDrainedEffects {
		ran, err := coordinator.runNextEffect(ctx, workItem)
		if err != nil || !ran {
			return err
		}
	}
	return nil
}

// runNextEffect claims the Work Item's next effect if it is due, runs it,
// and records its result. ran reports whether it took effect.
func (coordinator *Coordinator) runNextEffect(ctx context.Context, workItem string) (bool, error) {
	item, effect, claimed, err := coordinator.claimEffect(ctx, workItem)
	if err != nil || !claimed {
		return false, err
	}
	failure := coordinator.tryEffect(ctx, item, effect)
	if err := coordinator.finishEffect(ctx, workItem, effect, failure); err != nil {
		return false, err
	}
	return failure == nil, nil
}

// tryEffect runs one try of a claimed effect under a deadline that ends
// before the claim's lease does, measured on the coordinator's clock: a try
// that outlived its lease would run at the same time as the next claim of the
// effect by a concurrent drain.
func (coordinator *Coordinator) tryEffect(ctx context.Context, item repository.WorkItem, effect repository.Effect) error {
	left := effect.ClaimedUntil.Sub(coordinator.config.Now()) - effectLeaseMargin
	if left <= 0 {
		return fmt.Errorf("the claim of effect %s ended before its try started", effect.ID)
	}
	tryCtx, cancel := context.WithTimeout(ctx, left)
	defer cancel()
	return coordinator.runEffect(tryCtx, item, effect)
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
		if !item.EffectDue(now) {
			return repository.WorkItem{}, repository.Effect{}, false, nil
		}
		index, _ := item.NextEffect()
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
// with backoff, or FAILED once its tries are exhausted, which fails the
// Work Item closed (Q14). A claim that another drain took over after its
// lease records nothing.
func (coordinator *Coordinator) finishEffect(ctx context.Context, workItem string, claimed repository.Effect, failure error) error {
	for range staleRetries {
		item, err := coordinator.config.Repositories.WorkItems.Get(ctx, workItem)
		if err != nil {
			return fmt.Errorf("read Work Item %s: %w", workItem, err)
		}
		index := slices.IndexFunc(item.Effects, func(effect repository.Effect) bool { return effect.ID == claimed.ID })
		if index < 0 || item.Effects[index].State != repository.EffectPending || item.Effects[index].Tries != claimed.Tries {
			return nil
		}
		now := coordinator.config.Now()
		effect := &item.Effects[index]
		effect.ClaimedUntil = time.Time{}
		switch {
		case failure == nil:
			effect.State, effect.FinishedAt = repository.EffectDone, now
		case effect.Tries >= maxEffectTries:
			effect.State, effect.FinishedAt, effect.LastError = repository.EffectFailed, now, recordedError(failure)
		default:
			effect.NotBefore, effect.LastError = now.Add(firstEffectRetry<<(effect.Tries-1)), recordedError(failure)
		}
		_, err = coordinator.config.Repositories.WorkItems.Save(ctx, item)
		if errors.Is(err, repository.ErrStale) {
			continue
		}
		if err != nil {
			return fmt.Errorf("record the result of effect %s: %w", effect.ID, err)
		}
		if effect.State == repository.EffectFailed {
			coordinator.config.Logger.ErrorContext(ctx, "an effect of a Work Item exhausted its retries; the Work Item fails closed",
				"work_item", workItem, "effect", effect.ID, "kind", effect.Kind, "tries", effect.Tries, "error", effect.LastError)
		}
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
	case definition.ActionLabelAdd:
		return issue.addLabel(ctx, effect.Value)
	case definition.ActionLabelRemove:
		return issue.removeLabel(ctx, effect.Value)
	case definition.ActionComment:
		return issue.comment(ctx, item.ID, effect.ID, effect.Value)
	case effectProject:
		return coordinator.project(ctx, issue, item, effect.Attempt)
	case effectSubmitTurn:
		return coordinator.submit(ctx, credential, item, effect)
	}
	return fmt.Errorf("the effect kind %s is unknown", effect.Kind)
}

// project projects an Attempt of the Work Item on its Issue, level-based
// (Q19, decision 0069): while a Stage with a status label is active, the
// Issue has that label and no other Stage status label of the Definition,
// whoever added it; with no active Stage it has none; while an active
// activation waits for a human answer it has the waiting label, which is no
// Stage status label (decision 0069), and otherwise not; and once the
// Attempt is COMPLETED it has the completed label of the repository's GitHub
// settings at the Attempt's commit (Q28). Labels are matched as GitHub
// names them, in any case.
func (coordinator *Coordinator) project(ctx context.Context, issue issueOf, item repository.WorkItem, number int) error {
	attempt := item.Attempts[number-1]
	restored, err := coordinator.restore(ctx, attempt.Definition)
	if err != nil {
		return err
	}
	var desired labelNames
	managed := append(labelNames(restored.StatusLabels()), githubsettings.WaitingLabel)
	for _, activation := range attempt.Activations {
		if activation.State != repository.ActivationActive {
			continue
		}
		if stage, found := restored.Stage(activation.Stage); found && stage.StatusLabel() != "" {
			desired = append(desired, stage.StatusLabel())
		}
		if _, waiting := item.Waiting(activation.ID); waiting {
			desired = append(desired, githubsettings.WaitingLabel)
		}
	}
	if attempt.State == repository.AttemptCompleted {
		settings, err := coordinator.settings(ctx, issue.credential, issue.reference.Repository, attempt.SourceCommit)
		if err != nil {
			return err
		}
		desired = append(desired, settings.CompletedLabel)
		managed = append(managed, settings.CompletedLabel)
	}
	present, err := issue.labels(ctx)
	if err != nil {
		return err
	}
	for index, label := range managed {
		if _, seen := managed[:index].find(label); seen {
			continue
		}
		_, wanted := desired.find(label)
		name, found := present.find(label)
		switch {
		case wanted && !found:
			if err := issue.add(ctx, label); err != nil {
				return err
			}
		case !wanted && found:
			if err := issue.remove(ctx, name); err != nil {
				return err
			}
		}
	}
	return nil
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
