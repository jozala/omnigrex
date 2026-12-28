package github_test

// Phase-two slice V4 (plan section 3.3, Q10): the evaluation of a
// github_checks Stage. V4 extracts it from the legacy CI admission
// (internal/agentturn/review_admission.go and the polling of
// internal/store/review_admission.go at tag phase2-legacy-baseline); these
// are the legacy unit tests re-homed under the coordinator, with the legacy
// review policy replaced by the Stage's check selection and the legacy
// release reasons by the Stage's outcomes:
//
//	legacy completed_ci and no_ci_after_grace  -> Passed
//	legacy failed_ci                           -> Failed
//	legacy waiting                             -> Waiting
//	legacy timeout_incomplete                  -> TimedOut
//
// The legacy start policy immediate has no successor: a Workflow without a
// CI gate has no github_checks Stage.
//
// Expected API of package internal/provider/github:
//
//	type Verdict string
//	const (Waiting Verdict = "waiting"; Passed = "passed"; Failed = "failed"; TimedOut = "timed_out")
//	// Evidence is the coordinator's own read of the checks (never an
//	// agent's): the base branch's required checks, used only by a required
//	// selection, the mapping of the evaluated head to its verified test
//	// merge, and the observations of the head and of the test merge.
//	type Evidence struct {
//		Inventory    githubapi.CIInventory
//		Mapping      githubapi.CITargetMapping
//		Observations []githubapi.CIObservation
//	}
//	// Window is the evaluation's time frame: Started, when the evaluation
//	// of the current head started, anchors the registration grace, and
//	// Deadline is the activation's absolute deadline. Grace is the Stage's
//	// registration grace (F2e-3b, LL10): RegistrationGrace unless the
//	// Stage sets registration_grace.
//	type Window struct {
//		Started, Deadline time.Time
//		Grace             time.Duration
//	}
//	// RegistrationGrace is how long a required selection waits for its
//	// first requirement before it passes without any (legacy default).
//	const RegistrationGrace = time.Minute
//	type Evaluation struct {
//		Verdict       Verdict
//		// AllSuccessful reports that every selected result concluded
//		// success, not merely neutral or skipped.
//		AllSuccessful bool
//		// Failing are the selected results that failed, at most
//		// MaxFailingChecks, each value sanitized.
//		Failing []FailingCheck
//	}
//	type FailingCheck struct {
//		Name, Source string // the check run name or status context; "check" or "status"
//		ID           int64
//		Commit       string
//		Conclusion   string // the check run conclusion or the status state
//		URL          string // the result's https link, or ""
//	}
//	const MaxFailingChecks = 8
//	const MaxValueRunes = 120
//	func Evaluate(selection githubprovider.CheckSelection, evidence Evidence, window Window, now time.Time) Evaluation
//
//	// PollInterval is the delay between two reads of the checks (legacy
//	// 15s); NextPoll is when the next read is due, never after deadline.
//	const PollInterval = 15 * time.Second
//	func NextPoll(now, deadline time.Time) time.Time

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	githubapi "github.com/jozala/omnigrex/internal/github"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
)

var (
	epoch    = time.Date(2026, 10, 27, 12, 0, 0, 0, time.UTC)
	required = githubprovider.CheckSelection{Required: true}
)

func window(deadline time.Duration) githubprovider.Window {
	return githubprovider.Window{Started: epoch, Deadline: epoch.Add(deadline), Grace: githubprovider.RegistrationGrace}
}

func evidence(inventory githubapi.CIInventory, mapping githubapi.CITargetMapping, observations ...githubapi.CIObservation) githubprovider.Evidence {
	return githubprovider.Evidence{Inventory: inventory, Mapping: mapping, Observations: observations}
}

func check(id int64, name string, app int64, status, conclusion string) githubapi.CheckRun {
	return githubapi.CheckRun{ID: id, Name: name, App: &githubapi.CheckApp{ID: app}, Status: status, Conclusion: conclusion}
}

