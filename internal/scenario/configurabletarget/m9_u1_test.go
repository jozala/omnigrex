package configurabletarget_test

// M9 slice U1 "Overview behind the proxy" (M9 plan sections 2.1, 2.2, 2.4, and
// 4.1; design record UI-Q19, Q20, Q21, Q23, Q29, Q35, Q36; decision 0111). The
// scenarios run on every target (memory, and postgres in the integration tier)
// and read Omnigrex through the handler of the UI's listener alone. They are
// written from the plan and the record before the implementation.
//
// The reading of the record that they take:
//
//   - An active Work Item is one whose latest Attempt is ACTIVE, as CONTEXT.md
//     has it: a Stage runs, waits for input, or is queued, or the Attempt is
//     idle. So Work Items in Human Handoff, COMPLETED ones, closed ones, and
//     those that are not started are listed under their own state only.
//   - The elapsed time counts from the start of the latest Attempt, not of the
//     active Stage. The API returns that time, so that the page can count on.
//   - The last CI outcome is that of the latest github_checks Stage of the
//     Change Proposal. While the first one runs there is none.
//
// Every response of the API is checked against the contract, api/openapi.yaml.
// cmd/omnigrex/ui_test.go covers the listener and the build without the
// application, and internal/config/m9_u1_test.go the settings.

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	githubapi "github.com/jozala/omnigrex/internal/github"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/ui"
)

// proxied is the identity of a deployment behind a proxy with the default
// header names (UI-Q19).
var proxied = ui.Identity{UserHeader: "Remote-User", NameHeader: "Remote-Name", EmailHeader: "Remote-Email"}

// annSigned are the headers that the proxy sets for Ann.
var annSigned = map[string]string{"Remote-User": "ann", "Remote-Name": "Ann Nowak", "Remote-Email": "a.nowak@corp.example"}

// The operations of the API.
const (
	personPath    = "/api/me"
	workItemsPath = "/api/work-items"
)

// uiRun is a mirrorRun whose people use the UI's listener.
type uiRun struct{ *mirrorRun }

// uiScenario runs play as the scenario name on every target.
func uiScenario(t *testing.T, name string, files map[string]string, play func(t *testing.T, run *uiRun)) {
	t.Helper()
	mirrorScenario(t, name, files, "", func(t *testing.T, run *mirrorRun) { play(t, &uiRun{run}) })
}

// request sends one request to a new handler of the UI's listener.
func (run *uiRun) request(identity ui.Identity, application fs.FS, method, target string, headers map[string]string) *httptest.ResponseRecorder {
	run.t.Helper()
	host := "omnigrex.example"
	if identity.SingleUser != "" {
		// The single-user mode refuses the host of another site (slice U3).
		host = "localhost:8082"
	}
	request := httptest.NewRequestWithContext(run.t.Context(), method, "https://"+host+target, nil)
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response := httptest.NewRecorder()
	run.core.UI(identity, application).ServeHTTP(response, request)
	return response
}

// read reads path of the API with headers into value, and reports whether the
// API served it as the contract says.
func (run *uiRun) read(identity ui.Identity, path string, headers map[string]string, value any) bool {
	run.t.Helper()
	response := run.request(identity, nil, http.MethodGet, path, headers)
	if response.Code != http.StatusOK {
		run.t.Errorf("GET %s with the headers %v = %d %q, want 200", path, headers, response.Code, response.Body)
		return false
	}
	run.wantContract(path, response)
	if err := json.Unmarshal(response.Body.Bytes(), value); err != nil {
		run.t.Errorf("GET %s returned %q: %v", path, response.Body, err)
		return false
	}
	return true
}

// wantRefused checks that the API refuses path for want of a person.
func (run *uiRun) wantRefused(identity ui.Identity, path string, headers map[string]string) {
	run.t.Helper()
	response := run.request(identity, nil, http.MethodGet, path, headers)
	if response.Code != http.StatusUnauthorized {
		run.t.Errorf("GET %s with the headers %v = %d %q, want 401, because no person makes the request (UI-Q19)", path, headers, response.Code, response.Body)
		return
	}
	if strings.HasPrefix(path, "/api/") {
		run.wantContract(path, response)
	}
}

