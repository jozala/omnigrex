package repositorytest

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

var writtenAt = time.Date(2026, 9, 1, 13, 0, 0, 0, time.UTC)

// commentEntry is the entry of the comment id with text, as it was at the
// second after it was written.
func commentEntry(id int64, text string, second int) repository.Entry {
	return repository.Entry{
		Kind: repository.EntryMessage, Author: repository.Person{Kind: repository.PersonGitHubUser, Name: "alice", ExternalID: "4101"},
		At: writtenAt, Text: text, CommentID: id, URL: "https://example.test/comment", Updated: writtenAt.Add(time.Duration(second) * time.Second),
	}
}

func edited(entry repository.Entry) repository.Entry {
	entry.Edited = true
	return entry
}

func deleted(entry repository.Entry) repository.Entry {
	entry.Text, entry.Deleted = "", true
	return entry
}

// reviewEntry is the entry of a Review that alice gave on the Code Host.
func reviewEntry(operation, text string) repository.Entry {
	return repository.Entry{
		Kind: repository.EntryReview, Author: repository.Person{Kind: repository.PersonGitHubUser, Name: "alice", ExternalID: "4101"},
		At: writtenAt, Text: text, Operation: operation, URL: "https://example.test/review", ChangeProposal: 12,
		Review: &repository.Review{Verdict: definition.ReviewChangesRequested, Commit: "abc123", Comments: []repository.InlineComment{
			{Path: "docs/\"greeting\".md", StartLine: 12, Line: 17, Side: repository.ReviewSideRight, Text: "One <b>sentence</b>.\nPlease."},
			{Path: "greeting.md", StartLine: 20, StartSide: repository.ReviewSideLeft, Line: 3, Side: repository.ReviewSideRight, Text: "Why this change?"},
			{Path: "former.md", Side: repository.ReviewSideLeft, Text: "Keep this file."},
		}},
	}
}

func record(t *testing.T, repositories repository.Repositories, workItem string, entries ...repository.Entry) {
	t.Helper()
	for _, entry := range entries {
		if _, err := repositories.Conversation.Record(t.Context(), workItem, entry); err != nil {
			t.Fatalf("Record(%+v) error = %v", entry, err)
		}
	}
}

func conversation(t *testing.T, repositories repository.Repositories, workItem string) []repository.Entry {
	t.Helper()
	entries, err := repositories.Conversation.List(t.Context(), workItem)
	if err != nil {
		t.Fatal(err)
	}
	for index, entry := range entries {
		if entry.Position != int64(index+1) {
			t.Fatalf("entry %d has the position %d", index, entry.Position)
		}
	}
	return entries
}

func kinds(entries []repository.Entry) []repository.EntryKind {
	var found []repository.EntryKind
	for _, entry := range entries {
		found = append(found, entry.Kind)
	}
	return found
}

