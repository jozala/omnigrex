package coordinator_test

// Phase-two slice F2e-3a, r1 integrity nit: a refusal reason longer than
// 2000 runes is published as b06c474 published it, through the provider's
// rendering. A binding's reason is cut after its 2000th rune, never inside
// one, and "..." follows; the scenario TestALongReactivationRefusalIsCutAsTodays
// pins the cut of a new Attempt's refusal, whose reason with "..." is 2000
// runes. The reason here is a Definition load failure that quotes an Agent
// Profile name of multi-byte runes; the comment below was measured at
// b06c474 with the same harness and is recorded here.

import (
	"strings"
	"testing"
)

// longProfile is an Agent Profile name of 2500 two-byte runes, which no
// Agent Profile has.
var longProfile = strings.Repeat("ż", 2500)

// brokenWorkflow is baseReadsWorkflow whose development Stage uses the
// missing Agent Profile longProfile.
var brokenWorkflow = strings.Replace(baseReadsWorkflow, "    profile: developer\n", "    profile: "+longProfile+"\n", 1)

func TestALongRefusalReasonIsCutAsTodays(t *testing.T) {
	t.Run("a binding", func(t *testing.T) {
		h := newHarness(t)
		h.commitWorkflow(brokenWorkflow)
		issue := h.openIssue()
		before := len(h.developerComments(issue))
		delivery := h.labelAsUser(h.maintainer, issue, "omnigrex:workflow:x")
		if err := h.complete(h.claim(delivery), h.normalized(delivery), 1); err != nil {
			t.Fatalf("Complete() error = %v", err)
		}
		// The reason's 145 runes before the name, and 1855 of its runes:
		// the reason is cut after its 2000th rune, and "..." follows.
		wantComments(t, h.developerComments(issue)[before:], []string{published("Omnigrex did not bind this Issue to Workflow `x` and removed the label `omnigrex:workflow:x`: "+
			"the Workflow Definitions of the default branch do not load: invalid Workflow Definition .omnigrex/workflows/x.yaml: stages.development.profile: \""+
			strings.Repeat("ż", 1855)+"...", "binding-rejected-d0000000-0000-4000-8000-000000000003")})
	})
}

func wantComments(t *testing.T, got, want []string) {
	t.Helper()
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") || len(got) != len(want) {
		t.Errorf("published comments:\n  %s\nwant exactly b06c474's:\n  %s", strings.Join(quoted(got), "\n  "), strings.Join(quoted(want), "\n  "))
	}
}
