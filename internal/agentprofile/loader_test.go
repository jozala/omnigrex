package agentprofile_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/agentprofile"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/turnconfig"
)

type sourceCall struct {
	credential string
	owner      string
	repository string
	path       string
	commitSHA  string
}

type fakeSource struct {
	commitSHA    string
	resolveErr   error
	paths        []string
	listErr      error
	contents     map[string][]byte
	fetchErr     map[string]error
	resolveCalls []sourceCall
	listCalls    []sourceCall
	fetchCalls   []sourceCall
}

func (source *fakeSource) ResolveDefaultBranchCommit(_ context.Context, credential, owner, repository string) (string, error) {
	source.resolveCalls = append(source.resolveCalls, sourceCall{credential: credential, owner: owner, repository: repository})
	return source.commitSHA, source.resolveErr
}

func (source *fakeSource) ListRepositoryDirectoryFiles(_ context.Context, credential, owner, repository, path, commitSHA string) ([]string, error) {
	source.listCalls = append(source.listCalls, sourceCall{credential: credential, owner: owner, repository: repository, path: path, commitSHA: commitSHA})
	return source.paths, source.listErr
}

func (source *fakeSource) FetchRepositoryFile(_ context.Context, credential, owner, repository, path, commitSHA string) ([]byte, error) {
	source.fetchCalls = append(source.fetchCalls, sourceCall{credential: credential, owner: owner, repository: repository, path: path, commitSHA: commitSHA})
	return source.contents[path], source.fetchErr[path]
}

// bound is a fakeSource bound to one repository, as a provider serves the
// content of a Work Item's repository (agentprofile.Content, F2e-3a): the
// loader reads paths at commits, and the provider holds the credential,
// owner, and repository it reads them with.
type bound struct {
	source                        *fakeSource
	credential, owner, repository string
}

func content(source *fakeSource, credential, owner, repository string) bound {
	return bound{source: source, credential: credential, owner: owner, repository: repository}
}

func (content bound) DefaultBranchCommit(ctx context.Context) (string, error) {
	return content.source.ResolveDefaultBranchCommit(ctx, content.credential, content.owner, content.repository)
}

func (content bound) ListDirectoryFiles(ctx context.Context, directory, commitSHA string) ([]string, error) {
	return content.source.ListRepositoryDirectoryFiles(ctx, content.credential, content.owner, content.repository, directory, commitSHA)
}

func (content bound) FetchFile(ctx context.Context, path, commitSHA string) ([]byte, error) {
	return content.source.FetchRepositoryFile(ctx, content.credential, content.owner, content.repository, path, commitSHA)
}

func TestLoaderDiscoversAllProfilesAtOneCommit(t *testing.T) {
	const commitSHA = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	source := &fakeSource{
		commitSHA: commitSHA,
		paths: []string{
			".omnigrex/team/implementation.md",
			".omnigrex/team/quality.md",
			".omnigrex/team/README",
			".omnigrex/team/ignored.MD",
			".omnigrex/team/notes.md.backup",
		},
		contents: map[string][]byte{
			".omnigrex/team/implementation.md": validProfileContent("primary-developer", role.Developer, "openai/gpt-5.2", "Develop the Work Item.\n"),
			".omnigrex/team/quality.md":        validProfileContent("strict-reviewer", role.Reviewer, "anthropic/claude-sonnet-4", "Review the Change Proposal.\n"),
		},
		fetchErr: make(map[string]error),
	}

	snapshot, err := agentprofile.NewLoader(role.BuiltinPolicyCatalog()).Load(context.Background(), content(source, "installation-secret", "acme", "widgets"))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if snapshot.CommitSHA() != commitSHA {
		t.Errorf("CommitSHA() = %q, want %q", snapshot.CommitSHA(), commitSHA)
	}
	developer, found := snapshot.Profile("primary-developer")
	if !found || developer.Role() != role.Developer || developer.Path() != ".omnigrex/team/implementation.md" {
		t.Errorf("Profile(primary-developer) = (%#v, %t)", developer, found)
	}
	reviewer, found := snapshot.Profile("strict-reviewer")
	if !found || reviewer.Role() != role.Reviewer || reviewer.Model() != "anthropic/claude-sonnet-4" {
		t.Errorf("Profile(strict-reviewer) = (%#v, %t)", reviewer, found)
	}
	if _, found := snapshot.Profile("implementation"); found {
		t.Error("Profile path stem was incorrectly used as the Profile name")
	}
	if len(source.resolveCalls) != 1 || len(source.listCalls) != 2 {
		t.Fatalf("source calls = resolve %#v, list %#v", source.resolveCalls, source.listCalls)
	}
	wantListCall := sourceCall{credential: "installation-secret", owner: "acme", repository: "widgets", path: ".omnigrex/team", commitSHA: commitSHA}
	if source.listCalls[1] != wantListCall || source.listCalls[0].path != ".omnigrex" {
		t.Errorf("list calls = %#v, want pinned root and team", source.listCalls)
	}
	wantFetchCalls := []sourceCall{
		{credential: "installation-secret", owner: "acme", repository: "widgets", path: ".omnigrex/team/implementation.md", commitSHA: commitSHA},
		{credential: "installation-secret", owner: "acme", repository: "widgets", path: ".omnigrex/team/quality.md", commitSHA: commitSHA},
	}
	if !reflect.DeepEqual(source.fetchCalls, wantFetchCalls) {
		t.Errorf("fetch calls = %#v\nwant = %#v", source.fetchCalls, wantFetchCalls)
	}
	// No part of a loaded Profile, exported or not, holds the credential
	// the loader read it with.
	for _, profile := range []agentprofile.Profile{developer, reviewer} {
		if state := fmt.Sprintf("%#v", profile); strings.Contains(state, "installation-secret") {
			t.Errorf("Profile %s holds the repository credential: %s", profile.Name(), state)
		}
	}
}

