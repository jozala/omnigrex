package repository

import (
	"context"
	"slices"
)

// InstalledRepositories stores in which repositories people can create Work
// Items: those that Omnigrex is installed on, as the Code Host listed them last
// (UI-Q4). A repository that is not among them keeps its Work Items.
type InstalledRepositories interface {
	// Replace makes repositories the installed ones, and gives each the owner
	// and name that it has there, also in its Work Items. It returns the IDs of the
	// Work Items in the repositories that were not installed before, are not any
	// more, or have another name now, also when the outcome is unknown. A repository
	// without an identity, or one that comes twice, is ErrInvalid.
	Replace(ctx context.Context, repositories []CodeRepository) (affected []string, err error)
	// List returns the installed repositories by owner and name.
	List(ctx context.Context) ([]CodeRepository, error)
}

// ValidateInstalled checks repositories before a binding stores them.
func ValidateInstalled(repositories []CodeRepository) error {
	for index, repository := range repositories {
		if repository.ID <= 0 || repository.Owner == "" || repository.Name == "" {
			return invalid("an installed repository has an ID, an owner, and a name")
		}
		if slices.ContainsFunc(repositories[:index], func(other CodeRepository) bool { return other.ID == repository.ID }) {
			return invalid("the installed repositories name one twice")
		}
	}
	return nil
}