// readContract reads api/openapi.yaml only once, because the scenarios check every response of the API against it.
var readContract = sync.OnceValues(func() (map[string]any, error) {
	content, err := os.ReadFile(filepath.Join("..", "..", "..", "api", "openapi.yaml"))
	if err != nil {
		return nil, err
	}
	contract := map[string]any{}
	return contract, yaml.Unmarshal(content, &contract)
})

// apiContract is api/openapi.yaml. The tests share it, so none may change it.
func apiContract(t *testing.T) map[string]any {
	t.Helper()
	contract, err := readContract()
	if err != nil {
		t.Fatal(err)
	}
	return contract
}

// wantContract checks the JSON of response to a GET of target against the schema
// that the contract has for its path and status (UI-Q36).
func (run *uiRun) wantContract(target string, response *httptest.ResponseRecorder) {
	run.t.Helper()
	contract := apiContract(run.t)
	requested, _, _ := strings.Cut(target, "?")
	path := contractPath(contract, requested)
	status := fmt.Sprint(response.Code)
	schema := contractObject(contract, "paths", path, "get", "responses", status, "content", "application/json", "schema")
	if schema == nil {
		run.t.Fatalf("the contract has no JSON response %s of GET %s", status, path)
	}
	if kind := response.Header().Get("Content-Type"); !strings.HasPrefix(kind, "application/json") {
		run.t.Errorf("GET %s returned the content type %q, want application/json", target, kind)
	}
	var value any
	if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil {
		run.t.Errorf("GET %s returned %q, want JSON: %v", target, response.Body, err)
		return
	}
	for _, problem := range violations(contract, schema, value, "the response") {
		run.t.Errorf("GET %s breaks the contract: %s", target, problem)
	}
}

// contractPath is the path of the contract that has path, in which a parameter,
// such as {reference}, stands for any one segment, or path when there is none.
func contractPath(contract map[string]any, path string) string {
	paths, _ := contract["paths"].(map[string]any)
	segments := strings.Split(path, "/")
	for _, template := range slices.Sorted(maps.Keys(paths)) {
		if slices.EqualFunc(strings.Split(template, "/"), segments, func(named, segment string) bool {
			return named == segment || strings.HasPrefix(named, "{")
		}) {
			return template
		}
	}
	return path
}

// contractObject is the object at path of the contract, with every reference on
// the way resolved, or nil.
func contractObject(contract map[string]any, path ...string) map[string]any {
	object := contract
	for _, name := range path {
		next, _ := object[name].(map[string]any)
		if reference, ok := next["$ref"].(string); ok {
			next = contractObject(contract, strings.Split(strings.TrimPrefix(reference, "#/"), "/")...)
		}
		object = next
	}
	return object
}

