package github

import (
	"context"

	"github.com/jozala/omnigrex/internal/collaboration"
)

// ClarificationStore is the collaboration state that recovery reads and confirms.
type ClarificationStore interface {
	HasPendingHumanInput(context.Context, string, string) (bool, error)
	ConfirmClarificationPublication(context.Context, string, string, collaboration.Source) error
	GetClarificationRound(context.Context, string, string) (collaboration.Round, error)
}
