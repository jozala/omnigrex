package doctor

// Phase-two slice F2d (plan sections 3.3 and 6.4, Q10, Q19, decision 0081):
// repository preflight resolves Agent Profiles by the names that Workflow
// Definitions bind, so several Profiles may share a Role, and it loads
// .omnigrex/workflows/ through the coordinator's Definition loader, so an
// invalid Definition or a Stage naming a Profile that the commit does not
// hold is reported with the loader's error. Check selection moved into the
// github_checks Stage configuration (Q10), so preflight no longer reads
// .omnigrex/review-policy.yaml.
//
// The tests drive the agent-profiles check against a fake GitHub Contents
// API. The repository-environment qualification, which starts a container
// on the execution backend, is the state's repositoryEnvironment hook; nil
// means composition.CheckConfiguredRepositoryEnvironment with the settings.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/config"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	githubapi "github.com/jozala/omnigrex/internal/github"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
	"github.com/jozala/omnigrex/internal/role"
	runtimeprofile "github.com/jozala/omnigrex/internal/runtime/profile"
)

const (
	preflightOwner      = "acme"
	preflightRepository = "widgets"
	// preflightRepositoryID is the GitHub ID of acme/widgets.
	preflightRepositoryID = 9123
	preflightCommit       = "cccccccccccccccccccccccccccccccccccccccc"
	preflightToken        = "fixture-installation-token"
	reviewPolicyPath      = ".omnigrex/review-policy.yaml"
	preflightWorkflow     = ".omnigrex/workflows/delivery.yaml"
)

// preflightProfile is an Agent Profile of the fixture repository.
func preflightProfile(name string, roleID role.ID, model string) string {
	return "---\nname: " + name + "\nrole: " + string(roleID) + "\nruntime: pi-rpc/v2\nmodel: " + model + "\npermissions:\n  read: allow\n---\nRepository preferences.\n"
}

// twoReviewerDefinition binds one Developer Profile and two Reviewer
// Profiles, a quick and a thorough one, in different Stages (decision 0081).
const twoReviewerDefinition = `version: 1
stages:
  development:
    profile: developer
    instructions: Implement the Issue and open one Change Proposal.
    inputs: [work_item]
    triggers:
      - omnigrex_event: workflow.started
    outcomes:
      published:
        kind: change_proposal_published
        actions:
          - omnigrex_event: proposal.published
  quick_review:
    profile: quick-reviewer
    instructions: Skim the Change Proposal for obvious defects.
    inputs: [work_item, change_proposal, event]
    triggers:
      - omnigrex_event: proposal.published
    outcomes:
      approved:
        kind: review_approved
        actions:
          - omnigrex_event: quick.approved
      changes_requested:
        kind: review_changes_requested
  thorough_review:
    profile: thorough-reviewer
    instructions: Review the Change Proposal in depth.
    inputs: [work_item, change_proposal, event]
    triggers:
      - omnigrex_event: quick.approved
    outcomes:
      approved:
        kind: review_approved
        ends_attempt: true
      changes_requested:
        kind: review_changes_requested
`

// severalReviewerFiles is a repository whose Definition binds two Profiles
// of the Reviewer Role; the thorough Reviewer uses another provider.
func severalReviewerFiles() map[string]string {
	return map[string]string{
		".omnigrex/team/developer.md":         preflightProfile("developer", role.Developer, "openai/gpt-4o-mini"),
		".omnigrex/team/quick-reviewer.md":    preflightProfile("quick-reviewer", role.Reviewer, "openai/gpt-4o-mini"),
		".omnigrex/team/thorough-reviewer.md": preflightProfile("thorough-reviewer", role.Reviewer, "anthropic/claude-sonnet-4-5"),
		preflightWorkflow:                     twoReviewerDefinition,
	}
}

// contentsGitHub is a fake GitHub REST API that serves one repository's
// default branch and its files at preflightCommit through the Contents API,
// and records every requested path.
type contentsGitHub struct {
	files     map[string]string
	mutex     sync.Mutex
	requested []string
}

func (fake *contentsGitHub) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	fake.mutex.Lock()
	fake.requested = append(fake.requested, request.URL.Path)
	fake.mutex.Unlock()
	repositoryPath := "/repos/" + preflightOwner + "/" + preflightRepository
	switch {
	case request.Method != http.MethodGet:
		http.NotFound(response, request)
	case request.URL.Path == repositoryPath:
		writeJSON(response, map[string]any{
			"id": preflightRepositoryID, "name": preflightRepository, "full_name": preflightOwner + "/" + preflightRepository,
			"owner": map[string]any{"login": preflightOwner}, "default_branch": "main",
		})
	case request.URL.Path == repositoryPath+"/commits/main":
		writeJSON(response, map[string]any{"sha": preflightCommit})
	case strings.HasPrefix(request.URL.Path, repositoryPath+"/contents/"):
		if request.URL.Query().Get("ref") != preflightCommit {
			http.NotFound(response, request)
			return
		}
		fake.serveContents(response, request, strings.TrimPrefix(request.URL.Path, repositoryPath+"/contents/"))
	default:
		http.NotFound(response, request)
	}
}

