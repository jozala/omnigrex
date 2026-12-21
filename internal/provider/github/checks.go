// The evaluation of the checks of a github_checks Stage (phase-two plan
// section 3.3, Q10): from the provider's own read of the GitHub check runs
// and commit statuses of the Change Proposal head and its verified test
// merge (Integration.Evaluate), it decides whether the selected checks
// passed, failed, are still running, or ran out of time. It is the legacy
// CI admission evaluation (internal/agentturn/review_admission.go at tag
// phase2-legacy-baseline), with the legacy review policy replaced by the
// Stage's check selection, and it reads nothing itself.

package github

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	githubapi "github.com/jozala/omnigrex/internal/github"
)

// Verdict is the result of one evaluation of the selected checks.
type Verdict string

const (
	// Waiting is a selection whose results are not all in yet.
	Waiting Verdict = "waiting"
	// Passed is a selection whose every result succeeded, or, for the
	// required checks of a base branch that requires none, the end of the
	// registration grace.
	Passed Verdict = "passed"
	// Failed is a selection with a failed result.
	Failed Verdict = "failed"
	// TimedOut is a selection still waiting at its deadline.
	TimedOut Verdict = "timed_out"
)

const (
	// RegistrationGrace is how long a required selection waits for its
	// first check before it passes without any, unless its Stage sets
	// registration_grace (legacy default).
	RegistrationGrace = time.Minute
	// PollInterval is the delay between two reads of the checks (legacy).
	PollInterval = 15 * time.Second
	// MaxFailingChecks bounds the failing checks an evaluation reports.
	MaxFailingChecks = 8
	// MaxValueRunes bounds each reported value, in characters.
	MaxValueRunes = 120
	// maxURLLength bounds a reported link.
	maxURLLength = 2048
)

// Evidence is the coordinator's own read of the checks, never an agent's:
// the base branch's required checks, used only by a required selection, the
// mapping of the evaluated head to its verified test merge, and the
// observations of the head and of the test merge.
type Evidence struct {
	Inventory    githubapi.CIInventory
	Mapping      githubapi.CITargetMapping
	Observations []githubapi.CIObservation
}

// Window is the evaluation's time frame: Started, when the evaluation of the
// current head started, anchors the registration grace, Deadline is the
// activation's absolute deadline, and Grace is the Stage's registration
// grace (Grace); a zero Grace is the default RegistrationGrace, since a
// Stage's grace is always positive.
type Window struct {
	Started, Deadline time.Time
	Grace             time.Duration
}

// Evaluation is the verdict of one evaluation. AllSuccessful reports that
// every selected result concluded success, not merely neutral or skipped.
// Failing are the selected checks that failed, in selection order, at most
// MaxFailingChecks, each with its first failed result and each value
// sanitized, and Omitted counts the failed selected checks beyond them. A
// check counts once, however many of its results failed. Unfinished names,
// sanitized, what a waiting or timed-out evaluation of every check still
// waits for (EvaluateAll), beside the checks that already failed.
type Evaluation struct {
	Verdict       Verdict
	AllSuccessful bool
	Failing       []FailingCheck
	Omitted       int
	Unfinished    []string
}

// FailingCheck is one failed selected result: the check run name or status
// context, its source (check or status), its GitHub ID, the commit it ran
// on, the check run conclusion or status state, and its https link, or "".
// For every check of the default branch's head it may also be a check suite
// that failed without a failed check run, named by its App, with the source
// checkSourceSuite and no link (EvaluateAll).
type FailingCheck struct {
	Name, Source string
	ID           int64
	Commit       string
	Conclusion   string
	URL          string
}

const (
	requirementExplicit = "repository_explicit"
	requirementObserved = "all_observed"
)