// Legacy TestReviewSchedulingQualifiedResults: every terminal conclusion of
// a required check decides the evaluation, and a newer queued rerun of the
// same producer supersedes an older terminal result.
func TestEvaluateQualifiesEveryConclusion(t *testing.T) {
	mapping := githubapi.CITargetMapping{ReviewedHead: "head", State: "verified"}
	inventory := githubapi.CIInventory{Availability: githubapi.CIAvailable, Requirements: []githubapi.CIRequirement{{Context: "build", AppID: 7, Source: "classic"}}}
	for _, conclusion := range []string{"success", "failure", "cancelled", "timed_out", "skipped", "neutral", "action_required", "stale", "startup_failure", "unknown"} {
		t.Run(conclusion, func(t *testing.T) {
			observed := githubapi.CIObservation{Availability: githubapi.CIAvailable, HeadSHA: "head", Checks: []githubapi.CheckRun{check(1, "build", 7, "completed", conclusion)}}
			got := githubprovider.Evaluate(required, evidence(inventory, mapping, observed), window(30*time.Minute), epoch)
			want := githubprovider.Failed
			switch conclusion {
			case "success", "neutral", "skipped":
				want = githubprovider.Passed
			case "unknown":
				want = githubprovider.Waiting
			}
			if got.Verdict != want {
				t.Fatalf("Evaluate() = %+v, want %s", got, want)
			}
			if got.AllSuccessful != (conclusion == "success") {
				t.Errorf("AllSuccessful = %t for %s", got.AllSuccessful, conclusion)
			}
			if want == githubprovider.Failed && (len(got.Failing) != 1 || got.Failing[0].Name != "build" || got.Failing[0].Conclusion != conclusion || got.Failing[0].Commit != "head") {
				t.Errorf("Failing = %+v, want the build check's %s on head", got.Failing, conclusion)
			}
			if want != githubprovider.Failed && len(got.Failing) != 0 {
				t.Errorf("Failing = %+v, want none", got.Failing)
			}
			observed.Checks = append(observed.Checks, check(2, "build", 7, "queued", ""))
			if got := githubprovider.Evaluate(required, evidence(inventory, mapping, observed), window(30*time.Minute), epoch); got.Verdict != githubprovider.Waiting {
				t.Fatalf("Evaluate() with a newer queued rerun = %+v, want Waiting", got)
			}
		})
	}
}

// Legacy TestReviewSchedulingGraceFailuresAndAbsoluteDeadline: a required
// selection without requirements passes after the registration grace,
// incomplete or unavailable evidence waits, and the absolute deadline times
// an incomplete evaluation out.
func TestEvaluateGraceIncompleteEvidenceAndAbsoluteDeadline(t *testing.T) {
	mapping := githubapi.CITargetMapping{ReviewedHead: "head", State: "head_only"}
	empty := githubapi.CIInventory{Availability: githubapi.CIAvailable}
	observation := githubapi.CIObservation{Availability: githubapi.CIAvailable, HeadSHA: "head"}
	for _, test := range []struct {
		name    string
		elapsed time.Duration
		want    githubprovider.Verdict
		mutate  func(*githubapi.CIInventory, *githubapi.CIObservation, *githubapi.CITargetMapping)
	}{
		{name: "no CI before grace", elapsed: githubprovider.RegistrationGrace - time.Second, want: githubprovider.Waiting},
		{name: "no CI after grace", elapsed: githubprovider.RegistrationGrace, want: githubprovider.Passed},
		{name: "fast check before grace", elapsed: githubprovider.RegistrationGrace - time.Second, want: githubprovider.Waiting, mutate: func(_ *githubapi.CIInventory, o *githubapi.CIObservation, _ *githubapi.CITargetMapping) {
			o.Checks = []githubapi.CheckRun{check(1, "fast", 7, "completed", "success")}
		}},
		{name: "required missing after grace", elapsed: githubprovider.RegistrationGrace, want: githubprovider.Waiting, mutate: func(i *githubapi.CIInventory, _ *githubapi.CIObservation, _ *githubapi.CITargetMapping) {
			i.Requirements = []githubapi.CIRequirement{{Context: "missing"}}
		}},
		{name: "missing at deadline", elapsed: 30 * time.Minute, want: githubprovider.TimedOut, mutate: func(i *githubapi.CIInventory, _ *githubapi.CIObservation, _ *githubapi.CITargetMapping) {
			i.Requirements = []githubapi.CIRequirement{{Context: "missing"}}
		}},
		{name: "inaccessible inventory is not empty", elapsed: githubprovider.RegistrationGrace, want: githubprovider.Waiting, mutate: func(i *githubapi.CIInventory, _ *githubapi.CIObservation, _ *githubapi.CITargetMapping) {
			i.Availability = githubapi.CIUnavailable
		}},
		{name: "unresolved rule", elapsed: githubprovider.RegistrationGrace, want: githubprovider.Waiting, mutate: func(i *githubapi.CIInventory, _ *githubapi.CIObservation, _ *githubapi.CITargetMapping) {
			i.Unresolved = []githubapi.CIUnresolvedRule{{Type: "workflows"}}
		}},
		{name: "partial pagination", elapsed: githubprovider.RegistrationGrace, want: githubprovider.Waiting, mutate: func(_ *githubapi.CIInventory, o *githubapi.CIObservation, _ *githubapi.CITargetMapping) {
			o.Availability = githubapi.CIPartial
		}},
		{name: "unknown mergeability is not no CI", elapsed: githubprovider.RegistrationGrace, want: githubprovider.Waiting, mutate: func(_ *githubapi.CIInventory, _ *githubapi.CIObservation, m *githubapi.CITargetMapping) {
			m.Failures = []githubapi.CIEvidenceFailure{{Operation: "test_merge_mapping", Code: "mergeability_pending"}}
		}},
		{name: "missing merge mapping", elapsed: githubprovider.RegistrationGrace, want: githubprovider.Waiting, mutate: func(_ *githubapi.CIInventory, _ *githubapi.CIObservation, m *githubapi.CITargetMapping) {
			m.State = "unavailable"
		}},
		{name: "failed discovery deadline", elapsed: 30 * time.Minute, want: githubprovider.TimedOut, mutate: func(i *githubapi.CIInventory, _ *githubapi.CIObservation, _ *githubapi.CITargetMapping) {
			i.Availability = githubapi.CIUnavailable
		}},
		{name: "pending past the deadline", elapsed: 31 * time.Minute, want: githubprovider.TimedOut, mutate: func(i *githubapi.CIInventory, o *githubapi.CIObservation, _ *githubapi.CITargetMapping) {
			i.Requirements = []githubapi.CIRequirement{{Context: "build"}}
			o.Checks = []githubapi.CheckRun{check(1, "build", 7, "in_progress", "")}
		}},
		{name: "failure at the deadline", elapsed: 30 * time.Minute, want: githubprovider.Failed, mutate: func(i *githubapi.CIInventory, o *githubapi.CIObservation, _ *githubapi.CITargetMapping) {
			i.Requirements = []githubapi.CIRequirement{{Context: "build"}}
			o.Checks = []githubapi.CheckRun{check(1, "build", 7, "completed", "failure")}
		}},
		{name: "success at the deadline", elapsed: 30 * time.Minute, want: githubprovider.Passed, mutate: func(i *githubapi.CIInventory, o *githubapi.CIObservation, _ *githubapi.CITargetMapping) {
			i.Requirements = []githubapi.CIRequirement{{Context: "build"}}
			o.Checks = []githubapi.CheckRun{check(1, "build", 7, "completed", "success")}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			i, o, m := empty, observation, mapping
			if test.mutate != nil {
				test.mutate(&i, &o, &m)
			}
			if got := githubprovider.Evaluate(required, evidence(i, m, o), window(30*time.Minute), epoch.Add(test.elapsed)); got.Verdict != test.want {
				t.Fatalf("Evaluate() = %+v, want %s", got, test.want)
			}
		})
	}
}

