package definition_test

// The Definition loader follows internal/agentprofile/loader.go (plan
// sections 3.1 and 6.6, Q7): it reads an exact default-branch commit, decodes
// strictly, enforces a size limit, and fails the whole load when any file is
// invalid. An agent Stage binds a named Agent Profile loaded from the same
// commit (Q19).

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/role"
)

const (
	commitA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	commitB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

	developerProfile = "---\nname: developer\nrole: DEVELOPER\nruntime: pi-rpc/v2\nmodel: scripted/agent\npermissions:\n  read: allow\n  edit: allow\n---\nAct as the Developer.\n"
	reviewerProfile  = "---\nname: reviewer\nrole: REVIEWER\nruntime: pi-rpc/v2\nmodel: scripted/agent\npermissions:\n  read: allow\n---\nAct as the Reviewer.\n"
	implementer      = "---\nname: implementer\nrole: DEVELOPER\nruntime: pi-rpc/v2\nmodel: scripted/agent\npermissions:\n  read: allow\n---\nAct as the implementer.\n"
)

// fakeSource serves repository files at commits and moves the default branch
// through heads, one per resolution, staying at the last. It records every
// read with the commit it named.
type fakeSource struct {
	mutex    sync.Mutex
	heads    []string
	commits  map[string]map[string]string
	resolved int
	reads    []string
}

func newFakeSource(commits map[string]map[string]string, heads ...string) *fakeSource {
	return &fakeSource{heads: heads, commits: commits}
}

func (source *fakeSource) ResolveDefaultBranchCommit(_ context.Context, credential, owner, repository string) (string, error) {
	source.mutex.Lock()
	defer source.mutex.Unlock()
	if credential != "token" || owner != "acme" || repository != "widgets" {
		return "", fmt.Errorf("unexpected repository %s/%s with credential %q", owner, repository, credential)
	}
	head := source.heads[min(source.resolved, len(source.heads)-1)]
	source.resolved++
	return head, nil
}

func (source *fakeSource) ListRepositoryDirectoryFiles(_ context.Context, _, _, _, directory, commitSHA string) ([]string, error) {
	source.mutex.Lock()
	defer source.mutex.Unlock()
	source.reads = append(source.reads, "list "+directory+"@"+commitSHA)
	files, found := source.commits[commitSHA]
	if !found {
		return nil, fmt.Errorf("unknown commit %s", commitSHA)
	}
	var children []string
	for path := range files {
		if rest, ok := strings.CutPrefix(path, directory+"/"); ok && !strings.Contains(rest, "/") {
			children = append(children, path)
		}
	}
	slices.Sort(children)
	return children, nil
}

func (source *fakeSource) FetchRepositoryFile(_ context.Context, _, _, _, path, commitSHA string) ([]byte, error) {
	source.mutex.Lock()
	defer source.mutex.Unlock()
	source.reads = append(source.reads, "fetch "+path+"@"+commitSHA)
	content, found := source.commits[commitSHA][path]
	if !found {
		return nil, fmt.Errorf("no file %s at %s", path, commitSHA)
	}
	return []byte(content), nil
}

func (source *fakeSource) recorded() (int, []string) {
	source.mutex.Lock()
	defer source.mutex.Unlock()
	return source.resolved, slices.Clone(source.reads)
}

// repositoryFiles are the files of a commit: the README, the Developer and
// Reviewer Agent Profiles, and the given Definitions.
func repositoryFiles(definitions map[string]string) map[string]string {
	files := map[string]string{
		"README.md":                   "# widgets\n",
		".omnigrex/team/developer.md": developerProfile,
		".omnigrex/team/reviewer.md":  reviewerProfile,
	}
	for path, content := range definitions {
		files[path] = content
	}
	return files
}

// bound is a fakeSource bound to the repository acme/widgets and its
// credential, as a provider serves the content of a Work Item's repository
// (definition.Content, F2e-3a): the loader reads paths at commits, and the
// provider holds the credential and repository it reads them with.
type bound struct{ source *fakeSource }

func (content bound) DefaultBranchCommit(ctx context.Context) (string, error) {
	return content.source.ResolveDefaultBranchCommit(ctx, "token", "acme", "widgets")
}

