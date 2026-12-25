package github

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// contentGitHub is a GitHub that serves the content of one repository, and counts what
// it is asked for.
type contentGitHub struct {
	GitHub
	head  string
	files map[string]string
	// err fails every read.
	err   error
	asked []string
}

func (github *contentGitHub) answer(what string) error {
	github.asked = append(github.asked, what)
	return github.err
}

func (github *contentGitHub) ResolveDefaultBranchCommit(context.Context, string, string, string) (string, error) {
	return github.head, github.answer("head")
}

func (github *contentGitHub) ListRepositoryDirectoryFiles(_ context.Context, _, _, _, directory, commit string) ([]string, error) {
	var names []string
	for name := range github.files {
		names = append(names, name)
	}
	return names, github.answer(directory + "@" + commit)
}

func (github *contentGitHub) FetchRepositoryFile(_ context.Context, _, _, _, path, commit string) ([]byte, error) {
	return []byte(github.files[path]), github.answer(path + "@" + commit)
}

// wantAsked checks what github was asked for since the last call.
func (github *contentGitHub) wantAsked(t *testing.T, when string, want ...string) {
	t.Helper()
	if !slices.Equal(github.asked, want) {
		t.Errorf("%s GitHub is asked for %q, want %q", when, github.asked, want)
	}
	github.asked = nil
}

// What a commit holds is read once, for all reads that found it as the head of the
// default branch, and never again. That head is read by each of them, so nothing is
// served from the cache for a repository that Omnigrex cannot read any more.
func TestTheContentOfAHeadIsReadOnce(t *testing.T) {
	github := &contentGitHub{head: "one", files: map[string]string{"a.yaml": "first"}}
	provider := &Integration{config: Config{GitHub: github, Credential: func(context.Context, string, string, int64) (string, error) { return "token", nil }}}
	open := func(delivery string) integration.Reads {
		t.Helper()
		opened, err := provider.Reads(t.Context(), delivery, integration.WorkItemReference{Repository: repository.CodeRepository{ID: 7, Owner: "acme", Name: "widgets"}})
		if err != nil {
			t.Fatal(err)
		}
		return opened
	}
	read := func(opened integration.Reads, commit string) error {
		names, err := opened.ListDirectoryFiles(t.Context(), "dir", commit)
		content, fetchErr := opened.FetchFile(t.Context(), "a.yaml", commit)
		if err == nil && fetchErr == nil && (!slices.Equal(names, []string{"a.yaml"}) || string(content) != "first") {
			t.Errorf("at %s the reads give %q and %q", commit, names, content)
		}
		if err == nil && fetchErr == nil {
			// What a reader does with its content is its own.
			names[0], content[0] = "x", 'x'
		}
		return errors.Join(err, fetchErr)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for index, want := range [][]string{{"head", "dir@one", "a.yaml@one"}, {"head"}} {
		opened := open("")
		_, err := opened.DefaultBranchCommit(t.Context())
		must(err)
		must(read(opened, "one"))
		github.wantAsked(t, fmt.Sprintf("for the opening %d", index+1), want...)
	}

	must(read(open(""), "one"))
	github.wantAsked(t, "without the head", "dir@one", "a.yaml@one")

	github.err = errors.New("no access")
	opened := open("")
	if _, err := opened.DefaultBranchCommit(t.Context()); err == nil {
		t.Error("a repository without access has a head")
	}
	if err := read(opened, "one"); err == nil {
		t.Error("the content of a repository without access is served")
	}
	github.asked = nil

	github.err, github.head = nil, "two"
	opened = open("")
	_, err := opened.DefaultBranchCommit(t.Context())
	must(err)
	github.err = errors.New("outage")
	if err := read(opened, "two"); err == nil {
		t.Error("an outage is not told")
	}
	github.err = nil
	must(read(opened, "two"))
	github.wantAsked(t, "after an outage", "head", "dir@two", "a.yaml@two", "dir@two", "a.yaml@two")
}

// The cache takes a bounded memory, and lets the oldest content go first. An empty
// directory is read again.
func TestTheContentCacheIsBounded(t *testing.T) {
	var cache contentCache
	const files = 40
	reads := 0
	read := func(index int) {
		t.Helper()
		if _, err := cache.file(t.Context(), contentKey{repository: 1, commit: fmt.Sprint(index)}, func() ([]byte, error) {
			reads++
			return make([]byte, contentCacheBytes/16), nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	for index := range files {
		read(index)
	}
	if cache.size > contentCacheBytes || len(cache.kept) != len(cache.order) || len(cache.kept) < 10 {
		t.Errorf("the cache keeps %d files of %d bytes, want at most %d bytes", len(cache.kept), cache.size, contentCacheBytes)
	}
	read(files - 1)
	read(0)
	if reads != files+1 {
		t.Errorf("GitHub is read %d times, want %d: the newest is kept, and the oldest is not", reads, files+1)
	}
	for want := 1; want <= 2; want++ {
		if _, err := cache.names(t.Context(), contentKey{directory: true}, func() ([]string, error) { reads++; return nil, nil }); err != nil || reads != files+1+want {
			t.Errorf("an empty directory is kept (%v)", err)
		}
	}
}

// Two who ask for the same at the same time cause one read. When that fails, the other
// one reads it itself.
func TestTheContentIsReadOnceAtATime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, failure := range []error{nil, errors.New("outage")} {
			var cache contentCache
			finish, first, second := make(chan struct{}), make(chan error), make(chan error)
			go func() {
				_, err := cache.file(t.Context(), contentKey{}, func() ([]byte, error) { <-finish; return []byte("first"), failure })
				first <- err
			}()
			synctest.Wait()
			reads := 0
			go func() {
				_, err := cache.file(t.Context(), contentKey{}, func() ([]byte, error) { reads++; return []byte("second"), nil })
				second <- err
			}()
			synctest.Wait()
			if reads != 0 {
				t.Error("the second one does not wait for the first")
			}
			close(finish)
			if err := <-first; !errors.Is(err, failure) {
				t.Errorf("the first one gets %v, want %v", err, failure)
			}
			if err := <-second; err != nil {
				t.Errorf("the second one gets %v", err)
			}
			if want := map[bool]int{true: 0, false: 1}[failure == nil]; reads != want {
				t.Errorf("after %v the second one reads %d times, want %d", failure, reads, want)
			}
		}
	})
}