// RunConversation runs the conformance tests of Conversation (M8 slice S2,
// UI-Q5 to Q7), and of the entries and text revisions that a change of a
// Work Item appends.
func RunConversation(t *testing.T, open Open) {
	t.Run("RecordAppendsInOrderAndOnce", func(t *testing.T) {
		repositories := open(t)
		item := create(t, repositories, "work-item-1")
		create(t, repositories, "work-item-2")
		refusal := repository.Entry{Kind: repository.EntryRefusal, Author: repository.OmnigrexPerson, At: writtenAt, Text: "Not started.", Operation: "refused-1"}
		message := refusal
		message.Kind, message.Text = repository.EntryMessage, "Working on it."
		message.Author = repository.Person{Kind: repository.PersonAgent, Name: "developer"}
		comment := commentEntry(7, "Please greet.", 0)
		comment.ChangeProposal, comment.Backfilled = 12, true
		want := []repository.Entry{comment, refusal, message}
		record(t, repositories, item.ID, want...)
		record(t, repositories, item.ID, want...)
		for index := range want {
			want[index].Position = int64(index + 1)
		}
		if got := conversation(t, repositories, item.ID); !slices.Equal(got, want) {
			t.Errorf("List() = %+v, want %+v", got, want)
		}
		if got := conversation(t, repositories, "work-item-2"); len(got) != 0 {
			t.Errorf("List() of another Work Item = %+v, want none", got)
		}
	})
	t.Run("RecordRejectsAnInvalidEntryAndAnUnknownWorkItem", func(t *testing.T) {
		repositories := open(t)
		item := create(t, repositories, "work-item-1")
		if _, err := repositories.Conversation.Record(t.Context(), "unknown", commentEntry(7, "Hello", 0)); !errors.Is(err, repository.ErrNotFound) {
			t.Errorf("Record() in an unknown Work Item error = %v, want ErrNotFound", err)
		}
		for name, change := range map[string]func(*repository.Entry){
			"no author":                   func(entry *repository.Entry) { entry.Author = repository.Person{} },
			"no time":                     func(entry *repository.Entry) { entry.At = time.Time{} },
			"unknown kind":                func(entry *repository.Entry) { entry.Kind = "NOTE" },
			"no comment and no operation": func(entry *repository.Entry) { entry.CommentID = 0 },
			"no link to the comment":      func(entry *repository.Entry) { entry.URL = "" },
			"a deleted comment's text":    func(entry *repository.Entry) { entry.Deleted = true },
			"a NUL character":             func(entry *repository.Entry) { entry.Text = "a\x00b" },
			"an answer without its input": func(entry *repository.Entry) { entry.Kind = repository.EntryAnswer },
			"a copied Stage output": func(entry *repository.Entry) {
				entry.Kind, entry.Activation = repository.EntryStageOutput, "activation-1"
			},
		} {
			entry := commentEntry(7, "Hello", 0)
			change(&entry)
			if _, err := repositories.Conversation.Record(t.Context(), item.ID, entry); !errors.Is(err, repository.ErrInvalid) {
				t.Errorf("%s: Record() error = %v, want ErrInvalid", name, err)
			}
		}
	})
	// The deliveries of a comment arrive in any order and more than once
	// (UI-Q6): the entry ends with the comment's last text, and no text that
	// was withdrawn comes back.
	created, first, last, gone := commentEntry(7, "Original", 0), edited(commentEntry(7, "First", 1)), edited(commentEntry(7, "Last", 2)), deleted(commentEntry(7, "", 3))
	for _, tc := range []struct {
		name            string
		deliveries      []repository.Entry
		text            string
		edited, deleted bool
	}{
		{"Created", []repository.Entry{created, created}, "Original", false, false},
		{"Edited", []repository.Entry{created, first, last, first, created}, "Last", true, false},
		{"EditedBeforeItsCreation", []repository.Entry{last, first, created}, "Last", true, false},
		{"EditedWithinOneSecond", []repository.Entry{created, edited(commentEntry(7, "Quick", 0)), created}, "Quick", true, false},
		{"ReadAgainAfterAnEdit", []repository.Entry{created, commentEntry(7, "Read again", 1), created}, "Read again", true, false},
		{"Deleted", []repository.Entry{created, last, gone, last, created}, "", true, true},
		{"DeletedBeforeItsCreation", []repository.Entry{gone, created, last}, "", false, true},
	} {
		t.Run("AComment"+tc.name, func(t *testing.T) {
			repositories := open(t)
			item := create(t, repositories, "work-item-1")
			record(t, repositories, item.ID, commentEntry(6, "Before", 0), tc.deliveries[0], commentEntry(8, "After", 0))
			record(t, repositories, item.ID, tc.deliveries[1:]...)
			entries := conversation(t, repositories, item.ID)
			if len(entries) != 3 {
				t.Fatalf("List() = %+v, want 3 entries", entries)
			}
			if got := entries[1]; got.CommentID != 7 || got.Text != tc.text || got.Edited != tc.edited || got.Deleted != tc.deleted {
				t.Errorf("entry = %+v, want text %q, edited %t, deleted %t", got, tc.text, tc.edited, tc.deleted)
			}
		})
	}
	t.Run("ACommentFindsItsWorkItem", func(t *testing.T) {
		repositories := open(t)
		item := create(t, repositories, "work-item-1")
		record(t, repositories, create(t, repositories, "work-item-2").ID, commentEntry(8, "Hello", 0))
		record(t, repositories, item.ID, commentEntry(7, "Hello", 0),
			repository.Entry{Kind: repository.EntryRefusal, Author: repository.OmnigrexPerson, At: writtenAt, Text: "Not started.", Operation: "refused-1"})
		if id, err := repositories.Conversation.WithComment(t.Context(), 7); err != nil || id != item.ID {
			t.Errorf("WithComment(7) = (%q, %v), want %q", id, err, item.ID)
		}
		for _, comment := range []int64{0, 9} {
			if id, err := repositories.Conversation.WithComment(t.Context(), comment); !errors.Is(err, repository.ErrNotFound) {
				t.Errorf("WithComment(%d) = (%q, %v), want ErrNotFound", comment, id, err)
			}
		}
	})
	t.Run("ACommentBecomesTheInputItGave", func(t *testing.T) {
		repositories := open(t)
		item := create(t, repositories, "work-item-1")
		answer := commentEntry(7, "", 0)
		answer.Kind, answer.Input, answer.Operation = repository.EntryAnswer, "A1", "1"
		record(t, repositories, item.ID, commentEntry(7, "/omnigrex answer R1 Hello", 0), answer, answer, commentEntry(7, "/omnigrex answer R1 Hello", 0))
		entries := conversation(t, repositories, item.ID)
		if len(entries) != 1 || entries[0].Kind != repository.EntryAnswer || entries[0].Input != "A1" || entries[0].Operation != "1" || entries[0].Text != "" {
			t.Fatalf("List() = %+v, want one answer that references its input", entries)
		}
		record(t, repositories, item.ID, edited(commentEntry(7, "/omnigrex answer R1 Bye", 1)))
		if got := conversation(t, repositories, item.ID)[0]; got.Kind != repository.EntryAnswer || got.Text != "/omnigrex answer R1 Bye" || !got.Edited {
			t.Errorf("entry of an edited answer = %+v, want its current text", got)
		}
	})
	t.Run("ACommentEditedBeforeItsInputWasAcceptedKeepsItsCurrentText", func(t *testing.T) {
		repositories := open(t)
		item := create(t, repositories, "work-item-1")
		answer := commentEntry(7, "", 0)
		answer.Kind, answer.Input, answer.Operation = repository.EntryAnswer, "A1", "1"
		record(t, repositories, item.ID, edited(commentEntry(7, "/omnigrex answer R1 Bye", 1)), commentEntry(7, "/omnigrex answer R1 Hello", 0), answer)
		if entries := conversation(t, repositories, item.ID); len(entries) != 1 || entries[0].Kind != repository.EntryAnswer || entries[0].Input != "A1" ||
			entries[0].Text != "/omnigrex answer R1 Bye" || !entries[0].Edited {
			t.Errorf("List() = %+v, want one answer with the current text of its comment", entries)
		}
	})
	t.Run("AReviewKeepsWhatItJudged", func(t *testing.T) {
		repositories := open(t)
		item := create(t, repositories, "work-item-1")
		submitted, repeated := reviewEntry("review-1", "Please greet."), reviewEntry("review-1", "Another text.")
		repeated.Author, repeated.Review = repository.OmnigrexPerson, &repository.Review{Verdict: definition.ReviewApproved}
		without := reviewEntry("review-2", "")
		without.URL, without.ChangeProposal, without.Activation, without.Review = "", 0, "activation-1", &repository.Review{Verdict: definition.ReviewCommented}
		// Another kind may have the same operation.
		message := repository.Entry{Kind: repository.EntryMessage, Author: repository.OmnigrexPerson, At: writtenAt, Text: "Posted.", Operation: "review-1"}
		record(t, repositories, item.ID, submitted, repeated, without, message)
		want := []repository.Entry{submitted, without, message}
		for index := range want {
			want[index].Position = int64(index + 1)
		}
		if got := conversation(t, repositories, item.ID); !reflect.DeepEqual(got, want) {
			t.Errorf("List() = %+v, want %+v", got, want)
		}
	})
	t.Run("AnEditedReviewChangesItsTextAlone", func(t *testing.T) {
		repositories := open(t)
		item := create(t, repositories, "work-item-1")
		submitted, change := reviewEntry("review-1", "Please greet."), edited(reviewEntry("review-1", "Please greet them."))
		change.Review = &repository.Review{Verdict: definition.ReviewApproved, Commit: "def456"}
		unchanged := edited(submitted)
		record(t, repositories, item.ID, submitted, unchanged)
		submitted.Position = 1
		if got := conversation(t, repositories, item.ID); !reflect.DeepEqual(got, []repository.Entry{submitted}) {
			t.Errorf("List() after an edit that left the text = %+v, want %+v", got, submitted)
		}
		record(t, repositories, item.ID, change, change, reviewEntry("review-1", "Please greet."))
		submitted.Text, submitted.Edited = "Please greet them.", true
		if got := conversation(t, repositories, item.ID); !reflect.DeepEqual(got, []repository.Entry{submitted}) {
			t.Errorf("List() = %+v, want the new text and the verdict, commit, and inline comments as submitted: %+v", got, submitted)
		}
	})
	t.Run("RecordRejectsAnInvalidReview", func(t *testing.T) {
		repositories := open(t)
		item := create(t, repositories, "work-item-1")
		for name, change := range map[string]func(*repository.Entry){
			"a Review that judged nothing":     func(entry *repository.Entry) { entry.Review = nil },
			"a message with a verdict":         func(entry *repository.Entry) { entry.Kind = repository.EntryMessage },
			"an unknown verdict":               func(entry *repository.Entry) { entry.Review.Verdict = "dismissed" },
			"no operation":                     func(entry *repository.Entry) { entry.Operation = "" },
			"a Review that is a comment":       func(entry *repository.Entry) { entry.CommentID, entry.Updated = 7, writtenAt },
			"an inline comment on no file":     func(entry *repository.Entry) { entry.Review.Comments[0].Path = "" },
			"an inline comment on no side":     func(entry *repository.Entry) { entry.Review.Comments[0].Side = "" },
			"an inline comment without a text": func(entry *repository.Entry) { entry.Review.Comments[0].Text = " \n" },
			"a line without its start":         func(entry *repository.Entry) { entry.Review.Comments[0].StartLine = 0 },
			"a start without its line":         func(entry *repository.Entry) { entry.Review.Comments[0].Line = 0 },
			"a start after its line":           func(entry *repository.Entry) { entry.Review.Comments[0].StartLine = 18 },
			"a negative line":                  func(entry *repository.Entry) { entry.Review.Comments[1].StartLine = -1 },
			"a range from no side":             func(entry *repository.Entry) { entry.Review.Comments[1].StartSide = "MIDDLE" },
			"a start on another side for a file": func(entry *repository.Entry) {
				entry.Review.Comments[2].StartSide = repository.ReviewSideRight
			},
			"a start side that says nothing": func(entry *repository.Entry) {
				entry.Review.Comments[1].StartSide = repository.ReviewSideRight
			},
			"a NUL character in an inline comment": func(entry *repository.Entry) { entry.Review.Comments[0].Text = "a\x00b" },
		} {
			entry := reviewEntry("review-1", "Hello")
			change(&entry)
			if _, err := repositories.Conversation.Record(t.Context(), item.ID, entry); !errors.Is(err, repository.ErrInvalid) {
				t.Errorf("%s: Record() error = %v, want ErrInvalid", name, err)
			}
		}
	})
	t.Run("AWorkItemsWritesAppendTheirEntries", func(t *testing.T) {
		repositories := open(t)
		create(t, repositories, "work-item-0")
		item := newWorkItem("work-item-1", "x")
		item.Entries = []repository.Entry{commentEntry(7, "Backfilled", 0)}
		stored, err := repositories.WorkItems.Create(t.Context(), item)
		if err != nil || len(stored.Entries) != 0 {
			t.Fatalf("Create() = (entries %+v, %v), want none returned", stored.Entries, err)
		}
		stored = activeAttempt(repositories, t, stored)
		stored.Entries = []repository.Entry{{Kind: repository.EntryHumanAction, Author: repository.OmnigrexPerson, At: writtenAt, Text: "closed", Operation: "delivery-1"}}
		stale := stored.Clone()
		stored = saved(t, repositories, stored)
		if _, err := repositories.WorkItems.Save(t.Context(), stale); !errors.Is(err, repository.ErrStale) {
			t.Fatalf("Save() of a stale revision error = %v, want ErrStale", err)
		}
		publishPlan(&stored.Attempts[0].Activations[0], "operation-1")
		stored = saved(t, repositories, stored)
		handOff(&stored, repository.HandoffNoOutcome)
		stored = saved(t, repositories, stored)
		saved(t, repositories, stored)
		entries := conversation(t, repositories, stored.ID)
		want := []repository.EntryKind{repository.EntryMessage, repository.EntryHumanAction, repository.EntryOutcome, repository.EntryStageOutput, repository.EntryHandoff}
		if !slices.Equal(kinds(entries), want) {
			t.Fatalf("kinds = %v, want %v", kinds(entries), want)
		}
		output := entries[3]
		declared, found := stored.Declaration(output.Operation)
		if !found || output.Activation != "activation-1" || output.Text != "" || declared.Output == "" || declared.PlanRevision != 1 {
			t.Errorf("Stage output entry = %+v, which references %+v, want the plan revision", output, declared)
		}
		if handoff := entries[4]; handoff.Attempt != 1 || handoff.Author != repository.OmnigrexPerson {
			t.Errorf("handoff entry = %+v, want Omnigrex's notice of Attempt 1", handoff)
		}
	})
	t.Run("AWaitKeepsTheEntriesOfItsDeclaration", func(t *testing.T) {
		repositories := open(t)
		item := waiting(repositories, t, create(t, repositories, "work-item-1"))
		entries := conversation(t, repositories, item.ID)
		if !slices.Equal(kinds(entries), []repository.EntryKind{repository.EntryOutcome}) {
			t.Fatalf("kinds = %v, want one outcome", kinds(entries))
		}
		if declared, found := item.Declaration(entries[0].Operation); !found || declared.Summary == "" {
			t.Errorf("Declaration(%q) = (%+v, %t), want the summary of the wait", entries[0].Operation, declared, found)
		}
	})
	t.Run("SaveAppendsRevisionsOfTheTexts", func(t *testing.T) {
		repositories := open(t)
		item := create(t, repositories, "work-item-1")
		item.Texts = append(item.Texts, repository.TextRevision{
			Title: "Add a farewell", Author: repository.Person{Kind: repository.PersonGitHubUser, Name: "bob", ExternalID: "4102"}, At: writtenAt, Updated: writtenAt,
		})
		item = saved(t, repositories, item)
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantWorkItem(t, "Get()", got, item)
		item.Texts = item.Texts[:1]
		if _, err := repositories.WorkItems.Save(t.Context(), item); !errors.Is(err, repository.ErrInvalid) {
			t.Errorf("Save() that removes a revision error = %v, want ErrInvalid", err)
		}
	})
	t.Run("ShowTextsReturnsWhatTheTurnBeforeWasShown", func(t *testing.T) {
		repositories := open(t)
		item := create(t, repositories, "work-item-1")
		for _, step := range []struct {
			request          string
			revision, before int
		}{{"turn-1", 1, 0}, {"turn-1", 2, 0}, {"turn-2", 3, 2}, {"turn-2", 3, 2}, {"turn-3", 3, 3}} {
			if before, err := repositories.Conversation.ShowTexts(t.Context(), item.ID, step.request, step.revision); err != nil || before != step.before {
				t.Errorf("ShowTexts(%s, %d) = (%d, %v), want %d", step.request, step.revision, before, err, step.before)
			}
		}
		if _, err := repositories.Conversation.ShowTexts(t.Context(), "unknown", "turn-1", 1); !errors.Is(err, repository.ErrNotFound) {
			t.Errorf("ShowTexts() of an unknown Work Item error = %v, want ErrNotFound", err)
		}
	})
}
