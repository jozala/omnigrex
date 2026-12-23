package configurabletarget

import (
	"context"

	"github.com/jozala/omnigrex/internal/coordinator"
)

// Operations are the core operations of M8 slice S3 (M8 plan sections 2.3 and
// 2.4), called as the API of M9 will call them: by an Omnigrex user
// (PersonOmnigrexUser), whose Name is the display name and whose ExternalID is
// a login or an email address, on the Work Item of a reference, such as W-1.
//
// An operation takes effect in Omnigrex before it returns, whatever state
// GitHub is in, and mirroring does its part on the Linked Issue later (UI-Q41).
// It returns an error when it was refused, and has then changed nothing.
//
// S3 implements them. Until then each one does nothing and reports no error,
// so that a scenario fails at the effect it misses.
type Operations struct {
	core *coordinator.Coordinator
}

// compose keeps the core that a target was composed with, for Operations.
func (observed *Intake) compose(core *coordinator.Coordinator) {
	observed.mutex.Lock()
	defer observed.mutex.Unlock()
	observed.core = core
}

// Operations are the core operations of the target built over observed.
func (observed *Intake) Operations() Operations {
	observed.mutex.Lock()
	defer observed.mutex.Unlock()
	return Operations{core: observed.core}
}

// PostMessage adds the message text of person to the conversation. Every call
// is a submission of its own.
func (Operations) PostMessage(_ context.Context, _ Person, _, _ string) error { return nil }

// EditTexts replaces the title and the description of the Work Item with a
// revision by person (UI-Q5).
func (Operations) EditTexts(_ context.Context, _ Person, _, _, _ string) error { return nil }

// Close closes the Work Item, as closing its Linked Issue does, and Reopen
// reopens it, as reopening the Issue does. Each is a human action of person's.
func (Operations) Close(_ context.Context, _ Person, _ string) error { return nil }

// Reopen reopens the Work Item: see Close.
func (Operations) Reopen(_ context.Context, _ Person, _ string) error { return nil }

// CreateIssue asks for a new Issue in the repository of the Work Item, which
// has no Linked Issue, and links it (UI-Q15, Q16).
func (Operations) CreateIssue(_ context.Context, _ Person, _ string) error { return nil }

// LinkIssue links the Work Item, which has no Linked Issue, to the existing
// Issue number of its repository, which belongs to no Work Item (UI-Q15, Q16).
func (Operations) LinkIssue(_ context.Context, _ Person, _ string, _ int) error { return nil }

// MirroringFailure is what the Work Item shows of a lasting failure of its
// mirroring, or "" when it shows none (UI-Q41).
func (Operations) MirroringFailure(_ context.Context, _ string) (string, error) { return "", nil }
