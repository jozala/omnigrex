//go:build integration

package store_test

import "testing"

func TestPostgresExhaustionConformance(t *testing.T) {
	t.Parallel()
	runExhaustionConformance(t, newPostgresPlatformHarness)
	t.Run("publication retries", func(t *testing.T) { runExhaustionRetryConformance(t, newPostgresPlatformHarness) })
}
