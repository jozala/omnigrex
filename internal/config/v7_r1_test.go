package config_test

import (
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/config"
)

// V7 fix round 1 nit (pin): the infrastructure retry limit is a canonical
// decimal integer. A spelling that strconv.Atoi accepts but that is not the
// integer's canonical form, such as a leading zero or sign, is rejected with
// the variable named, as is any other non-canonical spelling.
func TestInfrastructureRetryLimitIsCanonical(t *testing.T) {
	for _, value := range []string{"01", "+1", "-0", "00", "1 ", "1e0", "1_0"} {
		if _, err := config.Load(environment(map[string]string{infrastructureRetryLimit: value})); err == nil || !strings.Contains(err.Error(), infrastructureRetryLimit) {
			t.Errorf("%s=%q: error = %v, want a rejection naming the variable", infrastructureRetryLimit, value, err)
		}
	}
}

// V7 fix round 1 decision (pin): an empty OMNIGREX_INFRASTRUCTURE_RETRY_LIMIT
// means unset, as for the other OMNIGREX_ settings and as the Compose
// files' `${OMNIGREX_INFRASTRUCTURE_RETRY_LIMIT:-1}` default does: the
// legacy default of one retry, with no error.
func TestAnEmptyInfrastructureRetryLimitIsTheDefault(t *testing.T) {
	got, err := config.Load(environment(map[string]string{infrastructureRetryLimit: ""}))
	if err != nil {
		t.Fatalf("%s=\"\": error = %v, want the default", infrastructureRetryLimit, err)
	}
	if got.InfrastructureRetryLimit != 1 {
		t.Errorf("%s=\"\": InfrastructureRetryLimit = %d, want the default 1", infrastructureRetryLimit, got.InfrastructureRetryLimit)
	}
}
