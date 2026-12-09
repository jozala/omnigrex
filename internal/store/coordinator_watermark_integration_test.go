//go:build integration

package store_test

import (
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/coordinator/repository/repositorytest"
)

// TestPostgresCoordinatorRepositoriesStoreTheReviewWatermark runs the
// review watermark checks on PostgreSQL, each test on its own clean
// database.
func TestPostgresCoordinatorRepositoriesStoreTheReviewWatermark(t *testing.T) {
	repositorytest.RunReviewWatermark(t, func(t *testing.T) repository.Repositories {
		database, _ := openCleanStore(t, conformanceRoute)
		return database.CoordinatorRepositories()
	})
}