// The registration grace runs from the start of the current head's
// evaluation, not of the activation: a head change restarts it, while the
// deadline stays absolute (legacy retarget).
func TestEvaluateAnchorsTheGraceOnTheEvaluatedHead(t *testing.T) {
	empty := githubapi.CIInventory{Availability: githubapi.CIAvailable}
	mapping := githubapi.CITargetMapping{ReviewedHead: "moved", State: "head_only"}
	observation := githubapi.CIObservation{Availability: githubapi.CIAvailable, HeadSHA: "moved"}
	moved := githubprovider.Window{Started: epoch.Add(10 * time.Minute), Deadline: epoch.Add(30 * time.Minute), Grace: githubprovider.RegistrationGrace}
	if got := githubprovider.Evaluate(required, evidence(empty, mapping, observation), moved, epoch.Add(10*time.Minute+30*time.Second)); got.Verdict != githubprovider.Waiting {
		t.Errorf("Evaluate() within the grace of the moved head = %+v, want Waiting", got)
	}
	if got := githubprovider.Evaluate(required, evidence(empty, mapping, observation), moved, epoch.Add(11*time.Minute)); got.Verdict != githubprovider.Passed {
		t.Errorf("Evaluate() after the grace of the moved head = %+v, want Passed", got)
	}
}

