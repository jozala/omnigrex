package coordinator

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// ErrNoRepository reports a name that no installed repository has.
var ErrNoRepository = errors.New("no such installed repository")

// FindRepositories lists the repositories that Omnigrex is installed on, and
// stores that list in place of the last one (UI-Q4). It runs when Omnigrex
// starts, again and again while it runs (FindRepositoriesAgain), and when the Code
// Host tells of a change: whatever an event says, and whatever was missed, the whole
// list is read, so it is right after each run. When that fails, the last list stays, and
// so does the part of it that could not be read alone. An outage of a part is a
// failure, too, after which the list is worth reading again soon. A part that fails
// for another reason waits for somebody to act, so it is logged.
func (coordinator *Coordinator) FindRepositories(ctx context.Context) error {
	// A list that is read later is not older when it is stored later.
	coordinator.finding.Lock()
	defer coordinator.finding.Unlock()
	return coordinator.findRepositories(ctx)
}

// FindRepositoriesAgain is FindRepositories once interval has passed since the list was
// read, or at once when the last reading failed, whoever caused it, and does nothing
// otherwise. So a worker that calls it often repeats also the reading that failed for a
// person.
func (coordinator *Coordinator) FindRepositoriesAgain(ctx context.Context, interval time.Duration) error {
	coordinator.finding.Lock()
	defer coordinator.finding.Unlock()
	if !coordinator.foundAt.IsZero() && coordinator.config.Now().Sub(coordinator.foundAt) < interval {
		return nil
	}
	return coordinator.findRepositories(ctx)
}

// findRepositories is FindRepositories while finding is held.
func (coordinator *Coordinator) findRepositories(ctx context.Context) error {
	coordinator.foundAt = time.Time{}
	if err := coordinator.readRepositories(ctx); err != nil {
		return err
	}
	coordinator.foundAt = coordinator.config.Now()
	return nil
}

func (coordinator *Coordinator) readRepositories(ctx context.Context) error {
	last, err := coordinator.config.Repositories.Installed.List(ctx)
	if err != nil {
		return fmt.Errorf("read the repositories that Omnigrex was installed on: %w", err)
	}
	found, err := coordinator.config.Provider.InstalledRepositories(ctx, last)
	if err != nil {
		return codeHostFailure{fmt.Errorf("list the repositories that Omnigrex is installed on: %w", err)}
	}
	if _, err := coordinator.config.Repositories.Installed.Replace(ctx, found.Repositories); err != nil {
		return fmt.Errorf("store the repositories that Omnigrex is installed on: %w", err)
	}
	// What the last list has of an owner stays, and was read whole if it was then.
	gaps := slices.DeleteFunc(slices.Clone(found.Unread), func(unread integration.UnreadRepositories) bool {
		return coordinator.gapOf(unread.Owner) == nil && slices.ContainsFunc(last, func(listed repository.CodeRepository) bool { return strings.EqualFold(listed.Owner, unread.Owner) })
	})
	coordinator.gaps.Store(&gaps)
	var outage, lasting error
	for _, unread := range found.Unread {
		if integration.Unreachable(unread.Err) {
			outage = errors.Join(outage, unread.Err)
		} else {
			lasting = errors.Join(lasting, unread.Err)
		}
	}
	if lasting != nil {
		coordinator.config.Logger.WarnContext(ctx, "a part of the repositories that Omnigrex is installed on cannot be listed, and the last list of it stays", "error", lasting)
	}
	if outage != nil {
		return codeHostFailure{fmt.Errorf("list a part of the repositories that Omnigrex is installed on: %w", outage)}
	}
	return nil
}

// InstalledRepositories are the names, as owner/name, of the repositories in
// which a person can create a Work Item, in their order, and whether Omnigrex
// knows them: until it listed them once, an empty list tells nothing.
func (coordinator *Coordinator) InstalledRepositories(ctx context.Context) ([]string, bool, error) {
	gaps := coordinator.gaps.Load()
	installed, err := coordinator.config.Repositories.Installed.List(ctx)
	if err != nil {
		return nil, false, err
	}
	names := make([]string, 0, len(installed))
	for _, listed := range installed {
		names = append(names, listed.FullName())
	}
	// An empty list tells something only if this process read it whole.
	return names, len(installed) != 0 || gaps != nil && len(*gaps) == 0, nil
}

// gapOf is why the stored list may lack a repository of owner on which Omnigrex is
// installed, or nil when this process read all of them. An earlier process does not
// count, since nobody knows what it could read. Whoever judges the stored list asks
// before reading it, because FindRepositories may store another list at any time: what
// a newer reading was able to read says nothing about an older list.
func (coordinator *Coordinator) gapOf(owner string) error {
	gaps := coordinator.gaps.Load()
	if gaps == nil {
		return errors.New("the installed repositories are not listed yet")
	}
	for _, gap := range *gaps {
		if strings.EqualFold(gap.Owner, owner) {
			return gap.Err
		}
	}
	return nil
}

