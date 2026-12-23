package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// coordinatorConversation binds the conversations of the Work Items. Every
// write holds the lock of the Work Item's row, so the entries of a Work Item
// are recorded one after another.
type coordinatorConversation struct{ store *Store }

var _ repository.Conversation = coordinatorConversation{}

const entryColumns = `"position", kind, author_kind, author_name, author_external_id, written_at, text, operation, activation_id, attempt_number,
       round_id, input_id, comment_id, url, change_proposal, source_updated_at, backfilled, edited, deleted, review`

func scanEntry(row pgx.CollectableRow) (repository.Entry, error) {
	var entry repository.Entry
	var updated *time.Time
	err := row.Scan(&entry.Position, &entry.Kind, &entry.Author.Kind, &entry.Author.Name, &entry.Author.ExternalID, &entry.At, &entry.Text,
		&entry.Operation, &entry.Activation, &entry.Attempt, &entry.Round, &entry.Input, &entry.CommentID, &entry.URL, &entry.ChangeProposal,
		&updated, &entry.Backfilled, &entry.Edited, &entry.Deleted, &entry.Review)
	entry.At, entry.Updated = entry.At.UTC(), timeOrZero(updated).UTC()
	return entry, err
}

func (conversation coordinatorConversation) List(ctx context.Context, workItem string) ([]repository.Entry, error) {
	rows, err := conversation.store.pool.Query(ctx, `SELECT `+entryColumns+` FROM work_item_conversation WHERE work_item_id = $1 ORDER BY "position"`, workItem)
	if err != nil {
		return nil, fmt.Errorf("read the conversation of Work Item %s: %w", workItem, err)
	}
	entries, err := pgx.CollectRows(rows, scanEntry)
	if err != nil {
		return nil, fmt.Errorf("read the conversation of Work Item %s: %w", workItem, err)
	}
	return entries, nil
}

func (conversation coordinatorConversation) WithComment(ctx context.Context, comment int64) (string, error) {
	return coordinatorWorkItems{conversation.store}.find(ctx, fmt.Sprintf("the entry of the comment %d", comment),
		`SELECT work_item_id FROM work_item_conversation WHERE comment_id = $1 AND comment_id <> 0 LIMIT 1`, comment)
}

func (conversation coordinatorConversation) Record(ctx context.Context, workItem string, entry repository.Entry) (repository.Entry, error) {
	if err := repository.ValidateEntry(entry); err != nil {
		return repository.Entry{}, err
	}
	var stored repository.Entry
	err := conversation.locked(ctx, workItem, "conversation entry", func(tx pgx.Tx) error {
		var err error
		stored, err = recordEntryTx(ctx, tx, workItem, entry)
		return err
	})
	return stored, err
}

func (conversation coordinatorConversation) ShowTexts(ctx context.Context, workItem, request string, revision int) (int, error) {
	var shown repository.ShownTexts
	err := conversation.locked(ctx, workItem, "shown title and description", func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `
SELECT COALESCE(shown_request_id, ''), COALESCE(shown_revision, 0), COALESCE(shown_before, 0) FROM coordinator_work_items WHERE id = $1`, workItem).
			Scan(&shown.Request, &shown.Revision, &shown.Before); err != nil {
			return fmt.Errorf("read the texts shown of Work Item %s: %w", workItem, err)
		}
		shown = shown.Show(request, revision)
		if _, err := tx.Exec(ctx, `
UPDATE coordinator_work_items SET shown_request_id = $2, shown_revision = $3, shown_before = $4 WHERE id = $1`,
			workItem, shown.Request, shown.Revision, shown.Before); err != nil {
			return fmt.Errorf("store the texts shown of Work Item %s: %w", workItem, err)
		}
		return nil
	})
	return shown.Before, err
}

// locked runs write in a transaction that holds the lock of the row of
// workItem, and commits it.
func (conversation coordinatorConversation) locked(ctx context.Context, workItem, action string, write func(pgx.Tx) error) error {
	tx, err := conversation.store.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin %s: %w", action, err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var id string
	err = tx.QueryRow(ctx, `SELECT id FROM coordinator_work_items WHERE id = $1 FOR UPDATE`, workItem).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("Work Item %s: %w", workItem, repository.ErrNotFound)
	}
	if err != nil {
		return fmt.Errorf("lock Work Item %s: %w", workItem, err)
	}
	if err := write(tx); err != nil {
		return err
	}
	return commitCoordinatorTx(ctx, tx, action)
}

// recordEntryTx records entry in the conversation of workItem, whose row tx
// holds locked, and returns it as stored.
func recordEntryTx(ctx context.Context, tx pgx.Tx, workItem string, entry repository.Entry) (repository.Entry, error) {
	entry.At, entry.Updated = entry.At.UTC().Truncate(time.Microsecond), entry.Updated.UTC().Truncate(time.Microsecond)
	same, key := `kind = $2 AND operation = $3`, []any{workItem, string(entry.Kind), entry.Operation}
	if entry.CommentID != 0 {
		same, key = `comment_id = $2`, []any{workItem, entry.CommentID}
	}
	rows, err := tx.Query(ctx, `SELECT `+entryColumns+` FROM work_item_conversation WHERE work_item_id = $1 AND `+same, key...)
	if err != nil {
		return repository.Entry{}, fmt.Errorf("read an entry of the conversation of Work Item %s: %w", workItem, err)
	}
	stored, err := pgx.CollectExactlyOneRow(rows, scanEntry)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		if err := tx.QueryRow(ctx, `
INSERT INTO work_item_conversation (work_item_id, `+entryColumns+`)
SELECT $1, COALESCE(max("position"), 0) + 1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20
FROM work_item_conversation WHERE work_item_id = $1
RETURNING "position"`,
			workItem, string(entry.Kind), string(entry.Author.Kind), entry.Author.Name, entry.Author.ExternalID, entry.At, entry.Text, entry.Operation,
			entry.Activation, entry.Attempt, entry.Round, entry.Input, entry.CommentID, entry.URL, entry.ChangeProposal, optionalTime(entry.Updated),
			entry.Backfilled, entry.Edited, entry.Deleted, entry.Review).Scan(&entry.Position); err != nil {
			return repository.Entry{}, fmt.Errorf("append to the conversation of Work Item %s: %w", workItem, err)
		}
		return entry, nil
	case err != nil:
		return repository.Entry{}, fmt.Errorf("read an entry of the conversation of Work Item %s: %w", workItem, err)
	}
	merged := repository.MergeEntry(stored, entry)
	if merged == stored {
		return stored, nil
	}
	if _, err := tx.Exec(ctx, `
UPDATE work_item_conversation SET kind = $3, text = $4, operation = $5, input_id = $6, source_updated_at = $7, edited = $8, deleted = $9
WHERE work_item_id = $1 AND "position" = $2`,
		workItem, stored.Position, string(merged.Kind), merged.Text, merged.Operation, merged.Input, optionalTime(merged.Updated), merged.Edited, merged.Deleted); err != nil {
		return repository.Entry{}, fmt.Errorf("change an entry of the conversation of Work Item %s: %w", workItem, err)
	}
	return merged, nil
}