// Legacy TestReviewSchedulingExplicitSourcesAndTestMerge: an explicit
// selector narrows the result to its source and App, and the verified test
// merge is observed too.
func TestEvaluateExplicitSourcesAndTestMerge(t *testing.T) {
	explicit := githubprovider.CheckSelection{Checks: []githubprovider.CheckSelector{{Name: "build", Source: "check", AppID: 7}}}
	// An explicit selection needs no discovery of the required checks.
	inventory := githubapi.CIInventory{Availability: githubapi.CIUnavailable}
	mapping := githubapi.CITargetMapping{State: "verified", ReviewedHead: "head", TestMergeSHA: "merge", BaseSHA: "base"}
	head := githubapi.CIObservation{Availability: githubapi.CIAvailable, HeadSHA: "head", Statuses: []githubapi.CommitStatus{{ID: 2, Context: "build", State: "pending"}}}
	merge := githubapi.CIObservation{Availability: githubapi.CIAvailable, HeadSHA: "merge", Checks: []githubapi.CheckRun{check(3, "build", 7, "completed", "failure")}}
	got := githubprovider.Evaluate(explicit, evidence(inventory, mapping, head, merge), window(time.Hour), epoch)
	if got.Verdict != githubprovider.Failed || len(got.Failing) != 1 || got.Failing[0].Commit != "merge" || got.Failing[0].Source != "check" || got.Failing[0].ID != 3 {
		t.Fatalf("Evaluate() of a failing test merge = %+v, want Failed naming the merge's check run", got)
	}
	head.Checks = []githubapi.CheckRun{check(4, "build", 7, "in_progress", "")}
	if got := githubprovider.Evaluate(explicit, evidence(inventory, mapping, head, merge), window(time.Hour), epoch); got.Verdict != githubprovider.Waiting {
		t.Fatalf("Evaluate() with the head's selected check pending = %+v, want Waiting", got)
	}
}

// Checks that the selection does not name never decide the evaluation:
// neither their failure nor their pending state (brief: checks not
// selected are ignored).
func TestEvaluateIgnoresChecksNotSelected(t *testing.T) {
	mapping := githubapi.CITargetMapping{State: "head_only", ReviewedHead: "head"}
	for name, selection := range map[string]githubprovider.CheckSelection{
		"explicit": {Checks: []githubprovider.CheckSelector{{Name: "build"}}},
		"required": required,
	} {
		t.Run(name, func(t *testing.T) {
			inventory := githubapi.CIInventory{Availability: githubapi.CIAvailable, Requirements: []githubapi.CIRequirement{{Context: "build"}}}
			observed := githubapi.CIObservation{Availability: githubapi.CIAvailable, HeadSHA: "head",
				Checks:   []githubapi.CheckRun{check(1, "build", 7, "completed", "success"), check(2, "lint", 7, "completed", "failure"), check(3, "docs", 7, "in_progress", "")},
				Statuses: []githubapi.CommitStatus{{ID: 4, Context: "deploy", State: "error"}},
			}
			got := githubprovider.Evaluate(selection, evidence(inventory, mapping, observed), window(time.Hour), epoch.Add(2*time.Minute))
			if got.Verdict != githubprovider.Passed || !got.AllSuccessful || len(got.Failing) != 0 {
				t.Fatalf("Evaluate() = %+v, want Passed on the selected build check alone", got)
			}
		})
	}
	// An explicit selector of a source or an App ignores the others.
	observed := githubapi.CIObservation{Availability: githubapi.CIAvailable, HeadSHA: "head",
		Checks:   []githubapi.CheckRun{check(1, "build", 8, "completed", "failure")},
		Statuses: []githubapi.CommitStatus{{ID: 2, Context: "build", State: "success"}},
	}
	for name, selector := range map[string]githubprovider.CheckSelector{
		"a status selector":   {Name: "build", Source: "status"},
		"another App's check": {Name: "build", Source: "check", AppID: 7},
	} {
		selection := githubprovider.CheckSelection{Checks: []githubprovider.CheckSelector{selector}}
		got := githubprovider.Evaluate(selection, evidence(githubapi.CIInventory{}, mapping, observed), window(time.Hour), epoch)
		want := githubprovider.Passed
		if selector.AppID == 7 {
			want = githubprovider.Waiting
		}
		if got.Verdict != want {
			t.Errorf("%s: Evaluate() = %+v, want %s", name, got, want)
		}
	}
}

// An explicitly selected check that never appears waits until the deadline,
// which times the evaluation out: an explicit selection has no
// registration grace.
func TestEvaluateWaitsForAnExplicitCheckUntilTheDeadline(t *testing.T) {
	explicit := githubprovider.CheckSelection{Checks: []githubprovider.CheckSelector{{Name: "build"}}}
	mapping := githubapi.CITargetMapping{State: "head_only", ReviewedHead: "head"}
	observed := githubapi.CIObservation{Availability: githubapi.CIAvailable, HeadSHA: "head"}
	if got := githubprovider.Evaluate(explicit, evidence(githubapi.CIInventory{}, mapping, observed), window(time.Hour), epoch.Add(59*time.Minute)); got.Verdict != githubprovider.Waiting {
		t.Errorf("Evaluate() before the deadline = %+v, want Waiting", got)
	}
	if got := githubprovider.Evaluate(explicit, evidence(githubapi.CIInventory{}, mapping, observed), window(time.Hour), epoch.Add(time.Hour)); got.Verdict != githubprovider.TimedOut {
		t.Errorf("Evaluate() at the deadline = %+v, want TimedOut", got)
	}
}

