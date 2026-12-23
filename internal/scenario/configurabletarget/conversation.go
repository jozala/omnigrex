package configurabletarget

import (
	"context"
	"fmt"
	"strconv"
	"strings"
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

// entryKinds are the kinds of the acceptance scenarios by the stored kind.
// A message is its author's: see entryKind.
var entryKinds = map[repository.EntryKind]EntryKind{
	repository.EntryAnswer:      "answer",
	repository.EntryAmendment:   "amendment",
	repository.EntrySteering:    "steering",
	repository.EntryHumanAction: "human action",
	repository.EntryQuestions:   "question round",
	repository.EntryOutcome:     "outcome summary",
	repository.EntryStageOutput: EntryStageOutput,
	repository.EntryHandoff:     "Human Handoff notice",
	repository.EntryRefusal:     "refusal",
	repository.EntryReview:      EntryReview,
}

// messageKinds are the kinds of a message by the kind of its author.
var messageKinds = map[repository.PersonKind]EntryKind{
	repository.PersonOmnigrexUser: EntryHumanMessage,
	repository.PersonGitHubUser:   EntryHumanMessage,
	repository.PersonAgent:        EntryAgentMessage,
	repository.PersonOmnigrex:     "Omnigrex message",
	repository.PersonBot:          "bot message",
}

// Conversation reads the stored conversation of the Work Item reference,
// such as W-1, in the order of its positions, deleted entries included. It
// is the one conversation query of the M8 S2 acceptance scenarios
// (m8_s2_test.go), over the repositories of either binding.
func Conversation(ctx context.Context, repositories repository.Repositories, reference string) ([]ConversationEntry, error) {
	stored, err := storedConversation(ctx, repositories, reference)
	if err != nil {
		return nil, err
	}
	entries := make([]ConversationEntry, 0, len(stored))
	for _, entry := range stored {
		entries = append(entries, conversationEntry(entry))
	}
	return entries, nil
}

func storedConversation(ctx context.Context, repositories repository.Repositories, reference string) ([]repository.Entry, error) {
	id, err := workItemOf(ctx, repositories.WorkItems, reference)
	if err != nil {
		return nil, err
	}
	return repositories.Conversation.List(ctx, id)
}

// workItemOf is the ID of the Work Item reference, such as W-1.
func workItemOf(ctx context.Context, workItems repository.WorkItems, reference string) (string, error) {
	number, err := strconv.ParseInt(strings.TrimPrefix(reference, "W-"), 10, 64)
	if err != nil {
		return "", fmt.Errorf("the Work Item reference %q: %w", reference, err)
	}
	return workItems.Numbered(ctx, number)
}

func conversationEntry(entry repository.Entry) ConversationEntry {
	kind := entryKinds[entry.Kind]
	if entry.Kind == repository.EntryMessage {
		kind = messageKinds[entry.Author.Kind]
	}
	return ConversationEntry{
		Position: entry.Position, Kind: kind, At: entry.At, Text: entry.Text, Activation: entry.Activation,
		Author:    Person{Kind: personKinds[entry.Author.Kind], Name: entry.Author.Name, ExternalID: entry.Author.ExternalID},
		CommentID: entry.CommentID, URL: entry.URL, Edited: entry.Edited, Deleted: entry.Deleted,
	}
}
