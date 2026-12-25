package coordinator

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// PageMirror is the Linked Issue of a Work Item as its page shows it (UI-Q15):
// Kind is what the provider calls one, and Name and URL are those of the Issue,
// both "" while there is none. Pending tells that it is being created. While there
// is none and none is pending, Reason is why the Work Item can get none now, or
// else Key is the idempotency key of everyone who creates or links one now.
type PageMirror struct {
	Kind, Name, URL string
	Pending         bool
	Reason, Key     string
}

// MirrorPart is a part of the mirroring, as people know it.
type MirrorPart string

// The parts are the lanes of the mirroring.
const (
	MirrorPartConversation MirrorPart = "conversation"
	MirrorPartWorkItem     MirrorPart = "work_item"
	MirrorPartReviews      MirrorPart = "reviews"
)

var mirrorParts = map[repository.MirrorLane]MirrorPart{
	repository.MirrorConversation: MirrorPartConversation, repository.MirrorIssue: MirrorPartWorkItem, repository.MirrorReviews: MirrorPartReviews,
}

// MirrorFailure is a part of the mirroring that does not work since it gave
// something up at FailedAt (UI-Q41), with what went wrong and what a person can do
// about it.
type MirrorFailure struct {
	Part           MirrorPart
	Reason, Advice string
	FailedAt       time.Time
}

// MirrorKind is what the provider calls that which mirrors a Work Item, or ""
// while GitHub collaboration is off, when nothing does.
func (coordinator *Coordinator) MirrorKind() string {
	if coordinator.config.CollaborationOff {
		return ""
	}
	return coordinator.config.Provider.SubjectKind()
}

// mirroringOf is what the page of item tells of its mirroring. While GitHub
// collaboration is off, that is only what failed of the Reviews, which go on the
// Change Proposal.
func (coordinator *Coordinator) mirroringOf(ctx context.Context, item repository.WorkItem) (*PageMirror, []MirrorFailure, error) {
	lanes, err := coordinator.config.Repositories.Mirroring.Lanes(ctx, item.ID)
	if err != nil {
		return nil, nil, err
	}
	pending := creatingIssue(item, lanes)
	var failures []MirrorFailure
	for _, lane := range lanes {
		if pending && lane.Lane == repository.MirrorIssue {
			// It is tried again, so there is nothing to do about the last time.
			continue
		}
		if lane.Failure == "" || coordinator.config.CollaborationOff && lane.Lane != repository.MirrorReviews {
			continue
		}
		failures = append(failures, MirrorFailure{
			Part: mirrorParts[lane.Lane], Reason: coordinator.redact(strings.TrimPrefix(lane.Failure, integration.ErrPermanent.Error()+": ")),
			Advice: coordinator.config.Provider.MirroringAdvice(lane.Lane, item.Issue.ID != 0), FailedAt: lane.FailedAt,
		})
	}
	if coordinator.config.CollaborationOff {
		return nil, failures, nil
	}
	mirror := &PageMirror{Kind: coordinator.MirrorKind(), Pending: pending}
	switch {
	case item.Issue.ID != 0:
		mirror.Name, mirror.URL = coordinator.config.Provider.NameSubject(item.Issue), coordinator.config.Provider.SubjectURL(item.Repository, item.Issue)
	case !pending:
		if mirror.Reason = coordinator.linkRefusal(item, lanes); mirror.Reason == "" {
			mirror.Key = linkKey(lanes)
		}
	}
	return mirror, failures, nil
}

// firstLink is the idempotency key of the first Issue that a Work Item gets.
const firstLink = "mirror"

// linkKey is the idempotency key of creating or linking an Issue for a Work Item
// without one, whose lanes are given (UI-Q12). Asking for one can fail, and then
// asking again has a new key.
func linkKey(lanes []repository.MirrorJob) string {
	for _, lane := range lanes {
		if lane.Lane == repository.MirrorIssue && lane.Failure != "" {
			return fmt.Sprintf("%s:%d", firstLink, lane.FailedAt.UnixMicro())
		}
	}
	return firstLink
}

// creatingIssue reports whether the mirroring still has to create the Linked
// Issue of item, whose lanes are given. Once it gave up, it does not.
func creatingIssue(item repository.WorkItem, lanes []repository.MirrorJob) bool {
	return item.Issue.ID == 0 && slices.ContainsFunc(lanes, func(lane repository.MirrorJob) bool {
		return lane.Lane == repository.MirrorIssue && lane.Handled < item.Mirror.Changes
	})
}
