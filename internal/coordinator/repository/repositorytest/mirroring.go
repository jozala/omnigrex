package repositorytest

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// createUnlinked stores a Work Item without a Linked Issue that has an entry.
func createUnlinked(t *testing.T, repositories repository.Repositories, id string) repository.WorkItem {
	t.Helper()
	item := newWorkItem(id, "x")
	item.Issue = repository.LinkedIssue{}
	item.Entries = []repository.Entry{omnigrexEntry("before")}
	created, err := repositories.WorkItems.Create(t.Context(), item)
	if err != nil {
		t.Fatal(err)
	}
	return created
}

func omnigrexEntry(operation string) repository.Entry {
	return repository.Entry{
		Kind: repository.EntryMessage, Author: repository.Person{Kind: repository.PersonOmnigrexUser, Name: "Ann"}, At: writtenAt, Text: "Text of " + operation, Operation: operation,
	}
}

// dueLanes are the lanes due at at, each as its Work Item and lane.
func dueLanes(t *testing.T, repositories repository.Repositories, at time.Time) []string {
	t.Helper()
	lanes, err := repositories.Mirroring.Due(t.Context(), at, 10)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, lane := range lanes {
		names = append(names, lane.WorkItem+" "+string(lane.Lane))
	}
	return names
}

func wantLanesDue(t *testing.T, when string, repositories repository.Repositories, at time.Time, want ...string) {
	t.Helper()
	if got := dueLanes(t, repositories, at); !slices.Equal(got, append([]string{}, want...)) {
		t.Errorf("lanes due %s = %q, want %q", when, got, want)
	}
}

// lane returns one lane of workItem.
func lane(t *testing.T, repositories repository.Repositories, workItem string, name repository.MirrorLane) repository.MirrorJob {
	t.Helper()
	lanes, err := repositories.Mirroring.Lanes(t.Context(), workItem)
	if err != nil {
		t.Fatal(err)
	}
	index := slices.IndexFunc(lanes, func(lane repository.MirrorJob) bool { return lane.Lane == name })
	if index < 0 {
		t.Fatalf("Lanes(%s) = %+v, want the lane %s", workItem, lanes, name)
	}
	return lanes[index]
}

