package repositorytest

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// creationOf creates the Work Item id from source in the Workflow slice, as a
// Dispatcher starts it under key or, without one, as an action does.
func creationOf(source, id, key string) repository.Creation {
	creation := repository.Creation{
		Source: source, Item: newWorkItem(id, "slice"),
		Entry: func(number int64) repository.Entry {
			entry := omnigrexEntry("created:" + id)
			entry.Text = "Created " + repository.WorkItemName(number) + "."
			return entry
		},
	}
	creation.Item.Issue = repository.LinkedIssue{}
	creation.Item.Mirror = repository.Mirror{}
	if key != "" {
		creation.Limit = 5
		creation.Link = &repository.StartedWorkItem{Source: source, Key: key, Workflow: creation.Item.Workflow, Content: strings.Repeat("a", 64), WorkItem: id}
	}
	return creation
}

func createFrom(t *testing.T, repositories repository.Repositories, creation repository.Creation) repository.WorkItem {
	t.Helper()
	item, created, err := repositories.WorkItems.CreateFrom(t.Context(), creation)
	if err != nil || !created || item.ID != creation.Item.ID {
		t.Fatalf("CreateFrom(%s) = (%s, %t, %v), want it created", creation.Item.ID, item.ID, created, err)
	}
	return item
}

// wantNothingCreated checks that a refused creation left no Work Item id, no
// link in source, and nothing in the source's conversation.
func wantNothingCreated(t *testing.T, repositories repository.Repositories, source, id string, links int) {
	t.Helper()
	if _, err := repositories.WorkItems.Get(t.Context(), id); !errors.Is(err, repository.ErrNotFound) {
		t.Errorf("Get() of the Work Item %s that was not created error = %v, want ErrNotFound", id, err)
	}
	if listed, err := repositories.StartedWorkItems.List(t.Context(), source); err != nil || len(listed) != links {
		t.Errorf("List() = (%+v, %v), want %d links", listed, err, links)
	}
	for _, entry := range conversation(t, repositories, source) {
		if entry.Operation == "created:"+id {
			t.Errorf("the conversation of the source has %+v, want nothing of a Work Item that was not created", entry)
		}
	}
}