// violations are the ways in which value, at place, breaks schema, for the
// keywords of JSON Schema that the contract uses.
func violations(contract, schema map[string]any, value any, place string) []string {
	if reference, ok := schema["$ref"].(string); ok {
		schema = contractObject(contract, strings.Split(strings.TrimPrefix(reference, "#/"), "/")...)
	}
	var found []string
	switch schema["type"] {
	case "object":
		object, ok := value.(map[string]any)
		if !ok {
			return []string{fmt.Sprintf("%s is %v, want an object", place, value)}
		}
		required, _ := schema["required"].([]any)
		for _, name := range required {
			if _, present := object[name.(string)]; !present {
				found = append(found, fmt.Sprintf("%s has no %s", place, name))
			}
		}
		properties, _ := schema["properties"].(map[string]any)
		for _, name := range slices.Sorted(maps.Keys(object)) {
			property, named := properties[name].(map[string]any)
			if !named {
				found = append(found, fmt.Sprintf("%s has %s, which the contract does not name", place, name))
				continue
			}
			found = append(found, violations(contract, property, object[name], place+"."+name)...)
		}
	case "array":
		items, ok := value.([]any)
		if !ok {
			return []string{fmt.Sprintf("%s is %v, want an array", place, value)}
		}
		element, _ := schema["items"].(map[string]any)
		for index, item := range items {
			found = append(found, violations(contract, element, item, fmt.Sprintf("%s[%d]", place, index))...)
		}
	case "string":
		text, ok := value.(string)
		if !ok || text == "" {
			return []string{fmt.Sprintf("%s is %v, want a text", place, value)}
		}
		if allowed, limited := schema["enum"].([]any); limited && !slices.Contains(allowed, value) {
			found = append(found, fmt.Sprintf("%s is %q, want one of %v", place, text, allowed))
		}
		if _, err := time.Parse(time.RFC3339, text); schema["format"] == "date-time" && err != nil {
			found = append(found, fmt.Sprintf("%s is %q, want a time: %v", place, text, err))
		}
	case "integer":
		if number, ok := value.(float64); !ok || number != math.Trunc(number) {
			found = append(found, fmt.Sprintf("%s is %v, want an integer", place, value))
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			found = append(found, fmt.Sprintf("%s is %v, want true or false", place, value))
		}
	default:
		found = append(found, fmt.Sprintf("%s has the type %v, which this check does not know", place, schema["type"]))
	}
	return found
}

// The contract names what belongs to the Code Host in the terms of CONTEXT.md:
// the provider supplies every other name (M9 plan section 2.2). It is a guard:
// the contract was written together with it.
func TestTheContractNamesNoProvider(t *testing.T) {
	t.Parallel()
	content, err := yaml.Marshal(apiContract(t))
	if err != nil {
		t.Fatal(err)
	}
	if named := regexp.MustCompile(`(?i)github|pull.?request|\bpulls?\b|\bissues?\b`).FindAllString(string(content), -1); len(named) != 0 {
		t.Errorf("api/openapi.yaml names %q, which are the provider's words", named)
	}
}

// apiPerson is a person as the API returns one.
type apiPerson struct {
	User        string    `json:"user"`
	Name        string    `json:"name"`
	Email       string    `json:"email"`
	FirstSeenAt time.Time `json:"first_seen_at"`
}

// slack covers the real time that a scenario takes on the PostgreSQL target.
const slack = 10 * time.Minute

// wantAge checks that at, the time of what, is age ago for the target.
func (run *uiRun) wantAge(what string, at time.Time, age time.Duration) {
	run.t.Helper()
	if passed := run.clock().Sub(at); passed < age-time.Minute || passed > age+slack {
		run.t.Errorf("%s is %s ago (%s), want about %s", what, passed, at, age)
	}
}

// wantPerson checks whom the API takes for the person of a request with headers,
// and that Omnigrex first saw that person age ago.
func (run *uiRun) wantPerson(identity ui.Identity, headers map[string]string, want apiPerson, age time.Duration) {
	run.t.Helper()
	var got apiPerson
	if !run.read(identity, personPath, headers, &got) {
		return
	}
	run.wantAge("the record of "+want.User, got.FirstSeenAt, age)
	got.FirstSeenAt = time.Time{}
	if got != want {
		run.t.Errorf("the person of a request with the headers %v is %+v, want %+v", headers, got, want)
	}
}

