package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

type coordinatorUsers struct{ store *Store }

// See reads first, since the UI sees its user with every request and has
// something to write only once in a while. No error names the user.
func (users coordinatorUsers) See(ctx context.Context, user repository.User) (repository.User, error) {
	if err := repository.ValidateUser(user); err != nil {
		return repository.User{}, err
	}
	stored := repository.User{ID: user.ID}
	err := users.store.pool.QueryRow(ctx, `SELECT name, email, first_seen_at FROM omnigrex_users WHERE id = $1`, user.ID).
		Scan(&stored.Name, &stored.Email, &stored.FirstSeen)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return repository.User{}, fmt.Errorf("read the user: %w", err)
	}
	if err != nil || stored.Name != user.Name || stored.Email != user.Email {
		stored = user
		if err := users.store.pool.QueryRow(ctx, `
INSERT INTO omnigrex_users (id, name, email, first_seen_at) VALUES ($1, $2, $3, $4)
ON CONFLICT (id) DO UPDATE SET name = EXCLUDED.name, email = EXCLUDED.email
RETURNING first_seen_at`, user.ID, user.Name, user.Email, user.FirstSeen.Truncate(time.Microsecond)).Scan(&stored.FirstSeen); err != nil {
			return repository.User{}, fmt.Errorf("store the user: %w", err)
		}
	}
	return stored, nil
}
