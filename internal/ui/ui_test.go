package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator"
	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/coordinator/integration"
	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/role"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

// The scenarios of internal/scenario/configurabletarget cover the API and the
// identity over the real coordinator. These tests cover what only the handler
// decides.

type noProvider struct{ integration.Provider }

func (noProvider) DefinitionProvider() definition.Provider { return definition.Provider{} }

type failingUsers struct{}

func (failingUsers) See(context.Context, repository.User) (repository.User, error) {
	return repository.User{}, errors.New("the store is away")
}

// coreOf is a coordinator over repositories alone, configured with changes.
func coreOf(t *testing.T, repositories repository.Repositories, changes ...func(*coordinator.Config)) *coordinator.Coordinator {
	t.Helper()
	gateway, err := mcp.New(mcp.Config{EndpointURL: "http://mcp.example"})
	if err != nil {
		t.Fatal(err)
	}
	configured := coordinator.Config{
		Repositories: repositories, Policies: role.BuiltinPolicyCatalog(), Roles: role.BuiltinCatalog(), Provider: noProvider{},
		Sessions: struct{ coordinator.Sessions }{}, Turns: struct{ turnexecution.TurnRequests }{}, Results: struct{ turnexecution.ResultDeliveries }{},
		Route: coordinator.ResultRoute, Gateway: gateway, Now: time.Now,
	}
	for _, change := range changes {
		change(&configured)
	}
	core, err := coordinator.New(configured)
	if err != nil {
		t.Fatal(err)
	}
	return core
}

// handlerOf is a handler over repositories alone, and its log. The coordinator is
// configured with changes.
func handlerOf(t *testing.T, repositories repository.Repositories, application fstest.MapFS, changes ...func(*coordinator.Config)) (http.Handler, *bytes.Buffer) {
	t.Helper()
	var log bytes.Buffer
	config := Config{
		Coordinator: coreOf(t, repositories, changes...), Logger: slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Identity: Identity{UserHeader: "Remote-User", NameHeader: "Remote-Name", EmailHeader: "Remote-Email"},
	}
	if application != nil {
		config.Application = application
	}
	return NewHandler(config), &log
}

func get(t *testing.T, handler http.Handler, path string, headers map[string]string) *http.Response {
	t.Helper()
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://omnigrex.example"+path, nil)
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response.Result()
}

func TestAFailureIsLoggedWithoutThePerson(t *testing.T) {
	repositories := memory.New()
	repositories.Users = failingUsers{}
	handler, log := handlerOf(t, repositories, nil)
	response := get(t, handler, "/api/me", map[string]string{"Remote-User": "ann", "Remote-Name": "Ann Nowak", "Remote-Email": "a.nowak@corp.example"})
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusInternalServerError || !strings.HasPrefix(string(body), `{"error":`) {
		t.Errorf("GET /api/me without the store = %d %q, want 500 with an error", response.StatusCode, body)
	}
	if !strings.Contains(log.String(), "the store is away") {
		t.Errorf("the log is %q, want why the request failed", log)
	}
	for _, private := range []string{"ann", "Ann", "Nowak", "corp.example"} {
		if strings.Contains(log.String(), private) {
			t.Errorf("the log %q names the person with %q", log, private)
		}
	}
}

// failingWorkItems fail every reading of a Work Item.
type failingWorkItems struct{ repository.WorkItems }

func (failingWorkItems) Get(context.Context, string) (repository.WorkItem, error) {
	return repository.WorkItem{}, errors.New("the store is away")
}

func (failingWorkItems) Numbered(context.Context, int64) (string, error) {
	return "", errors.New("the store is away")
}

// A write that fails is logged with why, but without who made it and what they
// wrote (M9 plan section 2.2).
func TestAFailedWriteIsLoggedWithoutWhatThePersonWrote(t *testing.T) {
	for path, body := range map[string]string{
		"/actions/polish": `{"text": "Mention the licence."}`,
		"/resume":         `{"note": "Mention the licence."}`,
		"/close":          "",
		"/reopen":         "",
		"/texts":          `{"title": "Mention the licence"}`,
		"/start":          `{"workflow": "licence"}`,
		"/mirror":         "",
		"/mirror/link":    `{"number": 7}`,
		"/reviews":        `{"verdict": "commented", "text": "Mention the licence.", "comments": [{"path": "licence.md", "side": "after", "start_line": 1, "line": 1, "text": "Mention it."}]}`,
	} {
		t.Run(path, func(t *testing.T) {
			repositories := memory.New()
			repositories.WorkItems = failingWorkItems{repositories.WorkItems}
			handler, log := handlerOf(t, repositories, nil)
			request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "https://omnigrex.example/api/work-items/W-1"+path, strings.NewReader(body))
			for name, value := range map[string]string{
				"Remote-User": "anowak7", "Remote-Name": "Ann Nowak", "Remote-Email": "a.nowak@corp.example", "Idempotency-Key": "key-1", "Content-Type": "application/json",
			} {
				request.Header.Set(name, value)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != http.StatusInternalServerError || !strings.HasPrefix(response.Body.String(), `{"error":`) {
				t.Errorf("POST %s without the store = %d %q, want 500 with an error", path, response.Code, response.Body)
			}
			if !strings.Contains(log.String(), "the store is away") {
				t.Errorf("the log is %q, want why the write failed", log)
			}
			for _, private := range []string{"anowak7", "Ann", "Nowak", "corp.example", "ention", "licence"} {
				if strings.Contains(log.String(), private) {
					t.Errorf("the log %q holds %q of the person", log, private)
				}
			}
		})
	}
}