// request-without-identity-refused (UI-Q19, Q36; M9 plan section 2.1): the
// listener refuses a request that names no user, for the API and for the
// application, also when it carries a name and an email address, and serves the
// same request with the user. Omnigrex stores the person at the first request,
// whatever it asks for: an hour later the record is an hour old. The headers have
// the names of the settings. In the single-user mode every request is the fixed
// person's, without headers and whatever they say.
func TestRequestWithoutIdentityRefused(t *testing.T) {
	t.Parallel()
	const name = "request-without-identity-refused"
	files := workflowFile(nativeWorkflow)
	var listed struct {
		WorkItems []json.RawMessage `json:"work_items"`
	}
	t.Run("behind the proxy", func(t *testing.T) {
		uiScenario(t, name, files, func(t *testing.T, run *uiRun) {
			for _, path := range []string{personPath, workItemsPath, "/"} {
				run.wantRefused(proxied, path, nil)
				run.wantRefused(proxied, path, map[string]string{"Remote-User": " ", "Remote-Name": "Ann Nowak", "Remote-Email": "a.nowak@corp.example"})
			}

			run.read(proxied, workItemsPath, annSigned, &listed)
			run.AdvanceClock(time.Hour)
			run.wantPerson(proxied, annSigned, apiPerson{User: "ann", Name: "Ann Nowak", Email: "a.nowak@corp.example"}, time.Hour)
			run.wantPerson(proxied, map[string]string{"Remote-User": "cberg77"}, apiPerson{User: "cberg77", Name: "cberg77"}, 0)
		})
	})
	t.Run("with other header names", func(t *testing.T) {
		uiScenario(t, name, files, func(t *testing.T, run *uiRun) {
			renamed := ui.Identity{UserHeader: "X-Auth-User", NameHeader: "X-Auth-Name", EmailHeader: "X-Auth-Email"}
			run.wantRefused(renamed, workItemsPath, annSigned)
			run.wantPerson(renamed, map[string]string{"X-Auth-User": "carl", "X-Auth-Name": "Carl Berg", "X-Auth-Email": "carl@corp.example", "Remote-User": "ann"},
				apiPerson{User: "carl", Name: "Carl Berg", Email: "carl@corp.example"}, 0)
		})
	})
	t.Run("in the single-user mode", func(t *testing.T) {
		uiScenario(t, name, files, func(t *testing.T, run *uiRun) {
			single := proxied
			single.SingleUser = "sam"
			run.read(single, workItemsPath, nil, &listed)
			run.wantPerson(single, nil, apiPerson{User: "sam", Name: "sam"}, 0)
			run.wantPerson(single, annSigned, apiPerson{User: "sam", Name: "sam"}, 0)
		})
	})
}

// cross-origin-write-refused (M9 plan section 2.1; UI-Q19): the proxy signs
// people in with a cookie, which a browser also sends with the request of another
// site. The listener refuses such a write with 403, as a browser marks it by
// Sec-Fetch-Site, and an older one by Origin alone, and it refuses a write of its
// own origin for no such reason. U1 has no write, so the writes go to a path that
// it only reads: the listener refuses them before it looks for an operation.
func TestCrossOriginWriteRefused(t *testing.T) {
	t.Parallel()
	uiScenario(t, "cross-origin-write-refused", workflowFile(nativeWorkflow), func(t *testing.T, run *uiRun) {
		write := func(method string, headers map[string]string) int {
			all := maps.Clone(annSigned)
			maps.Copy(all, headers)
			return run.request(proxied, nil, method, workItemsPath, all).Code
		}
		for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
			for name, headers := range map[string]map[string]string{
				"of another site":                      {"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site"},
				"of another site in an old browser":    {"Origin": "https://evil.example"},
				"of another host of the same site":     {"Origin": "https://blog.omnigrex.example", "Sec-Fetch-Site": "same-site"},
				"of another site without a known host": {"Origin": "null", "Sec-Fetch-Site": "cross-site"},
			} {
				if status := write(method, headers); status != http.StatusForbidden {
					t.Errorf("%s %s = %d, want 403", method, name, status)
				}
			}
			for name, headers := range map[string]map[string]string{
				"of its own origin":                   {"Origin": "https://omnigrex.example", "Sec-Fetch-Site": "same-origin"},
				"of its own origin in an old browser": {"Origin": "https://omnigrex.example"},
			} {
				if status := write(method, headers); status == http.StatusForbidden {
					t.Errorf("%s %s = 403, want it not refused for its origin", method, name)
				}
			}
		}
	})
}

