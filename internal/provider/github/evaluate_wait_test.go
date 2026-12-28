package github

import (
	"strings"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
)

func TestMappingDiagnosticUsesOnlyApprovedStructuredValues(t *testing.T) {
	t.Parallel()
	const hostile = "secret-token\n<script>@here"
	for _, state := range []string{"conflicting", "stale", "unavailable", "", hostile} {
		mapping := githubapi.CITargetMapping{State: state, ReviewedHead: hostile, BaseSHA: strings.Repeat("a", 40),
			TestMergeBaseSHA: hostile, Failures: []githubapi.CIEvidenceFailure{{Operation: "test_merge_mapping", Code: hostile}}}
		diagnostic := mappingDiagnostic(mapping)
		if diagnostic == "" || strings.Contains(diagnostic, hostile) || strings.Contains(diagnostic, "<") || !strings.Contains(diagnostic, "base="+mapping.BaseSHA) || !strings.Contains(diagnostic, "mapping_unverified") {
			t.Fatalf("unsafe or missing fallback: %q", diagnostic)
		}
		if len(diagnostic) > 512 {
			t.Fatal("unbounded diagnostic")
		}
	}
	for _, state := range []string{"verified", "head_only"} {
		if got := mappingDiagnostic(githubapi.CITargetMapping{State: state, BaseSHA: strings.Repeat("a", 40), TestMergeBaseSHA: strings.Repeat("b", 40)}); got != "" {
			t.Fatalf("usable mapping blocked: %q", got)
		}
	}
}