// installedRepository is the installed repository name, as owner/name, or
// ErrNoRepository. That the stored list lacks it is no reason by itself, so the list
// is read again then. When that fails, the last list decides if it was read whole,
// and otherwise the failure is that of the Code Host.
func (coordinator *Coordinator) installedRepository(ctx context.Context, name string) (repository.CodeRepository, error) {
	named := func(listed repository.CodeRepository) bool { return listed.FullName() == name }
	in, err := coordinator.storedRepository(ctx, named)
	if !errors.Is(err, ErrNoRepository) {
		return in, err
	}
	failure := coordinator.FindRepositories(ctx)
	owner, _, _ := strings.Cut(name, "/")
	gap := coordinator.gapOf(owner)
	if in, err = coordinator.storedRepository(ctx, named); !errors.Is(err, ErrNoRepository) {
		return in, err
	}
	if gap == nil {
		return repository.CodeRepository{}, ErrNoRepository
	}
	if failure == nil {
		failure = codeHostFailure{gap}
	}
	return repository.CodeRepository{}, failure
}

// storedRepository is the first repository of the stored list that is wanted, or
// ErrNoRepository.
func (coordinator *Coordinator) storedRepository(ctx context.Context, wanted func(repository.CodeRepository) bool) (repository.CodeRepository, error) {
	installed, err := coordinator.config.Repositories.Installed.List(ctx)
	if err != nil {
		return repository.CodeRepository{}, err
	}
	if index := slices.IndexFunc(installed, wanted); index >= 0 {
		return installed[index], nil
	}
	return repository.CodeRepository{}, ErrNoRepository
}

// notInstalledOn is why a person can do nothing that needs the repository name.
func notInstalledOn(name string) error { return refusal("Omnigrex is not installed on %s.", name) }

// unlisted reports whether the stored list lacks in.
func (coordinator *Coordinator) unlisted(ctx context.Context, in repository.CodeRepository) (bool, error) {
	_, err := coordinator.storedRepository(ctx, func(listed repository.CodeRepository) bool { return listed.ID == in.ID })
	if errors.Is(err, ErrNoRepository) {
		return true, nil
	}
	return false, err
}

// uninstalled reports whether the stored list tells that Omnigrex is not installed on
// in: it lacks it, and was read whole. Only the page of a Work Item, which reads
// nothing on the Code Host, and a read there that failed rely on that.
func (coordinator *Coordinator) uninstalled(ctx context.Context, in repository.CodeRepository) (bool, error) {
	whole := coordinator.gapOf(in.Owner) == nil
	unlisted, err := coordinator.unlisted(ctx, in)
	return unlisted && whole, err
}

// unlessInstalled is err, for which something in the repository in failed on the Code
// Host, or that Omnigrex is not installed there, which no trying again helps: the Code
// Host says so, or the stored list does (uninstalled). Without either, an outage is
// one, and a lasting failure too.
func (coordinator *Coordinator) unlessInstalled(ctx context.Context, in repository.CodeRepository, err error) error {
	if !errors.Is(err, integration.ErrNotInstalled) {
		if gone, failure := coordinator.uninstalled(ctx, in); failure != nil || !gone {
			return err
		}
	}
	coordinator.config.Logger.InfoContext(ctx, "a person asked for something in a repository that Omnigrex is not installed on", "repository", in.FullName(), "error", err)
	return notInstalledOn(in.FullName())
}

// reached takes note that the Code Host answered for the repository of subject. If the
// stored list says that Omnigrex is not installed there, it is wrong, such as after a
// lost webhook: nobody relies on it for that owner any more, it is read again, and an
// open page of subject learns that it changed. A list that was not read whole claims
// nothing, and is read again anyway.
func (coordinator *Coordinator) reached(ctx context.Context, subject integration.WorkItemReference) {
	in := subject.Repository
	if wrong, err := coordinator.uninstalled(ctx, in); err != nil || !wrong {
		return
	}
	coordinator.finding.Lock()
	defer coordinator.finding.Unlock()
	// Another request may have read it since.
	if wrong, err := coordinator.uninstalled(ctx, in); err != nil || !wrong {
		return
	}
	gaps := append(slices.Clone(*coordinator.gaps.Load()), integration.UnreadRepositories{Owner: in.Owner, Err: errors.New("the last list lacks a repository that Omnigrex is installed on")})
	coordinator.gaps.Store(&gaps)
	defer coordinator.activity.changed(subject.ID, nil)
	// The list is everybody's, so it is read also when the person leaves meanwhile.
	if err := coordinator.findRepositories(context.WithoutCancel(ctx)); err != nil {
		coordinator.config.Logger.WarnContext(ctx, "the list of the repositories that Omnigrex is installed on lacks one, and cannot be read again now", "repository", in.FullName(), "error", err)
	}
}