func TestLoaderRejectsInvalidDiscoveredProfileSets(t *testing.T) {
	const commitSHA = "0123456789abcdef0123456789abcdef01234567"
	baseContents := map[string][]byte{
		".omnigrex/team/developer.md": validProfileContent("developer", role.Developer, "openai/gpt-5.2", "Develop.\n"),
		".omnigrex/team/reviewer.md":  validProfileContent("reviewer", role.Reviewer, "anthropic/reviewer", "Review.\n"),
	}
	tests := []struct {
		name     string
		paths    []string
		contents map[string][]byte
	}{
		{name: "no markdown profiles"},
		{name: "duplicate names", paths: []string{".omnigrex/team/developer.md", ".omnigrex/team/reviewer.md"}, contents: map[string][]byte{
			".omnigrex/team/developer.md": baseContents[".omnigrex/team/developer.md"],
			".omnigrex/team/reviewer.md":  validProfileContent("developer", role.Reviewer, "anthropic/reviewer", "Review.\n"),
		}},
		{name: "unreferenced Role", paths: []string{".omnigrex/team/developer.md", ".omnigrex/team/reviewer.md", ".omnigrex/team/architect.md"}, contents: map[string][]byte{
			".omnigrex/team/developer.md": baseContents[".omnigrex/team/developer.md"],
			".omnigrex/team/reviewer.md":  baseContents[".omnigrex/team/reviewer.md"],
			".omnigrex/team/architect.md": validProfileContent("architect", role.ID("ARCHITECT"), "openai/gpt-5.2", "Design.\n"),
		}},
		{name: "unsafe listed path", paths: []string{".omnigrex/team/nested/developer.md"}, contents: map[string][]byte{
			".omnigrex/team/nested/developer.md": baseContents[".omnigrex/team/developer.md"],
		}},
		{name: "invalid profile", paths: []string{".omnigrex/team/developer.md"}, contents: map[string][]byte{
			".omnigrex/team/developer.md": []byte("invalid"),
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			source := &fakeSource{commitSHA: commitSHA, paths: test.paths, contents: test.contents, fetchErr: map[string]error{}}
			if _, err := agentprofile.NewLoader(role.BuiltinPolicyCatalog()).Load(context.Background(), content(source, "token", "acme", "widgets")); err == nil {
				t.Fatal("Load() error = nil, want rejection")
			}
		})
	}
}

