package coordinator

import (
	"context"
	"errors"
	"fmt"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// ErrNoRepository reports a name that no installed repository has.
var ErrNoRepository = errors.New("no such installed repository")

// FindRepositories lists the repositories that Omnigrex is installed on, and
// stores that list in place of the last one (UI-Q4). It runs when Omnigrex
// starts, again and again while it runs, and when the Code Host tells of a
// change: whatever an event says, and whatever was missed, the whole list is
// read, so it is right after each run. When that fails, the last list stays.
func (coordinator *Coordinator) FindRepositories(ctx context.Context) error {
	// A list that is read later is not older when it is stored later.
	coordinator.finding.Lock()
	defer coordinator.finding.Unlock()
	found, err := coordinator.config.Provider.InstalledRepositories(ctx)
	if err != nil {
		return fmt.Errorf("list the repositories that Omnigrex is installed on: %w", err)
	}
	if err := coordinator.config.Repositories.Installed.Replace(ctx, found); err != nil {
		return fmt.Errorf("store the repositories that Omnigrex is installed on: %w", err)
	}
	return nil
}

// InstalledRepositories are the names, as owner/name, of the repositories in
// which a person can create a Work Item, in their order.
func (coordinator *Coordinator) InstalledRepositories(ctx context.Context) ([]string, error) {
	installed, err := coordinator.config.Repositories.Installed.List(ctx)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(installed))
	for _, listed := range installed {
		names = append(names, listed.FullName())
	}
	return names, nil
}

// installedRepository is the installed repository name, or ErrNoRepository.
func (coordinator *Coordinator) installedRepository(ctx context.Context, name string) (repository.CodeRepository, error) {
	installed, err := coordinator.config.Repositories.Installed.List(ctx)
	if err != nil {
		return repository.CodeRepository{}, err
	}
	for _, listed := range installed {
		if listed.FullName() == name {
			return listed, nil
		}
	}
	return repository.CodeRepository{}, ErrNoRepository
}
