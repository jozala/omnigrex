//go:build integration

package store_test

import "testing"

func TestPostgresExhaustionConformance(t *testing.T) {
	runExhaustionConformance(t, newPostgresPlatformHarness)
	t.Run("publication retries", func(t *testing.T) { runExhaustionRetryConformance(t, newPostgresPlatformHarness) })
}
