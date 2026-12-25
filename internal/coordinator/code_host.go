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
// Code Host cannot be reached, no further read waits for it.
type codeHostReads struct {
	open   func() (integration.Reads, error)
	opened integration.Reads
	away   error
}

// readsWhenNeeded are the reads of item's subject for a person.
func (coordinator *Coordinator) readsWhenNeeded(ctx context.Context, item repository.WorkItem) integration.Reads {
	return &codeHostReads{open: func() (integration.Reads, error) {
		return coordinator.reads(ctx, "", coordinator.referenceOf(item))
	}}
}

// codeHostFailure is that the Code Host could not be read, in contrast to a failure
// of Omnigrex.
type codeHostFailure struct{ error }

func (failure codeHostFailure) Unwrap() error { return failure.error }

// unread is why something is not possible or not known, for a person to read, when
// err is that the Code Host could not be read: consequence completes the sentence.
// Only an outage passes, so for another failure nobody is told to try again.
func unread(err error, consequence string) (string, bool) {
	var failure codeHostFailure
	switch {
	case !errors.As(err, &failure):
		return "", false
	case integration.Unreachable(err):
		return "the Code Host cannot be reached now, " + consequence + ". Try again later.", true
	default:
		return "the Code Host cannot be read, " + consequence + ". Whoever runs Omnigrex has to check its access to the repository.", true
	}
}

func readCodeHost[Value any](reads *codeHostReads, read func(integration.Reads) (Value, error)) (Value, error) {
	var none Value
	if reads.away != nil {
		return none, reads.away
	}
	fail := func(err error) (Value, error) {
		if integration.Unreachable(err) {
			reads.away = codeHostFailure{err}
		}
		return none, codeHostFailure{err}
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
