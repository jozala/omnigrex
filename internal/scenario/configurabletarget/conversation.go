package configurabletarget

import (
	"context"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// ConversationEntry is one entry of the stored conversation of a Work Item
// (M8 slice S2; M8 plan section 2.2), as the acceptance scenarios read it
// where no effect shows it.
type ConversationEntry struct {
	// Position is the entry's place in the conversation. Later entries have
	// greater positions, and an entry never changes its own (UI-Q6).
	Position int64
	Kind     EntryKind
	Author   Person
	// At is the entry's time, which for a GitHub comment is when it was
	// written on GitHub.
	At time.Time
	// Text is the text that the entry itself holds, "" for an entry that
	// references the record that holds it (UI-Q7).
	Text string
	// Activation is the ID of the Stage activation that the entry
	// references for its text, "" for an entry that references none.
	Activation string
	// CommentID and URL are the ID and the link of the GitHub comment that
	// the entry came from, 0 and "" for an entry from elsewhere (UI-Q44).
	CommentID int64
	URL       string
	// Edited and Deleted mark an entry whose GitHub comment was edited or
	// deleted since it was ingested (UI-Q6).
	Edited, Deleted bool
}

// EntryKind is the kind of a ConversationEntry, one of those that UI-Q7
// lists. Only the kinds that a scenario names have a constant.
type EntryKind string

const (
	EntryHumanMessage EntryKind = "human message"
	EntryAgentMessage EntryKind = "agent message"
	// EntryStageOutput is a Stage output or plan revision.
	EntryStageOutput EntryKind = "Stage output"
)

// Conversation reads the stored conversation of the Work Item reference,
// such as W-1, in the order of its positions, deleted entries included. It
// is the one conversation query of the M8 S2 acceptance scenarios
// (m8_s2_test.go).
//
// Omnigrex stores no conversation yet, so it finds no entry. The
// implementation of S2 supplies the query over its own repositories, for
// the memory and the PostgreSQL binding alike.
func Conversation(context.Context, repository.Repositories, string) ([]ConversationEntry, error) {
	return nil, nil
}