// Evaluate decides the selected checks at now from evidence. A failed
// selected result fails the evaluation even while others are pending; a
// result superseded by a newer pending rerun of the same producer, on the
// head or the test merge, waits. Incomplete or unavailable evidence never
// passes and never invents a failure. A required selection of a base branch
// that requires no check passes on every observed check once the
// registration grace since window.Started has passed; an explicit selection
// has no grace. Waiting at window.Deadline or later times out.
func Evaluate(selection CheckSelection, evidence Evidence, window Window, now time.Time) Evaluation {
	inventory, mapping, observations := evidence.Inventory, evidence.Mapping, evidence.Observations
	explicit := !selection.Required
	if explicit {
		inventory = githubapi.CIInventory{Availability: githubapi.CIAvailable}
		for _, selector := range selection.Checks {
			inventory.Requirements = append(inventory.Requirements, githubapi.CIRequirement{
				Context: selector.Name, AppID: selector.AppID, Source: requirementExplicit, SourceType: SelectedSource(selector),
			})
		}
	} else {
		inventory.Requirements = append([]githubapi.CIRequirement(nil), inventory.Requirements...)
	}
	mappingKnown := len(mapping.Failures) == 0 && (mapping.State == "verified" || mapping.State == "head_only")
	available := mappingKnown && inventory.Availability == githubapi.CIAvailable && len(inventory.Failures) == 0 && len(inventory.Unresolved) == 0
	fallback := available && len(inventory.Requirements) == 0 && !explicit
	if fallback {
		seen := map[string]bool{}
		for _, observed := range observations {
			for _, check := range observed.Checks {
				if !seen[check.Name] {
					inventory.Requirements = append(inventory.Requirements, githubapi.CIRequirement{Context: check.Name, Source: requirementObserved})
					seen[check.Name] = true
				}
			}
			for _, status := range observed.Statuses {
				if !seen[status.Context] {
					inventory.Requirements = append(inventory.Requirements, githubapi.CIRequirement{Context: status.Context, Source: requirementObserved})
					seen[status.Context] = true
				}
			}
		}
	}

	type target struct {
		observation githubapi.CIObservation
		results     []githubapi.CIRequirementResult
	}
	allComplete := available && len(observations) > 0
	targets := make([]target, 0, len(observations))
	for _, observed := range observations {
		if !explicit && (observed.Availability != githubapi.CIAvailable || len(observed.Failures) > 0) {
			allComplete = false
		}
		current := target{observation: observed}
		for _, required := range inventory.Requirements {
			selected := observed
			if required.Source == requirementExplicit {
				selected = narrow(observed, required.SourceType)
			}
			current.results = append(current.results, githubapi.MatchRequiredCI(githubapi.CIInventory{Requirements: []githubapi.CIRequirement{required}}, selected)...)
		}
		targets = append(targets, current)
	}

	evaluation := Evaluation{Verdict: Waiting}
	allSuccessful := len(inventory.Requirements) > 0
	for _, required := range inventory.Requirements {
		found, reported := false, false
		for _, current := range targets {
			for _, result := range current.results {
				if result.Requirement != required {
					continue
				}
				// A newer pending rerun of this producer supersedes older
				// terminal data, even when GitHub reports it on the other
				// commit.
				superseded := false
				for _, other := range targets {
					for _, newer := range other.results {
						if newer.Requirement == required && newer.Source == result.Source && newer.ProducerAppID == result.ProducerAppID &&
							newer.State == githubapi.CIPending && newer.ResultID > result.ResultID {
							superseded = true
						}
					}
				}
				if superseded {
					allComplete, allSuccessful = false, false
					continue
				}
				eligible, failure := disposition(result)
				if eligible {
					found = true
				} else if result.State != githubapi.CIMissing {
					allComplete = false
				}
				// A positively identified selector stays actionable while
				// other discovery is incomplete; unknown discovery never
				// becomes a failure.
				selectorKnown := available || required.Source != "" && required.Source != requirementObserved
				if failure && selectorKnown && mappingKnown {
					evaluation.Verdict = Failed
					// A check counts once, however many of its results
					// failed, on the head and on the test merge.
					switch {
					case reported:
					case len(evaluation.Failing) < MaxFailingChecks:
						evaluation.Failing = append(evaluation.Failing, failing(required, result, current.observation))
					default:
						evaluation.Omitted++
					}
					reported = true
				}
				if result.State != githubapi.CIMissing && result.State != githubapi.CITerminalSuccess {
					allSuccessful = false
				}
			}
		}
		if !found {
			allComplete, allSuccessful = false, false
		}
	}
	if evaluation.Verdict == Failed {
		return evaluation
	}
	grace := window.Grace
	if grace == 0 {
		grace = RegistrationGrace
	}
	graceDone := !now.Before(window.Started.Add(grace))
	if allComplete && (!fallback || graceDone) {
		return Evaluation{Verdict: Passed, AllSuccessful: allSuccessful}
	}
	if !now.Before(window.Deadline) {
		return Evaluation{Verdict: TimedOut}
	}
	return Evaluation{Verdict: Waiting}
}