func (fake *contentsGitHub) serveContents(response http.ResponseWriter, request *http.Request, escaped string) {
	path, err := url.PathUnescape(escaped)
	if err != nil {
		http.NotFound(response, request)
		return
	}
	if content, found := fake.files[path]; found {
		writeJSON(response, map[string]any{
			"type": "file", "path": path, "encoding": "base64", "size": len(content),
			"content": base64.StdEncoding.EncodeToString([]byte(content)),
		})
		return
	}
	entries := []map[string]any{}
	seen := map[string]bool{}
	for file := range fake.files {
		rest, found := strings.CutPrefix(file, path+"/")
		if !found {
			continue
		}
		child, _, nested := strings.Cut(rest, "/")
		if seen[child] {
			continue
		}
		seen[child] = true
		entryType := "file"
		if nested {
			entryType = "dir"
		}
		entries = append(entries, map[string]any{"type": entryType, "path": path + "/" + child})
	}
	if len(entries) == 0 {
		http.NotFound(response, request)
		return
	}
	writeJSON(response, entries)
}

func (fake *contentsGitHub) requestedPaths() []string {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	return slices.Clone(fake.requested)
}

func writeJSON(response http.ResponseWriter, value any) {
	response.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(response).Encode(value)
}

// repositoryPreflight is a production state whose Developer installation
// check passed for the fake repository that serves files, with the Runtime
// Profile registry configured. Its repository-environment qualification
// records the Runtime Profiles it was asked to qualify instead of starting
// containers.
func repositoryPreflight(t *testing.T, files map[string]string) (*productionState, *contentsGitHub, *[]runtimeprofile.Profile) {
	t.Helper()
	fake := &contentsGitHub{files: files}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	qualified := &[]runtimeprofile.Profile{}
	state := &productionState{
		settings: config.Config{
			GitHubAPIURL: server.URL, ReadinessTimeout: 5 * time.Second,
			PiImage: "registry.example/pi@sha256:" + strings.Repeat("a", 64), PiPlatform: runtimeprofile.Platform{OS: "linux", Arch: "amd64"},
		},
		repo:                       Repository{Owner: preflightOwner, Name: preflightRepository},
		developerToken:             preflightToken,
		operatorInstructionsLoaded: true,
		repositoryEnvironment: func(_ context.Context, runtime runtimeprofile.Profile) error {
			*qualified = append(*qualified, runtime)
			return nil
		},
	}
	if err := state.checkRuntimeProfile(context.Background()); err != nil {
		t.Fatal(err)
	}
	return state, fake, qualified
}

// loaderError is the coordinator Definition loader's own result for the
// fake repository, read through the same GitHub API client as preflight,
// as the GitHub provider serves a repository's content (F2e-3a:
// githubprovider.RepositoryContent, a definition.Content of one repository
// read with its credential, whose missing directory is an empty listing).
func loaderError(t *testing.T, state *productionState) error {
	t.Helper()
	api, err := githubapi.NewAPIClient(&http.Client{Timeout: 5 * time.Second}, state.settings.GitHubAPIURL)
	if err != nil {
		t.Fatal(err)
	}
	_, err = definition.NewLoader(role.BuiltinPolicyCatalog(), githubprovider.Provider()).Load(context.Background(), githubprovider.RepositoryContent(api, preflightToken, preflightOwner, preflightRepository))
	return err
}

