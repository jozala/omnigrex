package github_test

// Phase-two slice F2e-3b, LL10 (plan section 3.15): a github_checks Stage
// accepts an optional registration_grace, one minute by default, only with
// the required selection and shorter than its deadline (the Definition
// package's f2e3b_registration_grace_test.go pins the validation and the
// schema). The evaluation applies the Stage's grace: a required selection
// of a base branch that requires no check passes on every observed check
// only once the Stage's grace has passed since the evaluation of the
// current head started; an explicit selection has no grace.
//
// Expected API, written before it exists:
//
//	// Grace is the registration grace of a github_checks Stage: its
//	// registration_grace, or RegistrationGrace when it sets none, and 0
//	// for a Stage of another kind.
//	func Grace(stage definition.Stage) time.Duration
//
//	// Window gains the evaluated Stage's grace (checks_test.go).
//	type Window struct {
//		Started, Deadline time.Time
//		Grace             time.Duration
//	}

import (
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	githubapi "github.com/jozala/omnigrex/internal/github"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
)

func TestAChecksStageReadsItsRegistrationGrace(t *testing.T) {
	withGrace := func(grace string) string {
		return strings.Replace(checksGate, "    deadline: 60m\n", "    deadline: 60m\n    registration_grace: "+grace+"\n", 1)
	}
	for _, tc := range []struct {
		content string
		want    time.Duration
	}{
		{checksGate, githubprovider.RegistrationGrace},
		{withGrace("3m"), 3 * time.Minute},
		{withGrace("90s"), 90 * time.Second},
		{withGrace("59m59s"), 59*time.Minute + 59*time.Second},
	} {
		parsed := checksDefinition(t, tc.content)
		snapshot, err := parsed.Snapshot("0123456789abcdef0123456789abcdef01234567")
		if err != nil {
			t.Fatal(err)
		}
		restored, err := definition.Restore(snapshot.Hash, snapshot.Canonical)
		if err != nil {
			t.Fatal(err)
		}
		for name, loaded := range map[string]definition.Definition{"parsed": parsed, "restored": restored} {
			ci, _ := loaded.Stage("ci")
			if got := githubprovider.Grace(ci); got != tc.want {
				t.Errorf("%s Grace(ci) = %v, want %v", name, got, tc.want)
			}
			development, _ := loaded.Stage("development")
			if got := githubprovider.Grace(development); got != 0 {
				t.Errorf("%s Grace(development) = %v, want 0 for an agent Stage", name, got)
			}
		}
	}
	if githubprovider.RegistrationGrace != time.Minute {
		t.Errorf("RegistrationGrace = %v, want the one-minute default", githubprovider.RegistrationGrace)
	}
}

// The evaluation applies the window's grace, not the default: a required
// selection of a base branch that requires no check, whose observed check
// already succeeded, waits until the window's grace has passed since its
// start, whatever that grace is.
func TestEvaluateAppliesTheStagesRegistrationGrace(t *testing.T) {
	empty := githubapi.CIInventory{Availability: githubapi.CIAvailable}
	mapping := githubapi.CITargetMapping{ReviewedHead: "head", State: "head_only"}
	observation := githubapi.CIObservation{Availability: githubapi.CIAvailable, HeadSHA: "head", Checks: []githubapi.CheckRun{check(1, "fast", 7, "completed", "success")}}
	for _, grace := range []time.Duration{90 * time.Second, 3 * time.Minute, 20 * time.Minute} {
		window := githubprovider.Window{Started: epoch, Deadline: epoch.Add(30 * time.Minute), Grace: grace}
		if got := githubprovider.Evaluate(required, evidence(empty, mapping, observation), window, epoch.Add(grace-time.Second)); got.Verdict != githubprovider.Waiting {
			t.Errorf("Evaluate() a second before the grace %v = %+v, want Waiting", grace, got)
		}
		if got := githubprovider.Evaluate(required, evidence(empty, mapping, observation), window, epoch.Add(grace)); got.Verdict != githubprovider.Passed {
			t.Errorf("Evaluate() at the end of the grace %v = %+v, want Passed", grace, got)
		}
	}
	// An explicit selection has no grace: its selected check passes at once.
	explicit := githubprovider.CheckSelection{Checks: []githubprovider.CheckSelector{{Name: "fast"}}}
	window := githubprovider.Window{Started: epoch, Deadline: epoch.Add(30 * time.Minute), Grace: 20 * time.Minute}
	if got := githubprovider.Evaluate(explicit, evidence(empty, mapping, observation), window, epoch.Add(time.Second)); got.Verdict != githubprovider.Passed {
		t.Errorf("Evaluate() of an explicit selection within a grace = %+v, want Passed", got)
	}
}

// F2e-3b r1 correctness nit 6: a Stage's grace is always positive, so a
// Window without one (a zero Grace, as every Window was before LL10) waits
// the default registration grace; it never passes a required selection of
// a base branch that requires no check at once.
func TestAWindowWithoutAGraceWaitsTheDefault(t *testing.T) {
	empty := githubapi.CIInventory{Availability: githubapi.CIAvailable}
	mapping := githubapi.CITargetMapping{ReviewedHead: "head", State: "head_only"}
	observation := githubapi.CIObservation{Availability: githubapi.CIAvailable, HeadSHA: "head", Checks: []githubapi.CheckRun{check(1, "fast", 7, "completed", "success")}}
	window := githubprovider.Window{Started: epoch, Deadline: epoch.Add(30 * time.Minute)}
	if got := githubprovider.Evaluate(required, evidence(empty, mapping, observation), window, epoch); got.Verdict != githubprovider.Waiting {
		t.Errorf("Evaluate() of a Window without a grace at its start = %+v, want Waiting", got)
	}
	if got := githubprovider.Evaluate(required, evidence(empty, mapping, observation), window, epoch.Add(githubprovider.RegistrationGrace-time.Second)); got.Verdict != githubprovider.Waiting {
		t.Errorf("Evaluate() of a Window without a grace a second before the default grace = %+v, want Waiting", got)
	}
	if got := githubprovider.Evaluate(required, evidence(empty, mapping, observation), window, epoch.Add(githubprovider.RegistrationGrace)); got.Verdict != githubprovider.Passed {
		t.Errorf("Evaluate() of a Window without a grace at the default grace = %+v, want Passed", got)
	}
}