// EvaluateAll decides checks: all on the default branch's head at now
// (M7-Q75) from the observation of its check runs and commit statuses and
// its check suites, which suitesRead reports read. It waits until every
// check suite on the head has completed, every latest check run of a name
// and App has completed, and no latest commit status of a context is
// pending; only then it decides, so it never fails early while a suite is
// still in progress. It passes when every latest check run concluded
// success, neutral, or skipped, as GitHub's branch protection counts them,
// and every latest commit status succeeded; otherwise it fails, naming the
// failed check runs and commit statuses, and a completed check suite that
// failed without a failed check run of its own, such as a workflow that
// never started. A head without any check suite, check run, or commit
// status passes only once the registration grace since window.Started has
// passed, since GitHub creates the suites of a commit shortly after it is
// pushed. Incomplete evidence never decides, and waiting at window.Deadline
// or later times out, naming what was unfinished and keeping what already
// failed, so a timeout reports both (M7-Q66, Q76).
func EvaluateAll(observed githubapi.CIObservation, suites []githubapi.CheckSuite, suitesRead bool, window Window, now time.Time) Evaluation {
	latestRuns := map[string]githubapi.CheckRun{}
	var runKeys []string
	for _, check := range observed.Checks {
		app := int64(0)
		if check.App != nil {
			app = check.App.ID
		}
		key := fmt.Sprintf("%d\x00%s", app, check.Name)
		prior, seen := latestRuns[key]
		if !seen {
			runKeys = append(runKeys, key)
		}
		if !seen || check.ID > prior.ID {
			latestRuns[key] = check
		}
	}
	latestStatuses := map[string]githubapi.CommitStatus{}
	var contexts []string
	for _, status := range observed.Statuses {
		prior, seen := latestStatuses[status.Context]
		if !seen {
			contexts = append(contexts, status.Context)
		}
		if !seen || status.ID > prior.ID {
			latestStatuses[status.Context] = status
		}
	}

	evaluation := Evaluation{Verdict: Waiting, AllSuccessful: true}
	unfinishedSuites, failedSuites := map[int64]bool{}, map[int64]bool{}
	for _, key := range runKeys {
		check := latestRuns[key]
		suite := int64(0)
		if check.CheckSuite != nil {
			suite = check.CheckSuite.ID
		}
		// A completed check run that is not eligible failed, also with a
		// conclusion GitHub may add later, which is no success.
		eligible, _ := disposition(githubapi.CIRequirementResult{Source: CheckSourceRun, State: runState(check), Conclusion: check.Conclusion})
		switch {
		case check.Status != "completed":
			evaluation.Unfinished = append(evaluation.Unfinished, fmt.Sprintf("%s (check run, %s)", Sanitize(check.Name), Sanitize(check.Status)))
			unfinishedSuites[suite] = true
		case !eligible:
			evaluation.addFailing(FailingCheck{
				Name: Sanitize(check.Name), Source: CheckSourceRun, ID: check.ID, Commit: Sanitize(observed.HeadSHA),
				Conclusion: Sanitize(check.Conclusion), URL: httpsLink(check.HTMLURL),
			})
			failedSuites[suite] = true
		}
		if check.Conclusion != "success" {
			evaluation.AllSuccessful = false
		}
	}
	for _, context := range contexts {
		status := latestStatuses[context]
		switch status.State {
		case "pending":
			evaluation.Unfinished = append(evaluation.Unfinished, fmt.Sprintf("%s (commit status, pending)", Sanitize(context)))
			evaluation.AllSuccessful = false
		case "success":
		default:
			evaluation.addFailing(FailingCheck{
				Name: Sanitize(context), Source: CheckSourceStatus, ID: status.ID, Commit: Sanitize(observed.HeadSHA),
				Conclusion: Sanitize(status.State), URL: httpsLink(status.TargetURL),
			})
			evaluation.AllSuccessful = false
		}
	}
	for _, suite := range suites {
		app := "an unknown App"
		if suite.App != nil && suite.App.Name != "" {
			app = suite.App.Name
		}
		switch {
		case suite.Status != "completed":
			if !unfinishedSuites[suite.ID] {
				evaluation.Unfinished = append(evaluation.Unfinished, fmt.Sprintf("check suite #%d of %s (%s)", suite.ID, Sanitize(app), Sanitize(suite.Status)))
			}
		case !failedSuites[suite.ID] && !slices.Contains([]string{"success", "neutral", "skipped"}, suite.Conclusion):
			evaluation.addFailing(FailingCheck{Name: Sanitize(app), Source: checkSourceSuite, ID: suite.ID, Commit: Sanitize(observed.HeadSHA), Conclusion: Sanitize(suite.Conclusion)})
			evaluation.AllSuccessful = false
		}
	}

	complete := suitesRead && observed.Availability == githubapi.CIAvailable && len(observed.Failures) == 0
	none := len(suites) == 0 && len(observed.Checks) == 0 && len(observed.Statuses) == 0
	grace := window.Grace
	if grace == 0 {
		grace = RegistrationGrace
	}
	switch {
	case !complete || len(evaluation.Unfinished) > 0 || none && now.Before(window.Started.Add(grace)):
		if !now.Before(window.Deadline) {
			evaluation.Verdict = TimedOut
		}
		evaluation.AllSuccessful = false
	case len(evaluation.Failing) > 0 || evaluation.Omitted > 0:
		evaluation.Verdict, evaluation.AllSuccessful, evaluation.Unfinished = Failed, false, nil
	default:
		evaluation.Verdict, evaluation.AllSuccessful = Passed, evaluation.AllSuccessful && !none
	}
	return evaluation
}