// RunStartedWorkItems runs the conformance tests of WorkItems.CreateFrom and
// StartedWorkItems (UI-Q31, M7-Q6, Q14, Q22, Q23, Q28, Q34, Q40, Q42): a Work
// Item, its link to its Source Work Item, and the entry in the source's
// conversation are stored together or not at all, once per key and per ID, also
// for creations at the same time, and never over max_per_source.
func RunStartedWorkItems(t *testing.T, open Open) {
	t.Run("AStartedWorkItemIsCreatedWhole", func(t *testing.T) {
		repositories := open(t)
		create(t, repositories, "source-1")
		create(t, repositories, "source-2")
		creation := creationOf("source-1", "started-1", "S1")
		creation.Item.Entries = []repository.Entry{omnigrexEntry("created:started-1")}
		creation.Link.DependsOn = []string{"S3", "S2"}
		creation.Link.Pins = []repository.PlanPin{{WorkItem: "source-1", Revision: 2}, {WorkItem: "root-1", Revision: 1}}
		created := createFrom(t, repositories, creation)
		if got, err := repositories.WorkItems.Get(t.Context(), "started-1"); err != nil || got.Number != created.Number || got.Workflow != "slice" {
			t.Errorf("Get() = (%+v, %v), want the created Work Item", got, err)
		}
		links := repositories.StartedWorkItems
		if got, err := links.Get(t.Context(), "source-1", "S1"); err != nil || !reflect.DeepEqual(got, *creation.Link) {
			t.Errorf("Get() of the link = (%+v, %v), want %+v", got, err, *creation.Link)
		}
		if got, err := links.Source(t.Context(), "started-1"); err != nil || !reflect.DeepEqual(got, *creation.Link) {
			t.Errorf("Source() = (%+v, %v), want %+v", got, err, *creation.Link)
		}
		if entries := conversation(t, repositories, "started-1"); len(entries) != 1 {
			t.Errorf("the conversation of the created Work Item = %+v, want its one entry", entries)
		}
		if entries := conversation(t, repositories, "source-1"); len(entries) != 1 || entries[0].Text != "Created "+repository.WorkItemName(created.Number)+"." {
			t.Errorf("the conversation of the source = %+v, want the one entry that names %s", entries, repository.WorkItemName(created.Number))
		}
		// The same key in another source is other work.
		other := createFrom(t, repositories, creationOf("source-2", "started-2", "S1"))
		if got, err := links.Get(t.Context(), "source-2", "S1"); err != nil || got.WorkItem != other.ID || got.DependsOn != nil || got.Pins != nil {
			t.Errorf("Get() of the key in another source = (%+v, %v), want %s without dependencies and pins", got, err, other.ID)
		}
		if _, err := links.Get(t.Context(), "source-1", "S9"); !errors.Is(err, repository.ErrNotFound) {
			t.Errorf("Get() of an unknown key error = %v, want ErrNotFound", err)
		}
		if _, err := links.Source(t.Context(), "source-1"); !errors.Is(err, repository.ErrNotFound) {
			t.Errorf("Source() of a Work Item without a source error = %v, want ErrNotFound", err)
		}
	})
	t.Run("AnActionCreatesAWorkItemWithoutALink", func(t *testing.T) {
		repositories := open(t)
		create(t, repositories, "source-1")
		creation := creationOf("source-1", "planned-1", "")
		creation.Item.Workflow = ""
		first := createFrom(t, repositories, creation)
		if listed, err := repositories.StartedWorkItems.List(t.Context(), "source-1"); err != nil || len(listed) != 0 {
			t.Errorf("List() = (%+v, %v), want no Started Work Item", listed, err)
		}
		again, created, err := repositories.WorkItems.CreateFrom(t.Context(), creation)
		if err != nil || created || again.Number != first.Number {
			t.Errorf("CreateFrom() again = (%+v, %t, %v), want the first Work Item, %d", again, created, err, first.Number)
		}
		if entries := conversation(t, repositories, "source-1"); len(entries) != 1 {
			t.Errorf("the conversation of the source = %+v, want one entry", entries)
		}
	})
	t.Run("ARepeatedKeyReturnsTheFirstWorkItem", func(t *testing.T) {
		repositories := open(t)
		create(t, repositories, "source-1")
		first := creationOf("source-1", "started-1", "S1")
		first.Limit = 1
		created := createFrom(t, repositories, first)
		again := creationOf("source-1", "started-2", "S1")
		again.Limit, again.Link.Content, again.Link.Pins = 1, strings.Repeat("b", 64), []repository.PlanPin{{WorkItem: "source-1", Revision: 1}}
		got, second, err := repositories.WorkItems.CreateFrom(t.Context(), again)
		if err != nil || second || got.ID != "started-1" || got.Number != created.Number {
			t.Errorf("CreateFrom() of the key again = (%+v, %t, %v), want started-1, also at the limit", got, second, err)
		}
		if link, err := repositories.StartedWorkItems.Get(t.Context(), "source-1", "S1"); err != nil || !reflect.DeepEqual(link, *first.Link) {
			t.Errorf("Get() = (%+v, %v), want the first link %+v unchanged", link, err, *first.Link)
		}
		wantNothingCreated(t, repositories, "source-1", "started-2", 1)
	})
	t.Run("TheSourceAsItIsStoredAdmitsTheCreation", func(t *testing.T) {
		repositories := open(t)
		create(t, repositories, "source-1")
		errClosed := errors.New("the source is closed")
		admitted := func(id, key string) repository.Creation {
			creation := creationOf("source-1", id, key)
			creation.Limit = 2
			creation.Admit = func(source repository.WorkItem) error {
				if source.ID != "source-1" || source.Closed {
					return errClosed
				}
				return nil
			}
			return creation
		}
		createFrom(t, repositories, admitted("started-1", "S1"))
		source, err := repositories.WorkItems.Get(t.Context(), "source-1")
		if err != nil {
			t.Fatal(err)
		}
		source.Closed = true
		if _, err := repositories.WorkItems.Save(t.Context(), source); err != nil {
			t.Fatal(err)
		}
		if _, _, err := repositories.WorkItems.CreateFrom(t.Context(), admitted("started-2", "S2")); !errors.Is(err, errClosed) {
			t.Errorf("CreateFrom() of a source that admits nothing error = %v, want its reason", err)
		}
		wantNothingCreated(t, repositories, "source-1", "started-2", 1)
		// The key names a Work Item already, whatever the source admits by now.
		if again, created, err := repositories.WorkItems.CreateFrom(t.Context(), admitted("started-3", "S1")); err != nil || created || again.ID != "started-1" {
			t.Errorf("CreateFrom() of the key again = (%s, %t, %v), want started-1", again.ID, created, err)
		}
		// The reason not to admit it comes before the limit.
		full := admitted("started-4", "S4")
		full.Limit = 1
		if _, _, err := repositories.WorkItems.CreateFrom(t.Context(), full); !errors.Is(err, errClosed) {
			t.Errorf("CreateFrom() over the limit error = %v, want the source's reason first", err)
		}
	})
	t.Run("CreationsAtTheSameTimeKeepTheKeyAndTheLimit", func(t *testing.T) {
		repositories := open(t)
		create(t, repositories, "source-1")
		var group sync.WaitGroup
		type result struct {
			id      string
			created bool
			err     error
		}
		results := make([]result, 8)
		for index := range results {
			group.Go(func() {
				// Two calls each of four keys, for three Work Items at most.
				key := fmt.Sprintf("S%d", index%4)
				creation := creationOf("source-1", "started-"+key, key)
				creation.Limit = 3
				item, created, err := repositories.WorkItems.CreateFrom(t.Context(), creation)
				results[index] = result{item.ID, created, err}
			})
		}
		group.Wait()
		created := 0
		for index, got := range results {
			if got.created {
				created++
			}
			if got.err != nil && !errors.Is(got.err, repository.ErrStartLimit) || got.err == nil && got.id != fmt.Sprintf("started-S%d", index%4) {
				t.Errorf("CreateFrom() %d = %+v, want its Work Item or ErrStartLimit", index, got)
			}
		}
		listed, err := repositories.StartedWorkItems.List(t.Context(), "source-1")
		if err != nil || created != 3 || len(listed) != 3 {
			t.Errorf("%d creations with the links %+v (%v), want 3", created, listed, err)
		}
		if entries := conversation(t, repositories, "source-1"); len(entries) != 3 {
			t.Errorf("the conversation of the source = %+v, want 3 entries", entries)
		}
	})
	t.Run("TheLimitCountsTheSourcesLinksIntoTheWorkflow", func(t *testing.T) {
		repositories := open(t)
		create(t, repositories, "source-1")
		create(t, repositories, "source-2")
		limited := func(source, id, key, workflow string) repository.Creation {
			creation := creationOf(source, id, key)
			creation.Limit, creation.Item.Workflow, creation.Link.Workflow = 2, workflow, workflow
			return creation
		}
		for _, creation := range []repository.Creation{
			limited("source-1", "started-1", "S1", "slice"), limited("source-1", "started-2", "F1", "feature"),
			limited("source-2", "started-3", "S1", "slice"), limited("source-1", "started-4", "S2", "slice"),
		} {
			createFrom(t, repositories, creation)
		}
		if _, _, err := repositories.WorkItems.CreateFrom(t.Context(), limited("source-1", "started-5", "S3", "slice")); !errors.Is(err, repository.ErrStartLimit) {
			t.Errorf("CreateFrom() over the limit error = %v, want ErrStartLimit", err)
		}
		wantNothingCreated(t, repositories, "source-1", "started-5", 3)
	})
	t.Run("ListReturnsTheNewestFirst", func(t *testing.T) {
		repositories := open(t)
		create(t, repositories, "source-1")
		create(t, repositories, "source-2")
		if listed, err := repositories.StartedWorkItems.List(t.Context(), "source-1"); err != nil || len(listed) != 0 {
			t.Fatalf("List() of a source without links = (%+v, %v), want none", listed, err)
		}
		for _, creation := range []repository.Creation{
			creationOf("source-1", "started-c", "S1"), creationOf("source-2", "started-x", "T1"), creationOf("source-1", "started-a", "S3"), creationOf("source-1", "started-b", "S2"),
		} {
			createFrom(t, repositories, creation)
		}
		listed, err := repositories.StartedWorkItems.List(t.Context(), "source-1")
		if err != nil {
			t.Fatal(err)
		}
		var keys []string
		for _, link := range listed {
			keys = append(keys, link.Key)
		}
		if want := []string{"S2", "S3", "S1"}; !reflect.DeepEqual(keys, want) {
			t.Errorf("List() keys = %q, want %q", keys, want)
		}
	})
	t.Run("AnInvalidCreationStoresNothing", func(t *testing.T) {
		repositories := open(t)
		create(t, repositories, "source-1")
		createWithIssue(t, repositories, "work-item-7", 7)
		dependsOn := func(keys []string) func(*repository.Creation) {
			return func(creation *repository.Creation) { creation.Link.DependsOn = keys }
		}
		pins := func(pins ...repository.PlanPin) func(*repository.Creation) {
			return func(creation *repository.Creation) { creation.Link.Pins = pins }
		}
		for name, change := range map[string]func(*repository.Creation){
			"no source":               func(creation *repository.Creation) { creation.Source = "" },
			"itself as its source":    func(creation *repository.Creation) { creation.Source = "started-1" },
			"no entry for its source": func(creation *repository.Creation) { creation.Entry = nil },
			"an invalid entry": func(creation *repository.Creation) {
				creation.Entry = func(int64) repository.Entry { return repository.Entry{} }
			},
			"a link of another source":    func(creation *repository.Creation) { creation.Link.Source = "source-2" },
			"a link of another Work Item": func(creation *repository.Creation) { creation.Link.WorkItem = "started-2" },
			"a link of another Workflow":  func(creation *repository.Creation) { creation.Link.Workflow = "feature" },
			"no limit":                    func(creation *repository.Creation) { creation.Limit = 0 },
			"no key":                      func(creation *repository.Creation) { creation.Link.Key = "" },
			"a key too long": func(creation *repository.Creation) {
				creation.Link.Key = strings.Repeat("k", repository.MaxStartKeyLength+1)
			},
			"content that is no digest":    func(creation *repository.Creation) { creation.Link.Content = "not a digest" },
			"its own key as a dependency":  dependsOn([]string{"S1"}),
			"a dependency twice":           dependsOn([]string{"S0", "S0"}),
			"an empty dependency":          dependsOn([]string{""}),
			"a dependency too long":        dependsOn([]string{strings.Repeat("k", repository.MaxStartKeyLength+1)}),
			"no dependencies but not nil":  dependsOn([]string{}),
			"too many dependencies":        dependsOn(manyKeys(repository.MaxDependsOn + 1)),
			"a pin before P1":              pins(repository.PlanPin{WorkItem: "source-1"}),
			"a pin without a Work Item":    pins(repository.PlanPin{Revision: 1}),
			"a Work Item pinned twice":     pins(repository.PlanPin{WorkItem: "source-1", Revision: 2}, repository.PlanPin{WorkItem: "source-1", Revision: 1}),
			"a pin of itself":              pins(repository.PlanPin{WorkItem: "started-1", Revision: 1}),
			"a Work Item without its text": func(creation *repository.Creation) { creation.Item.Texts = nil },
		} {
			creation := creationOf("source-1", "started-1", "S1")
			change(&creation)
			if _, _, err := repositories.WorkItems.CreateFrom(t.Context(), creation); !errors.Is(err, repository.ErrInvalid) {
				t.Errorf("CreateFrom() with %s error = %v, want ErrInvalid", name, err)
			}
			wantNothingCreated(t, repositories, "source-1", "started-1", 0)
		}
		if _, _, err := repositories.WorkItems.CreateFrom(t.Context(), creationOf("source-9", "started-1", "S1")); !errors.Is(err, repository.ErrNotFound) {
			t.Errorf("CreateFrom() of an unknown source error = %v, want ErrNotFound", err)
		}
		wantNothingCreated(t, repositories, "source-1", "started-1", 0)
	})
	t.Run("ACreatedWorkItemKeepsWhatItsIssueNeeds", func(t *testing.T) {
		repositories := open(t)
		create(t, repositories, "source-1")
		creation := creationOf("source-1", "started-1", "S1")
		creation.Item.Mirror = repository.Mirror{Changes: 1, Asked: writtenAt, Parent: issueOf(8), NestWaits: true}
		creation.Item.IssueLabels = []string{"slice", "backend"}
		for name, change := range map[string]func(*repository.WorkItem){
			"labels without a parent": func(item *repository.WorkItem) {
				item.Mirror.Parent, item.Mirror.NestWaits = repository.LinkedIssue{}, false
			},
			"nesting without a parent": func(item *repository.WorkItem) { item.Mirror.Parent, item.IssueLabels = repository.LinkedIssue{}, nil },
		} {
			parentless := creation
			parentless.Item = creation.Item.Clone()
			change(&parentless.Item)
			if _, _, err := repositories.WorkItems.CreateFrom(t.Context(), parentless); !errors.Is(err, repository.ErrInvalid) {
				t.Errorf("CreateFrom() with %s error = %v, want ErrInvalid", name, err)
			}
		}
		item := createFrom(t, repositories, creation)
		if got, err := repositories.WorkItems.Get(t.Context(), item.ID); err != nil || got.Mirror != creation.Item.Mirror || !reflect.DeepEqual(got.IssueLabels, creation.Item.IssueLabels) {
			t.Errorf("Get() = (%+v, %q, %v), want %+v and %q", got.Mirror, got.IssueLabels, err, creation.Item.Mirror, creation.Item.IssueLabels)
		}
		for name, change := range map[string]func(*repository.WorkItem){
			"another parent": func(item *repository.WorkItem) { item.Mirror.Parent = issueOf(9) },
			"no parent": func(item *repository.WorkItem) {
				item.Mirror.Parent, item.Mirror.NestWaits = repository.LinkedIssue{}, false
			},
			"other labels":       func(item *repository.WorkItem) { item.IssueLabels = []string{"slice"} },
			"no labels any more": func(item *repository.WorkItem) { item.IssueLabels = nil },
		} {
			next := item.Clone()
			change(&next)
			if _, err := repositories.WorkItems.Save(t.Context(), next); !errors.Is(err, repository.ErrInvalid) {
				t.Errorf("Save() with %s error = %v, want ErrInvalid", name, err)
			}
		}
		item.Mirror.NestWaits = false
		nested, err := repositories.WorkItems.Save(t.Context(), item)
		if err != nil {
			t.Fatalf("Save() of the nested Issue error = %v", err)
		}
		if got, err := repositories.WorkItems.Get(t.Context(), item.ID); err != nil || got.Mirror != item.Mirror {
			t.Errorf("Get() after the nesting = (%+v, %v), want %+v", got.Mirror, err, item.Mirror)
		}
		nested.Mirror.NestWaits = true
		if _, err := repositories.WorkItems.Save(t.Context(), nested); !errors.Is(err, repository.ErrInvalid) {
			t.Errorf("Save() of a nested Issue that waits again error = %v, want ErrInvalid", err)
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
