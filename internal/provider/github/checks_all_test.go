package github_test

// M7 S10 (M7-Q75): the evaluation of checks: all on the default branch's
// head, beside the scenarios of internal/scenario/configurabletarget/
// m7_s10_test.go, for the cases a scenario does not reach: the latest
// result of a rerun, neutral and skipped check runs, pending commit
// statuses, a suite that failed without a failed check run, a head without
// any check, and unreadable evidence.

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	githubapi "github.com/jozala/omnigrex/internal/github"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
)

const allHead = "abcabcabcabcabcabcabcabcabcabcabcabcabca"

var allStarted = time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)

// allRun is a check run of GitHub Actions on allHead in suite.
func allRun(id int64, name, status, conclusion string, suite int64) githubapi.CheckRun {
	check := githubapi.CheckRun{ID: id, Name: name, HeadSHA: allHead, Status: status, Conclusion: conclusion, App: &githubapi.CheckApp{ID: 15368, Name: "GitHub Actions"}}
	check.CheckSuite = &struct {
		ID int64 `json:"id"`
	}{ID: suite}
	return check
}

// allSuite is a check suite of GitHub Actions on allHead.
func allSuite(id int64, status, conclusion string) githubapi.CheckSuite {
	return githubapi.CheckSuite{ID: id, HeadSHA: allHead, Status: status, Conclusion: conclusion, App: &githubapi.CheckApp{ID: 15368, Name: "GitHub Actions"}}
}

func allObservation(checks []githubapi.CheckRun, statuses ...githubapi.CommitStatus) githubapi.CIObservation {
	return githubapi.CIObservation{Availability: githubapi.CIAvailable, HeadSHA: allHead, Checks: checks, Statuses: statuses}
}

func TestEvaluateAllDecidesOnlyOnceEverythingCompleted(t *testing.T) {
	window := githubprovider.Window{Started: allStarted, Deadline: allStarted.Add(4 * time.Hour)}
	now := allStarted.Add(5 * time.Minute)
	for name, tc := range map[string]struct {
		observed      githubapi.CIObservation
		suites        []githubapi.CheckSuite
		suitesRead    bool
		now           time.Time
		want          githubprovider.Verdict
		allSuccessful bool
		failing       []string
		unfinished    []string
	}{
		"every check succeeded": {
			observed: allObservation([]githubapi.CheckRun{allRun(1, "check", "completed", "success", 10)}, githubapi.CommitStatus{ID: 5, Context: "Website check", State: "success"}),
			suites:   []githubapi.CheckSuite{allSuite(10, "completed", "success")}, suitesRead: true, now: now, want: githubprovider.Passed, allSuccessful: true,
		},
		"neutral and skipped check runs count as succeeded": {
			observed: allObservation([]githubapi.CheckRun{allRun(1, "lint", "completed", "neutral", 10), allRun(2, "deploy", "completed", "skipped", 10)}),
			suites:   []githubapi.CheckSuite{allSuite(10, "completed", "success")}, suitesRead: true, now: now, want: githubprovider.Passed,
		},
		"a rerun that succeeded replaces the failed run": {
			observed: allObservation([]githubapi.CheckRun{allRun(1, "check", "completed", "failure", 10), allRun(3, "check", "completed", "success", 10)}),
			suites:   []githubapi.CheckSuite{allSuite(10, "completed", "success")}, suitesRead: true, now: now, want: githubprovider.Passed, allSuccessful: true,
		},
		"a failure waits while a suite is in progress": {
			observed: allObservation([]githubapi.CheckRun{allRun(1, "check", "completed", "failure", 10)}),
			suites:   []githubapi.CheckSuite{allSuite(10, "completed", "failure"), allSuite(11, "in_progress", "")}, suitesRead: true, now: now,
			want: githubprovider.Waiting, failing: []string{"check"}, unfinished: []string{"check suite #11 of GitHub Actions (in_progress)"},
		},
		"a failure with an unfinished check at the deadline times out and keeps both": {
			observed: allObservation([]githubapi.CheckRun{allRun(1, "deploy-smoke", "completed", "failure", 10), allRun(2, "deploy-smoke-microsandbox", "in_progress", "", 10)}),
			suites:   []githubapi.CheckSuite{allSuite(10, "in_progress", "")}, suitesRead: true, now: window.Deadline,
			want: githubprovider.TimedOut, failing: []string{"deploy-smoke"}, unfinished: []string{"deploy-smoke-microsandbox (check run, in_progress)"},
		},
		"completed suites concluding neutral or skipped pass": {
			observed: allObservation([]githubapi.CheckRun{allRun(1, "check", "completed", "success", 10)}),
			suites:   []githubapi.CheckSuite{allSuite(10, "completed", "neutral"), allSuite(11, "completed", "skipped")}, suitesRead: true, now: now, want: githubprovider.Passed, allSuccessful: true,
		},
		"the latest commit status of a context decides: pending then success": {
			observed:   allObservation(nil, githubapi.CommitStatus{ID: 5, Context: "docs/build", State: "pending"}, githubapi.CommitStatus{ID: 6, Context: "docs/build", State: "success"}),
			suitesRead: true, now: now, want: githubprovider.Passed, allSuccessful: true,
		},
		"the latest commit status of a context decides: failure then success": {
			observed:   allObservation(nil, githubapi.CommitStatus{ID: 6, Context: "docs/build", State: "success"}, githubapi.CommitStatus{ID: 5, Context: "docs/build", State: "failure"}),
			suitesRead: true, now: now, want: githubprovider.Passed, allSuccessful: true,
		},
		"a pending commit status waits": {
			observed: allObservation(nil, githubapi.CommitStatus{ID: 5, Context: "docs/build", State: "pending"}), suitesRead: true, now: now,
			want: githubprovider.Waiting, unfinished: []string{"docs/build (commit status, pending)"},
		},
		"a failed run and status of completed suites fail": {
			observed: allObservation([]githubapi.CheckRun{allRun(1, "check", "completed", "success", 10), allRun(2, "deploy-smoke", "completed", "cancelled", 10)},
				githubapi.CommitStatus{ID: 5, Context: "docs/build", State: "error"}),
			suites: []githubapi.CheckSuite{allSuite(10, "completed", "failure")}, suitesRead: true, now: now,
			want: githubprovider.Failed, failing: []string{"deploy-smoke", "docs/build"},
		},
		"a suite that failed without a check run fails": {
			observed: allObservation([]githubapi.CheckRun{allRun(1, "check", "completed", "success", 10)}),
			suites:   []githubapi.CheckSuite{allSuite(10, "completed", "success"), allSuite(11, "completed", "startup_failure")}, suitesRead: true, now: now,
			want: githubprovider.Failed, failing: []string{"GitHub Actions"},
		},
		"a head without any check waits for the registration grace": {
			observed: allObservation(nil), suitesRead: true, now: allStarted.Add(30 * time.Second), want: githubprovider.Waiting,
		},
		"a head without any check passes after the registration grace": {
			observed: allObservation(nil), suitesRead: true, now: allStarted.Add(time.Minute), want: githubprovider.Passed,
		},
		"unread check suites wait": {
			observed: allObservation([]githubapi.CheckRun{allRun(1, "check", "completed", "success", 10)}), now: now, want: githubprovider.Waiting,
		},
		"unread check runs wait": {
			observed: githubapi.CIObservation{Availability: githubapi.CIPartial, HeadSHA: allHead, Failures: []githubapi.CIEvidenceFailure{{Operation: "checks", Code: "transient"}}},
			suites:   []githubapi.CheckSuite{allSuite(10, "completed", "success")}, suitesRead: true, now: now, want: githubprovider.Waiting,
		},
		"an unfinished check run at the deadline times out and is named once": {
			observed: allObservation([]githubapi.CheckRun{allRun(1, "deploy-smoke-microsandbox", "in_progress", "", 11)}),
			suites:   []githubapi.CheckSuite{allSuite(11, "in_progress", ""), allSuite(12, "queued", "")}, suitesRead: true, now: window.Deadline,
			want:       githubprovider.TimedOut,
			unfinished: []string{"deploy-smoke-microsandbox (check run, in_progress)", "check suite #12 of GitHub Actions (queued)"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := githubprovider.EvaluateAll(tc.observed, tc.suites, tc.suitesRead, window, tc.now)
			if got.Verdict != tc.want || got.AllSuccessful != tc.allSuccessful {
				t.Errorf("EvaluateAll() = %+v, want verdict %s with AllSuccessful %t", got, tc.want, tc.allSuccessful)
			}
			var failing []string
			for _, check := range got.Failing {
				failing = append(failing, check.Name)
			}
			if !slices.Equal(failing, tc.failing) {
				t.Errorf("EvaluateAll() failing = %q, want %q", failing, tc.failing)
			}
			if !slices.Equal(got.Unfinished, tc.unfinished) {
				t.Errorf("EvaluateAll() unfinished = %q, want %q", got.Unfinished, tc.unfinished)
			}
		})
	}
}