func writeProviderCredentials(t *testing.T, state *productionState, credentials string) {
	t.Helper()
	if state.settings.ProviderCredentialsFile == "" {
		state.settings.ProviderCredentialsFile = filepath.Join(t.TempDir(), "credentials.json")
	}
	if err := os.WriteFile(state.settings.ProviderCredentialsFile, []byte(credentials), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A Definition may bind several Agent Profiles of one Role by name (Q19,
// decision 0081): preflight accepts them, and checks every Profile the
// Definition names, so a provider credential that only the second Reviewer
// Profile needs is still required.
func TestPreflightAcceptsSeveralProfilesPerRole(t *testing.T) {
	state, _, qualified := repositoryPreflight(t, severalReviewerFiles())
	if err := loaderError(t, state); err != nil {
		t.Fatalf("fixture Definition does not load: %v", err)
	}
	if err := state.checkAgentProfiles(context.Background()); err != nil {
		t.Fatalf("agent-profiles check of two Reviewer Profiles bound by name: error = %v, want nil", err)
	}
	if len(*qualified) == 0 {
		t.Error("agent-profiles check qualified no repository environment for the named Profiles")
	}

	writeProviderCredentials(t, state, `{"openai":{"type":"api_key","key":"fixture-only"},"anthropic":{"type":"api_key","key":"fixture-only"}}`)
	if err := state.checkEffectiveProfiles(context.Background()); err != nil {
		t.Fatalf("effective-agent-profiles check with every provider credential: error = %v, want nil", err)
	}
	writeProviderCredentials(t, state, `{"openai":{"type":"api_key","key":"fixture-only"}}`)
	err := state.checkEffectiveProfiles(context.Background())
	if err == nil || !strings.Contains(err.Error(), "thorough-reviewer") {
		t.Fatalf("effective-agent-profiles check without the thorough Reviewer's provider credential: error = %v, want a failure naming the thorough-reviewer Profile", err)
	}
}

// A Stage that names an Agent Profile the commit does not hold fails the
// Definition load (decision 0081); preflight reports the loader's error.
func TestPreflightReportsADefinitionNamingAMissingProfile(t *testing.T) {
	files := severalReviewerFiles()
	delete(files, ".omnigrex/team/thorough-reviewer.md")
	state, _, _ := repositoryPreflight(t, files)
	want := loaderError(t, state)
	if want == nil || !strings.Contains(want.Error(), "thorough-reviewer") {
		t.Fatalf("fixture: Definition loader error = %v, want the missing thorough-reviewer Profile", want)
	}
	err := state.checkAgentProfiles(context.Background())
	if err == nil || !strings.Contains(err.Error(), want.Error()) {
		t.Fatalf("agent-profiles check of a Stage naming a missing Profile: error = %v, want the loader's error %q", err, want)
	}
}

// An invalid Definition fails the whole load (Q7); preflight reports it with
// the loader's error, which names the file.
func TestPreflightReportsAnInvalidDefinitionWithTheLoaderError(t *testing.T) {
	for name, content := range map[string]string{
		"unknown key":     twoReviewerDefinition + "unknown: true\n",
		"not YAML":        "version: [1\n",
		"wrong version":   strings.Replace(twoReviewerDefinition, "version: 1", "version: 2", 1),
		"undeclarable":    strings.Replace(twoReviewerDefinition, "profile: developer", "profile: quick-reviewer", 1),
		"unknown outcome": strings.Replace(twoReviewerDefinition, "kind: review_changes_requested\n  thorough_review", "kind: not_a_kind\n  thorough_review", 1),
	} {
		t.Run(name, func(t *testing.T) {
			files := severalReviewerFiles()
			files[preflightWorkflow] = content
			state, _, _ := repositoryPreflight(t, files)
			want := loaderError(t, state)
			if want == nil {
				t.Fatal("fixture: the Definition loader accepted the invalid Definition")
			}
			err := state.checkAgentProfiles(context.Background())
			if err == nil || !strings.Contains(err.Error(), want.Error()) {
				t.Fatalf("agent-profiles check of an invalid Definition: error = %v, want the loader's error %q", err, want)
			}
			if !strings.Contains(err.Error(), preflightWorkflow) {
				t.Errorf("agent-profiles check error %q does not name %s", err, preflightWorkflow)
			}
		})
	}
}

// Check selection and deadlines live in the github_checks Stage
// configuration (Q10): preflight neither reads nor validates
// .omnigrex/review-policy.yaml, so a leftover invalid file does not fail it.
func TestPreflightDoesNotCheckTheReviewPolicy(t *testing.T) {
	files := severalReviewerFiles()
	files[reviewPolicyPath] = "not: [a, valid, review policy\n"
	state, fake, _ := repositoryPreflight(t, files)
	if err := state.checkAgentProfiles(context.Background()); err != nil {
		t.Fatalf("agent-profiles check with a leftover invalid review policy: error = %v, want nil", err)
	}
	for _, path := range fake.requestedPaths() {
		if strings.Contains(path, "review-policy") {
			t.Errorf("preflight requested %s; the review-policy check is removed", path)
		}
	}
}

// The actions of the hooks on_handoff and on_cancel count among the kinds that
// have no effect while GitHub collaboration is off (UI-Q14).
func TestKindsOfHooksWithoutEffectAreNamed(t *testing.T) {
	state, _, _ := repositoryPreflight(t, map[string]string{
		".omnigrex/team/developer.md": preflightProfile("developer", role.Developer, "openai/gpt-4o-mini"),
		".omnigrex/workflows/hooked.yaml": settingDefinition("on_handoff:\n  - github_label_add: work:stuck\n"+
			"on_cancel:\n  - github_comment: The work was cancelled.\n", "", ""),
	})
	state.settings.GitHubCollaborationOff = true
	const want = "OMNIGREX_GITHUB_COLLABORATION is off, so these kinds in the Workflow Definitions have no effect: hooked (github_comment, github_label_add)"
	if err := state.checkAgentProfiles(t.Context()); err == nil || err.Error() != want {
		t.Errorf("the agent-profiles check = %v, want the notice %q", err, want)
	}
}
