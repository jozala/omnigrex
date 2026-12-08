//go:build integration

package configurabletarget_test

import (
	"os"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/postgrestarget"
)

// The integration tier also runs V1's scenarios on the PostgreSQL target.
func init() { targets["postgres"] = postgrestarget.New }

// TestMain removes the PostgreSQL target's shared PostgreSQL server after
// the integration tests.
func TestMain(m *testing.M) { os.Exit(postgrestarget.Main(m)) }
