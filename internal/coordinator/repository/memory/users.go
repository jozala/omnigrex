package memory

import (
	"context"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

type users struct{ store *store }

func (users users) See(_ context.Context, user repository.User) (repository.User, error) {
	if err := repository.ValidateUser(user); err != nil {
		return repository.User{}, err
	}
	users.store.mutex.Lock()
	defer users.store.mutex.Unlock()
	if stored, found := users.store.users[user.ID]; found {
		user.FirstSeen = stored.FirstSeen
	}
	users.store.users[user.ID] = user
	return user, nil
}
