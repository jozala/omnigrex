package repository

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
	"unicode/utf8"
)

// ErrStartLimit reports a reservation of a Started Work Item over the
// started Workflow's max_per_source (M7-Q23).
var ErrStartLimit = errors.New("the Source Work Item started as many Work Items into the Workflow as it may")

// MaxStartKeyLength bounds the key of a Started Work Item.
const MaxStartKeyLength = 64

// MaxDependsOn bounds the keys a Started Work Item depends on (M7-Q40).
const MaxDependsOn = 100

// StartSettlement is why a link of a Started Work Item needs no binding
// any more (StartedWorkItems.Unfinished).
type StartSettlement string

const (
	// StartBound settles a link whose Started Work Item is bound. It is
	// final.
	StartBound StartSettlement = "BOUND"
	// StartClosed settles a link whose Started Work Item's subject was
	// closed, or gone, when the coordinator would have bound it: a closed
	// subject starts no work (Q12), so the coordinator never binds it, and
	// it stays a closed Started Work Item of its Source Work Item. It is
	// final. It says nothing about whether the Work Item exists: a human
	// who reopens the subject can bind it with its binding label, and a
	// binding that raced the settlement can have created it.
	StartClosed StartSettlement = "CLOSED"
	// StartRetired settles a link of a reserved key whose subject the
	// coordinator did not find once no call of the key could still create
	// it, so it stops looking. A call again with the same key ends the
	// retirement before it creates anything (StartedWorkItems.Call).
	StartRetired StartSettlement = "RETIRED"
)

// StartLink is the state of the comment that links a Started Work Item
// from its Source Work Item's subject.
type StartLink string

const (
	// StartLinked records that the linking comment exists.
	StartLinked StartLink = "POSTED"
	// StartUnlinkable records that the linking comment failed for good,
	// such as on a Source Work Item's subject that is gone, so the
	// coordinator stopped trying.
	StartUnlinkable StartLink = "ABANDONED"
)

// StartedWorkItem is the link of a Started Work Item to its Source Work
// Item (M7-Q22): the Source Work Item, the key that names the work within
// it, the Workflow it was started into, its title, and the SHA-256 of its
// content, by which a repeated create_work_item with the same key is the
// same Work Item (M7-Q6). DependsOn are the keys of the Started Work Items
// of the same source that it depends on, distinct and never its own, nil
// for none: recorded with the link and never acted on in M7 (M7-Q40).
// Reserved is when the key was reserved, on the
// coordinator's clock, before the Work Item's Issue was created, and
// Called when the latest call that may create the Issue began, Reserved
// until a call again. WorkItem and Issue are the Started Work Item and its
// Linked Issue, in its source's repository (M7-Q12), once the Issue exists,
// empty until then. Settled and SettledAt are why and when the link stopped needing a
// binding, and Linked the state of its linking comment, empty until then.
// Pins are the Pinned plans of the Started Work Item, nearest source first,
// nil for none (M7-Q34, Q42): those of the latest call that may create its
// subject, recorded with the reservation and replaced by each call again
// before it creates anything, and never changed once the link records its
// Started Work Item. Reported records, on a CLOSED link only, that the
// built-in work_item.closed of its closure reached its source (M7-Q78):
// the CLOSED settlement records the closure first, so the coordinator
// delivers the event without deciding again from the subject's state. A
// link records its Started Work Item once, a final settlement once, its
// linking comment's state once, and its report once, and a Work Item has
// at most one source (M7-Q14, Q71).
type StartedWorkItem struct {
	Source, Key, Workflow, Title, Content string
	DependsOn                             []string
	Reserved, Called                      time.Time
	WorkItem                              string
	Issue                                 LinkedIssue
	Settled                               StartSettlement
	SettledAt                             time.Time
	Linked                                StartLink
	Pins                                  []PlanPin
	Reported                              bool
}

// Finished reports whether the coordinator has nothing left to do for the
// link but its linking comment: it is settled, and a CLOSED link reported
// its closure to its source.
func (link StartedWorkItem) Finished() bool {
	return link.Settled != "" && (link.Settled != StartClosed || link.Reported)
}

