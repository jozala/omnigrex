package memory

import (
	"context"
	"fmt"
	"slices"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// converse records entries in the conversation of workItem. Callers hold the
// mutex.
func (shared *store) converse(workItem string, entries []repository.Entry) {
	for _, entry := range entries {
		shared.recordEntry(workItem, entry)
	}
}

// recordEntry records one entry and returns it as stored. Callers hold the
// mutex.
func (shared *store) recordEntry(workItem string, entry repository.Entry) repository.Entry {
	stored := shared.conversations[workItem]
	index := slices.IndexFunc(stored, func(candidate repository.Entry) bool { return sameEntry(candidate, entry) })
	if index >= 0 {
		stored[index] = repository.MergeEntry(stored[index], entry)
		return stored[index]
	}
	entry.Position = int64(len(stored) + 1)
	shared.conversations[workItem] = append(stored, entry)
	return entry
}

type conversations struct{ store *store }

var _ repository.Conversation = conversations{}

func (conversations conversations) List(_ context.Context, workItem string) ([]repository.Entry, error) {
	conversations.store.mutex.Lock()
	defer conversations.store.mutex.Unlock()
	return slices.Clone(conversations.store.conversations[workItem]), nil
}

func (conversations conversations) Record(_ context.Context, workItem string, entry repository.Entry) (repository.Entry, error) {
	if err := repository.ValidateEntry(entry); err != nil {
		return repository.Entry{}, err
	}
	conversations.store.mutex.Lock()
	defer conversations.store.mutex.Unlock()
	if _, found := conversations.store.workItems[workItem]; !found {
		return repository.Entry{}, fmt.Errorf("Work Item %s: %w", workItem, repository.ErrNotFound)
	}
	return conversations.store.recordEntry(workItem, entry), nil
}

func (conversations conversations) WithComment(_ context.Context, comment int64) (string, error) {
	conversations.store.mutex.Lock()
	defer conversations.store.mutex.Unlock()
	for workItem, entries := range conversations.store.conversations {
		if slices.ContainsFunc(entries, func(entry repository.Entry) bool { return comment != 0 && entry.CommentID == comment }) {
			return workItem, nil
		}
	}
	return "", fmt.Errorf("the entry of the comment %d: %w", comment, repository.ErrNotFound)
}

func (conversations conversations) ShowTexts(_ context.Context, workItem, request string, revision int) (int, error) {
	conversations.store.mutex.Lock()
	defer conversations.store.mutex.Unlock()
	if _, found := conversations.store.workItems[workItem]; !found {
		return 0, fmt.Errorf("Work Item %s: %w", workItem, repository.ErrNotFound)
	}
	shown := conversations.store.shown[workItem].Show(request, revision)
	conversations.store.shown[workItem] = shown
	return shown.Before, nil
}

// sameEntry reports whether next is about the thing that stored records: the
// same comment, or the same operation in an entry of the same kind.
func sameEntry(stored, next repository.Entry) bool {
	if next.CommentID != 0 {
		return stored.CommentID == next.CommentID
	}
	return stored.Kind == next.Kind && stored.Operation == next.Operation
}
