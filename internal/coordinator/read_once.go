package coordinator

import (
	"context"
	"encoding/json"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
)

// readOnce are reads of a Work Item's subject that read each thing once, for one
// request of a person that asks the rules many questions, such as whether each
// Workflow can start: all answers are of one state then. It lives as long as the
// request, whose goroutine alone uses it. A failure is not kept.
type readOnce struct {
	integration.Reads
	known map[string]any
}

func readingOnce(reads integration.Reads) integration.Reads {
	return &readOnce{Reads: reads, known: map[string]any{}}
}

func once[Value any](reads *readOnce, what string, read func() (Value, error)) (Value, error) {
	if value, known := reads.known[what].(Value); known {
		return value, nil
	}
	value, err := read()
	if err == nil {
		reads.known[what] = value
	}
	return value, err
}

func (reads *readOnce) DefaultBranchCommit(ctx context.Context) (string, error) {
	return once(reads, "default branch", func() (string, error) { return reads.Reads.DefaultBranchCommit(ctx) })
}

func (reads *readOnce) ListDirectoryFiles(ctx context.Context, directory, commitSHA string) ([]string, error) {
	return once(reads, "directory "+commitSHA+":"+directory, func() ([]string, error) { return reads.Reads.ListDirectoryFiles(ctx, directory, commitSHA) })
}

func (reads *readOnce) FetchFile(ctx context.Context, path, commitSHA string) ([]byte, error) {
	return once(reads, "file "+commitSHA+":"+path, func() ([]byte, error) { return reads.Reads.FetchFile(ctx, path, commitSHA) })
}

func (reads *readOnce) ChangeProposal(ctx context.Context, reference json.RawMessage) (integration.ChangeProposal, error) {
	return once(reads, "Change Proposal "+string(reference), func() (integration.ChangeProposal, error) { return reads.Reads.ChangeProposal(ctx, reference) })
}

func (reads *readOnce) Branch(ctx context.Context) (integration.Branch, error) {
	return once(reads, "branch", func() (integration.Branch, error) { return reads.Reads.Branch(ctx) })
}