// addFailing reports a failed check, beyond MaxFailingChecks only by count.
func (evaluation *Evaluation) addFailing(check FailingCheck) {
	if len(evaluation.Failing) < MaxFailingChecks {
		evaluation.Failing = append(evaluation.Failing, check)
		return
	}
	evaluation.Omitted++
}

// checkSourceSuite is the source of a failed check suite of every check
// of the default branch's head (EvaluateAll), named by its App.
const checkSourceSuite = "check suite"

// runState is the result state of a check run.
func runState(check githubapi.CheckRun) githubapi.CIResultState {
	switch {
	case check.Status != "completed":
		return githubapi.CIPending
	case check.Conclusion == "success":
		return githubapi.CITerminalSuccess
	}
	return githubapi.CITerminalNonSuccess
}

// NextPoll is when the next read of the checks is due after a read at now:
// one PollInterval later, never after deadline, and never later than now
// once deadline has passed.
func NextPoll(now, deadline time.Time) time.Time {
	if !now.Before(deadline) {
		return now
	}
	next := now.Add(PollInterval)
	if next.After(deadline) {
		return deadline
	}
	return next
}

// SelectedSource is the source a selector matches: its own, check runs for
// a selector of an App, since a commit status has no App identity, and ""
// for both otherwise.
func SelectedSource(selector CheckSelector) string {
	if selector.Source == "" && selector.AppID != 0 {
		return CheckSourceRun
	}
	return selector.Source
}

