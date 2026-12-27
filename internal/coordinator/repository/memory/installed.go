package memory

import (
	"cmp"
	"context"
	"slices"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

type installed struct{ store *store }

func (installed installed) Replace(_ context.Context, repositories []repository.CodeRepository) ([]string, error) {
	if err := repository.ValidateInstalled(repositories); err != nil {
		return nil, err
	}
	installed.store.mutex.Lock()
	defer installed.store.mutex.Unlock()
	var affected []string
	for id, item := range installed.store.workItems {
		is := func(listed repository.CodeRepository) bool { return listed.ID == item.Repository.ID }
		before, now := slices.IndexFunc(installed.store.installed, is), slices.IndexFunc(repositories, is)
		if (before < 0) != (now < 0) || now >= 0 && repositories[now] != item.Repository {
			affected = append(affected, id)
		}
	}
	slices.Sort(affected)
	installed.store.installed = slices.Clone(repositories)
	for _, named := range repositories {
		installed.store.rename(named)
	}
	return affected, nil
}

func (installed installed) List(context.Context) ([]repository.CodeRepository, error) {
	installed.store.mutex.Lock()
	defer installed.store.mutex.Unlock()
	return slices.SortedFunc(slices.Values(installed.store.installed), func(one, other repository.CodeRepository) int {
		return cmp.Or(cmp.Compare(one.Owner, other.Owner), cmp.Compare(one.Name, other.Name), cmp.Compare(one.ID, other.ID))
	}), nil
}
