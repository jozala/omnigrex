// Package workitem holds the get_work_item, list_conversation, and
// list_reviews MCP capabilities of the configurable coordinator (decisions
// 0103 and 0109, UI-Q8): every Role's Turn reads its Work Item's title and
// description, its conversation, and the Reviews in it from the coordinator's
// records, through the registration-bound Ports of the Turn, and never from
// the Code Host.
package workitem

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/mcp"
)

// MaxText bounds the characters of the texts that one list_conversation or
// list_reviews call returns; a longer newest entry is returned whole.
const MaxText = 64000

// WorkItem is the Work Item as get_work_item reports it. The authors and the
// Linked Issue are named as a prompt names them.
type WorkItem struct {
	Reference   string    `json:"work_item"`
	Repository  string    `json:"repository"`
	Workflow    string    `json:"workflow"`
	LinkedIssue int64     `json:"linked_issue,omitempty"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	WrittenBy   string    `json:"written_by"`
	WrittenAt   time.Time `json:"written_at"`
	Revision    int       `json:"revision"`
}

// Entry is one entry of the conversation as list_conversation and
// list_reviews report it.
type Entry struct {
	Position int64     `json:"position"`
	Kind     string    `json:"kind"`
	Author   string    `json:"author"`
	At       time.Time `json:"at"`
	Text     string    `json:"text"`
	// ChangeProposal is the number of the Change Proposal the entry was
	// written on, and URL the comment or the review it was ingested from.
	ChangeProposal int64  `json:"change_proposal,omitempty"`
	URL            string `json:"url,omitempty"`
	Edited         bool   `json:"edited,omitempty"`
	Deleted        bool   `json:"deleted,omitempty"`
	// Review is the verdict of a Review, with the commit it judged and its
	// inline comments, or nil for any other entry.
	Review *repository.Review `json:"review,omitempty"`
}

// size counts the characters of the entry's texts.
func (entry Entry) size() int {
	size := utf8.RuneCountInString(entry.Text)
	if entry.Review != nil {
		for _, comment := range entry.Review.Comments {
			size += utf8.RuneCountInString(comment.Text)
		}
	}
	return size
}

// Ports are the coordinator's registration-bound ports of one Turn.
type Ports interface {
	// WorkItem returns the Turn's Work Item with its current title and
	// description.
	WorkItem(ctx context.Context) (WorkItem, error)
	// Conversation returns every entry of its conversation, oldest first.
	Conversation(ctx context.Context) ([]Entry, error)
}

// Provider is what the tools read through the integration provider whose MCP
// group serves the Turn's scope.
type Provider interface {
	// ValidateInvocation validates an invocation of the tool against its
	// definition, as the provider's group validates its own tools'.
	ValidateInvocation(invocation mcp.Invocation, tool mcp.ToolDefinition) error
}

// Capabilities returns the get_work_item, list_conversation, and list_reviews
// capabilities.
func Capabilities(provider Provider) ([]mcp.Capability, error) {
	if provider == nil {
		return nil, fmt.Errorf("%w: get_work_item, list_conversation, and list_reviews need the integration provider of their scope", mcp.ErrInvalidConfiguration)
	}
	return []mcp.Capability{
		tool{provider: provider, definition: getWorkItem, read: readWorkItem},
		tool{provider: provider, definition: listConversation, read: readConversation},
		tool{provider: provider, definition: listReviews, read: readReviews},
	}, nil
}

var getWorkItem = mcp.ToolDefinition{
	Name:        mcp.ToolGetWorkItem,
	Description: "Read the current Work Item: its reference, repository, Workflow, and current title and description, with who last wrote the description and when.",
	InputSchema: mcp.EmptyObjectSchema(),
	Class:       mcp.ReadTool,
}

var listConversation = mcp.ToolDefinition{
	Name: mcp.ToolListConversation,
	Description: "Read the conversation of the current Work Item, oldest first: what humans, bots, agents, and Omnigrex wrote on the Work Item and its Change Proposal, " +
		"with question rounds, answers, outcomes, Stage outputs, Human Handoffs, refusals, and Reviews. " +
		"One call returns the newest entries that fit; when older ones are left out, the answer says how many, and before with the first returned position reads them. " +
		"A plan revision is named, such as P1; read its text with get_plan.",
	InputSchema: pageSchema,
	Class:       mcp.ReadTool,
}

var listReviews = mcp.ToolDefinition{
	Name: mcp.ToolListReviews,
	Description: "Read the Reviews of the current Work Item, oldest first, by anyone: agents, humans on GitHub or in Omnigrex, and bots. " +
		"Each has its author, text, verdict (approved, changes_requested, or commented), the commit it judged, and its inline comments with file, lines, and side (LEFT is the file before the change; start_side is the side of start_line when it is the other one). " +
		"A verdict stays as it was given: a Review that was dismissed on GitHub since is not marked. " +
		"One call returns the newest Reviews that fit; when older ones are left out, the answer says how many, and before with the first returned position reads them. " +
		"Read the state of the inline threads on GitHub with list_review_threads.",
	InputSchema: pageSchema,
	Class:       mcp.ReadTool,
}

var pageSchema = mcp.ObjectSchema(map[string]any{
	"before": map[string]any{
		"type": "integer", "minimum": 1, "maximum": math.MaxInt32,
		"description": "Return only entries before this position, to read older entries than an earlier call returned.",
	},
})

type tool struct {
	provider   Provider
	definition mcp.ToolDefinition
	read       func(ctx context.Context, ports Ports, arguments json.RawMessage) (any, error)
}

func (tool tool) Definition() mcp.ToolDefinition { return tool.definition }

func (tool tool) Execute(ctx context.Context, invocation mcp.Invocation) (json.RawMessage, error) {
	if err := tool.provider.ValidateInvocation(invocation, tool.definition); err != nil {
		return nil, err
	}
	ports, ok := invocation.Ports.(Ports)
	if !ok {
		return nil, mcp.ErrToolDependency
	}
	answer, err := tool.read(ctx, ports, invocation.Arguments)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", mcp.ErrToolDependency, tool.definition.Name, err)
	}
	// The texts read as written, without the HTML escapes of JSON.
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(answer); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(encoded.Bytes(), []byte("\n")), nil
}

func readWorkItem(ctx context.Context, ports Ports, _ json.RawMessage) (any, error) {
	return ports.WorkItem(ctx)
}

// page is the answer of list_conversation and list_reviews: Older counts the
// entries before the first returned one.
type page struct {
	Entries []Entry `json:"entries"`
	Older   int     `json:"older_entries_left_out"`
	Note    string  `json:"note,omitempty"`
}

func readConversation(ctx context.Context, ports Ports, arguments json.RawMessage) (any, error) {
	entries, err := ports.Conversation(ctx)
	if err != nil {
		return nil, err
	}
	return newest(mcp.ToolListConversation, entries, arguments)
}

func readReviews(ctx context.Context, ports Ports, arguments json.RawMessage) (any, error) {
	entries, err := ports.Conversation(ctx)
	if err != nil {
		return nil, err
	}
	return newest(mcp.ToolListReviews, slices.DeleteFunc(entries, func(entry Entry) bool { return entry.Review == nil }), arguments)
}

// newest is the page of the newest of entries that arguments select, for the
// tool of that name.
func newest(name string, entries []Entry, arguments json.RawMessage) (any, error) {
	var selected struct {
		Before int64 `json:"before"`
	}
	if err := json.Unmarshal(arguments, &selected); err != nil {
		return nil, err
	}
	end := len(entries)
	for selected.Before != 0 && end > 0 && entries[end-1].Position >= selected.Before {
		end--
	}
	first, used := end, 0
	for first > 0 {
		size := entries[first-1].size()
		if first < end && used+size > MaxText {
			break
		}
		used += size
		first--
	}
	answer := page{Entries: append([]Entry{}, entries[first:end]...), Older: first}
	if first > 0 {
		answer.Note = fmt.Sprintf("Call %s with before %d to read the entries before these.", name, entries[first].Position)
	}
	return answer, nil
}
