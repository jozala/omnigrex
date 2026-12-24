package repository

import (
	"context"
	"time"
)

// User is a person who uses Omnigrex through its UI, as the authentication proxy
// named them last (UI-Q19): by ID, their identity there, by their display name,
// and by their email address, or "" for none. FirstSeen is when they came first,
// stored to the microsecond.
type User struct {
	ID, Name, Email string
	FirstSeen       time.Time
}

// Users stores the people who use the UI.
type Users interface {
	// See returns the stored user of the ID of user. A new one is stored as it
	// is, and one with another name or email address takes both over and keeps
	// FirstSeen; it writes nothing else. A user without an ID or a name is
	// ErrInvalid.
	See(ctx context.Context, user User) (User, error)
}

// ValidateUser checks user before a binding stores it.
func ValidateUser(user User) error {
	if user.ID == "" || user.Name == "" || user.FirstSeen.IsZero() {
		return invalid("a user has an ID, a name, and the time at which they came first")
	}
	return nil
}
