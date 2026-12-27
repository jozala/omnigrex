package workitem_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/coordinator/workitem"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

type fakeProvider struct{ err error }

func (provider fakeProvider) ValidateInvocation(mcp.Invocation, mcp.ToolDefinition) error {
	return provider.err
}

type fakePorts struct {
	item    workitem.WorkItem
	entries []workitem.Entry
	err     error
}

func (ports fakePorts) WorkItem(context.Context) (workitem.WorkItem, error) {
	return ports.item, ports.err
}

func (ports fakePorts) Conversation(context.Context) ([]workitem.Entry, error) {
	return ports.entries, ports.err
}

func (fakePorts) Authority() execution.TurnAuthority { return execution.TurnAuthority{} }

// noPorts are a Turn's ports without the coordinator's Work Item.
type noPorts struct{}

func (noPorts) Authority() execution.TurnAuthority { return execution.TurnAuthority{} }

func call(t *testing.T, provider fakeProvider, ports mcp.TurnPorts, name, arguments string) (string, error) {
	t.Helper()
	tools, err := workitem.Capabilities(provider)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools {
		if tool.Definition().Name == name {
			result, err := tool.Execute(t.Context(), mcp.Invocation{Name: name, Arguments: json.RawMessage(arguments), Class: mcp.ReadTool, Ports: ports})
			return string(result), err
		}
	}
	t.Fatalf("no tool %s", name)
	return "", nil
}

var written = time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)

func TestGetWorkItemAnswersTheWorkItemAsWritten(t *testing.T) {
	got, err := call(t, fakeProvider{}, fakePorts{item: workitem.WorkItem{
		Reference: "W-7", Repository: "acme/widgets", Workflow: "x", LinkedIssue: 3, Title: "Greet <all>", Description: "Say \"hi\" & more.",
		WrittenBy: "bob (human)", WrittenAt: written, Revision: 2,
	}}, mcp.ToolGetWorkItem, `{}`)
	want := `{"work_item":"W-7","repository":"acme/widgets","workflow":"x","linked_issue":3,"title":"Greet <all>","description":"Say \"hi\" & more.",` +
		`"written_by":"bob (human)","written_at":"2027-01-02T03:04:05Z","revision":2}`
	if err != nil || got != want {
		t.Errorf("get_work_item = %s, %v\nwant %s", got, err, want)
	}
}

func TestListConversationReturnsTheNewestEntriesThatFit(t *testing.T) {
	entry := func(position int64, text string) workitem.Entry {
		return workitem.Entry{Position: position, Kind: "message", Author: "bob (human)", At: written, Text: text}
	}
	half := strings.Repeat("ż", workitem.MaxText/2)
	// Position 4 is missing: positions ascend, and need not be consecutive.
	entries := []workitem.Entry{entry(1, "one"), entry(2, half), entry(3, half), entry(5, half+half+"!"), entry(6, "six")}
	for name, test := range map[string]struct {
		entries   []workitem.Entry
		arguments string
		positions []int64
		older     int
	}{
		"nothing written":                    {nil, `{}`, nil, 0},
		"everything":                         {entries[:1], `{}`, []int64{1}, 0},
		"what fits":                          {entries, `{}`, []int64{6}, 4},
		"the newest whole, however long":     {entries, `{"before":6}`, []int64{5}, 3},
		"exactly the bound":                  {entries, `{"before":5}`, []int64{2, 3}, 1},
		"the oldest":                         {entries, `{"before":2}`, []int64{1}, 0},
		"nothing before the first":           {entries, `{"before":1}`, nil, 0},
		"before a position without an entry": {entries, `{"before":4}`, []int64{2, 3}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := call(t, fakeProvider{}, fakePorts{entries: test.entries}, mcp.ToolListConversation, test.arguments)
			if err != nil {
				t.Fatal(err)
			}
			var answer struct {
				Entries []workitem.Entry `json:"entries"`
				Older   int              `json:"older_entries_left_out"`
				Note    string           `json:"note"`
			}
			if err := json.Unmarshal([]byte(got), &answer); err != nil {
				t.Fatal(err)
			}
			if answer.Entries == nil || len(answer.Entries) != len(test.positions) || answer.Older != test.older || (answer.Note != "") != (test.older > 0) {
				t.Fatalf("list_conversation = %d entries, %d left out, note %q, want positions %v and %d left out", len(answer.Entries), answer.Older, answer.Note, test.positions, test.older)
			}
			for index, position := range test.positions {
				if got := answer.Entries[index]; got.Position != position || got.Text != test.entries[indexOf(test.entries, position)].Text {
					t.Errorf("entry %d is at position %d with %d characters, want position %d, whole", index, got.Position, len(got.Text), position)
				}
			}
		})
	}
}

