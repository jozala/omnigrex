package store

import (
	"context"
	"errors"
	"fmt"
	"sort"

	"github.com/jackc/pgx/v5/pgxpool"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
)

var ErrProtectedRuntimeConfigurationConflict = errors.New("protected Runtime Profile configuration conflict")

// ListProtectedRuntimeBindings returns distinct launchable immutable bindings for every generation
// whose opaque state has not been marked deleted by Participant collection finalization.
func (store *Store) ListProtectedRuntimeBindings(ctx context.Context) ([]runtimeprofile.Binding, error) {
	return listProtectedRuntimeBindings(ctx, store.pool)
}

// ListProtectedRuntimeBindings returns protected bindings through the read-only Store.
func (store *ReadOnlyStore) ListProtectedRuntimeBindings(ctx context.Context) ([]runtimeprofile.Binding, error) {
	return listProtectedRuntimeBindings(ctx, store.pool)
}

func listProtectedRuntimeBindings(ctx context.Context, pool *pgxpool.Pool) ([]runtimeprofile.Binding, error) {
	rows, err := pool.Query(ctx, `
SELECT id::text, runtime_profile_name, runtime_profile_version,
       runtime_profile_content_sha256, runtime_image_digest
FROM agent_participants
WHERE state_deleted_at IS NULL
ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("query protected Assignments: %w", err)
	}
	assignments := make(map[string]runtimeprofile.Binding)
	protected := make(map[runtimeprofile.Binding]struct{})
	for rows.Next() {
		var id string
		var binding runtimeprofile.Binding
		if err := rows.Scan(&id, &binding.Name, &binding.Version, &binding.ContentSHA256, &binding.Image); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan protected Assignment: %w", err)
		}
		if binding.Validate() != nil {
			rows.Close()
			return nil, fmt.Errorf("%w: invalid Assignment binding", ErrProtectedRuntimeConfigurationConflict)
		}
		assignments[id] = binding
		protected[binding] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("iterate protected Assignments: %w", err)
	}
	rows.Close()

	rows, err = pool.Query(ctx, `
SELECT session.agent_participant_id::text, session.status,
       session.runtime_profile_name, session.runtime_profile_version,
       session.runtime_profile_content_sha256, session.runtime_image_digest
FROM agent_sessions AS session
WHERE session.state_deleted_at IS NULL
ORDER BY session.id`)
	if err != nil {
		return nil, fmt.Errorf("query protected Agent Sessions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var assignmentID string
		var status AgentSessionStatus
		var binding runtimeprofile.Binding
		if err := rows.Scan(&assignmentID, &status, &binding.Name, &binding.Version, &binding.ContentSHA256, &binding.Image); err != nil {
			return nil, fmt.Errorf("scan protected Agent Session: %w", err)
		}
		assignment, ok := assignments[assignmentID]
		if !ok {
			return nil, fmt.Errorf("%w: Assignment and Agent Session bindings differ", ErrProtectedRuntimeConfigurationConflict)
		}
		if status == AgentSessionDeleted || binding.Validate() != nil || binding != assignment {
			return nil, fmt.Errorf("%w: Assignment and Agent Session bindings differ", ErrProtectedRuntimeConfigurationConflict)
		}
		protected[binding] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate protected Agent Sessions: %w", err)
	}

	bindings := make([]runtimeprofile.Binding, 0, len(protected))
	for binding := range protected {
		bindings = append(bindings, binding)
	}
	sort.Slice(bindings, func(i, j int) bool {
		left, right := bindings[i], bindings[j]
		if left.Name != right.Name {
			return left.Name < right.Name
		}
		if left.Version != right.Version {
			return left.Version < right.Version
		}
		if left.ContentSHA256 != right.ContentSHA256 {
			return left.ContentSHA256 < right.ContentSHA256
		}
		return left.Image < right.Image
	})
	return bindings, nil
}