// PlanPin is a Pinned plan (M7-Q34, Q42): the plan revision Revision,
// counted from 1 as P1, P2, and so on (M6-Q6), of the Work Item WorkItem,
// which a Started Work Item references from its creation. It copies
// nothing: the plan's text, commit, and Issue are read from the pinned Work
// Item's records, which are kept as long as the Work Item's (M7-Q35).
type PlanPin struct {
	WorkItem string
	Revision int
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
	// Reserve records link, which records no Started Work Item, no
	// settlement, and no linking comment yet, and whose Called is its
	// Reserved or zero for it, with its Pins, as the Source Work Item's
	// link of its key,
	// unless the source already holds a link of that key, which it returns
	// unchanged with reserved false. A new link is reserved only while the
	// source holds fewer than limit links into the link's Workflow;
	// otherwise it is ErrStartLimit. An invalid link is ErrInvalid.
	Reserve(ctx context.Context, link StartedWorkItem, limit int) (stored StartedWorkItem, reserved bool, err error)
	// Start records issue as the Issue of the Started Work Item on the
	// source's link of key, which ends its retirement, and returns the
	// link. The Started Work Item is the one that issue is linked to
	// already, such as one that a human bound meanwhile, or else workItem,
	// a new ID, to which this links issue in the same write
	// (WorkItems.Linked), before the Work Item itself exists. Recording the
	// same Issue again changes nothing; a link that records another Issue,
	// a Work Item that another link records, or an unknown link is
	// ErrInvalid or ErrNotFound.
	Start(ctx context.Context, source, key, workItem string, issue LinkedIssue) (StartedWorkItem, error)
	// Call records at, unless it is earlier, as the latest call of the
	// source's link of key that may create its subject, with pins as the
	// link's Pins, and ends the link's retirement, in one write, before the
	// call creates anything, and returns the link. A call earlier than the
	// latest one changes no Pins. A link that records its Started Work
	// Item is returned unchanged. An unknown link is ErrNotFound, and
	// invalid pins ErrInvalid.
	Call(ctx context.Context, source, key string, at time.Time, pins []PlanPin) (StartedWorkItem, error)
	// Get returns the source's link of key, or ErrNotFound.
	Get(ctx context.Context, source, key string) (StartedWorkItem, error)
	// List returns every link of the source, the one reserved last first
	// (M7-Q28); none for a Work Item that started none.
	List(ctx context.Context, source string) ([]StartedWorkItem, error)
	// Source returns the link that records workItem as its Started Work
	// Item, or ErrNotFound for a Work Item that no Dispatcher started.
	Source(ctx context.Context, workItem string) (StartedWorkItem, error)
	// Settle records settlement at the time at on the stored link of
	// link's source and key, as the caller read it, and returns the stored
	// link. A link that is settled already, that settlement does not fit
	// (StartedWorkItem.Fits), or, for RETIRED, whose latest call is no
	// longer link.Called, is returned unchanged, so a concurrent change,
	// such as a call again, wins. An unknown link is ErrNotFound, and an
	// unknown settlement ErrInvalid.
	Settle(ctx context.Context, link StartedWorkItem, settlement StartSettlement, at time.Time) (StartedWorkItem, error)
	// Link records linked on the source's link of key, which records its
	// Started Work Item and no linking comment's state yet, and returns the
	// link and true; any other link is returned unchanged with false, so of
	// concurrent calls only the one that recorded the state reports it. An
	// unknown link is ErrNotFound, and an unknown state ErrInvalid.
	Link(ctx context.Context, source, key string, linked StartLink) (StartedWorkItem, bool, error)
	// Report records that the closure of the source's CLOSED link of key
	// reached the source and returns the link; any other link is returned
	// unchanged. An unknown link is ErrNotFound.
	Report(ctx context.Context, source, key string) (StartedWorkItem, error)
	// Unfinished returns at most limit links that the coordinator has yet
	// to finish, oldest reservation first: every unsettled one that records
	// its Started Work Item, every unsettled one that records none whose
	// latest call began at or before calledBefore, every CLOSED one that
	// has not reported its closure, and every one that records its Started
	// Work Item without its linking comment's state.
	Unfinished(ctx context.Context, calledBefore time.Time, limit int) ([]StartedWorkItem, error)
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
	case !validDependsOn(link):
		return invalid(fmt.Sprintf("a Started Work Item link depends on at most %d distinct keys of at most 64 bytes, never its own", MaxDependsOn))
	case link.Reserved.IsZero() || link.Called.Before(link.Reserved):
		return invalid("a Started Work Item link needs the time its key was reserved, and its latest call began no earlier")
	case (link.WorkItem == "") != (link.Issue == LinkedIssue{}) || link.Started() && !link.Issue.valid() || link.WorkItem == link.Source:
		return invalid("a Started Work Item link records its Started Work Item with its Linked Issue, and never its source")
	case (link.Settled == "") != link.SettledAt.IsZero() || link.Settled != "" && !link.Fits(link.Settled):
		return invalid("a Started Work Item link records when it was settled, BOUND or CLOSED with its Started Work Item, RETIRED without it")
	case link.Linked != "" && (link.Linked != StartLinked && link.Linked != StartUnlinkable || !link.Started()):
		return invalid("a Started Work Item link records its linking comment as POSTED or ABANDONED, and only with its Started Work Item")
	case !validPins(link):
		return invalid("a Started Work Item link pins plan revisions numbered from 1 of distinct Work Items other than itself")
	case link.Reported && link.Settled != StartClosed:
		return invalid("only a CLOSED Started Work Item link reports its closure")
	}
	return nil
}

// validPins reports whether the Pins of link are valid (ValidatePlanPins)
// and name another Work Item than the Started Work Item.
func validPins(link StartedWorkItem) bool {
	return ValidatePlanPins(link.Pins) == nil && !slices.ContainsFunc(link.Pins, func(pin PlanPin) bool { return pin.WorkItem == link.WorkItem })
}

// ValidatePlanPins checks that pins name each a plan revision, numbered
// from 1, of a Work Item, and no Work Item twice.
func ValidatePlanPins(pins []PlanPin) error {
	seen := make(map[string]bool, len(pins))
	for _, pin := range pins {
		if pin.WorkItem == "" || len(pin.WorkItem) > 256 || pin.Revision < 1 || seen[pin.WorkItem] {
			return invalid("Pinned plans name plan revisions numbered from 1 of distinct Work Items")
		}
		seen[pin.WorkItem] = true
	}
	return nil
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