func (content bound) ListDirectoryFiles(ctx context.Context, directory, commitSHA string) ([]string, error) {
	return content.source.ListRepositoryDirectoryFiles(ctx, "token", "acme", "widgets", directory, commitSHA)
}

func (content bound) FetchFile(ctx context.Context, path, commitSHA string) ([]byte, error) {
	return content.source.FetchRepositoryFile(ctx, "token", "acme", "widgets", path, commitSHA)
}

func load(source *fakeSource) (definition.Set, error) {
	return definition.NewLoader(role.BuiltinPolicyCatalog(), everyEvidence()).Load(context.Background(), bound{source})
}

func TestLoaderReadsEveryFileAtOneResolvedCommit(t *testing.T) {
	ySkeleton := strings.Replace(walkingSkeleton, "Implement the Issue", "Implement the Issue carefully", 1)
	source := newFakeSource(map[string]map[string]string{
		commitA: repositoryFiles(map[string]string{definitionX: walkingSkeleton, definitionY: ySkeleton}),
		// The default branch moves on while the load runs; nothing of
		// commit B may be read.
		commitB: repositoryFiles(map[string]string{definitionX: "version: 1\n"}),
	}, commitA, commitB)
	set, err := load(source)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if set.CommitSHA() != commitA {
		t.Errorf("CommitSHA() = %s, want the resolved commit %s", set.CommitSHA(), commitA)
	}
	if got := set.Names(); !slices.Equal(got, []string{"x", "y"}) {
		t.Errorf("Names() = %q, want [x y]", got)
	}
	x, found := set.Definition("x")
	if !found {
		t.Fatal("Definition(x) not found")
	}
	if stage, found := x.Stage("development"); !found || stage.Profile() != "developer" {
		t.Errorf("x Stage development = (%+v, %t), want the developer Profile", stage, found)
	}
	if _, found := set.Definition("z"); found {
		t.Error("Definition(z) found without a file")
	}
	resolved, reads := source.recorded()
	if resolved != 1 {
		t.Errorf("default branch resolved %d times, want exactly once per load", resolved)
	}
	for _, read := range reads {
		if !strings.HasSuffix(read, "@"+commitA) {
			t.Errorf("read %q is not at the resolved commit %s", read, commitA)
		}
	}
	for _, want := range []string{"fetch " + definitionX + "@" + commitA, "fetch " + definitionY + "@" + commitA, "fetch .omnigrex/team/developer.md@" + commitA} {
		if !slices.Contains(reads, want) {
			t.Errorf("reads %q do not include %q", reads, want)
		}
	}
	// The loaded Definition is the one of commit A.
	if snapshot, err := x.Snapshot(commitA); err != nil {
		t.Fatal(err)
	} else if want, _ := mustParse(t, definitionX, walkingSkeleton).Snapshot(commitA); snapshot.Hash != want.Hash {
		t.Errorf("Definition(x) is not the walking skeleton of commit A")
	}
}

func TestLoaderRejectsAnInvalidCommit(t *testing.T) {
	for _, head := range []string{"main", "", strings.Repeat("g", 40), commitA[:39]} {
		source := newFakeSource(map[string]map[string]string{head: repositoryFiles(map[string]string{definitionX: walkingSkeleton})}, head)
		if _, err := load(source); !errors.Is(err, definition.ErrInvalidCommitSHA) {
			t.Errorf("Load() at %q error = %v, want ErrInvalidCommitSHA", head, err)
		}
	}
}

func TestLoaderNeedsASource(t *testing.T) {
	if _, err := definition.NewLoader(role.BuiltinPolicyCatalog(), everyEvidence()).Load(context.Background(), nil); !errors.Is(err, definition.ErrMissingSource) {
		t.Fatalf("Load() without a source error = %v, want ErrMissingSource", err)
	}
}

// One invalid file fails the whole load (Q7): no Definition of the commit is
// usable, not even a valid one.
func TestLoaderFailsTheWholeLoadOnAnyInvalidFile(t *testing.T) {
	for name, invalid := range map[string]string{
		"unknown key":           walkingSkeleton + "name: y\n",
		"unimplemented":         strings.Replace(walkingSkeleton, "kind: change_proposal_published", "kind: review_approved", 1),
		"oversize":              walkingSkeleton + "# " + strings.Repeat("x", definition.MaxFileSize) + "\n",
		"not YAML":              "version: [1\n",
		"invalid workflow name": "",
	} {
		files := map[string]string{definitionX: walkingSkeleton, definitionY: invalid}
		if name == "invalid workflow name" {
			files = map[string]string{definitionX: walkingSkeleton, ".omnigrex/workflows/Y.yaml": walkingSkeleton}
		}
		source := newFakeSource(map[string]map[string]string{commitA: repositoryFiles(files)}, commitA)
		_, err := load(source)
		wantInvalid(t, name, err)
		if err != nil && !strings.Contains(err.Error(), "workflows/") {
			t.Errorf("%s: Load() error %q does not name the invalid file", name, err)
		}
	}
}