// Legacy TestReviewSchedulingFailurePrecedesUnrelatedIncompleteEvidence: a
// selected failure fails the evaluation although another selected result
// is still pending.
func TestEvaluateFailurePrecedesUnrelatedIncompleteEvidence(t *testing.T) {
	inventory := githubapi.CIInventory{Availability: githubapi.CIAvailable, Requirements: []githubapi.CIRequirement{{Context: "build"}, {Context: "tests"}}}
	mapping := githubapi.CITargetMapping{State: "head_only", ReviewedHead: "head"}
	for _, state := range []string{"failure", "error", "unknown", "pending", "success"} {
		t.Run(state, func(t *testing.T) {
			observed := githubapi.CIObservation{Availability: githubapi.CIAvailable, HeadSHA: "head", Statuses: []githubapi.CommitStatus{{ID: 1, Context: "build", State: state}, {ID: 2, Context: "tests", State: "pending"}}}
			got := githubprovider.Evaluate(required, evidence(inventory, mapping, observed), window(2*time.Hour), epoch)
			want := githubprovider.Waiting
			if state == "failure" || state == "error" {
				want = githubprovider.Failed
			}
			if got.Verdict != want || got.AllSuccessful {
				t.Fatalf("Evaluate() = %+v, want %s", got, want)
			}
		})
	}
}

// Legacy TestReviewSchedulingSuccessResetExclusionsAndCollisions: success,
// neutral, and skipped pass, only success counts as all successful, and a
// success of one producer or target never hides another's failure, unless
// a newer rerun of that producer supersedes it.
func TestEvaluateSuccessExclusionsAndCollisions(t *testing.T) {
	inventory := githubapi.CIInventory{Availability: githubapi.CIAvailable, Requirements: []githubapi.CIRequirement{{Context: "build"}}}
	mapping := githubapi.CITargetMapping{State: "verified", ReviewedHead: "head", TestMergeSHA: "merge", BaseSHA: "live-base", TestMergeBaseSHA: "ancestor-base"}
	started := githubprovider.Window{Started: epoch.Add(-time.Minute), Deadline: epoch.Add(2 * time.Hour), Grace: githubprovider.RegistrationGrace}
	for _, conclusion := range []string{"success", "neutral", "skipped"} {
		t.Run(conclusion, func(t *testing.T) {
			observed := githubapi.CIObservation{Availability: githubapi.CIAvailable, HeadSHA: "head", Checks: []githubapi.CheckRun{check(1, "build", 7, "completed", conclusion)}}
			got := githubprovider.Evaluate(required, evidence(inventory, mapping, observed), started, epoch)
			if got.Verdict != githubprovider.Passed || got.AllSuccessful != (conclusion == "success") {
				t.Fatalf("Evaluate() = %+v, want Passed, all successful only for success", got)
			}
			other := githubapi.CIObservation{Availability: githubapi.CIAvailable, HeadSHA: "merge", Checks: []githubapi.CheckRun{check(2, "build", 8, "completed", "failure")}}
			if got := githubprovider.Evaluate(required, evidence(inventory, mapping, observed, other), started, epoch); got.Verdict != githubprovider.Failed {
				t.Fatalf("Evaluate() with another producer's failure = %+v, want Failed", got)
			}
			other.Checks = append(other.Checks, check(3, "build", 8, "queued", ""))
			if got := githubprovider.Evaluate(required, evidence(inventory, mapping, observed, other), started, epoch); got.Verdict != githubprovider.Waiting {
				t.Fatalf("Evaluate() with the failure superseded by a rerun = %+v, want Waiting", got)
			}
		})
	}
	empty := githubapi.CIInventory{Availability: githubapi.CIAvailable}
	if got := githubprovider.Evaluate(required, evidence(empty, mapping, githubapi.CIObservation{Availability: githubapi.CIAvailable, HeadSHA: "head"}), started, epoch); got.Verdict != githubprovider.Passed || got.AllSuccessful {
		t.Fatalf("Evaluate() without required checks after the grace = %+v, want Passed, not all successful", got)
	}
}

