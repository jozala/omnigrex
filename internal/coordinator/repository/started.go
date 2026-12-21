package repository

import (
	"context"
	"encoding/json"
	"errors"
	"time"
	"unicode/utf8"
)

// ErrStartLimit reports a reservation of a Started Work Item over the
// started Workflow's max_per_source (M7-Q23).
var ErrStartLimit = errors.New("the Source Work Item started as many Work Items into the Workflow as it may")

// MaxStartKeyLength bounds the key of a Started Work Item.
const MaxStartKeyLength = 64

// StartSettlement is why a link of a Started Work Item needs no completion
// any more (StartedWorkItems.Unbound).
type StartSettlement string

const (
	// StartBound settles a link whose Started Work Item is bound. It is
	// final.
	StartBound StartSettlement = "BOUND"
	// StartClosed settles a link whose Started Work Item's subject was
	// closed before it was bound: a closed subject starts no work (Q12), so
	// nothing binds it, and it stays a closed Started Work Item of its
	// Source Work Item. It is final.
	StartClosed StartSettlement = "CLOSED"
	// StartRetired settles a link of a reserved key whose subject the
	// coordinator did not find once no call of the key could still create
	// it, so it stops looking. A call again with the same key still creates
	// and records the subject, which ends the retirement.
	StartRetired StartSettlement = "RETIRED"
)

// StartedWorkItem is the link of a Started Work Item to its Source Work
// Item (M7-Q22): the Source Work Item, the key that names the work within
// it, the Workflow it was started into, its title, and the SHA-256 of its
// content, by which a repeated create_work_item with the same key is the
// same Work Item (M7-Q6). Reserved is when the key was reserved, on the
// coordinator's clock, before the Work Item's subject was created; WorkItem
// and Subject are the Started Work Item and the integration's reference to
// it once its subject exists, empty until then. Settled and SettledAt are
// why and when the link stopped needing completion, empty until then. A
// link records its Started Work Item once and a final settlement once, and
// a Work Item has at most one source (M7-Q14, Q71).
type StartedWorkItem struct {
	Source, Key, Workflow, Title, Content string
	Reserved                              time.Time
	WorkItem                              string
	Subject                               json.RawMessage
	Settled                               StartSettlement
	SettledAt                             time.Time
}

// Started reports whether the link records its Started Work Item.
func (link StartedWorkItem) Started() bool { return link.WorkItem != "" }

// Fits reports whether settlement can settle the link: BOUND and CLOSED
// one that records its Started Work Item, and RETIRED one that records
// none.
func (link StartedWorkItem) Fits(settlement StartSettlement) bool {
	switch settlement {
	case StartBound, StartClosed:
		return link.Started()
	case StartRetired:
		return !link.Started()
	}
	return false
}

// StartedWorkItems stores the links of Started Work Items to their Source
// Work Items (M7-Q22).
type StartedWorkItems interface {
	// Reserve records link, which records no Started Work Item and no
	// settlement yet, as the
	// Source Work Item's link of its key, unless the source already holds a
	// link of that key, which it returns unchanged with reserved false. A new
	// link is reserved only while the source holds fewer than limit links
	// into the link's Workflow; otherwise it is ErrStartLimit. An invalid
	// link is ErrInvalid.
	Reserve(ctx context.Context, link StartedWorkItem, limit int) (stored StartedWorkItem, reserved bool, err error)
	// Start records the Started Work Item and its subject on the source's
	// link of key, which ends its retirement, and returns the link.
	// Recording the same ones again changes nothing; a link that records
	// another Work Item, a Work Item that another link records, or an
	// unknown link is ErrInvalid or ErrNotFound.
	Start(ctx context.Context, source, key, workItem string, subject json.RawMessage) (StartedWorkItem, error)
	// Get returns the source's link of key, or ErrNotFound.
	Get(ctx context.Context, source, key string) (StartedWorkItem, error)
	// Source returns the link that records workItem as its Started Work
	// Item, or ErrNotFound for a Work Item that no Dispatcher started.
	Source(ctx context.Context, workItem string) (StartedWorkItem, error)
	// Settle records settlement at the time at on the source's link of key
	// and returns the link. A link that is settled already, or that
	// settlement does not fit (StartedWorkItem.Fits), is returned
	// unchanged, so a concurrent change wins. An unknown link is
	// ErrNotFound, and an unknown settlement ErrInvalid.
	Settle(ctx context.Context, source, key string, settlement StartSettlement, at time.Time) (StartedWorkItem, error)
	// Unbound returns at most limit links that are not settled, oldest
	// reservation first: every one that records its Started Work Item, and
	// every one that records none whose key was reserved at or before
	// reservedBefore.
	Unbound(ctx context.Context, reservedBefore time.Time, limit int) ([]StartedWorkItem, error)
}

// ValidateStartedWorkItem checks a link before a binding stores it.
func ValidateStartedWorkItem(link StartedWorkItem) error {
	switch {
	case link.Source == "" || len(link.Source) > 256:
		return invalid("a Started Work Item link needs its Source Work Item")
	case link.Key == "" || len(link.Key) > MaxStartKeyLength:
		return invalid("a Started Work Item link needs a key of at most 64 bytes")
	case link.Workflow == "" || link.Title == "" || !utf8.ValidString(link.Title):
		return invalid("a Started Work Item link needs its Workflow and title")
	case !sha256Hex(link.Content):
		return invalid("a Started Work Item link needs the SHA-256 of its content")
	case link.Reserved.IsZero():
		return invalid("a Started Work Item link needs the time its key was reserved")
	case (link.WorkItem == "") != (len(link.Subject) == 0) || len(link.Subject) != 0 && !jsonObject(link.Subject) || link.WorkItem == link.Source:
		return invalid("a Started Work Item link records its Started Work Item with its subject, a JSON object, and never its source")
	case (link.Settled == "") != link.SettledAt.IsZero() || link.Settled != "" && !link.Fits(link.Settled):
		return invalid("a Started Work Item link records when it was settled, BOUND or CLOSED with its Started Work Item, RETIRED without it")
	}
	return nil
}