// The Workflows of the overview: delivery publishes a Change Proposal, waits for
// its CI, and has it reviewed, and audit is one Stage that ends as its Turn says.
const (
	overviewDelivery = `version: 1
stages:
  develop:
    profile: developer
    instructions: Implement the Work Item in one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
  ci:
    kind: github_checks
    checks:
      - name: ci
    deadline: 2h
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      passed:
        actions:
          - omnigrex_event: ci.passed
      failed:
        ends_attempt: false
  review:
    profile: reviewer
    instructions: Review the Change Proposal.
    inputs: [work_item, change_proposal]
    triggers:
      - omnigrex_event: ci.passed
    outcomes:
      approved:
        kind: review_approved
        ends_attempt: true
      needs_input:
        kind: needs_human_input
`
	overviewAudit = `version: 1
stages:
  look:
    profile: developer
    instructions: Look at the Work Item.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      noted:
        kind: done
      finished:
        kind: done
        ends_attempt: true
      blocked:
        kind: blocked
`
)

// overviewRow is a Work Item as the overview lists it.
type overviewRow struct {
	Reference      string `json:"reference"`
	Title          string `json:"title"`
	Repository     string `json:"repository"`
	Workflow       string `json:"workflow"`
	State          string `json:"state"`
	ActiveStage    string `json:"active_stage"`
	ChangeProposal struct {
		Name string `json:"name"`
		URL  string `json:"url"`
	} `json:"change_proposal"`
	CIOutcome string    `json:"ci_outcome"`
	StartedAt time.Time `json:"started_at"`
}

// listed are the Work Items that the overview lists for query, by reference.
func (run *uiRun) listed(query string) map[string]overviewRow {
	run.t.Helper()
	var list struct {
		WorkItems []overviewRow `json:"work_items"`
	}
	if !run.read(proxied, workItemsPath+query, annSigned, &list) {
		return nil
	}
	rows := map[string]overviewRow{}
	for _, row := range list.WorkItems {
		if _, twice := rows[row.Reference]; twice {
			run.t.Errorf("the overview %s lists %s twice", query, row.Reference)
		}
		rows[row.Reference] = row
	}
	return rows
}

// deliver has the Developer publish the Change Proposal of a new Issue title of
// the repository name, whose fake is github, and returns its Pull Request. Its CI
// runs then.
func (run *uiRun) deliver(github *fakegithub.Server, name, title string) githubapi.PullRequest {
	run.t.Helper()
	run.Script(baseline.Developer, scriptedagent.OpenChangeProposal(title, "Implements what was asked."), scriptedagent.Finish(baseline.OutcomePublished, "Implemented it."))
	run.bind(github, run.openIssueAfter(github, 0, title, "Please."), bindingLabelOf("delivery"))
	pulls := run.pullRequestsOf(github, name)
	if len(pulls) == 0 {
		run.t.Fatalf("the Developer published no Change Proposal for %q", title)
	}
	return pulls[len(pulls)-1]
}

// decideCI ends the CI of pull in the first repository with conclusion.
func (run *uiRun) decideCI(pull githubapi.PullRequest, conclusion string) {
	run.t.Helper()
	run.SetCheckRun(pull.Head.SHA, baseline.CheckName, "completed", conclusion)
	run.AdvanceClock(baseline.CIPollInterval)
	run.Step()
}

// audit runs the audit of a new Issue title, which ends with outcome.
func (run *uiRun) audit(title, outcome string) {
	run.t.Helper()
	run.Script(baseline.Developer, scriptedagent.Finish(outcome, "Looked at it."))
	run.bind(run.GitHub(), run.openIssueAfter(run.GitHub(), 0, title, "Please."), bindingLabelOf("audit"))
}

// inState stops the test unless the latest Attempt of the Work Item number is in
// state, so that no failure of the overview is one of the scenario itself.
func (run *uiRun) inState(number int64, state repository.AttemptState) {
	run.t.Helper()
	attempts := run.item(number).Attempts
	if len(attempts) != 1 || attempts[0].State != state {
		run.t.Fatalf("W-%d has the Attempts %s, want one in %s", number, described(attempts), state)
	}
}

