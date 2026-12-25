package coordinator

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// ErrNoRepository reports a name that no installed repository has.
var ErrNoRepository = errors.New("no such installed repository")

// FindRepositories lists the repositories that Omnigrex is installed on, and
// stores that list in place of the last one (UI-Q4). It runs when Omnigrex
// starts, again and again while it runs, and when the Code Host tells of a
// change: whatever an event says, and whatever was missed, the whole list is
// read, so it is right after each run. When that fails, the last list stays, and
// so does the part of it that could not be read alone. An outage of a part is a
// failure, too, after which the list is worth reading again soon. A part that fails
// for another reason waits for somebody to act, so it is logged.
func (coordinator *Coordinator) FindRepositories(ctx context.Context) error {
	// A list that is read later is not older when it is stored later.
	coordinator.finding.Lock()
	defer coordinator.finding.Unlock()
	last, err := coordinator.config.Repositories.Installed.List(ctx)
	if err != nil {
		return fmt.Errorf("read the repositories that Omnigrex was installed on: %w", err)
	}
	found, err := coordinator.config.Provider.InstalledRepositories(ctx, last)
	if err != nil {
		return fmt.Errorf("list the repositories that Omnigrex is installed on: %w", err)
	}
	if err := coordinator.config.Repositories.Installed.Replace(ctx, found.Repositories); err != nil {
		return fmt.Errorf("store the repositories that Omnigrex is installed on: %w", err)
	}
	switch {
	case found.Unread == nil:
		coordinator.found.Store(true)
	case integration.Unreachable(found.Unread):
		return fmt.Errorf("list a part of the repositories that Omnigrex is installed on: %w", found.Unread)
	default:
		coordinator.config.Logger.WarnContext(ctx, "a part of the repositories that Omnigrex is installed on cannot be listed, and the last list of it stays", "error", found.Unread)
	}
	return nil
}

// InstalledRepositories are the names, as owner/name, of the repositories in
// which a person can create a Work Item, in their order, and whether Omnigrex
// knows them: until it listed them once, an empty list tells nothing.
func (coordinator *Coordinator) InstalledRepositories(ctx context.Context) ([]string, bool, error) {
	installed, err := coordinator.config.Repositories.Installed.List(ctx)
	if err != nil {
		return nil, false, err
	}
	names := make([]string, 0, len(installed))
	for _, listed := range installed {
		names = append(names, listed.FullName())
	}
	return names, coordinator.listed(installed), nil
}

// listed reports whether installed, the stored list, was ever read on the Code
// Host: by this process, or by an earlier one that found any repository.
func (coordinator *Coordinator) listed(installed []repository.CodeRepository) bool {
	return coordinator.found.Load() || len(installed) != 0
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

// notInstalledOn is why a person can do nothing that needs the repository name.
func notInstalledOn(name string) error { return refusal("Omnigrex is not installed on %s.", name) }

// uninstalled reports whether Omnigrex is known to be installed on in no more: it is
// not in the stored list.
func (coordinator *Coordinator) uninstalled(ctx context.Context, in repository.CodeRepository) (bool, error) {
	installed, err := coordinator.config.Repositories.Installed.List(ctx)
	if err != nil {
		return false, err
	}
	return coordinator.listed(installed) && !slices.ContainsFunc(installed, func(listed repository.CodeRepository) bool { return listed.ID == in.ID }), nil
}

// unlessInstalled is err, for which something in the repository in failed on the Code
// Host, or that Omnigrex is not installed there, which no trying again helps. An
// outage tells nothing of that.
func (coordinator *Coordinator) unlessInstalled(ctx context.Context, in repository.CodeRepository, err error) error {
	if integration.Unreachable(err) {
		return err
	}
	if gone, failure := coordinator.uninstalled(ctx, in); failure != nil || !gone {
		return err
	}
	coordinator.config.Logger.InfoContext(ctx, "a person asked for something in a repository that Omnigrex is not installed on", "repository", in.FullName(), "error", err)
	return notInstalledOn(in.FullName())
}