// Legacy TestReviewSchedulingEstablishedFailureWithPartialDiscovery: a
// failure of a known requirement fails although other discovery is
// unavailable, while unknown discovery never invents a failure.
func TestEvaluateEstablishedFailureWithPartialDiscovery(t *testing.T) {
	inventory := githubapi.CIInventory{Availability: githubapi.CIPartial, Requirements: []githubapi.CIRequirement{{Context: "build", Source: "classic"}}, Failures: []githubapi.CIEvidenceFailure{{Operation: "effective_rules", Code: "unavailable"}}}
	mapping := githubapi.CITargetMapping{State: "head_only", ReviewedHead: "head"}
	observed := githubapi.CIObservation{Availability: githubapi.CIAvailable, HeadSHA: "head", Statuses: []githubapi.CommitStatus{{ID: 1, Context: "build", State: "failure"}}}
	if got := githubprovider.Evaluate(required, evidence(inventory, mapping, observed), window(time.Hour), epoch); got.Verdict != githubprovider.Failed {
		t.Fatalf("Evaluate() = %+v, want the known requirement's failure", got)
	}
	inventory.Requirements = nil
	if got := githubprovider.Evaluate(required, evidence(inventory, mapping, observed), window(time.Hour), epoch); got.Verdict != githubprovider.Waiting {
		t.Fatalf("Evaluate() with unknown discovery = %+v, want Waiting", got)
	}
}

// The failing checks reach the ci_fix Turn as its input (Q17, Q18): legacy
// admissionFailureSummary listed at most 8 failing results, each value with
// control characters and the markup characters `<>@[] replaced by spaces
// and cut to 120 runes. Links are kept only as https URLs.
func TestEvaluateBoundsAndSanitizesTheFailingChecks(t *testing.T) {
	var checks []githubapi.CheckRun
	var selectors []githubprovider.CheckSelector
	for id := int64(1); id <= 12; id++ {
		name := fmt.Sprintf("check-%02d", id)
		run := check(id, name, 7, "completed", "failure")
		run.HTMLURL = fmt.Sprintf("https://github.test/acme/widgets/runs/%d", id)
		checks = append(checks, run)
		selectors = append(selectors, githubprovider.CheckSelector{Name: name})
	}
	hostile := "build `rm -rf` <script>@here [x]\x00\x1b" + strings.Repeat("é", 200)
	hostileRun := check(13, hostile, 7, "completed", "action_required")
	hostileRun.HTMLURL = "javascript:alert(1)"
	checks = append([]githubapi.CheckRun{hostileRun}, checks...)
	selectors = append([]githubprovider.CheckSelector{{Name: hostile}}, selectors...)
	observed := githubapi.CIObservation{Availability: githubapi.CIAvailable, HeadSHA: "head", Checks: checks}
	mapping := githubapi.CITargetMapping{State: "head_only", ReviewedHead: "head"}
	got := githubprovider.Evaluate(githubprovider.CheckSelection{Checks: selectors}, evidence(githubapi.CIInventory{}, mapping, observed), window(time.Hour), epoch)
	if got.Verdict != githubprovider.Failed {
		t.Fatalf("Evaluate() = %+v, want Failed", got)
	}
	if len(got.Failing) != githubprovider.MaxFailingChecks || githubprovider.MaxFailingChecks != 8 {
		t.Fatalf("Failing has %d entries, want the bound of 8", len(got.Failing))
	}
	sawHostile := false
	for _, failing := range got.Failing {
		for _, value := range []string{failing.Name, failing.Conclusion, failing.Source, failing.Commit} {
			if utf8.RuneCountInString(value) > githubprovider.MaxValueRunes || strings.ContainsAny(value, "`<>@[]\x00\x1b") {
				t.Errorf("failing check value %q is not sanitized", value)
			}
		}
		if failing.URL != "" && !strings.HasPrefix(failing.URL, "https://") {
			t.Errorf("failing check URL %q, want only https links", failing.URL)
		}
		if failing.ID == 13 {
			sawHostile = true
			if failing.URL != "" || !strings.HasPrefix(failing.Name, "build  rm -rf   script  here  x") {
				t.Errorf("hostile failing check = %+v, want its name sanitized and no link", failing)
			}
		} else if failing.URL != fmt.Sprintf("https://github.test/acme/widgets/runs/%d", failing.ID) {
			t.Errorf("failing check %+v, want its https link", failing)
		}
	}
	if !sawHostile {
		t.Errorf("Failing = %+v, want the failing checks in selection order, the hostile one first", got.Failing)
	}
}

