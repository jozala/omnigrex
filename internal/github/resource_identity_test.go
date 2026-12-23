package github_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
)

// movedGitHub answers every request for acme/widgets, whose ID is 1 and which is
// called current now, with a redirect of status to target, and serves the Issue
// that the path names, or #17, of the repository name there, or redirects it to
// further. It records the
// writes that reach a target. A broken one answers for the repository without
// saying which it is.
type movedGitHub struct {
	status                int
	target, current, name string
	further               string
	broken                bool
	written               []string
}

func (moved *movedGitHub) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	const asked = "/repos/acme/widgets"
	repository := fmt.Sprintf(`{"id":1,"name":%q,"full_name":"acme/%s","owner":{"login":"acme"}}`, moved.current, moved.current)
	switch rest, old := strings.CutPrefix(request.URL.Path, asked); {
	case old && rest == "":
		http.Redirect(writer, request, "/repositories/1", http.StatusMovedPermanently)
		return
	case request.URL.Path == "/repositories/1" && moved.broken:
		_, _ = io.WriteString(writer, "{}")
		return
	case request.URL.Path == "/repositories/1":
		_, _ = io.WriteString(writer, repository)
		return
	case old:
		target, query, _ := strings.Cut(moved.target, "?")
		http.Redirect(writer, request, strings.TrimSuffix(target+rest+"?"+query, "?"), moved.status)
		return
	case moved.further != "" && strings.HasPrefix(request.URL.Path, moved.target+"/"):
		http.Redirect(writer, request, moved.further, moved.status)
		return
	}
	var sent map[string]any
	if request.Method != http.MethodGet {
		body, _ := io.ReadAll(request.Body)
		moved.written = append(moved.written, request.Method+" "+request.URL.Path+" "+string(body))
		_ = json.Unmarshal(body, &sent)
	}
	if strings.HasSuffix(request.URL.Path, "/comments") {
		if request.Method == http.MethodGet {
			_, _ = io.WriteString(writer, "[]")
			return
		}
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"id": 5, "node_id": "IC_5", "body": sent["body"], "html_url": "https://github.test/acme/" + moved.name + "/issues/17#issuecomment-5",
			"issue_url": "https://api.github.test/repos/acme/" + moved.name + "/issues/17", "created_at": "2026-09-03T10:00:00Z", "updated_at": "2026-09-03T10:00:00Z",
		})
		return
	}
	number := 17
	_, _ = fmt.Sscanf(path.Base(request.URL.Path), "%d", &number)
	title, body := "Greet", "Hello"
	if sent != nil {
		title, body = fmt.Sprint(sent["title"]), fmt.Sprint(sent["body"])
	}
	_ = json.NewEncoder(writer).Encode(map[string]any{
		"id": 1700, "node_id": "I_1700", "number": number, "title": title, "body": body, "state": "open",
		"html_url": fmt.Sprintf("https://github.test/acme/%s/issues/%d", moved.name, number), "updated_at": "2026-09-03T10:00:00Z",
	})
}

const movedMarker = "<!-- omnigrex:v1 workflow=work-item-1 operation=entry-1 -->"

// issueWrites are the writes of mirroring.
func issueWrites(t *testing.T, client *githubapi.APIClient) map[string]func() error {
	title, body := "Greet", "private text"
	return map[string]func() error{
		"a comment": func() error {
			_, err := client.CreateIssueComment(t.Context(), "token", "acme", "widgets", 17, githubapi.CommentRequest{Body: body, Marker: movedMarker})
			return err
		},
		"an update": func() error {
			_, err := client.UpdateIssue(t.Context(), "token", "acme", "widgets", 17, githubapi.IssueUpdate{Title: &title, Body: &body})
			return err
		},
		"a description": func() error {
			_, err := client.UpdateIssueBody(t.Context(), "token", "acme", "widgets", 17, githubapi.CommentRequest{Body: body, Marker: movedMarker})
			return err
		},
		"an Issue": func() error {
			_, err := client.CreateIssue(t.Context(), "token", "acme", "widgets", githubapi.CreateIssueRequest{Title: title, Body: body, Marker: movedMarker})
			return err
		},
	}
}

var redirectStatuses = []int{http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect}

