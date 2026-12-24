package repository

import (
	"context"
	"errors"
	"fmt"
)

// ErrStartLimit reports a creation of a Started Work Item over the started
// Workflow's max_per_source (M7-Q23).
var ErrStartLimit = errors.New("the Source Work Item started as many Work Items into the Workflow as it may")

// MaxStartKeyLength bounds the key of a Started Work Item.
const MaxStartKeyLength = 64

// MaxDependsOn bounds the keys a Started Work Item depends on (M7-Q40).
const MaxDependsOn = 100

// Creation is a Work Item that a Workflow of the Work Item Source, its Source
// Work Item, creates (WorkItems.CreateFrom), by an action or by a Dispatcher's
// call.
type Creation struct {
	Source string
	// Item is the Work Item, whose ID the action or the call derives, so that a
	// repeated one names the same.
	Item WorkItem
	// Link is the link of a Work Item that a Dispatcher starts, or nil. Limit
	// is how many the source may start into the link's Workflow.
	Link  *StartedWorkItem
	Limit int
	// Admit, unless it is nil, refuses the creation with its error, by the
	// source as it is stored when the creation is, before anything of it is
	// (M7-Q22). It is not asked for a link that the source has already.
	Admit func(source WorkItem) error
	// Entry is the entry that tells of the created Work Item of number in the
	// conversation of the source.
	Entry func(number int64) Entry
}

// StartedWorkItem is the link of a Started Work Item to its Source Work Item
// (M7-Q22): the Source Work Item, the key that names the work within it, the
// Workflow it was started into, and the SHA-256 of its content, by which a
// repeated create_work_item with the same key is the same Work Item (M7-Q6).
// DependsOn are the keys of the Started Work Items of the same source that it
// depends on, distinct and never its own, nil for none: recorded with the link
// and never acted on (M7-Q40). Pins are its Pinned plans, nearest source first,
// nil for none (M7-Q34, Q42). A link is stored with its Work Item
// (WorkItems.CreateFrom) and never changes, and a Work Item has at most one
// source (M7-Q14, Q71).
type StartedWorkItem struct {
	Source, Key, Workflow, Content string
	DependsOn                      []string
	WorkItem                       string
	Pins                           []PlanPin
}

// PlanPin is a Pinned plan (M7-Q34, Q42): the plan revision Revision,
// counted from 1 as P1, P2, and so on (M6-Q6), of the Work Item WorkItem,
// which a Started Work Item references from its creation. It copies
// nothing: the plan's text and commit are read from the pinned Work Item's
// records, which are kept as long as the Work Item's (M7-Q35).
type PlanPin struct {
	WorkItem string
	Revision int
}

// StartedWorkItems reads the links of Started Work Items to their Source Work
// Items (M7-Q22).
type StartedWorkItems interface {
	// Get returns the source's link of key, or ErrNotFound.
	Get(ctx context.Context, source, key string) (StartedWorkItem, error)
	// List returns every link of the source, the one of the newest Work Item
	// first (M7-Q28); none for a Work Item that started none.
	List(ctx context.Context, source string) ([]StartedWorkItem, error)
	// Source returns the link that records workItem as its Started Work
	// Item, or ErrNotFound for a Work Item that no Dispatcher started.
	Source(ctx context.Context, workItem string) (StartedWorkItem, error)
}

// ValidateCreation checks what creation tells beside its Work Item, before a
// binding stores it.
func ValidateCreation(creation Creation) error {
	link := creation.Link
	switch {
	case creation.Source == "" || creation.Item.ID == creation.Source || creation.Entry == nil:
		return invalid("a created Work Item has another one as its source, whose conversation tells of it")
	case link == nil:
		return ValidateEntry(creation.Entry(1))
	case link.Source != creation.Source || link.WorkItem != creation.Item.ID || link.Workflow == "" || link.Workflow != creation.Item.Workflow || creation.Limit <= 0:
		return invalid("a Started Work Item link names its source, its Work Item, and the Workflow that runs on it, with a positive limit")
	case link.Key == "" || len(link.Key) > MaxStartKeyLength:
		return invalid("a Started Work Item link needs a key of at most 64 bytes")
	case !sha256Hex(link.Content):
		return invalid("a Started Work Item link needs the SHA-256 of its content")
	case !validDependsOn(*link):
		return invalid(fmt.Sprintf("a Started Work Item link depends on at most %d distinct keys of at most 64 bytes, never its own", MaxDependsOn))
	case !validPins(*link):
		return invalid("a Started Work Item link pins plan revisions numbered from 1 of distinct Work Items other than itself")
	}
	return ValidateEntry(creation.Entry(1))
}

// validPins reports whether the Pins of link name each a plan revision,
// numbered from 1, of another Work Item than the Started Work Item, and no Work
// Item twice.
func validPins(link StartedWorkItem) bool {
	seen := map[string]bool{link.WorkItem: true}
	for _, pin := range link.Pins {
		if pin.WorkItem == "" || pin.Revision < 1 || seen[pin.WorkItem] {
			return false
		}
		seen[pin.WorkItem] = true
	}
	return true
}

// validDependsOn reports whether the keys link depends on are at most
// MaxDependsOn distinct keys, none empty, too long, or its own, and nil
// when there are none.
func validDependsOn(link StartedWorkItem) bool {
	if link.DependsOn != nil && len(link.DependsOn) == 0 || len(link.DependsOn) > MaxDependsOn {
		return false
	}
	seen := make(map[string]bool, len(link.DependsOn))
	for _, key := range link.DependsOn {
		if key == "" || len(key) > MaxStartKeyLength || key == link.Key || seen[key] {
			return false
		}
		seen[key] = true
	}
	return true
}