// Legacy polling: the gate re-reads the checks every 15 seconds and never
// waits past the absolute deadline, so a deadline is observed on time.
func TestNextPollFollowsThePollIntervalUntilTheDeadline(t *testing.T) {
	if githubprovider.PollInterval <= 0 || githubprovider.PollInterval > time.Minute {
		t.Fatalf("PollInterval = %v, want a positive interval of at most a minute", githubprovider.PollInterval)
	}
	deadline := epoch.Add(time.Hour)
	if got := githubprovider.NextPoll(epoch, deadline); !got.Equal(epoch.Add(githubprovider.PollInterval)) {
		t.Errorf("NextPoll() far from the deadline = %v, want one interval later", got)
	}
	near := deadline.Add(-githubprovider.PollInterval / 2)
	if got := githubprovider.NextPoll(near, deadline); !got.Equal(deadline) {
		t.Errorf("NextPoll() near the deadline = %v, want the deadline %v", got, deadline)
	}
	if got := githubprovider.NextPoll(deadline.Add(time.Minute), deadline); got.After(deadline.Add(time.Minute)) {
		t.Errorf("NextPoll() past the deadline = %v, want no later than now", got)
	}
}

// V4 round 1, I1: a selector without a source matches check runs and commit
// statuses alike, so it is unevaluable while either of them could not be
// read. A successful check run of the selected name never passes a
// selection whose commit statuses of that name are unknown, and the reverse.
// Unavailable evidence never passes.
func TestEvaluateASelectorWithoutASourceWaitsForBothSources(t *testing.T) {
	mapping := githubapi.CITargetMapping{State: "head_only", ReviewedHead: "head"}
	anySource := githubprovider.CheckSelection{Checks: []githubprovider.CheckSelector{{Name: "build"}}}
	checkRuns := githubprovider.CheckSelection{Checks: []githubprovider.CheckSelector{{Name: "build", Source: githubprovider.CheckSourceRun}}}
	statuses := githubprovider.CheckSelection{Checks: []githubprovider.CheckSelector{{Name: "build", Source: githubprovider.CheckSourceStatus}}}
	unreadStatuses := githubapi.CIObservation{
		Availability: githubapi.CIPartial, HeadSHA: "head", Checks: []githubapi.CheckRun{check(1, "build", 7, "completed", "success")},
		Failures: []githubapi.CIEvidenceFailure{{Operation: "statuses", Code: "transient"}},
	}
	unreadCheckRuns := githubapi.CIObservation{
		Availability: githubapi.CIPartial, HeadSHA: "head", Statuses: []githubapi.CommitStatus{{ID: 2, Context: "build", State: "success"}},
		Failures: []githubapi.CIEvidenceFailure{{Operation: "checks", Code: "transient"}},
	}
	for _, test := range []struct {
		name      string
		selection githubprovider.CheckSelection
		observed  githubapi.CIObservation
		want      githubprovider.Verdict
	}{
		{"any source with its statuses unread", anySource, unreadStatuses, githubprovider.Waiting},
		{"any source with its check runs unread", anySource, unreadCheckRuns, githubprovider.Waiting},
		{"check runs with the statuses unread", checkRuns, unreadStatuses, githubprovider.Passed},
		{"statuses with the check runs unread", statuses, unreadCheckRuns, githubprovider.Passed},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := githubprovider.Evaluate(test.selection, evidence(githubapi.CIInventory{}, mapping, test.observed), window(time.Hour), epoch); got.Verdict != test.want {
				t.Fatalf("Evaluate() = %+v, want %s", got, test.want)
			}
		})
	}
	if got := githubprovider.Evaluate(anySource, evidence(githubapi.CIInventory{}, mapping, unreadStatuses), window(time.Hour), epoch.Add(time.Hour)); got.Verdict != githubprovider.TimedOut {
		t.Errorf("Evaluate() of any source with its statuses unread at the deadline = %+v, want TimedOut", got)
	}
}

// V4 round 1, I2: a selector that names an App and no source matches check
// runs only, because a commit status has no App identity (legacy
// reviewpolicy.Validate): its commit statuses of the same name neither fail
// nor pass it.
func TestEvaluateASelectorOfAnAppIgnoresCommitStatuses(t *testing.T) {
	mapping := githubapi.CITargetMapping{State: "head_only", ReviewedHead: "head"}
	app := githubprovider.CheckSelection{Checks: []githubprovider.CheckSelector{{Name: "build", AppID: 7}}}
	failingStatus := githubapi.CommitStatus{ID: 2, Context: "build", State: "failure"}
	passingStatus := githubapi.CommitStatus{ID: 3, Context: "build", State: "success"}
	withRun := githubapi.CIObservation{Availability: githubapi.CIAvailable, HeadSHA: "head",
		Checks: []githubapi.CheckRun{check(1, "build", 7, "completed", "success")}, Statuses: []githubapi.CommitStatus{failingStatus}}
	if got := githubprovider.Evaluate(app, evidence(githubapi.CIInventory{}, mapping, withRun), window(time.Hour), epoch); got.Verdict != githubprovider.Passed {
		t.Errorf("Evaluate() with the App's check run passed and a failing status = %+v, want Passed", got)
	}
	onlyStatus := githubapi.CIObservation{Availability: githubapi.CIAvailable, HeadSHA: "head", Statuses: []githubapi.CommitStatus{passingStatus}}
	if got := githubprovider.Evaluate(app, evidence(githubapi.CIInventory{}, mapping, onlyStatus), window(time.Hour), epoch); got.Verdict != githubprovider.Waiting {
		t.Errorf("Evaluate() with only a passing status = %+v, want Waiting for the App's check run", got)
	}
	unreadStatuses := withRun
	unreadStatuses.Statuses, unreadStatuses.Availability = nil, githubapi.CIPartial
	unreadStatuses.Failures = []githubapi.CIEvidenceFailure{{Operation: "statuses", Code: "transient"}}
	if got := githubprovider.Evaluate(app, evidence(githubapi.CIInventory{}, mapping, unreadStatuses), window(time.Hour), epoch); got.Verdict != githubprovider.Passed {
		t.Errorf("Evaluate() with the App's check run passed and the statuses unread = %+v, want Passed", got)
	}
}