// A timeout keeps the failed checks beyond MaxFailingChecks by count, so
// its summary counts them among the omitted ones (M7-Q66, Q76).
func TestEvaluateAllKeepsOmittedFailuresAtTheDeadline(t *testing.T) {
	window := githubprovider.Window{Started: allStarted, Deadline: allStarted.Add(4 * time.Hour)}
	var checks []githubapi.CheckRun
	for index := range 10 {
		checks = append(checks, allRun(int64(index+1), fmt.Sprintf("deploy-%d", index), "completed", "failure", 10))
	}
	checks = append(checks, allRun(11, "deploy-smoke-microsandbox", "in_progress", "", 10))
	got := githubprovider.EvaluateAll(allObservation(checks), []githubapi.CheckSuite{allSuite(10, "in_progress", "")}, true, window, window.Deadline)
	if got.Verdict != githubprovider.TimedOut || len(got.Failing) != githubprovider.MaxFailingChecks || got.Omitted != 10-githubprovider.MaxFailingChecks ||
		!slices.Equal(got.Unfinished, []string{"deploy-smoke-microsandbox (check run, in_progress)"}) {
		t.Errorf("EvaluateAll() = %d failing, %d omitted, unfinished %q, verdict %s, want %d failing and %d omitted at the timeout",
			len(got.Failing), got.Omitted, got.Unfinished, got.Verdict, githubprovider.MaxFailingChecks, 10-githubprovider.MaxFailingChecks)
	}
}

// A check name is reported sanitized, so it never renders as markup.
func TestEvaluateAllSanitizesWhatItNames(t *testing.T) {
	window := githubprovider.Window{Started: allStarted, Deadline: allStarted.Add(time.Hour)}
	got := githubprovider.EvaluateAll(allObservation([]githubapi.CheckRun{allRun(1, "@team <b>", "queued", "", 10)}),
		[]githubapi.CheckSuite{allSuite(10, "queued", "")}, true, window, window.Deadline)
	if got.Verdict != githubprovider.TimedOut || len(got.Unfinished) != 1 || strings.ContainsAny(got.Unfinished[0], "@<>") {
		t.Errorf("EvaluateAll() = %+v, want a timeout naming the sanitized check run", got)
	}
}