// narrow restricts an observation to the source an explicit selector
// matches: it never substitutes a status creator for an App, and keeps only
// the observation failures of that source. A selector of both sources keeps
// the failures of both, so it stays unevaluable while either could not be
// read: unavailable evidence never passes.
func narrow(observed githubapi.CIObservation, source string) githubapi.CIObservation {
	selected := observed
	operations := []string{"checks", "statuses"}
	switch source {
	case CheckSourceRun:
		selected.Statuses, operations = nil, []string{"checks"}
	case CheckSourceStatus:
		selected.Checks, operations = nil, []string{"statuses"}
	}
	selected.Failures = nil
	selected.Availability = githubapi.CIAvailable
	for _, failure := range observed.Failures {
		if slices.Contains(operations, failure.Operation) || failure.Operation == "repository" {
			selected.Failures = append(selected.Failures, failure)
			selected.Availability = githubapi.CIPartial
		}
	}
	if observed.Availability == githubapi.CIUnavailable || observed.Availability != githubapi.CIAvailable && len(observed.Failures) == 0 {
		selected.Availability = githubapi.CIUnavailable
	}
	return selected
}

// disposition reports whether a result lets the selection pass and whether
// it fails it; it never rewrites the matched result state.
func disposition(result githubapi.CIRequirementResult) (eligible, failed bool) {
	if result.State == githubapi.CITerminalSuccess {
		return true, false
	}
	if result.State != githubapi.CITerminalNonSuccess {
		return false, false
	}
	if result.Source == "status" {
		return false, result.Conclusion == "failure" || result.Conclusion == "error"
	}
	switch result.Conclusion {
	case "neutral", "skipped":
		return true, false
	case "failure", "cancelled", "timed_out", "action_required", "stale", "startup_failure":
		return false, true
	}
	return false, false
}

// failing describes a failed result of observed, sanitized.
func failing(required githubapi.CIRequirement, result githubapi.CIRequirementResult, observed githubapi.CIObservation) FailingCheck {
	link := ""
	switch result.Source {
	case "check":
		for _, check := range observed.Checks {
			if check.ID == result.ResultID {
				link = check.HTMLURL
			}
		}
	case "status":
		for _, status := range observed.Statuses {
			if status.ID == result.ResultID {
				link = status.TargetURL
			}
		}
	}
	return FailingCheck{
		Name: Sanitize(required.Context), Source: Sanitize(result.Source), ID: result.ResultID,
		Commit: Sanitize(observed.HeadSHA), Conclusion: Sanitize(result.Conclusion), URL: httpsLink(link),
	}
}

// Sanitize bounds a reported value to MaxValueRunes characters and replaces
// control characters and the markup characters `<>@[] with spaces, so a
// check name never renders as markup, a mention, or a link.
func Sanitize(value string) string {
	var builder strings.Builder
	runes := 0
	for _, character := range value {
		if runes == MaxValueRunes {
			break
		}
		if character == utf8.RuneError || unicode.IsControl(character) || strings.ContainsRune("`<>@[]", character) {
			character = ' '
		}
		builder.WriteRune(character)
		runes++
	}
	return builder.String()
}

// httpsLink returns link when it is a bounded absolute https URL without
// white space or control characters, and "" otherwise.
func httpsLink(link string) string {
	if link == "" || len(link) > maxURLLength || strings.IndexFunc(link, func(character rune) bool {
		return unicode.IsSpace(character) || unicode.IsControl(character)
	}) >= 0 {
		return ""
	}
	parsed, err := url.Parse(link)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return ""
	}
	return link
}
