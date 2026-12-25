package coordinator

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// codeHostReads are the reads of a Work Item for a person who acts on it (UI-Q41).
// They reach the Code Host only when a rule needs it, so what Omnigrex decides
// alone works without it, and each of their errors is a codeHostFailure. Once the
// Code Host cannot be reached, or Omnigrex is not installed there, no further read
// tries it.
type codeHostReads struct {
	open func() (integration.Reads, error)
	// explain is why a read failed with err, if there is more to say of it than err,
	// and reached learns that the first one did not.
	explain func(err error) error
	reached func()
	opened  integration.Reads
	away    error
}

// readsWhenNeeded are the reads of item's subject.
func (coordinator *Coordinator) readsWhenNeeded(ctx context.Context, item repository.WorkItem) integration.Reads {
	return coordinator.readsOf(ctx, coordinator.referenceOf(item))
}

// readsForPerson are the reads of subject for a person, who learns when Omnigrex is
// not installed on its repository any more: that failure is a refusal, too
// (unlessInstalled). A read that succeeds corrects the stored list (reached).
func (coordinator *Coordinator) readsForPerson(ctx context.Context, subject integration.WorkItemReference) integration.Reads {
	reads := coordinator.readsOf(ctx, subject)
	reads.explain = func(err error) error { return coordinator.unlessInstalled(ctx, subject.Repository, err) }
	reads.reached = func() { coordinator.reached(ctx, subject.Repository) }
	return reads
}

func (coordinator *Coordinator) readsOf(ctx context.Context, subject integration.WorkItemReference) *codeHostReads {
	return &codeHostReads{open: func() (integration.Reads, error) { return coordinator.reads(ctx, "", subject) }}
}

// codeHostFailure is that the Code Host could not be read, in contrast to a failure
// of Omnigrex.
type codeHostFailure struct{ error }

func (failure codeHostFailure) Unwrap() error { return failure.error }

// NeedsAccess reports whether err is that the Code Host did not let Omnigrex read
// something, which lasts until somebody acts, in contrast to an outage
// (integration.Unreachable) and to a failure of Omnigrex.
func NeedsAccess(err error) bool {
	var failure codeHostFailure
	return errors.As(err, &failure) && !integration.Unreachable(err)
}

// unread is why something is not possible or not known, for a person to read, when
// err is that the Code Host could not be read: consequence completes the sentence.
// Only an outage passes, so for another failure nobody is told to try again.
func unread(err error, consequence string) (string, bool) {
	var failure codeHostFailure
	var refused notAdmitted
	switch {
	case !errors.As(err, &failure):
		return "", false
	case errors.As(err, &refused):
		return string(refused), true
	case integration.Unreachable(err):
		return "the Code Host cannot be reached now, " + consequence + ". Try again later.", true
	default:
		return "the Code Host cannot be read, " + consequence + ". Whoever runs Omnigrex has to check its access to the repository.", true
	}
}

// missing is unread for something that is missing on the page of item, and logs the
// failure. Neither a person who gave the request up makes one, nor a repository that
// Omnigrex is not installed on.
func (coordinator *Coordinator) missing(ctx context.Context, item repository.WorkItem, err error, consequence string) (string, bool) {
	reason, failed := unread(err, consequence)
	if refused := notAdmitted(""); failed && ctx.Err() == nil && !errors.As(err, &refused) {
		coordinator.config.Logger.WarnContext(ctx, "the Code Host cannot be read, so not everything that people can do with a Work Item is known", "work_item", item.ID, "error", err)
	}
	return reason, failed
}

func readCodeHost[Value any](reads *codeHostReads, read func(integration.Reads) (Value, error)) (Value, error) {
	var none Value
	if reads.away != nil {
		return none, reads.away
	}
	fail := func(err error) (Value, error) {
		if reads.explain != nil {
			err = reads.explain(err)
		}
		failure := codeHostFailure{err}
		if refused := notAdmitted(""); integration.Unreachable(err) || errors.As(err, &refused) {
			reads.away = failure
		}
		return none, failure
	}
	if reads.opened == nil {
		opened, err := reads.open()
		if err != nil {
			return fail(err)
		}
		reads.opened = opened
	}
	value, err := read(reads.opened)
	if err != nil {
		return fail(err)
	}
	if reads.reached != nil {
		reads.reached()
		reads.reached = nil
	}
	return value, nil
}

func (reads *codeHostReads) DefaultBranchCommit(ctx context.Context) (string, error) {
	return readCodeHost(reads, func(opened integration.Reads) (string, error) { return opened.DefaultBranchCommit(ctx) })
}

func (reads *codeHostReads) ListDirectoryFiles(ctx context.Context, directory, commitSHA string) ([]string, error) {
	return readCodeHost(reads, func(opened integration.Reads) ([]string, error) {
		return opened.ListDirectoryFiles(ctx, directory, commitSHA)
	})
}

func (reads *codeHostReads) FetchFile(ctx context.Context, path, commitSHA string) ([]byte, error) {
	return readCodeHost(reads, func(opened integration.Reads) ([]byte, error) { return opened.FetchFile(ctx, path, commitSHA) })
}

func (reads *codeHostReads) Open(ctx context.Context) (bool, error) {
	return readCodeHost(reads, func(opened integration.Reads) (bool, error) { return opened.Open(ctx) })
}

func (reads *codeHostReads) Texts(ctx context.Context) (bool, repository.TextRevision, error) {
	open := false
	texts, err := readCodeHost(reads, func(opened integration.Reads) (texts repository.TextRevision, err error) {
		open, texts, err = opened.Texts(ctx)
		return texts, err
	})
	return open, texts, err
}

func (reads *codeHostReads) Comments(ctx context.Context) ([]integration.Comment, error) {
	return readCodeHost(reads, func(opened integration.Reads) ([]integration.Comment, error) { return opened.Comments(ctx) })
}

func (reads *codeHostReads) ChangeProposal(ctx context.Context, reference json.RawMessage) (integration.ChangeProposal, error) {
	return readCodeHost(reads, func(opened integration.Reads) (integration.ChangeProposal, error) {
		return opened.ChangeProposal(ctx, reference)
	})
}

func (reads *codeHostReads) Branch(ctx context.Context) (integration.Branch, error) {
	return readCodeHost(reads, func(opened integration.Reads) (integration.Branch, error) { return opened.Branch(ctx) })
}

func (reads *codeHostReads) BranchHead(ctx context.Context) (string, error) {
	return readCodeHost(reads, func(opened integration.Reads) (string, error) { return opened.BranchHead(ctx) })
}
