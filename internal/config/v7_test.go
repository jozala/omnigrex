package config_test

// Phase-two slice V7 (plan section 3.9, Q11): the infrastructure retry limit
// is deployment-owned environment configuration. OMNIGREX_INFRASTRUCTURE_RETRY_LIMIT
// is how many times the coordinator retries a Turn that failed for an
// infrastructure cause before it hands the Work Item to a human. Unset, it
// is 1, the legacy coordinator's one retry of a crashed Runtime Process
// (DIVERGENCES entry 13); it is a decimal integer from 0, no retry, to 10.
// It is documented with the other deployment settings and passed through
// by both Compose files.
//
// Expected API of package internal/config:
//
//	// Config gains the deployment's infrastructure retry limit.
//	InfrastructureRetryLimit int

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/config"
)

const infrastructureRetryLimit = "OMNIGREX_INFRASTRUCTURE_RETRY_LIMIT"

func TestInfrastructureRetryLimit(t *testing.T) {
	got, err := config.Load(environment(nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.InfrastructureRetryLimit != 1 {
		t.Errorf("unset InfrastructureRetryLimit = %d, want the legacy default 1", got.InfrastructureRetryLimit)
	}
	for _, limit := range []int{0, 1, 2, 10} {
		got, err := config.Load(environment(map[string]string{infrastructureRetryLimit: strconv.Itoa(limit)}))
		if err != nil || got.InfrastructureRetryLimit != limit {
			t.Errorf("%s=%d: InfrastructureRetryLimit = %d, %v, want %d", infrastructureRetryLimit, limit, got.InfrastructureRetryLimit, err, limit)
		}
	}
	for _, value := range []string{"-1", "11", "1.5", "one", " 1", "0x1"} {
		if _, err := config.Load(environment(map[string]string{infrastructureRetryLimit: value})); err == nil || !strings.Contains(err.Error(), infrastructureRetryLimit) {
			t.Errorf("%s=%q: error = %v, want a rejection naming the variable", infrastructureRetryLimit, value, err)
		}
	}
}

// The setting is documented and reaches the control plane in both Compose
// deployments.
func TestInfrastructureRetryLimitIsDocumentedAndDeployed(t *testing.T) {
	root := filepath.Join("..", "..")
	for _, name := range []string{"docs/reference/deployment-configuration.md", ".env.example", "compose.yaml", "deploy/compose.pi.yaml"} {
		content, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(content), infrastructureRetryLimit) {
			t.Errorf("%s does not name %s", name, infrastructureRetryLimit)
		}
	}
}
