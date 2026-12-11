package store_test

// Phase-two slice F2e-3a (plan section 3.13: coordinator tables are
// provider-neutral; approved F2e-3 split, decisions 2 and 3, and decision 3
// of the F2e split: no GitHub-shaped field may remain in a coordinator table
// after V12): the coordinator's activations record no GitHub commit, check,
// review, or Pull Request of the provider's evaluation and evidence, only
// the provider's opaque state, checks_state and evidence_state. Plan 6.5
// edits the baseline in place, since no installation exists before M5.

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestTheCoordinatorActivationsHoldOnlyTheProvidersOpaqueState(t *testing.T) {
	baseline, err := os.ReadFile("migrations/000001_baseline.sql")
	if err != nil {
		t.Fatal(err)
	}
	columns := tableColumns(t, string(baseline), "coordinator_activations")
	for _, githubShaped := range []string{"checks_base_sha", "checks_test_merge", "checks_required", "review_watermark", "review_watermark_proposal"} {
		if slices.Contains(columns, githubShaped) {
			t.Errorf("coordinator_activations has the column %s, which the GitHub provider keeps in its opaque state", githubShaped)
		}
	}
	for _, opaque := range []string{"checks_state", "evidence_state"} {
		if !slices.Contains(columns, opaque) {
			t.Errorf("coordinator_activations has no column %s for the provider's opaque state; columns %q", opaque, columns)
		}
	}
}

// tableColumns returns the column names of a CREATE TABLE of the baseline.
func tableColumns(t *testing.T, baseline, table string) []string {
	t.Helper()
	start := strings.Index(baseline, "CREATE TABLE public."+table+" (")
	if start < 0 {
		t.Fatalf("the baseline creates no table %s", table)
	}
	body := baseline[start:]
	body = body[:strings.Index(body, "\n);")]
	column := regexp.MustCompile(`^    ("?[a-z_]+"?) `)
	var columns []string
	for _, line := range strings.Split(body, "\n")[1:] {
		if strings.HasPrefix(line, "    CONSTRAINT ") || strings.HasPrefix(line, "    --") {
			continue
		}
		if match := column.FindStringSubmatch(line); match != nil {
			columns = append(columns, strings.Trim(match[1], `"`))
		}
	}
	if len(columns) == 0 {
		t.Fatalf("no column of %s was read", table)
	}
	return columns
}