// Agent Stages bind Profiles by name (decision 0081), so discovery neither
// requires a Profile for every Role nor limits a Role to one Profile.
func TestLoaderAcceptsSeveralProfilesPerRoleAndUncoveredRoles(t *testing.T) {
	const commitSHA = "0123456789abcdef0123456789abcdef01234567"
	for name, contents := range map[string]map[string][]byte{
		"several Profiles of one Role": {
			".omnigrex/team/developer.md": validProfileContent("developer", role.Developer, "openai/gpt-5.2", "Develop.\n"),
			".omnigrex/team/alternate.md": validProfileContent("alternate", role.Developer, "openai/gpt-5.2", "Develop.\n"),
			".omnigrex/team/reviewer.md":  validProfileContent("reviewer", role.Reviewer, "anthropic/reviewer", "Review.\n"),
		},
		"a Role without a Profile": {
			".omnigrex/team/developer.md": validProfileContent("developer", role.Developer, "openai/gpt-5.2", "Develop.\n"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			var paths []string
			for path := range contents {
				paths = append(paths, path)
			}
			source := &fakeSource{commitSHA: commitSHA, paths: paths, contents: contents, fetchErr: map[string]error{}}
			snapshot, err := agentprofile.NewLoader(role.BuiltinPolicyCatalog()).Load(context.Background(), content(source, "token", "acme", "widgets"))
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			for path := range contents {
				profileName := agentprofile.Name(strings.TrimSuffix(strings.TrimPrefix(path, ".omnigrex/team/"), ".md"))
				if _, found := snapshot.Profile(profileName); !found {
					t.Errorf("Profile(%s) not found", profileName)
				}
			}
		})
	}
}

func TestLoaderPinsTurnConfigurationToProfileCommit(t *testing.T) {
	commit := strings.Repeat("a", 40)
	source := &fakeSource{commitSHA: commit, paths: []string{turnconfig.Path, ".omnigrex/team/developer.md", ".omnigrex/team/reviewer.md"}, contents: map[string][]byte{
		turnconfig.Path:               []byte("version: 1\nenvironment-paths:\n  directories:\n    build: {lifecycle: turn}\n  environment:\n    - {name: GOTMPDIR, directory: build}\n"),
		".omnigrex/team/developer.md": validProfileContent("developer", role.Developer, "openai/gpt-5.2", "Develop.\n"),
		".omnigrex/team/reviewer.md":  validProfileContent("reviewer", role.Reviewer, "openai/gpt-5.2", "Review.\n"),
	}}
	snapshot, err := agentprofile.NewLoader(role.BuiltinPolicyCatalog(), "GOTMPDIR").Load(context.Background(), content(source, "token", "acme", "widgets"))
	if err != nil || snapshot.TurnConfiguration().Environment["GOTMPDIR"] != "build" || len(source.fetchCalls) != 3 || source.fetchCalls[0].commitSHA != commit {
		t.Fatalf("pinned turn configuration = (%#v, %v); fetches %#v", snapshot.TurnConfiguration(), err, source.fetchCalls)
	}
}

func TestLoaderStopsOnSourceFailures(t *testing.T) {
	failure := errors.New("source unavailable")
	validCommit := strings.Repeat("a", 40)
	tests := []struct {
		name          string
		source        *fakeSource
		wantListCalls int
		wantFetchCall int
	}{
		{name: "nil source"},
		{name: "resolution failure", source: &fakeSource{resolveErr: failure}},
		{name: "blank commit", source: &fakeSource{commitSHA: "  "}},
		{name: "unsafe commit", source: &fakeSource{commitSHA: "main~1"}},
		{name: "abbreviated commit", source: &fakeSource{commitSHA: "abc123"}},
		{name: "list failure", source: &fakeSource{commitSHA: validCommit, listErr: failure}, wantListCalls: 1},
		{name: "fetch failure", source: &fakeSource{
			commitSHA: validCommit,
			paths:     []string{".omnigrex/team/developer.md"},
			contents:  map[string][]byte{},
			fetchErr:  map[string]error{".omnigrex/team/developer.md": failure},
		}, wantListCalls: 2, wantFetchCall: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var source agentprofile.Content
			if test.source != nil {
				source = content(test.source, "token", "acme", "widgets")
			}
			loader := agentprofile.NewLoader(role.BuiltinPolicyCatalog())
			if _, err := loader.Load(context.Background(), source); err == nil {
				t.Fatal("Load() error = nil, want failure")
			}
			if test.source != nil && (len(test.source.listCalls) != test.wantListCalls || len(test.source.fetchCalls) != test.wantFetchCall) {
				t.Errorf("calls = list %d, fetch %d; want list %d, fetch %d", len(test.source.listCalls), len(test.source.fetchCalls), test.wantListCalls, test.wantFetchCall)
			}
		})
	}
}
