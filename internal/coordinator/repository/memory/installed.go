package memory

import (
	"cmp"
	"context"
	"slices"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

type installed struct{ store *store }

func (installed installed) Replace(_ context.Context, repositories []repository.CodeRepository) error {
	if err := repository.ValidateInstalled(repositories); err != nil {
		return err
	}
	installed.store.mutex.Lock()
	defer installed.store.mutex.Unlock()
	installed.store.installed = slices.Clone(repositories)
	for _, named := range repositories {
		installed.store.rename(named)
	}
	return nil
}

func (installed installed) List(context.Context) ([]repository.CodeRepository, error) {
	installed.store.mutex.Lock()
	defer installed.store.mutex.Unlock()
	return slices.SortedFunc(slices.Values(installed.store.installed), func(one, other repository.CodeRepository) int {
		return cmp.Or(cmp.Compare(one.Owner, other.Owner), cmp.Compare(one.Name, other.Name), cmp.Compare(one.ID, other.ID))
	}), nil
}