// overview-lists-active-work-items (UI-Q23, Q29; M9 plan sections 2.2 and 2.4):
// eight Work Items of two repositories are in as many situations. The overview
// lists the active ones of both by default, each with its active Stage, the link
// of its Change Proposal, its last CI outcome, and since when it goes on. The
// filters for repository, Workflow, and state narrow the list, also together, and
// "not started" is a state of its own, which the default leaves out.
func TestOverviewListsActiveWorkItems(t *testing.T) {
	t.Parallel()
	files := map[string]string{".omnigrex/workflows/delivery.yaml": overviewDelivery, ".omnigrex/workflows/audit.yaml": overviewAudit}
	uiScenario(t, "overview-lists-active-work-items", files, func(t *testing.T, run *uiRun) {
		const widgets, other = scenario.Owner + "/" + scenario.Repository, scenario.Owner + "/" + gadgets
		second := run.AddRepository(gadgets, run.files)

		// W-1 has its CI passed after an hour, and then the Reviewer asks.
		greeting := run.deliver(run.GitHub(), scenario.Repository, "Add a greeting")
		run.AdvanceClock(time.Hour)
		run.Script(baseline.Reviewer, scriptedagent.Finish(baseline.OutcomeNeedsInput, "In which language?"))
		run.decideCI(greeting, "success")
		// W-2, in the other repository, waits for its CI, and that of W-3 failed.
		gadget := run.deliver(second, gadgets, "Add a gadget")
		farewell := run.deliver(run.GitHub(), scenario.Repository, "Add a farewell")
		run.decideCI(farewell, "failure")
		run.audit("Look at the names", "noted")
		run.audit("Look at the docs", "finished")
		run.audit("Look at the budget", baseline.OutcomeBlocked)
		run.audit("Look at the logo", "noted")
		run.must(run.core.Close(t.Context(), ann, "W-7"))
		code := repository.CodeRepository{ID: 9123, Owner: scenario.Owner, Name: scenario.Repository}
		reference, err := run.core.CreateWorkItem(t.Context(), ann, code, "Add a logo", "Some day.", run.clock())
		if run.must(err); reference != "W-8" {
			t.Fatalf("the Work Item that nobody started is %s, want W-8", reference)
		}
		run.Step()
		for number, state := range []repository.AttemptState{
			repository.AttemptActive, repository.AttemptActive, repository.AttemptActive, repository.AttemptActive,
			repository.AttemptCompleted, repository.AttemptHumanHandoff, repository.AttemptCancelled,
		} {
			run.inState(int64(number+1), state)
		}
		if waits := run.item(1).Waits; len(waits) != 1 || !waits[0].Open() {
			t.Fatalf("W-1 has the waits %+v, want the Reviewer's open question", waits)
		}

		active := run.listed("")
		for _, want := range []struct {
			row      overviewRow
			proposal *githubapi.PullRequest
			age      time.Duration
		}{
			{overviewRow{Reference: "W-1", Title: "Add a greeting", Repository: widgets, Workflow: "delivery", State: "waiting_for_input", ActiveStage: "review", CIOutcome: "passed"}, &greeting, time.Hour},
			{overviewRow{Reference: "W-2", Title: "Add a gadget", Repository: other, Workflow: "delivery", State: "running", ActiveStage: "ci"}, &gadget, 0},
			{overviewRow{Reference: "W-3", Title: "Add a farewell", Repository: widgets, Workflow: "delivery", State: "idle", CIOutcome: "failed"}, &farewell, 0},
			{overviewRow{Reference: "W-4", Title: "Look at the names", Repository: widgets, Workflow: "audit", State: "idle"}, nil, 0},
		} {
			got, found := active[want.row.Reference]
			if !found {
				t.Errorf("the overview does not list %s, which is active (UI-Q23)", want.row.Reference)
				continue
			}
			run.wantAge("the start of "+want.row.Reference, got.StartedAt, want.age)
			if want.proposal != nil {
				if number := fmt.Sprintf("#%d", want.proposal.Number); got.ChangeProposal.URL != want.proposal.HTMLURL || !strings.Contains(got.ChangeProposal.Name, number) {
					t.Errorf("the Change Proposal of %s is %+v, want the link %s and a name with %s", want.row.Reference, got.ChangeProposal, want.proposal.HTMLURL, number)
				}
				got.ChangeProposal = want.row.ChangeProposal
			}
			if got.StartedAt = want.row.StartedAt; got != want.row {
				t.Errorf("the overview lists %+v, want %+v (UI-Q23)", got, want.row)
			}
		}

		for query, want := range map[string]map[string]string{
			"":                                       {"W-1": "waiting_for_input", "W-2": "running", "W-3": "idle", "W-4": "idle"},
			"?repository=" + widgets:                 {"W-1": "waiting_for_input", "W-3": "idle", "W-4": "idle"},
			"?repository=" + other:                   {"W-2": "running"},
			"?workflow=audit":                        {"W-4": "idle"},
			"?state=waiting_for_input":               {"W-1": "waiting_for_input"},
			"?state=running":                         {"W-2": "running"},
			"?state=idle":                            {"W-3": "idle", "W-4": "idle"},
			"?state=completed":                       {"W-5": "completed"},
			"?state=human_handoff":                   {"W-6": "human_handoff"},
			"?state=closed":                          {"W-7": "closed"},
			"?state=not_started":                     {"W-8": "not_started"},
			"?workflow=delivery&state=idle":          {"W-3": "idle"},
			"?state=not_started&repository=" + other: {},
		} {
			states := map[string]string{}
			for reference, row := range run.listed(query) {
				states[reference] = row.State
			}
			if !maps.Equal(states, want) {
				t.Errorf("the overview %q lists %v, want %v", query, states, want)
			}
		}
	})
}