// V4 round 1 nit: a failing check's link is reported only when it is https;
// an http link, which a check producer controls, is dropped.
func TestEvaluateReportsOnlyHTTPSLinks(t *testing.T) {
	mapping := githubapi.CITargetMapping{State: "head_only", ReviewedHead: "head"}
	explicit := githubprovider.CheckSelection{Checks: []githubprovider.CheckSelector{{Name: "build"}, {Name: "lint"}}}
	plain := check(1, "build", 7, "completed", "failure")
	plain.HTMLURL = "http://ci.example/runs/1"
	secure := check(2, "lint", 7, "completed", "failure")
	secure.HTMLURL = "https://ci.example/runs/2"
	observed := githubapi.CIObservation{Availability: githubapi.CIAvailable, HeadSHA: "head", Checks: []githubapi.CheckRun{plain, secure}}
	got := githubprovider.Evaluate(explicit, evidence(githubapi.CIInventory{}, mapping, observed), window(time.Hour), epoch)
	if got.Verdict != githubprovider.Failed || len(got.Failing) != 2 {
		t.Fatalf("Evaluate() = %+v, want both checks failing", got)
	}
	if got.Failing[0].URL != "" || got.Failing[1].URL != secure.HTMLURL {
		t.Errorf("Failing = %+v, want the http link dropped and the https link kept", got.Failing)
	}
}

// V4 round-2 nit: failing checks are counted per check, not per result: a
// check that failed on the head and on the test merge counts once toward
// MaxFailingChecks and toward Omitted.
func TestEvaluateCountsAFailingCheckOncePerCheck(t *testing.T) {
	var selectors []githubprovider.CheckSelector
	var headChecks, mergeChecks []githubapi.CheckRun
	for id := int64(1); id <= 9; id++ {
		name := fmt.Sprintf("check-%02d", id)
		selectors = append(selectors, githubprovider.CheckSelector{Name: name})
		headChecks = append(headChecks, check(id, name, 7, "completed", "failure"))
		mergeChecks = append(mergeChecks, check(100+id, name, 7, "completed", "failure"))
	}
	mapping := githubapi.CITargetMapping{State: "verified", ReviewedHead: "head", TestMergeSHA: "merge", BaseSHA: "base"}
	head := githubapi.CIObservation{Availability: githubapi.CIAvailable, HeadSHA: "head", Checks: headChecks}
	merge := githubapi.CIObservation{Availability: githubapi.CIAvailable, HeadSHA: "merge", Checks: mergeChecks}
	got := githubprovider.Evaluate(githubprovider.CheckSelection{Checks: selectors}, evidence(githubapi.CIInventory{}, mapping, head, merge), window(time.Hour), epoch)
	names := map[string]bool{}
	for _, failing := range got.Failing {
		names[failing.Name] = true
	}
	if got.Verdict != githubprovider.Failed || len(names) != githubprovider.MaxFailingChecks || got.Omitted != 1 {
		t.Fatalf("Evaluate() of 9 checks failing on the head and the test merge = %+v (%d checks), want 8 failing checks reported and 1 omitted", got, len(names))
	}

	one := githubprovider.CheckSelection{Checks: selectors[:1]}
	got = githubprovider.Evaluate(one, evidence(githubapi.CIInventory{}, mapping, head, merge), window(time.Hour), epoch)
	if got.Verdict != githubprovider.Failed || len(got.Failing) == 0 || got.Omitted != 0 {
		t.Errorf("Evaluate() of one check failing on the head and the test merge = %+v, want it reported and none omitted", got)
	}
}
