package repository

import (
	"context"
	"time"
)

// Mirror is what the Linked Issue of a Work Item holds of its title,
// description, and state, as far as Omnigrex knows. The three are mirrored as
// they are now and not change by change, so the last write wins (UI-Q5).
type Mirror struct {
	// Changes counts the changes made in Omnigrex that the Issue has to take
	// over; the ISSUE lane of the mirroring handles them.
	Changes int64
	// Title and Description are what the Issue holds of the two, each apart
	// from the other.
	Title, Description MirroredText
	// StateWaits tells that the Work Item was closed or reopened in Omnigrex,
	// and that the Issue is not known to have that state since.
	StateWaits bool
	// LeftApart tells that one of the two was closed or reopened alone while
	// GitHub collaboration was off, so that they differ, as far as the
	// webhooks told. It asks for no write, and holds until somebody closes or
	// reopens one of them again, or starts an Attempt by a label or a command
	// on the Issue or on the Change Proposal while the Issue is open (UI-Q42).
	LeftApart bool
	// Asked is when somebody asked for a new Issue for the Work Item, or zero.
	Asked time.Time
	// Parent is the Linked Issue that the Source Work Item had when a Workflow
	// created the Work Item, or none. The Issue of the Work Item names it and
	// becomes a sub-issue of it, which NestWaits tells is still to do (UI-Q31,
	// Q51).
	Parent    LinkedIssue
	NestWaits bool
}

// MirroredText is the title or the description that the Linked Issue holds:
// that of the revision of number Revision, counted from 1, or 0 when it never
// held one. The Issue is known to hold it at At, on the Code Host's clock.
type MirroredText struct {
	Revision int
	At       time.Time
}

// Mirrored reports whether the Work Item has a Linked Issue or gets one, from
// which on its conversation is mirrored to that Issue (UI-Q16).
func (item WorkItem) Mirrored() bool { return item.Issue.ID != 0 || !item.Mirror.Asked.IsZero() }

// Reopening reports whether the Work Item is open and its Linked Issue may
// still be closed, since it was reopened in Omnigrex. That Issue counts as open
// then, also once its reopening was given up.
func (item WorkItem) Reopening() bool { return item.Mirror.StateWaits && !item.Closed }

// MirrorLane is one of the lanes in which a Work Item is mirrored to the Code
// Host. They fail and are retried apart from each other.
type MirrorLane string

const (
	// MirrorConversation posts the entries of the conversation on the Linked
	// Issue in their order; MirrorJob.Handled is the position of the last one
	// handled.
	MirrorConversation MirrorLane = "CONVERSATION"
	// MirrorIssue creates the Issue, writes its title, description, and state,
	// and nests it; MirrorJob.Handled is the number of the last change handled
	// (Mirror.Changes).
	MirrorIssue MirrorLane = "ISSUE"
	// MirrorReviews posts the Reviews that people give in Omnigrex on the
	// Change Proposal that each judged (Entry.ReviewsInOmnigrex), for which it
	// needs no Linked Issue; MirrorJob.Handled is the position of the last
	// one handled.
	MirrorReviews MirrorLane = "REVIEWS"
)

// MirrorJob is the state of one lane. Tries counts the tries of what comes
// after Handled, whose retry is due at NotBefore; a claim holds the lane until
// ClaimedUntil. Failure is why the last thing was given up that was not
// mirrored, at FailedAt, or "" once mirroring worked again (UI-Q41).
type MirrorJob struct {
	WorkItem     string
	Lane         MirrorLane
	Handled      int64
	Tries        int
	NotBefore    time.Time
	ClaimedUntil time.Time
	Failure      string
	FailedAt     time.Time
}

// Mirroring stores the lanes of the Work Items, apart from the aggregate, so
// that mirroring never makes a change of a Work Item stale. A Work Item has the
// lane of its Reviews from its creation. The write in which it is first
// Mirrored starts the other two: the conversation after the entries that it
// then holds, including those of that write, which are never replayed (UI-Q16).
type Mirroring interface {
	// Due returns at most limit lanes that have something to handle and that
	// neither a retry nor a claim holds back at now, the ones without a retry
	// first and then by when it is due, and otherwise in the order in which the
	// Work Items were created, so that their Issues are numbered alike. The
	// conversation has something to handle once the Work Item has its Linked
	// Issue.
	Due(ctx context.Context, now time.Time, limit int) ([]MirrorJob, error)
	// Lanes returns the lanes of workItem in the order of their names.
	Lanes(ctx context.Context, workItem string) ([]MirrorJob, error)
	// Save replaces stored with next, the same lane, or returns ErrStale when
	// the lane is not as stored any more.
	Save(ctx context.Context, stored, next MirrorJob) error
	// Retire hands every lane to a Linked Issue as if all that it has to
	// handle were handled, also what a retry or a claim holds back and the
	// conversation of a Work Item that has no Issue yet. The Reviews keep
	// waiting, and what was given up still shows. A state that waits to be
	// written (Mirror.StateWaits), also one that was given up, is left apart
	// instead (Mirror.LeftApart).
	Retire(ctx context.Context) error
}
