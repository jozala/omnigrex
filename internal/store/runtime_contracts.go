package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jozala/omnigrex/internal/runtime/profile"
)

// RecordRuntimeProfileContract persists the immutable canonical contract of
// runtime, the Runtime Profile a coordinator binds its Participants to, so
// their protected state stays resolvable after the configured Catalog no
// longer holds that profile. Recording the same contract again is a no-op.
func (store *Store) RecordRuntimeProfileContract(ctx context.Context, runtime profile.Profile) error {
	binding := runtime.Binding()
	content, err := json.Marshal(runtime.Contract())
	if err != nil {
		return fmt.Errorf("encode Runtime Profile contract: %w", err)
	}
	if _, err := profile.DecodeContract(content, binding); err != nil {
		return err
	}
	if _, err := store.pool.Exec(ctx, `INSERT INTO runtime_profile_contracts (content_sha256, contract) VALUES ($1, $2) ON CONFLICT (content_sha256) DO NOTHING`, binding.ContentSHA256, content); err != nil {
		return fmt.Errorf("persist Runtime Profile contract: %w", err)
	}
	return nil
}

func (store *Store) RuntimeProfileContract(ctx context.Context, binding profile.Binding) (json.RawMessage, error) {
	return runtimeProfileContract(ctx, store.pool, binding)
}

func (store *ReadOnlyStore) RuntimeProfileContract(ctx context.Context, binding profile.Binding) (json.RawMessage, error) {
	return runtimeProfileContract(ctx, store.pool, binding)
}

func runtimeProfileContract(ctx context.Context, pool *pgxpool.Pool, binding profile.Binding) (json.RawMessage, error) {
	if err := binding.Validate(); err != nil {
		return nil, err
	}
	var content json.RawMessage
	err := pool.QueryRow(ctx, `SELECT contract FROM runtime_profile_contracts WHERE content_sha256 = $1`, binding.ContentSHA256).Scan(&content)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, profile.ErrNotFound
	}
	return content, err
}