// list_reviews returns the Reviews of the conversation alone, whole and by the
// bound of list_conversation, which counts their inline comments too (UI-Q25).
func TestListReviewsReturnsTheReviewsOfTheConversation(t *testing.T) {
	review := func(position int64, text string) workitem.Entry {
		return workitem.Entry{Position: position, Kind: "review", Author: "bob (human)", At: written, Text: "Look.", ChangeProposal: 3, Review: &repository.Review{
			Verdict: "changes_requested", Commit: "c1", Comments: []repository.InlineComment{{Path: "a.go", StartLine: 3, Line: 5, Side: "LEFT", Text: text}},
		}}
	}
	message := workitem.Entry{Position: 2, Kind: "message", Author: "bob (human)", At: written, Text: "Hello."}
	entries := []workitem.Entry{review(1, strings.Repeat("ż", workitem.MaxText)), message, review(3, "Shorter.")}
	const newest = `{"position":3,"kind":"review","author":"bob (human)","at":"2027-01-02T03:04:05Z","text":"Look.","change_proposal":3,` +
		`"review":{"verdict":"changes_requested","commit":"c1","comments":[{"path":"a.go","start_line":3,"line":5,"side":"LEFT","text":"Shorter."}]}}`
	for name, test := range map[string]struct {
		entries         []workitem.Entry
		arguments, want string
	}{
		"none":     {[]workitem.Entry{message}, `{}`, `{"entries":[],"older_entries_left_out":0}`},
		"one":      {entries[1:], `{}`, `{"entries":[` + newest + `],"older_entries_left_out":0}`},
		"the rest": {entries, `{}`, `{"entries":[` + newest + `],"older_entries_left_out":1,"note":"Call list_reviews with before 3 to read the entries before these."}`},
	} {
		// The provider's port returns a new slice for every call.
		got, err := call(t, fakeProvider{}, fakePorts{entries: slices.Clone(test.entries)}, mcp.ToolListReviews, test.arguments)
		if err != nil || got != test.want {
			t.Errorf("%s: list_reviews = %s, %v\nwant %s", name, got, err, test.want)
		}
	}
	if got, err := call(t, fakeProvider{}, fakePorts{entries: slices.Clone(entries)}, mcp.ToolListReviews, `{"before":3}`); err != nil || !strings.HasPrefix(got, `{"entries":[{"position":1,`) || !strings.HasSuffix(got, `"older_entries_left_out":0}`) {
		t.Errorf("list_reviews before 3 = %.200s, %v, want the Review at position 1, whole", got, err)
	}
}

func indexOf(entries []workitem.Entry, position int64) int {
	for index, entry := range entries {
		if entry.Position == position {
			return index
		}
	}
	return -1
}

func TestCallsThatCannotBeAnswered(t *testing.T) {
	failed := errors.New("the repository is gone")
	for _, name := range []string{mcp.ToolGetWorkItem, mcp.ToolListConversation, mcp.ToolListReviews} {
		if _, err := call(t, fakeProvider{err: mcp.ErrInvalidInvocation}, fakePorts{}, name, `{}`); !errors.Is(err, mcp.ErrInvalidInvocation) {
			t.Errorf("%s of an invalid invocation: error = %v, want ErrInvalidInvocation", name, err)
		}
		if _, err := call(t, fakeProvider{}, noPorts{}, name, `{}`); !errors.Is(err, mcp.ErrToolDependency) {
			t.Errorf("%s without the coordinator's ports: error = %v, want ErrToolDependency", name, err)
		}
		if _, err := call(t, fakeProvider{}, fakePorts{err: failed}, name, `{}`); !errors.Is(err, mcp.ErrToolDependency) || !errors.Is(err, failed) {
			t.Errorf("%s after a failed read: error = %v, want ErrToolDependency with its cause", name, err)
		}
	}
	if _, err := workitem.Capabilities(nil); !errors.Is(err, mcp.ErrInvalidConfiguration) {
		t.Errorf("Capabilities(nil) error = %v, want ErrInvalidConfiguration", err)
	}
}