// An agent Stage binds a named Agent Profile from the same commit as the
// Definition (Q19): a Profile that exists only at a later commit does not
// count, and the whole load fails.
func TestLoaderRequiresStageProfilesOfTheSameCommit(t *testing.T) {
	usesImplementer := strings.Replace(walkingSkeleton, "profile: developer", "profile: implementer", 1)
	laterFiles := repositoryFiles(map[string]string{definitionX: usesImplementer})
	laterFiles[".omnigrex/team/implementer.md"] = implementer
	source := newFakeSource(map[string]map[string]string{
		commitA: repositoryFiles(map[string]string{definitionX: usesImplementer}),
		commitB: laterFiles,
	}, commitA, commitB)
	_, err := load(source)
	wantInvalid(t, "Stage Profile missing at the loaded commit", err)

	source = newFakeSource(map[string]map[string]string{commitB: laterFiles}, commitB)
	set, err := load(source)
	if err != nil {
		t.Fatalf("Load() with the Profile at the loaded commit error = %v", err)
	}
	if x, found := set.Definition("x"); !found {
		t.Error("Definition(x) not found")
	} else if stage, _ := x.Stage("development"); stage.Profile() != "implementer" {
		t.Errorf("Stage Profile = %q, want implementer", stage.Profile())
	}
}

// Agent Profiles are loaded with the same strictness: an invalid Profile
// fails the Definition load too.
func TestLoaderFailsOnAnInvalidAgentProfile(t *testing.T) {
	files := repositoryFiles(map[string]string{definitionX: walkingSkeleton})
	files[".omnigrex/team/developer.md"] = "---\nname: developer\nrole: DEVELOPER\nunknown: key\n---\nAct.\n"
	if _, err := load(newFakeSource(map[string]map[string]string{commitA: files}, commitA)); err == nil {
		t.Fatal("Load() accepted an invalid Agent Profile")
	}
}

func TestLoaderAcceptsARepositoryWithoutDefinitions(t *testing.T) {
	set, err := load(newFakeSource(map[string]map[string]string{commitA: repositoryFiles(nil)}, commitA))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(set.Names()) != 0 || set.CommitSHA() != commitA {
		t.Fatalf("Load() = (%q at %s), want no Definitions at %s", set.Names(), set.CommitSHA(), commitA)
	}
}

// An agent Stage whose bound Agent Profile serves a Role that may not
// declare one of the Stage's outcome kinds can never complete: the
// Definition fails validation at load time, before any Attempt starts
// (review fix C4, Q18, Q19). The same Stage bound to a Developer Profile is
// the control.
func TestLoaderRejectsAStageWhoseProfileMayNotDeclareItsOutcomes(t *testing.T) {
	boundToReviewer := strings.Replace(walkingSkeleton, "profile: developer", "profile: reviewer", 1)
	_, err := load(newFakeSource(map[string]map[string]string{commitA: repositoryFiles(map[string]string{definitionX: boundToReviewer})}, commitA))
	wantInvalid(t, "change_proposal_published bound to a Reviewer Profile", err)
	if err != nil {
		for _, named := range []string{"development", "reviewer", "change_proposal_published"} {
			if !strings.Contains(err.Error(), named) {
				t.Errorf("Load() error %q does not name %s", err, named)
			}
		}
	}

	files := repositoryFiles(map[string]string{definitionX: strings.Replace(walkingSkeleton, "profile: developer", "profile: implementer", 1)})
	files[".omnigrex/team/implementer.md"] = implementer
	if _, err := load(newFakeSource(map[string]map[string]string{commitA: files}, commitA)); err != nil {
		t.Errorf("Load() of a Stage bound to another Developer Profile error = %v", err)
	}
}
