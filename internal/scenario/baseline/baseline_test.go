package baseline_test

import (
	"slices"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/baseline"
)

// The plan's baseline scenario names (section 6.4, the "baseline" column of
// every slice), each recorded once on the legacy coordinator.
var planned = []string{
	"activation-to-pr", "duplicate-binding-delivery", "review-approve", "changes-requested-loop",
	"review-limit-exhausted-handoff", "ci-pass-then-review", "ci-fail-repair-limit", "ci-timeout",
	"stale-review-on-push", "handoff-and-resume", "clarification-round-trip", "non-user-comment-not-an-answer",
	"closure-mid-activity", "blocked-outcome-handoff", "infra-retry-limit",
}

func TestScenariosAreThePlannedBaselineOnTheSetupRepository(t *testing.T) {
	if !slices.Equal(baseline.Names, planned) {
		t.Fatalf("Names = %v, want the plan's baseline scenarios %v", baseline.Names, planned)
	}
	setup := baseline.Setup{
		Files:      map[string]string{".omnigrex/config.yaml": "coordinator: test\n"},
		StartLabel: "start", ResumeLabel: "resume",
	}
	scenarios := baseline.Scenarios(setup)
	names := make([]string, 0, len(scenarios))
	for _, defined := range scenarios {
		names = append(names, defined.Name)
		if defined.Play == nil {
			t.Errorf("%s has no play", defined.Name)
		}
		if defined.Files[".omnigrex/config.yaml"] != "coordinator: test\n" || defined.Files["README.md"] == "" {
			t.Errorf("%s files = %v, want the setup's files and the scenario repository's README.md", defined.Name, defined.Files)
		}
	}
	if !slices.Equal(names, planned) {
		t.Fatalf("Scenarios() names = %v, want %v", names, planned)
	}

	// Each call builds independent repositories: changing one scenario's
	// files changes neither the setup nor another scenario.
	scenarios[0].Files["extra"] = "x"
	if _, leaked := baseline.Scenarios(setup)[0].Files["extra"]; leaked {
		t.Fatal("scenario files alias across calls")
	}
	if _, leaked := scenarios[1].Files["extra"]; leaked {
		t.Fatal("scenario files alias across scenarios")
	}
	if _, leaked := setup.Files["extra"]; leaked {
		t.Fatal("scenario files alias the setup's files")
	}
}
