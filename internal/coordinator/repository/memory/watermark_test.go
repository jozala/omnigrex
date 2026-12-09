package memory_test

import (
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/coordinator/repository/repositorytest"
)

// TestMemoryRepositoriesStoreTheReviewWatermark runs the review watermark
// checks on the memory binding.
func TestMemoryRepositoriesStoreTheReviewWatermark(t *testing.T) {
	repositorytest.RunReviewWatermark(t, func(*testing.T) repository.Repositories { return memory.New() })
}
