//go:build integration

package scenario_test

import (
	"os"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/legacytarget"
)

// TestMain removes the legacy target's shared PostgreSQL server after the
// integration tests.
func TestMain(m *testing.M) { os.Exit(legacytarget.Main(m)) }
