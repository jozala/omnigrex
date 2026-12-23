package repositorytest

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// RunStartedWorkItems runs the conformance tests of StartedWorkItems (M7
// slice S1, M7-Q6, Q14, Q22, Q23, Q71): a key is reserved once per Source
// Work Item, a reservation over max_per_source of the link's Workflow is
// refused, a link records its Started Work Item once and never changes, and
// a Work Item has at most one source. A link settles once, as its
// settlement fits it, except that a call again or the record of its
// Started Work Item ends a retirement, and a retirement read before a call
// again loses to it. A link records its linking comment once, and
// Unfinished lists the links the coordinator has yet to finish. A link
// records its Pinned plans, nearest source first, with its reservation; a
// later call replaces them until the link records its Started Work Item,
// and then they never change (M7 slice S6, M7-Q34, Q42).
func RunStartedWorkItems(t *testing.T, open Open) {
	reserved := time.Date(2026, 12, 20, 10, 0, 0, 123456000, time.UTC)
	linkOf := func(source, key, workflow string) repository.StartedWorkItem {
		return repository.StartedWorkItem{
			Source: source, Key: key, Workflow: workflow, Title: "Slice " + key, Content: strings.Repeat("a", 64), Reserved: reserved, Called: reserved,
		}
	}
	issue := issueOf(2)
	t.Run("ReserveRecordsAKeyOncePerSource", func(t *testing.T) {
		repositories := open(t)
		create(t, repositories, "source-1")
		create(t, repositories, "source-2")
		links := repositories.StartedWorkItems
		first := linkOf("source-1", "S1", "slice")
		got, created, err := links.Reserve(t.Context(), first, 5)
		if err != nil || !created || !reflect.DeepEqual(got, first) {
			t.Fatalf("Reserve() = (%+v, %t, %v), want the new link %+v", got, created, err, first)
		}
		changed := first
		changed.Title, changed.Content = "Another title", strings.Repeat("b", 64)
		if got, created, err := links.Reserve(t.Context(), changed, 5); err != nil || created || !reflect.DeepEqual(got, first) {
			t.Errorf("Reserve() of the same key = (%+v, %t, %v), want the stored link %+v unchanged", got, created, err, first)
		}
		if _, created, err := links.Reserve(t.Context(), linkOf("source-2", "S1", "slice"), 5); err != nil || !created {
			t.Errorf("Reserve() of the key in another source = (%t, %v), want it reserved", created, err)
		}
		if got, err := links.Get(t.Context(), "source-1", "S1"); err != nil || !reflect.DeepEqual(got, first) {
			t.Errorf("Get() = (%+v, %v), want %+v", got, err, first)
		}
		if _, err := links.Get(t.Context(), "source-1", "S2"); !errors.Is(err, repository.ErrNotFound) {
			t.Errorf("Get() of an unknown key error = %v, want ErrNotFound", err)
		}
	})
	t.Run("ReserveCountsTheSourcesLinksIntoTheWorkflow", func(t *testing.T) {
		repositories := open(t)
		create(t, repositories, "source-1")
		links := repositories.StartedWorkItems
		for _, link := range []repository.StartedWorkItem{linkOf("source-1", "S1", "slice"), linkOf("source-1", "S2", "slice"), linkOf("source-1", "F1", "feature")} {
			if _, _, err := links.Reserve(t.Context(), link, 2); err != nil {
				t.Fatalf("Reserve(%s) error = %v", link.Key, err)
			}
		}
		if _, _, err := links.Reserve(t.Context(), linkOf("source-1", "S3", "slice"), 2); !errors.Is(err, repository.ErrStartLimit) {
			t.Errorf("Reserve() over the limit error = %v, want ErrStartLimit", err)
		}
		if _, created, err := links.Reserve(t.Context(), linkOf("source-1", "S1", "slice"), 2); err != nil || created {
			t.Errorf("Reserve() of a reserved key at the limit = (%t, %v), want the stored link", created, err)
		}
	})
	t.Run("StartRecordsTheStartedWorkItemOnce", func(t *testing.T) {
		repositories := open(t)
		create(t, repositories, "source-1")
		links := repositories.StartedWorkItems
		for _, key := range []string{"S1", "S2"} {
			if _, _, err := links.Reserve(t.Context(), linkOf("source-1", key, "slice"), 5); err != nil {
				t.Fatal(err)
			}
		}
		want := linkOf("source-1", "S1", "slice")
		want.WorkItem, want.Issue = "started-1", issue
		for range 2 {
			got, err := links.Start(t.Context(), "source-1", "S1", "started-1", issue)
			if err != nil || got.WorkItem != want.WorkItem || got.Issue != issue {
				t.Fatalf("Start() = (%+v, %v), want %+v", got, err, want)
			}
		}
		if _, err := links.Start(t.Context(), "source-1", "S1", "started-2", issueOf(9)); !errors.Is(err, repository.ErrInvalid) {
			t.Errorf("Start() of another Issue error = %v, want ErrInvalid: a link never changes", err)
		}
		if _, err := links.Start(t.Context(), "source-1", "S2", "started-1", issue); !errors.Is(err, repository.ErrInvalid) {
			t.Errorf("Start() of a Work Item another link records error = %v, want ErrInvalid: a Work Item has at most one source", err)
		}
		if _, err := links.Start(t.Context(), "source-1", "S9", "started-9", issue); !errors.Is(err, repository.ErrNotFound) {
			t.Errorf("Start() of an unknown key error = %v, want ErrNotFound", err)
		}
		// S2 is reserved and records no Work Item.
		if got, err := links.Source(t.Context(), ""); !errors.Is(err, repository.ErrNotFound) {
			t.Errorf("Source() of no Work Item = (%+v, %v), want ErrNotFound", got, err)
		}
		got, err := links.Source(t.Context(), "started-1")
		if err != nil || got.Source != "source-1" || got.Key != "S1" || got.Workflow != "slice" || !got.Reserved.Equal(reserved) {
			t.Errorf("Source() = (%+v, %v), want the link of S1", got, err)
		}
		if _, err := links.Source(t.Context(), "started-2"); !errors.Is(err, repository.ErrNotFound) {
			t.Errorf("Source() of a Work Item without a source error = %v, want ErrNotFound", err)
		}
	})
	// The Issue of a Started Work Item is linked before its Work Item is
	// stored, so a human's binding of it uses the same Work Item; an Issue
	// that a human bound first keeps its Work Item.
	t.Run("AStartedWorkItemHoldsItsIssue", func(t *testing.T) {
		repositories := open(t)
		create(t, repositories, "source-1")
		links := repositories.StartedWorkItems
		for _, key := range []string{"S1", "S2"} {
			if _, _, err := links.Reserve(t.Context(), linkOf("source-1", key, "slice"), 5); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := links.Start(t.Context(), "source-1", "S1", "started-1", issueOf(1)); err != nil {
			t.Fatal(err)
		}
		if id, err := repositories.WorkItems.Linked(t.Context(), issueOf(1).ID); err != nil || id != "started-1" {
			t.Errorf("Linked() of the started Issue = (%q, %v), want started-1", id, err)
		}
		if _, err := repositories.WorkItems.Create(t.Context(), workItemOf("work-item-1", "x", 1)); !errors.Is(err, repository.ErrStale) {
			t.Errorf("Create() of another Work Item of the started Issue error = %v, want ErrStale", err)
		}
		if _, err := repositories.WorkItems.Create(t.Context(), workItemOf("started-1", "x", 1)); err != nil {
			t.Errorf("Create() of the Started Work Item error = %v", err)
		}
		createWithIssue(t, repositories, "work-item-2", 2)
		if got, err := links.Start(t.Context(), "source-1", "S2", "started-2", issueOf(2)); err != nil || got.WorkItem != "work-item-2" {
			t.Errorf("Start() of a bound Issue = (%+v, %v), want its Work Item work-item-2", got, err)
		}
	})
	t.Run("UnfinishedListsTheLinksToFinish", func(t *testing.T) {
		repositories := open(t)
		create(t, repositories, "source-1")
		links := repositories.StartedWorkItems
		at := func(key string, offset time.Duration) repository.StartedWorkItem {
			link := linkOf("source-1", key, "slice")
			link.Reserved = reserved.Add(offset)
			link.Called = link.Reserved
			return link
		}
		for _, link := range []repository.StartedWorkItem{
			at("old", 0), at("recent", 2*time.Hour), at("bound", time.Minute), at("unbound", 3*time.Hour), at("retired", -time.Hour),
			at("called", -2*time.Hour), at("unlinked", 4*time.Hour),
		} {
			if _, _, err := links.Reserve(t.Context(), link, 10); err != nil {
				t.Fatalf("Reserve(%s) error = %v", link.Key, err)
			}
		}
		for index, key := range []string{"bound", "unbound", "unlinked"} {
			if _, err := links.Start(t.Context(), "source-1", key, "started-"+key, issueOf(index+2)); err != nil {
				t.Fatal(err)
			}
		}
		settle := func(key string, settlement repository.StartSettlement) {
			t.Helper()
			link, err := links.Get(t.Context(), "source-1", key)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := links.Settle(t.Context(), link, settlement, reserved); err != nil || got.Settled != settlement {
				t.Fatalf("Settle(%s, %s) = (%+v, %v)", key, settlement, got, err)
			}
		}
		settle("bound", repository.StartBound)
		settle("unlinked", repository.StartBound)
		settle("retired", repository.StartRetired)
		if _, _, err := links.Link(t.Context(), "source-1", "bound", repository.StartLinked); err != nil {
			t.Fatal(err)
		}
		if _, _, err := links.Link(t.Context(), "source-1", "unbound", repository.StartLinked); err != nil {
			t.Fatal(err)
		}
		// A call again two hours after the reservation of "called" moves its
		// latest call past the cutoff.
		if got, err := links.Call(t.Context(), "source-1", "called", reserved.Add(2*time.Hour), nil); err != nil || !got.Called.Equal(reserved.Add(2*time.Hour)) {
			t.Fatalf("Call() = (%+v, %v), want its latest call moved", got, err)
		}
		keys := func(got []repository.StartedWorkItem) []string {
			var names []string
			for _, link := range got {
				names = append(names, link.Key)
			}
			return names
		}
		got, err := links.Unfinished(t.Context(), reserved.Add(time.Hour), 10)
		if want := []string{"old", "unbound", "unlinked"}; err != nil || !reflect.DeepEqual(keys(got), want) {
			t.Errorf("Unfinished() = (%q, %v), want %q: an unsettled reserved key last called before the cutoff, an unsettled link that records its Started Work Item, and a settled one without its linking comment, oldest first", keys(got), err, want)
		}
		if len(got) == 3 && (got[1].WorkItem != "started-unbound" || got[1].Issue != issueOf(3)) {
			t.Errorf("Unfinished() link = %+v, want it to record its Started Work Item", got[1])
		}
		if got, err := links.Unfinished(t.Context(), reserved.Add(time.Hour), 1); err != nil || !reflect.DeepEqual(keys(got), []string{"old"}) {
			t.Errorf("Unfinished() with limit 1 = (%q, %v), want the oldest", keys(got), err)
		}
		if _, err := links.Unfinished(t.Context(), reserved, 0); !errors.Is(err, repository.ErrInvalid) {
			t.Errorf("Unfinished() with limit 0 error = %v, want ErrInvalid", err)
		}
	})
	t.Run("ReportRecordsTheClosureOfAClosedLinkOnce", func(t *testing.T) {
		repositories := open(t)
		create(t, repositories, "source-1")
		links := repositories.StartedWorkItems
		for index, key := range []string{"closed", "bound"} {
			if _, _, err := links.Reserve(t.Context(), linkOf("source-1", key, "slice"), 5); err != nil {
				t.Fatal(err)
			}
			if _, err := links.Start(t.Context(), "source-1", key, "started-"+key, issueOf(index+2)); err != nil {
				t.Fatal(err)
			}
			if _, _, err := links.Link(t.Context(), "source-1", key, repository.StartLinked); err != nil {
				t.Fatal(err)
			}
		}
		if got, err := links.Report(t.Context(), "source-1", "closed"); err != nil || got.Reported {
			t.Errorf("Report() of an unsettled link = (%+v, %v), want it unchanged", got, err)
		}
		for key, settlement := range map[string]repository.StartSettlement{"closed": repository.StartClosed, "bound": repository.StartBound} {
			link, err := links.Get(t.Context(), "source-1", key)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := links.Settle(t.Context(), link, settlement, reserved); err != nil {
				t.Fatal(err)
			}
		}
		// A CLOSED link stays unfinished until it reports its closure.
		got, err := links.Unfinished(t.Context(), reserved, 10)
		if err != nil || len(got) != 1 || got[0].Key != "closed" || got[0].Reported || got[0].Finished() {
			t.Fatalf("Unfinished() = (%+v, %v), want the unreported CLOSED link only", got, err)
		}
		if got, err := links.Report(t.Context(), "source-1", "bound"); err != nil || got.Reported {
			t.Errorf("Report() of a BOUND link = (%+v, %v), want it unchanged", got, err)
		}
		reported, err := links.Report(t.Context(), "source-1", "closed")
		if err != nil || !reported.Reported || !reported.Finished() || reported.Settled != repository.StartClosed {
			t.Fatalf("Report() of the CLOSED link = (%+v, %v), want it reported", reported, err)
		}
		if again, err := links.Report(t.Context(), "source-1", "closed"); err != nil || !again.Reported {
			t.Errorf("Report() again = (%+v, %v), want it reported still", again, err)
		}
		if stored, err := links.Get(t.Context(), "source-1", "closed"); err != nil || !stored.Reported {
			t.Errorf("Get() of the reported link = (%+v, %v), want it reported", stored, err)
		}
		if got, err := links.Unfinished(t.Context(), reserved, 10); err != nil || len(got) != 0 {
			t.Errorf("Unfinished() after the report = (%+v, %v), want none", got, err)
		}
		if _, err := links.Report(t.Context(), "source-1", "S9"); !errors.Is(err, repository.ErrNotFound) {
			t.Errorf("Report() of an unknown key error = %v, want ErrNotFound", err)
		}
	})
	t.Run("SettleRecordsOneFittingSettlement", func(t *testing.T) {
		repositories := open(t)
		create(t, repositories, "source-1")
		links := repositories.StartedWorkItems
		for _, key := range []string{"S1", "S2", "S3"} {
			if _, _, err := links.Reserve(t.Context(), linkOf("source-1", key, "slice"), 5); err != nil {
				t.Fatal(err)
			}
		}
		s1, err := links.Start(t.Context(), "source-1", "S1", "started-1", issue)
		if err != nil {
			t.Fatal(err)
		}
		s2 := linkOf("source-1", "S2", "slice")
		settledAt := reserved.Add(time.Hour)
		if got, err := links.Settle(t.Context(), s1, repository.StartRetired, settledAt); err != nil || got.Settled != "" {
			t.Errorf("Settle(RETIRED) of a link that records its Started Work Item = (%+v, %v), want it unchanged", got, err)
		}
		if got, err := links.Settle(t.Context(), s2, repository.StartClosed, settledAt); err != nil || got.Settled != "" {
			t.Errorf("Settle(CLOSED) of a reserved key = (%+v, %v), want it unchanged", got, err)
		}
		got, err := links.Settle(t.Context(), s1, repository.StartClosed, settledAt)
		if err != nil || got.Settled != repository.StartClosed || !got.SettledAt.Equal(settledAt) {
			t.Fatalf("Settle(CLOSED) = (%+v, %v), want it CLOSED at %s", got, err, settledAt)
		}
		if got, err := links.Settle(t.Context(), s1, repository.StartBound, settledAt.Add(time.Hour)); err != nil || got.Settled != repository.StartClosed || !got.SettledAt.Equal(settledAt) {
			t.Errorf("Settle(BOUND) of a CLOSED link = (%+v, %v), want it CLOSED: a settlement is final", got, err)
		}
		if got, err := links.Get(t.Context(), "source-1", "S1"); err != nil || got.Settled != repository.StartClosed || !got.SettledAt.Equal(settledAt) {
			t.Errorf("Get() of the CLOSED link = (%+v, %v), want it CLOSED", got, err)
		}

		// A retirement read before a call again loses to it.
		if _, err := links.Call(t.Context(), "source-1", "S2", reserved.Add(time.Minute), nil); err != nil {
			t.Fatal(err)
		}
		if got, err := links.Settle(t.Context(), s2, repository.StartRetired, settledAt); err != nil || got.Settled != "" {
			t.Errorf("Settle(RETIRED) of a key called again since it was read = (%+v, %v), want it unchanged", got, err)
		}
		// A call again of a retired key ends its retirement before it creates
		// anything, and the binding settles it later.
		s2, err = links.Get(t.Context(), "source-1", "S2")
		if err != nil {
			t.Fatal(err)
		}
		if got, err := links.Settle(t.Context(), s2, repository.StartRetired, settledAt); err != nil || got.Settled != repository.StartRetired {
			t.Fatalf("Settle(RETIRED) of a reserved key = (%+v, %v), want it RETIRED", got, err)
		}
		if got, err := links.Settle(t.Context(), s2, repository.StartBound, settledAt); err != nil || got.Settled != repository.StartRetired {
			t.Errorf("Settle(BOUND) of a retired key = (%+v, %v), want it RETIRED", got, err)
		}
		calledAgain := reserved.Add(4 * time.Hour)
		if got, err := links.Call(t.Context(), "source-1", "S2", calledAgain, nil); err != nil || got.Settled != "" || !got.SettledAt.IsZero() || !got.Called.Equal(calledAgain) {
			t.Fatalf("Call() of a retired key = (%+v, %v), want it no longer settled and called at %s", got, err, calledAgain)
		}
		if got, err := links.Call(t.Context(), "source-1", "S2", reserved.Add(3*time.Hour), nil); err != nil || !got.Called.Equal(calledAgain) {
			t.Errorf("Call() at an earlier time = (%+v, %v), want its latest call kept", got, err)
		}
		if got, err := links.Start(t.Context(), "source-1", "S2", "started-2", issueOf(3)); err != nil || got.Settled != "" {
			t.Fatalf("Start() of the called key = (%+v, %v), want it recorded and not settled", got, err)
		}
		if got, err := links.Call(t.Context(), "source-1", "S2", reserved.Add(5*time.Hour), nil); err != nil || !got.Called.Equal(calledAgain) {
			t.Errorf("Call() of a link that records its Started Work Item = (%+v, %v), want it unchanged", got, err)
		}
		if got, err := links.Settle(t.Context(), s2, repository.StartBound, settledAt); err != nil || got.Settled != repository.StartBound {
			t.Errorf("Settle(BOUND) of the recorded key = (%+v, %v), want it BOUND", got, err)
		}

		// The record of the Started Work Item of a retired key ends its
		// retirement by itself, as when the effect worker records the
		// subject that a call created.
		s3 := linkOf("source-1", "S3", "slice")
		if got, err := links.Settle(t.Context(), s3, repository.StartRetired, settledAt); err != nil || got.Settled != repository.StartRetired {
			t.Fatalf("Settle(RETIRED) of S3 = (%+v, %v), want it RETIRED", got, err)
		}
		if got, err := links.Start(t.Context(), "source-1", "S3", "started-3", issueOf(4)); err != nil || got.Settled != "" || !got.SettledAt.IsZero() || got.WorkItem != "started-3" {
			t.Errorf("Start() of a retired key = (%+v, %v), want it recorded and no longer settled", got, err)
		}
		if got, err := links.Get(t.Context(), "source-1", "S3"); err != nil || got.Settled != "" || got.WorkItem != "started-3" {
			t.Errorf("Get() of the retired key after Start() = (%+v, %v), want it recorded and not settled", got, err)
		}

		missing := linkOf("source-1", "S9", "slice")
		if _, err := links.Settle(t.Context(), missing, repository.StartBound, settledAt); !errors.Is(err, repository.ErrNotFound) {
			t.Errorf("Settle() of an unknown key error = %v, want ErrNotFound", err)
		}
		if _, err := links.Call(t.Context(), "source-1", "S9", settledAt, nil); !errors.Is(err, repository.ErrNotFound) {
			t.Errorf("Call() of an unknown key error = %v, want ErrNotFound", err)
		}
		if _, err := links.Settle(t.Context(), s3, "DONE", settledAt); !errors.Is(err, repository.ErrInvalid) {
			t.Errorf("Settle() of an unknown settlement error = %v, want ErrInvalid", err)
		}
	})
	t.Run("LinkRecordsTheLinkingCommentOnce", func(t *testing.T) {
		repositories := open(t)
		create(t, repositories, "source-1")
		links := repositories.StartedWorkItems
		for _, key := range []string{"S1", "S2"} {
			if _, _, err := links.Reserve(t.Context(), linkOf("source-1", key, "slice"), 5); err != nil {
				t.Fatal(err)
			}
		}
		if got, wrote, err := links.Link(t.Context(), "source-1", "S2", repository.StartLinked); err != nil || got.Linked != "" || wrote {
			t.Errorf("Link() of a reserved key = (%+v, %v), want it unchanged", got, err)
		}
		if _, err := links.Start(t.Context(), "source-1", "S1", "started-1", issue); err != nil {
			t.Fatal(err)
		}
		if got, wrote, err := links.Link(t.Context(), "source-1", "S1", repository.StartUnlinkable); err != nil || got.Linked != repository.StartUnlinkable || !wrote {
			t.Fatalf("Link(ABANDONED) = (%+v, %v), want it ABANDONED", got, err)
		}
		if got, wrote, err := links.Link(t.Context(), "source-1", "S1", repository.StartLinked); err != nil || got.Linked != repository.StartUnlinkable || wrote {
			t.Errorf("Link(POSTED) of an ABANDONED link = (%+v, %v), want it ABANDONED: the state is recorded once", got, err)
		}
		if _, _, err := links.Link(t.Context(), "source-1", "S1", "LOST"); !errors.Is(err, repository.ErrInvalid) {
			t.Errorf("Link() of an unknown state error = %v, want ErrInvalid", err)
		}
		if _, _, err := links.Link(t.Context(), "source-1", "S9", repository.StartLinked); !errors.Is(err, repository.ErrNotFound) {
			t.Errorf("Link() of an unknown key error = %v, want ErrNotFound", err)
		}
	})
	t.Run("PinsChangeOnlyWithALaterCallUntilTheStartedWorkItemIsRecorded", func(t *testing.T) {
		repositories := open(t)
		create(t, repositories, "source-1")
		links := repositories.StartedWorkItems
		pinned := linkOf("source-1", "S1", "slice")
		pinned.Pins = []repository.PlanPin{{WorkItem: "source-1", Revision: 2}, {WorkItem: "root-1", Revision: 1}}
		if got, created, err := links.Reserve(t.Context(), pinned, 5); err != nil || !created || !reflect.DeepEqual(got, pinned) {
			t.Fatalf("Reserve() with pins = (%+v, %t, %v), want %+v", got, created, err, pinned)
		}
		repinned := []repository.PlanPin{{WorkItem: "source-1", Revision: 3}, {WorkItem: "root-1", Revision: 1}}
		other := pinned
		other.Pins = repinned
		if got, created, err := links.Reserve(t.Context(), other, 5); err != nil || created || !reflect.DeepEqual(got.Pins, pinned.Pins) {
			t.Errorf("Reserve() of the key with other pins = (%+v, %t, %v), want the stored pins %+v unchanged", got, created, err, pinned.Pins)
		}
		calledAgain := reserved.Add(time.Hour)
		if got, err := links.Call(t.Context(), "source-1", "S1", calledAgain, repinned); err != nil || !reflect.DeepEqual(got.Pins, repinned) {
			t.Errorf("Call() with newer pins = (%+v, %v), want the pins %+v of the latest call", got, err, repinned)
		}
		if got, err := links.Call(t.Context(), "source-1", "S1", reserved.Add(time.Minute), pinned.Pins); err != nil || !reflect.DeepEqual(got.Pins, repinned) {
			t.Errorf("Call() earlier than the latest call = (%+v, %v), want the pins %+v of the latest call kept", got, err, repinned)
		}
		if got, err := links.Call(t.Context(), "source-1", "S1", calledAgain, nil); err != nil || got.Pins != nil {
			t.Errorf("Call() as late as the latest call without pins = (%+v, %v), want no pins", got, err)
		}
		if _, err := links.Call(t.Context(), "source-1", "S1", calledAgain, []repository.PlanPin{{WorkItem: "source-1"}}); !errors.Is(err, repository.ErrInvalid) {
			t.Errorf("Call() with a pin before P1 error = %v, want ErrInvalid", err)
		}
		if _, err := links.Call(t.Context(), "source-1", "S1", calledAgain.Add(time.Minute), repinned); err != nil {
			t.Fatal(err)
		}
		if _, err := links.Start(t.Context(), "source-1", "S1", "started-1", issue); err != nil {
			t.Fatal(err)
		}
		if got, err := links.Call(t.Context(), "source-1", "S1", calledAgain.Add(time.Hour), pinned.Pins); err != nil || !reflect.DeepEqual(got.Pins, repinned) {
			t.Errorf("Call() after the record of the Started Work Item = (%+v, %v), want its pins %+v frozen", got, err, repinned)
		}
		got, err := links.Source(t.Context(), "started-1")
		if err != nil || !reflect.DeepEqual(got.Pins, repinned) {
			t.Errorf("Source() = (%+v, %v), want the pins %+v, nearest first", got, err, repinned)
		}
		if got, err := links.Settle(t.Context(), got, repository.StartBound, reserved.Add(3*time.Hour)); err != nil || !reflect.DeepEqual(got.Pins, repinned) {
			t.Errorf("Settle() = (%+v, %v), want the pins %+v kept", got, err, repinned)
		}
		if got, _, err := links.Link(t.Context(), "source-1", "S1", repository.StartLinked); err != nil || !reflect.DeepEqual(got.Pins, repinned) {
			t.Errorf("Link() = (%+v, %v), want the pins %+v kept", got, err, repinned)
		}
		unpinned := linkOf("source-1", "S2", "slice")
		unpinned.Pins = []repository.PlanPin{}
		if got, _, err := links.Reserve(t.Context(), unpinned, 5); err != nil || got.Pins != nil {
			t.Errorf("Reserve() without pins = (%+v, %v), want no pins", got, err)
		}
		if got, err := links.Get(t.Context(), "source-1", "S2"); err != nil || got.Pins != nil {
			t.Errorf("Get() of a link without pins = (%+v, %v), want no pins", got, err)
		}
	})
	t.Run("ReserveRejectsInvalidPins", func(t *testing.T) {
		repositories := open(t)
		create(t, repositories, "source-1")
		for name, pins := range map[string][]repository.PlanPin{
			"a revision before P1":      {{WorkItem: "source-1", Revision: 0}},
			"a pin without a Work Item": {{Revision: 1}},
			"a Work Item pinned twice":  {{WorkItem: "source-1", Revision: 2}, {WorkItem: "source-1", Revision: 1}},
		} {
			link := linkOf("source-1", "S1", "slice")
			link.Pins = pins
			if _, _, err := repositories.StartedWorkItems.Reserve(t.Context(), link, 5); !errors.Is(err, repository.ErrInvalid) {
				t.Errorf("Reserve() with %s error = %v, want ErrInvalid", name, err)
			}
		}
	})
	t.Run("ReserveRejectsAnInvalidLink", func(t *testing.T) {
		repositories := open(t)
		create(t, repositories, "source-1")
		invalid := linkOf("source-1", "S1", "slice")
		invalid.Content = "not a digest"
		if _, _, err := repositories.StartedWorkItems.Reserve(t.Context(), invalid, 5); !errors.Is(err, repository.ErrInvalid) {
			t.Errorf("Reserve() of an invalid link error = %v, want ErrInvalid", err)
		}
		for name, dependsOn := range map[string][]string{
			"its own key": {"S1"}, "a key twice": {"S0", "S0"}, "an empty key": {""}, "a key too long": {strings.Repeat("k", repository.MaxStartKeyLength+1)},
			"no keys but not nil": {}, "too many keys": manyKeys(repository.MaxDependsOn + 1),
		} {
			invalid := linkOf("source-1", "S1", "slice")
			invalid.DependsOn = dependsOn
			if _, _, err := repositories.StartedWorkItems.Reserve(t.Context(), invalid, 5); !errors.Is(err, repository.ErrInvalid) {
				t.Errorf("Reserve() of a link that depends on %s error = %v, want ErrInvalid", name, err)
			}
		}
	})
	// M7 slice S2 (M7-Q28, Q40): a link records the keys it depends on with
	// its reservation, and List returns a source's links, the one reserved
	// last first, whatever their reservation times.
	t.Run("ReserveRecordsDependsOnAndListReturnsTheNewestFirst", func(t *testing.T) {
		repositories := open(t)
		create(t, repositories, "source-1")
		create(t, repositories, "source-2")
		links := repositories.StartedWorkItems
		if listed, err := links.List(t.Context(), "source-1"); err != nil || len(listed) != 0 {
			t.Fatalf("List() of a source without links = (%+v, %v), want none", listed, err)
		}
		dependent := linkOf("source-1", "S3", "slice")
		dependent.DependsOn = []string{"S2", "S1"}
		// The clock may go back between reservations: the order is theirs.
		dependent.Reserved = reserved.Add(-time.Hour)
		dependent.Called = dependent.Reserved
		for _, link := range []repository.StartedWorkItem{linkOf("source-1", "S1", "slice"), linkOf("source-2", "T1", "slice"), linkOf("source-1", "S2", "feature"), dependent} {
			if _, _, err := links.Reserve(t.Context(), link, 5); err != nil {
				t.Fatalf("Reserve(%s) error = %v", link.Key, err)
			}
		}
		if got, err := links.Get(t.Context(), "source-1", "S3"); err != nil || !reflect.DeepEqual(got, dependent) {
			t.Errorf("Get() = (%+v, %v), want %+v with its depends_on in order", got, err, dependent)
		}
		if got, err := links.Get(t.Context(), "source-1", "S1"); err != nil || got.DependsOn != nil {
			t.Errorf("Get() of a link without dependencies = (%+v, %v), want depends_on nil", got, err)
		}
		if _, err := links.Start(t.Context(), "source-1", "S1", "started-1", issue); err != nil {
			t.Fatal(err)
		}
		listed, err := links.List(t.Context(), "source-1")
		if err != nil {
			t.Fatal(err)
		}
		var keys []string
		for _, link := range listed {
			keys = append(keys, link.Key)
		}
		if want := []string{"S3", "S2", "S1"}; !reflect.DeepEqual(keys, want) {
			t.Fatalf("List() keys = %q, want %q", keys, want)
		}
		if !reflect.DeepEqual(listed[0], dependent) || listed[2].WorkItem != "started-1" || listed[2].Issue != issue {
			t.Errorf("List() = %+v, want the stored links", listed)
		}
	})
}

// manyKeys returns count distinct keys.
func manyKeys(count int) []string {
	keys := make([]string, 0, count)
	for index := range count {
		keys = append(keys, fmt.Sprintf("K%d", index))
	}
	return keys
}
