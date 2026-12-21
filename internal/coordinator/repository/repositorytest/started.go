package repositorytest

import (
	"encoding/json"
	"errors"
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
// settlement fits it, except that the record of its Started Work Item ends
// a retirement, and Unbound lists the links that are not settled.
func RunStartedWorkItems(t *testing.T, open Open) {
	reserved := time.Date(2026, 12, 20, 10, 0, 0, 123456000, time.UTC)
	linkOf := func(source, key, workflow string) repository.StartedWorkItem {
		return repository.StartedWorkItem{
			Source: source, Key: key, Workflow: workflow, Title: "Slice " + key, Content: strings.Repeat("a", 64), Reserved: reserved,
		}
	}
	subject := json.RawMessage(`{"issue":2}`)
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
		want.WorkItem, want.Subject = "started-1", subject
		for range 2 {
			got, err := links.Start(t.Context(), "source-1", "S1", "started-1", subject)
			if err != nil || got.WorkItem != want.WorkItem || !sameJSONValue(got.Subject, subject) {
				t.Fatalf("Start() = (%+v, %v), want %+v", got, err, want)
			}
		}
		if _, err := links.Start(t.Context(), "source-1", "S1", "started-2", subject); !errors.Is(err, repository.ErrInvalid) {
			t.Errorf("Start() of another Work Item error = %v, want ErrInvalid: a link never changes", err)
		}
		if _, err := links.Start(t.Context(), "source-1", "S2", "started-1", subject); !errors.Is(err, repository.ErrInvalid) {
			t.Errorf("Start() of a Work Item another link records error = %v, want ErrInvalid: a Work Item has at most one source", err)
		}
		if _, err := links.Start(t.Context(), "source-1", "S9", "started-9", subject); !errors.Is(err, repository.ErrNotFound) {
			t.Errorf("Start() of an unknown key error = %v, want ErrNotFound", err)
		}
		got, err := links.Source(t.Context(), "started-1")
		if err != nil || got.Source != "source-1" || got.Key != "S1" || got.Workflow != "slice" || !got.Reserved.Equal(reserved) {
			t.Errorf("Source() = (%+v, %v), want the link of S1", got, err)
		}
		if _, err := links.Source(t.Context(), "started-2"); !errors.Is(err, repository.ErrNotFound) {
			t.Errorf("Source() of a Work Item without a source error = %v, want ErrNotFound", err)
		}
	})
	t.Run("UnboundListsTheLinksThatAreNotSettled", func(t *testing.T) {
		repositories := open(t)
		create(t, repositories, "source-1")
		links := repositories.StartedWorkItems
		at := func(key string, offset time.Duration) repository.StartedWorkItem {
			link := linkOf("source-1", key, "slice")
			link.Reserved = reserved.Add(offset)
			return link
		}
		for _, link := range []repository.StartedWorkItem{at("old", 0), at("recent", 2*time.Hour), at("bound", time.Minute), at("unbound", 3*time.Hour), at("retired", -time.Hour)} {
			if _, _, err := links.Reserve(t.Context(), link, 10); err != nil {
				t.Fatalf("Reserve(%s) error = %v", link.Key, err)
			}
		}
		if _, err := links.Start(t.Context(), "source-1", "bound", "started-bound", subject); err != nil {
			t.Fatal(err)
		}
		if _, err := links.Start(t.Context(), "source-1", "unbound", "started-unbound", json.RawMessage(`{"issue":3}`)); err != nil {
			t.Fatal(err)
		}
		if _, err := links.Settle(t.Context(), "source-1", "bound", repository.StartBound, reserved); err != nil {
			t.Fatal(err)
		}
		if _, err := links.Settle(t.Context(), "source-1", "retired", repository.StartRetired, reserved); err != nil {
			t.Fatal(err)
		}
		keys := func(got []repository.StartedWorkItem) []string {
			var names []string
			for _, link := range got {
				names = append(names, link.Key)
			}
			return names
		}
		got, err := links.Unbound(t.Context(), reserved.Add(time.Hour), 10)
		if want := []string{"old", "unbound"}; err != nil || !reflect.DeepEqual(keys(got), want) {
			t.Errorf("Unbound() = (%q, %v), want %q: an unsettled reserved key older than the bound and an unsettled link that records its Started Work Item, oldest first", keys(got), err, want)
		}
		if len(got) == 2 && (got[1].WorkItem != "started-unbound" || !sameJSONValue(got[1].Subject, json.RawMessage(`{"issue":3}`))) {
			t.Errorf("Unbound() link = %+v, want it to record its Started Work Item", got[1])
		}
		if got, err := links.Unbound(t.Context(), reserved.Add(time.Hour), 1); err != nil || !reflect.DeepEqual(keys(got), []string{"old"}) {
			t.Errorf("Unbound() with limit 1 = (%q, %v), want the oldest", keys(got), err)
		}
		if _, err := links.Unbound(t.Context(), reserved, 0); !errors.Is(err, repository.ErrInvalid) {
			t.Errorf("Unbound() with limit 0 error = %v, want ErrInvalid", err)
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
		if _, err := links.Start(t.Context(), "source-1", "S1", "started-1", subject); err != nil {
			t.Fatal(err)
		}
		settledAt := reserved.Add(time.Hour)
		if got, err := links.Settle(t.Context(), "source-1", "S1", repository.StartRetired, settledAt); err != nil || got.Settled != "" {
			t.Errorf("Settle(RETIRED) of a link that records its Started Work Item = (%+v, %v), want it unchanged", got, err)
		}
		if got, err := links.Settle(t.Context(), "source-1", "S2", repository.StartClosed, settledAt); err != nil || got.Settled != "" {
			t.Errorf("Settle(CLOSED) of a reserved key = (%+v, %v), want it unchanged", got, err)
		}
		got, err := links.Settle(t.Context(), "source-1", "S1", repository.StartClosed, settledAt)
		if err != nil || got.Settled != repository.StartClosed || !got.SettledAt.Equal(settledAt) {
			t.Fatalf("Settle(CLOSED) = (%+v, %v), want it CLOSED at %s", got, err, settledAt)
		}
		if got, err := links.Settle(t.Context(), "source-1", "S1", repository.StartBound, settledAt.Add(time.Hour)); err != nil || got.Settled != repository.StartClosed || !got.SettledAt.Equal(settledAt) {
			t.Errorf("Settle(BOUND) of a CLOSED link = (%+v, %v), want it CLOSED: a settlement is final", got, err)
		}
		if got, err := links.Get(t.Context(), "source-1", "S1"); err != nil || got.Settled != repository.StartClosed || !got.SettledAt.Equal(settledAt) {
			t.Errorf("Get() of the CLOSED link = (%+v, %v), want it CLOSED", got, err)
		}

		// A call again creates the subject of a retired key: its record ends
		// the retirement, and the binding settles it.
		if got, err := links.Settle(t.Context(), "source-1", "S2", repository.StartRetired, settledAt); err != nil || got.Settled != repository.StartRetired {
			t.Fatalf("Settle(RETIRED) of a reserved key = (%+v, %v), want it RETIRED", got, err)
		}
		if got, err := links.Settle(t.Context(), "source-1", "S2", repository.StartBound, settledAt); err != nil || got.Settled != repository.StartRetired {
			t.Errorf("Settle(BOUND) of a retired key = (%+v, %v), want it RETIRED", got, err)
		}
		if got, err := links.Start(t.Context(), "source-1", "S2", "started-2", json.RawMessage(`{"issue":3}`)); err != nil || got.Settled != "" || !got.SettledAt.IsZero() {
			t.Fatalf("Start() of a retired key = (%+v, %v), want it recorded and no longer settled", got, err)
		}
		if got, err := links.Settle(t.Context(), "source-1", "S2", repository.StartBound, settledAt); err != nil || got.Settled != repository.StartBound {
			t.Errorf("Settle(BOUND) of the recorded key = (%+v, %v), want it BOUND", got, err)
		}

		if _, err := links.Settle(t.Context(), "source-1", "S9", repository.StartBound, settledAt); !errors.Is(err, repository.ErrNotFound) {
			t.Errorf("Settle() of an unknown key error = %v, want ErrNotFound", err)
		}
		if _, err := links.Settle(t.Context(), "source-1", "S3", "DONE", settledAt); !errors.Is(err, repository.ErrInvalid) {
			t.Errorf("Settle() of an unknown settlement error = %v, want ErrInvalid", err)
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
	})
}