func TestAnswersCarryTheirHeaders(t *testing.T) {
	handler, _ := handlerOf(t, memory.New(), fstest.MapFS{"index.html": {Data: []byte("<!doctype html>")}, "assets/index-1a2b.js": {Data: []byte("1")}})
	ann := map[string]string{"Remote-User": "ann"}
	for _, tc := range []struct {
		path    string
		headers map[string]string
		status  int
		cache   string
	}{
		{"/", ann, http.StatusOK, "no-cache"},
		{"/assets/index-1a2b.js", ann, http.StatusOK, "public, max-age=31536000, immutable"},
		{"/assets/gone.js", ann, http.StatusNotFound, ""},
		{"/assets/", ann, http.StatusNotFound, ""},
		{"/work-items/W-12", ann, http.StatusOK, "no-cache"},
		{"/usage", ann, http.StatusOK, "no-cache"},
		{"/work-items/W-0", ann, http.StatusNotFound, ""},
		{"/work-items/W-012", ann, http.StatusNotFound, ""},
		{"/work-items/W-12/", ann, http.StatusNotFound, ""},
		{"/work-items/W-12/plan", ann, http.StatusNotFound, ""},
		{"/work-items", ann, http.StatusNotFound, ""},
		{"/inbox", ann, http.StatusNotFound, ""},
		{"/elsewhere", ann, http.StatusNotFound, ""},
		{"/api/me", ann, http.StatusOK, "no-store"},
		{"/api/me", nil, http.StatusUnauthorized, "no-store"},
		{"/", nil, http.StatusUnauthorized, ""},
	} {
		response := get(t, handler, tc.path, tc.headers)
		if response.StatusCode != tc.status || response.Header.Get("Cache-Control") != tc.cache {
			t.Errorf("GET %s as %v = %d with Cache-Control %q, want %d with %q", tc.path, tc.headers, response.StatusCode, response.Header.Get("Cache-Control"), tc.status, tc.cache)
		}
		if policy := response.Header.Get("Content-Security-Policy"); !strings.Contains(policy, "default-src 'self'") || !strings.Contains(policy, "frame-ancestors 'none'") {
			t.Errorf("GET %s has the Content-Security-Policy %q, want nothing from elsewhere and no frame", tc.path, policy)
		}
		if response.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("GET %s lacks X-Content-Type-Options", tc.path)
		}
	}
}

// The refusal of a write from another origin comes first, so that no other site
// learns whether somebody is signed in.
func TestTheOriginIsCheckedBeforeThePerson(t *testing.T) {
	handler, _ := handlerOf(t, memory.New(), nil)
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "https://omnigrex.example/api/me", nil)
	request.Header.Set("Origin", "https://evil.example")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Errorf("a write from another origin without a person = %d, want 403", response.Code)
	}
}

// GitHub's bots write entries, and a comment of a Review may begin on the other
// side of the change than it ends.
func TestAnEntryNamesItsAuthorsKindAndTheSidesOfItsComments(t *testing.T) {
	entry := timelineEntryOf(coordinator.TimelineEntry{
		Kind: coordinator.TimelineReview, Author: repository.Person{Kind: repository.PersonBot, Name: "linter"},
		Review: &repository.Review{Verdict: definition.ReviewCommented, Comments: []repository.InlineComment{
			{Path: "a.md", StartLine: 3, StartSide: repository.ReviewSideLeft, Line: 4, Side: repository.ReviewSideRight, Text: "Why?"},
		}},
	})
	if *entry.Author != (author{Kind: "bot", Name: "linter"}) {
		t.Errorf("author = %+v, want the bot linter", entry.Author)
	}
	if want := (inlineComment{Path: "a.md", StartLine: 3, StartSide: "before", Line: 4, Side: "after", Text: "Why?"}); entry.Review.Comments[0] != want {
		t.Errorf("inline comment = %+v, want %+v", entry.Review.Comments[0], want)
	}
}

// The contract exposes a kind separately from a custom name, and does not invent
// one for historical declarations whose metadata could not be restored.
func TestTimelineRESTSerializesOnlyAvailableOutcomeKinds(t *testing.T) {
	for _, kind := range []string{"blocked", ""} {
		shown := timelineEntryOf(coordinator.TimelineEntry{Kind: coordinator.TimelineOutcome, Outcome: "custom", OutcomeKind: kind})
		encoded, err := json.Marshal(shown)
		if err != nil {
			t.Fatal(err)
		}
		var entry map[string]any
		if err := json.Unmarshal(encoded, &entry); err != nil {
			t.Fatal(err)
		}
		value, present := entry["outcome_kind"]
		if entry["outcome"] != "custom" || present != (kind != "") || present && value != kind {
			t.Errorf("REST entry = %s, want custom with kind %q only when available", encoded, kind)
		}
	}
}