// A write to an Issue that was transferred, or a redirect to anything else than
// the same path of the same repository, reaches nothing, also when the new Issue
// has the number of the old one.
func TestNoWriteFollowsARedirectElsewhere(t *testing.T) {
	for _, status := range redirectStatuses {
		other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
			t.Errorf("%s %s reached another host", request.Method, request.URL.Path)
		}))
		for _, target := range []string{"/repositories/2", "/repos/acme/public", "/repositories/1/issues/99", "/repositories/1?a=b", other.URL + "/repositories/1"} {
			moved := &movedGitHub{status: status, target: target, current: "widgets", name: "widgets"}
			server := httptest.NewServer(moved)
			client, err := githubapi.NewAPIClient(server.Client(), server.URL)
			if err != nil {
				t.Fatal(err)
			}
			for name, write := range issueWrites(t, client) {
				if err := write(); !errors.Is(err, githubapi.ErrOtherResource) {
					t.Errorf("%s after a redirect %d to %s = %v, want ErrOtherResource", name, status, target, err)
				}
			}
			if len(moved.written) != 0 {
				t.Errorf("writes after a redirect %d to %s = %q, want none", status, target, moved.written)
			}
			server.Close()
		}
		other.Close()
	}
}

// A repository that was renamed answers as before, once for each write.
func TestARenamedRepositoryIsWrittenAndRead(t *testing.T) {
	for _, status := range redirectStatuses {
		for _, target := range []string{"/repositories/1", "/repos/acme/gadgets"} {
			moved := &movedGitHub{status: status, target: target, current: "gadgets", name: "gadgets"}
			server := httptest.NewServer(moved)
			client, err := githubapi.NewAPIClient(server.Client(), server.URL)
			if err != nil {
				t.Fatal(err)
			}
			for name, write := range issueWrites(t, client) {
				moved.written = nil
				if err := write(); err != nil || len(moved.written) != 1 || !strings.Contains(moved.written[0], "private text") {
					t.Errorf("%s after a redirect %d to %s = %v with the writes %q, want one", name, status, target, err, moved.written)
				}
			}
			if issue, err := client.GetIssue(t.Context(), "token", "acme", "widgets", 17); err != nil || issue.ID != 1700 {
				t.Errorf("GetIssue() after a redirect to %s = %+v, %v", target, issue, err)
			}
			server.Close()
		}
	}
}

// The repository was renamed, and the Issue left it: the redirect to the new name
// is followed, and the one from there is not, so no retry can help.
func TestNoWriteFollowsASecondRedirect(t *testing.T) {
	for _, status := range redirectStatuses {
		moved := &movedGitHub{status: status, target: "/repositories/1", current: "gadgets", further: "/repositories/2/issues/5"}
		server := httptest.NewServer(moved)
		client, err := githubapi.NewAPIClient(server.Client(), server.URL)
		if err != nil {
			t.Fatal(err)
		}
		for name, write := range issueWrites(t, client) {
			if err := write(); !errors.Is(err, githubapi.ErrOtherResource) {
				t.Errorf("%s after two redirects %d = %v, want ErrOtherResource", name, status, err)
			}
		}
		if len(moved.written) != 0 {
			t.Errorf("writes after two redirects %d = %q, want none", status, moved.written)
		}
		server.Close()
	}
}

// While GitHub does not say what the repository is called now, nothing tells
// that the Issue is another one, and a later read may succeed.
func TestAnUnknownNameIsNotAnotherIssue(t *testing.T) {
	server := httptest.NewServer(&movedGitHub{status: http.StatusMovedPermanently, target: "/repos/acme/gadgets", current: "gadgets", name: "gadgets", broken: true})
	defer server.Close()
	client, err := githubapi.NewAPIClient(server.Client(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.GetIssue(t.Context(), "token", "acme", "widgets", 17); !errors.Is(err, githubapi.ErrInvalidAPIResponse) || errors.Is(err, githubapi.ErrOtherResource) {
		t.Errorf("GetIssue() = %v, want ErrInvalidAPIResponse alone", err)
	}
}

// An Issue that was transferred is told as another one, also when it has the
// number of the old one in its new repository.
func TestATransferredIssueIsAnotherOne(t *testing.T) {
	for further, name := range map[string]string{"": "public", "/repositories/2/issues/5": "widgets"} {
		server := httptest.NewServer(&movedGitHub{status: http.StatusMovedPermanently, target: "/repos/acme/public", current: "widgets", name: name, further: further})
		defer server.Close()
		client, err := githubapi.NewAPIClient(server.Client(), server.URL)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := client.GetIssue(t.Context(), "token", "acme", "widgets", 17); !errors.Is(err, githubapi.ErrOtherResource) {
			t.Errorf("GetIssue() after a transfer to %s%s = %v, want ErrOtherResource", name, further, err)
		}
	}
}

// A comment that GitHub says is on another Issue is told as such.
func TestACommentOnAnotherIssueIsTold(t *testing.T) {
	server := httptest.NewServer(&movedGitHub{status: http.StatusMovedPermanently, target: "/repositories/1", current: "widgets", name: "public"})
	defer server.Close()
	client, err := githubapi.NewAPIClient(server.Client(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if err := issueWrites(t, client)["a comment"](); !errors.Is(err, githubapi.ErrOtherResource) {
		t.Errorf("CreateIssueComment() = %v, want ErrOtherResource", err)
	}
}