// taskCommand is a mise task that a page tells people to run.
var taskCommand = regexp.MustCompile(`mise run ([a-z][a-z0-9:-]*)`)

// go-build-works-without-ui-build (UI-Q35; M9 plan section 2.4): a binary that
// was built without the application serves a page that says how to build it, by a
// task that mise.toml has, and one that was built with it serves the application.
// TestGoBuildWorksWithoutTheApplication of cmd/omnigrex covers the build itself.
func TestGoBuildWorksWithoutUIBuild(t *testing.T) {
	t.Parallel()
	uiScenario(t, "go-build-works-without-ui-build", workflowFile(nativeWorkflow), func(t *testing.T, run *uiRun) {
		tasks, err := os.ReadFile(filepath.Join("..", "..", "..", "mise.toml"))
		if err != nil {
			t.Fatal(err)
		}
		page := run.request(proxied, nil, http.MethodGet, "/", annSigned)
		if page.Code != http.StatusOK || !strings.HasPrefix(page.Header().Get("Content-Type"), "text/html") {
			t.Errorf("without the application GET / = %d %q, want a page", page.Code, page.Header().Get("Content-Type"))
		}
		if command := taskCommand.FindStringSubmatch(page.Body.String()); command == nil {
			t.Errorf("without the application GET / = %q, want it to say with which mise task to build the application", page.Body)
		} else if !strings.Contains(string(tasks), "[tasks."+command[1]+"]") {
			t.Errorf("the page tells people to run %q, which is no task of mise.toml", command[0])
		}

		const index, script = "<!doctype html><title>The built application</title>", "console.log('built')"
		built := fstest.MapFS{"index.html": {Data: []byte(index)}, "assets/index.js": {Data: []byte(script)}}
		for path, want := range map[string]string{"/": index, "/assets/index.js": script} {
			if response := run.request(proxied, built, http.MethodGet, path, annSigned); response.Code != http.StatusOK || response.Body.String() != want {
				t.Errorf("with the application GET %s = %d %q, want 200 %q", path, response.Code, response.Body, want)
			}
		}
	})
}