// RunMirroring runs the conformance tests of Mirroring and of the Mirror of a
// Work Item (M8 slice S3, UI-Q15, Q16, Q41).
func RunMirroring(t *testing.T, open Open) {
	now := writtenAt.Add(time.Hour)
	save := func(t *testing.T, repositories repository.Repositories, item repository.WorkItem) repository.WorkItem {
		t.Helper()
		saved, err := repositories.WorkItems.Save(t.Context(), item)
		if err != nil {
			t.Fatal(err)
		}
		return saved
	}
	t.Run("AWorkItemIsLinkedOnce", func(t *testing.T) {
		repositories := open(t)
		taken := createWithIssue(t, repositories, "work-item-1", 1)
		item := createUnlinked(t, repositories, "work-item-2")
		item.Issue = taken.Issue
		if _, err := repositories.WorkItems.Save(t.Context(), item); !errors.Is(err, repository.ErrExists) {
			t.Errorf("Save() with the Linked Issue of another Work Item error = %v, want ErrExists", err)
		}
		item.Issue = issueOf(2)
		item.Mirror = repository.Mirror{
			Changes: 1, Title: repository.MirroredText{Revision: 1, At: writtenAt}, Description: repository.MirroredText{Revision: 1, At: writtenAt.Add(time.Second)},
			LeftApart: true, Asked: writtenAt.Add(-time.Minute),
		}
		saved := save(t, repositories, item)
		if id, err := repositories.WorkItems.Linked(t.Context(), issueOf(2).ID); err != nil || id != item.ID {
			t.Errorf("Linked() = (%q, %v), want %q", id, err, item.ID)
		}
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil || got.Issue != item.Issue || got.Mirror != item.Mirror {
			t.Errorf("Get() = %+v with %+v (%v), want %+v with %+v", got.Issue, got.Mirror, err, item.Issue, item.Mirror)
		}
		for name, change := range map[string]func(*repository.WorkItem){
			"another Issue":                  func(item *repository.WorkItem) { item.Issue = issueOf(3) },
			"no Issue":                       func(item *repository.WorkItem) { item.Issue = repository.LinkedIssue{} },
			"fewer changes":                  func(item *repository.WorkItem) { item.Mirror.Changes-- },
			"a title that does not exist":    func(item *repository.WorkItem) { item.Mirror.Title.Revision = 2 },
			"a description before the first": func(item *repository.WorkItem) { item.Mirror.Description.Revision = -1 },
			"another time of asking":         func(item *repository.WorkItem) { item.Mirror.Asked = writtenAt },
		} {
			next := saved.Clone()
			change(&next)
			if _, err := repositories.WorkItems.Save(t.Context(), next); !errors.Is(err, repository.ErrInvalid) {
				t.Errorf("Save() with %s error = %v, want ErrInvalid", name, err)
			}
		}
	})
	t.Run("ARevisionKeepsItsSubmission", func(t *testing.T) {
		repositories := open(t)
		item := createWithIssue(t, repositories, "work-item-1", 1)
		edit := repository.TextRevision{Title: "Greet all", Author: repository.Person{Kind: repository.PersonOmnigrexUser, Name: "Ann", ExternalID: "ann"}, At: writtenAt, Operation: "edit:key-1"}
		item.Texts = append(item.Texts, edit)
		saved := save(t, repositories, item)
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil || !slices.Equal(got.Texts, item.Texts) {
			t.Errorf("Get() = %+v, %v, want %+v", got.Texts, err, item.Texts)
		}
		saved.Texts[1].Operation = "edit:key-2"
		if _, err := repositories.WorkItems.Save(t.Context(), saved); !errors.Is(err, repository.ErrInvalid) {
			t.Errorf("Save() with another submission of a revision error = %v, want ErrInvalid", err)
		}
	})
	t.Run("MirroringStartsAfterTheEntriesOfTheLink", func(t *testing.T) {
		repositories := open(t)
		item := createUnlinked(t, repositories, "work-item-1")
		if lanes, err := repositories.Mirroring.Lanes(t.Context(), item.ID); err != nil || !slices.Equal(lanes, []repository.MirrorJob{{WorkItem: item.ID, Lane: repository.MirrorReviews}}) {
			t.Errorf("Lanes() without a Linked Issue = (%+v, %v), want the one of its Reviews alone", lanes, err)
		}
		item.Issue, item.Entries = issueOf(1), []repository.Entry{omnigrexEntry("link")}
		item = save(t, repositories, item)
		if got := lane(t, repositories, item.ID, repository.MirrorConversation); got.Handled != 2 {
			t.Errorf("the conversation is handled up to %d, want up to the entry of the link, 2", got.Handled)
		}
		wantLanesDue(t, "after the link", repositories, now)
		record(t, repositories, item.ID, omnigrexEntry("after"))
		wantLanesDue(t, "after a new entry", repositories, now, "work-item-1 CONVERSATION")
		item.Mirror.Changes = 1
		save(t, repositories, item)
		wantLanesDue(t, "after a change", repositories, now, "work-item-1 CONVERSATION", "work-item-1 ISSUE")
		if got := lane(t, repositories, item.ID, repository.MirrorConversation); got.Handled != 2 {
			t.Errorf("a later write moved the conversation to %d, want it left at 2", got.Handled)
		}
	})
	t.Run("TheConversationWaitsForTheIssueThatWasAskedFor", func(t *testing.T) {
		repositories := open(t)
		item := createUnlinked(t, repositories, "work-item-1")
		item.Mirror.Asked, item.Mirror.Changes = writtenAt, 1
		item = save(t, repositories, item)
		record(t, repositories, item.ID, omnigrexEntry("after"))
		wantLanesDue(t, "without the Issue", repositories, now, "work-item-1 ISSUE")
		item.Issue = issueOf(1)
		save(t, repositories, item)
		wantLanesDue(t, "with the Issue", repositories, now, "work-item-1 CONVERSATION", "work-item-1 ISSUE")
		if got := lane(t, repositories, item.ID, repository.MirrorConversation); got.Handled != 1 {
			t.Errorf("the conversation is handled up to %d, want up to the entry before the Issue was asked for, 1", got.Handled)
		}
	})
	t.Run("AReviewOfAChangeProposalWaitsForNoIssue", func(t *testing.T) {
		repositories := open(t)
		item := createUnlinked(t, repositories, "work-item-1")
		review := func(operation string, by repository.PersonKind, proposal int64) repository.Entry {
			entry := omnigrexEntry(operation)
			entry.Kind, entry.Author.Kind, entry.ChangeProposal = repository.EntryReview, by, proposal
			entry.Review = &repository.Review{Verdict: definition.ReviewApproved}
			return entry
		}
		record(t, repositories, item.ID, omnigrexEntry("message"))
		record(t, repositories, item.ID, review("of no Change Proposal", repository.PersonOmnigrexUser, 0))
		record(t, repositories, item.ID, review("of an agent", repository.PersonAgent, 8))
		wantLanesDue(t, "without a Review to post", repositories, now)
		record(t, repositories, item.ID, review("to post", repository.PersonOmnigrexUser, 8))
		wantLanesDue(t, "with a Review to post", repositories, now, "work-item-1 REVIEWS")
		item.Issue = issueOf(1)
		save(t, repositories, item)
		if got := lane(t, repositories, item.ID, repository.MirrorReviews); got.Handled != 0 {
			t.Errorf("the link moved the Reviews to %d, want them left at 0", got.Handled)
		}
		wantLanesDue(t, "after the link", repositories, now, "work-item-1 REVIEWS")
		stored := lane(t, repositories, item.ID, repository.MirrorReviews)
		handled := stored
		handled.Handled = 5
		if err := repositories.Mirroring.Save(t.Context(), stored, handled); err != nil {
			t.Fatal(err)
		}
		wantLanesDue(t, "once the Review is posted", repositories, now)
	})
	t.Run("EachWorkItemHasItsOwnLanes", func(t *testing.T) {
		repositories := open(t)
		for index, id := range []string{"work-item-1", "work-item-2"} {
			createWithIssue(t, repositories, id, index+1)
		}
		for _, operation := range []string{"first", "second", "third"} {
			record(t, repositories, "work-item-2", omnigrexEntry(operation))
		}
		record(t, repositories, "work-item-1", omnigrexEntry("only"))
		asked := newWorkItem("work-item-3", "x")
		asked.Issue, asked.Mirror = repository.LinkedIssue{}, repository.Mirror{Asked: now}
		if _, err := repositories.WorkItems.Create(t.Context(), asked); err != nil {
			t.Fatal(err)
		}
		record(t, repositories, "work-item-3", omnigrexEntry("before its Issue"))
		stored := lane(t, repositories, "work-item-1", repository.MirrorConversation)
		handled := stored
		handled.Handled, handled.Failure, handled.FailedAt = 1, "GitHub is away", now
		if err := repositories.Mirroring.Save(t.Context(), stored, handled); err != nil {
			t.Fatal(err)
		}
		wantLanesDue(t, "once the first Work Item is handled", repositories, now, "work-item-2 CONVERSATION")
		for _, other := range []repository.MirrorJob{lane(t, repositories, "work-item-1", repository.MirrorIssue), lane(t, repositories, "work-item-2", repository.MirrorConversation)} {
			if other.Handled != 0 || other.Failure != "" {
				t.Errorf("another lane = %+v after one was saved, want it unchanged", other)
			}
		}
	})
	t.Run("AWorkItemIsCreatedWithWhatItsIssueHolds", func(t *testing.T) {
		repositories := open(t)
		precise := writtenAt.Add(1234567 * time.Nanosecond)
		item := newWorkItem("work-item-1", "x")
		item.Issue = issueOf(1)
		item.Mirror = repository.Mirror{
			Changes: 2, Title: repository.MirroredText{Revision: 1, At: precise}, Description: repository.MirroredText{Revision: 1, At: precise.Add(time.Second)},
			StateWaits: true, LeftApart: true, Asked: precise.Add(time.Minute),
		}
		created, err := repositories.WorkItems.Create(t.Context(), item)
		if err != nil {
			t.Fatal(err)
		}
		got, err := repositories.WorkItems.Get(t.Context(), item.ID)
		if err != nil || got.Mirror != created.Mirror {
			t.Errorf("Get() = %+v, %v, want what Create() returned, %+v", got.Mirror, err, created.Mirror)
		}
		if mirror := got.Mirror; mirror.Changes != 2 || !mirror.StateWaits || !mirror.LeftApart || mirror.Title.Revision != 1 || mirror.Description.Revision != 1 ||
			precise.Sub(mirror.Title.At) >= time.Microsecond || precise.Add(time.Second).Sub(mirror.Description.At) >= time.Microsecond || precise.Add(time.Minute).Sub(mirror.Asked) >= time.Microsecond {
			t.Errorf("Mirror = %+v, want %+v to the microsecond", mirror, item.Mirror)
		}
		wantLanesDue(t, "with changes from the start", repositories, now, "work-item-1 ISSUE")

		stored := lane(t, repositories, item.ID, repository.MirrorIssue)
		claimed := stored
		claimed.Tries, claimed.ClaimedUntil = 1, now.Add(1234567*time.Nanosecond)
		done := claimed
		done.Handled, done.Tries, done.ClaimedUntil = 2, 0, time.Time{}
		if err := errors.Join(repositories.Mirroring.Save(t.Context(), stored, claimed), repositories.Mirroring.Save(t.Context(), claimed, done)); err != nil {
			t.Errorf("Save() over a claim until a time between two microseconds = %v, want it to be the same claim", err)
		}
	})
	// Issues that are asked for at once are created in the order of their Work
	// Items (M8 slice S7), here against the order of their IDs.
	t.Run("LanesAreDueInTheOrderOfTheirWorkItems", func(t *testing.T) {
		repositories := open(t)
		for _, id := range []string{"work-item-2", "work-item-1"} {
			item := createUnlinked(t, repositories, id)
			item.Mirror = repository.Mirror{Changes: 1, Asked: now}
			save(t, repositories, item)
		}
		wantLanesDue(t, "after two creations", repositories, now, "work-item-2 ISSUE", "work-item-1 ISSUE")
	})
	t.Run("AClaimAndARetryHoldALaneBack", func(t *testing.T) {
		repositories := open(t)
		for index, id := range []string{"work-item-1", "work-item-2"} {
			item := createWithIssue(t, repositories, id, index+1)
			record(t, repositories, item.ID, omnigrexEntry("after"))
		}
		first := lane(t, repositories, "work-item-1", repository.MirrorConversation)
		claimed := first
		claimed.Tries, claimed.ClaimedUntil = 1, now.Add(time.Minute)
		if err := repositories.Mirroring.Save(t.Context(), first, claimed); err != nil {
			t.Fatal(err)
		}
		if err := repositories.Mirroring.Save(t.Context(), first, claimed); !errors.Is(err, repository.ErrStale) {
			t.Errorf("a second claim error = %v, want ErrStale", err)
		}
		for name, change := range map[string]func(*repository.MirrorJob){
			"another position": func(lane *repository.MirrorJob) { lane.Handled++ },
			"another try":      func(lane *repository.MirrorJob) { lane.Tries++ },
			"another claim":    func(lane *repository.MirrorJob) { lane.ClaimedUntil = now },
		} {
			stale := claimed
			change(&stale)
			if err := repositories.Mirroring.Save(t.Context(), stale, first); !errors.Is(err, repository.ErrStale) {
				t.Errorf("Save() over %s error = %v, want ErrStale", name, err)
			}
		}
		wantLanesDue(t, "beside a claim", repositories, now, "work-item-2 CONVERSATION")
		wantLanesDue(t, "after the claim", repositories, claimed.ClaimedUntil, "work-item-1 CONVERSATION", "work-item-2 CONVERSATION")
		failed := claimed
		failed.ClaimedUntil, failed.NotBefore, failed.Failure, failed.FailedAt = time.Time{}, now.Add(time.Hour), "GitHub is away", now
		if err := repositories.Mirroring.Save(t.Context(), claimed, failed); err != nil {
			t.Fatal(err)
		}
		if got := lane(t, repositories, "work-item-1", repository.MirrorConversation); got != failed {
			t.Errorf("Lanes() = %+v, want %+v", got, failed)
		}
		wantLanesDue(t, "before the retry", repositories, now.Add(59*time.Minute), "work-item-2 CONVERSATION")
		wantLanesDue(t, "at the retry", repositories, failed.NotBefore, "work-item-2 CONVERSATION", "work-item-1 CONVERSATION")
		if lanes, err := repositories.Mirroring.Due(t.Context(), failed.NotBefore, 1); err != nil || len(lanes) != 1 {
			t.Errorf("Due() of one = (%+v, %v), want one", lanes, err)
		}
	})
	// With GitHub collaboration off, nothing that waits for a Linked
	// Issue is caught up later (UI-Q42, M8 slice S9).
	t.Run("WhatWaitsForALinkedIssueIsRetired", func(t *testing.T) {
		repositories := open(t)
		linked, asked, idle := createWithIssue(t, repositories, "work-item-1", 1), createUnlinked(t, repositories, "work-item-2"), createWithIssue(t, repositories, "work-item-3", 3)
		linked.Mirror.Changes, linked.Mirror.StateWaits, asked.Mirror = 2, true, repository.Mirror{Changes: 1, Asked: now}
		linked, asked = save(t, repositories, linked), save(t, repositories, asked)
		for _, id := range []string{linked.ID, asked.ID} {
			review := omnigrexEntry("review")
			review.Kind, review.Author.Kind, review.ChangeProposal = repository.EntryReview, repository.PersonOmnigrexUser, 8
			review.Review = &repository.Review{Verdict: definition.ReviewApproved}
			record(t, repositories, id, omnigrexEntry("waits"))
			record(t, repositories, id, review)
		}
		// A retry holds one lane back, and a claim another one.
		retried := lane(t, repositories, linked.ID, repository.MirrorConversation)
		waiting := retried
		waiting.Tries, waiting.NotBefore, waiting.Failure, waiting.FailedAt = 3, now.Add(time.Hour), "GitHub is away", now
		claimed := lane(t, repositories, linked.ID, repository.MirrorIssue)
		held := claimed
		held.Tries, held.ClaimedUntil = 1, now.Add(time.Hour)
		if err := errors.Join(repositories.Mirroring.Save(t.Context(), retried, waiting), repositories.Mirroring.Save(t.Context(), claimed, held)); err != nil {
			t.Fatal(err)
		}
		untouched := lane(t, repositories, idle.ID, repository.MirrorConversation)

		if err := errors.Join(repositories.Mirroring.Retire(t.Context()), repositories.Mirroring.Retire(t.Context())); err != nil {
			t.Fatal(err)
		}

		wantLanesDue(t, "after everything was retired", repositories, now.Add(24*time.Hour), "work-item-1 REVIEWS", "work-item-2 REVIEWS")
		if got, want := lane(t, repositories, linked.ID, repository.MirrorConversation), (repository.MirrorJob{
			WorkItem: linked.ID, Lane: repository.MirrorConversation, Handled: 2, Failure: waiting.Failure, FailedAt: now,
		}); got != want {
			t.Errorf("the retired conversation = %+v, want %+v", got, want)
		}
		if got := lane(t, repositories, asked.ID, repository.MirrorConversation); got.Handled != 3 {
			t.Errorf("the conversation without an Issue = %+v, want its 3 entries handled too", got)
		}
		if got, want := lane(t, repositories, linked.ID, repository.MirrorIssue), (repository.MirrorJob{WorkItem: linked.ID, Lane: repository.MirrorIssue, Handled: 2}); got != want {
			t.Errorf("the retired Issue lane = %+v, want %+v", got, want)
		}
		if err := repositories.Mirroring.Save(t.Context(), held, claimed); !errors.Is(err, repository.ErrStale) {
			t.Errorf("Save() of the claim from before error = %v, want ErrStale", err)
		}
		if got := lane(t, repositories, idle.ID, repository.MirrorConversation); got != untouched {
			t.Errorf("a lane with nothing to handle = %+v, want %+v", got, untouched)
		}
		apart := linked.Mirror
		apart.StateWaits, apart.LeftApart = false, true
		if got, err := repositories.WorkItems.Get(t.Context(), linked.ID); err != nil || got.Mirror != apart {
			t.Errorf("the Mirror of a state that waited = %+v, %v, want %+v", got.Mirror, err, apart)
		}
		if _, err := repositories.WorkItems.Save(t.Context(), linked); !errors.Is(err, repository.ErrStale) {
			t.Errorf("Save() of the Work Item from before error = %v, want ErrStale", err)
		}
		if got, err := repositories.WorkItems.Get(t.Context(), idle.ID); err != nil || got.Mirror != idle.Mirror || got.Revision != idle.Revision {
			t.Errorf("a Work Item whose state did not wait = %+v at revision %d, %v, want it unchanged", got.Mirror, got.Revision, err)
		}
		record(t, repositories, linked.ID, omnigrexEntry("new"))
		wantLanesDue(t, "after a new entry", repositories, now, "work-item-1 CONVERSATION", "work-item-1 REVIEWS", "work-item-2 REVIEWS")
	})
}
