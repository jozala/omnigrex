package ui

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository/memory"
)

func post(ctx context.Context, handler http.Handler, path, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequestWithContext(ctx, http.MethodPost, "https://omnigrex.example/api/work-items/W-1"+path, strings.NewReader(body))
	request.Header.Set("Remote-User", "ann")
	request.Header.Set("Idempotency-Key", "key-1")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

// A body that is not what the contract describes is refused with why, before
// anything else of the request is looked at: here there is no Work Item. What it
// requires has to be there, and may be empty, which the core judges.
func TestABodyThatTheContractDoesNotDescribeIsRefused(t *testing.T) {
	sized := func(size int) string {
		return fmt.Sprintf(`{"text": %q}`, strings.Repeat("a", size-len(`{"text": ""}`)))
	}
	handler, _ := handlerOf(t, memory.New(), nil)
	const invalid = "The request is not the JSON that the API describes"
	for body, reason := range map[string]string{
		`{}`:               invalid + ": it has no text.",
		`{"text": ""}`:     "",
		`{"text": "Yes."}`: "",
		sized(maxBody):     "",
		sized(maxBody + 1): "The request is larger than 256 KiB.",
		`null`:             "The request is not the JSON that the API describes: it has a null.",
		`{"text": null}`:   "The request is not the JSON that the API describes: it has a null.",
		`{"text": 3}`:      "The request is not the JSON that the API describes: text cannot be a number.",
		`{"note": "Yes."}`: "The request is not the JSON that the API describes.",
		`{"text": "Yes."`:  "The request is not the JSON that the API describes.",
		`{} {}`:            "The request is not the JSON that the API describes: something follows it.",
		`{} no`:            "The request is not the JSON that the API describes: something follows it.",
		``:                 "The request is not the JSON that the API describes.",
		`[]`:               invalid + ".",
	} {
		status, want := http.StatusBadRequest, reason
		if reason == "" {
			status, want = http.StatusNotFound, "There is no Work Item W-1."
		}
		if response := post(t.Context(), handler, "/comments", body); response.Code != status || !strings.Contains(response.Body.String(), `"`+want+`"`) {
			t.Errorf("a write of %.40s with %d bytes = %d %s, want %d with %q", body, len(body), response.Code, response.Body, status, want)
		}
	}
}

// Each write requires what the contract does.
func TestAWriteRequiresItsMembers(t *testing.T) {
	handler, _ := handlerOf(t, memory.New(), nil)
	for path, bodies := range map[string]map[string]string{
		"/answers":    {`{"answers": []}`: "target", `{"target": "R1"}`: "answers", `{"target": "R1", "answers": [{"question": "q1"}, {"text": "Yes."}]}`: "question", `{"target": "R1", "answers": []}`: ""},
		"/amendments": {`{"text": "Yes."}`: "target", `{"target": "A1"}`: "text", `{"target": "A1", "text": "Yes."}`: ""},
		"/steering":   {`{}`: "text", `{"text": "Yes."}`: ""},
		"/reviews": {`{"text": "Yes."}`: "verdict", `{"verdict": "approved"}`: "",
			`{"verdict": "approved", "comments": [{"path": "a.txt", "side": "after", "text": "Yes."}, {"path": "a.txt", "text": "Yes."}]}`: "side"},
		"/actions/polish": {`{}`: ""},
		"/resume":         {`{}`: ""},
		"/texts":          {`{}`: "title and no description", `{"title": "Greet"}`: "", `{"description": ""}`: ""},
		"/start":          {`{}`: "workflow", `{"workflow": "delivery"}`: ""},
		"/mirror/link":    {`{}`: "number", `{"number": 7}`: ""},
	} {
		for body, missing := range bodies {
			status, want := http.StatusBadRequest, "it has no "+missing+"."
			if missing == "" {
				status, want = http.StatusNotFound, "There is no Work Item W-1."
			}
			if response := post(t.Context(), handler, path, body); response.Code != status || !strings.Contains(response.Body.String(), want) {
				t.Errorf("POST %s of %s = %d %s, want %d with %q", path, body, response.Code, response.Body, status, want)
			}
		}
	}
}

// A person who leaves the page while it waits for Omnigrex makes no error.
func TestARequestThatThePersonGaveUpIsNotLogged(t *testing.T) {
	repositories := memory.New()
	repositories.WorkItems = failingWorkItems{repositories.WorkItems}
	handler, log := handlerOf(t, repositories, nil)
	ctx, leave := context.WithCancel(t.Context())
	post(ctx, handler, "/comments", `{"text": "Yes."}`)
	if !strings.Contains(log.String(), "a UI request failed") {
		t.Fatalf("the log of a failed write is %q, want why it failed", log)
	}
	if strings.Contains(log.String(), "key-1") || strings.Contains(log.String(), "Yes.") {
		t.Errorf("the log of a failed write is %q, want neither its key nor its text", log)
	}
	log.Reset()
	leave()
	post(ctx, handler, "/comments", `{"text": "Yes."}`)
	if log.Len() != 0 {
		t.Errorf("the log of a write that was given up is %q, want nothing", log)
	}
}

// A request without a host is at none of Omnigrex's own, also when no address of the
// UI is configured.
func TestSingleUserModeRefusesARequestWithoutAHost(t *testing.T) {
	served := ownHostOnly("", http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) { response.WriteHeader(http.StatusOK) }))
	for host, status := range map[string]int{"": http.StatusForbidden, ":8082": http.StatusForbidden, "localhost": http.StatusOK} {
		request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/me", nil)
		request.Host = host
		response := httptest.NewRecorder()
		served.ServeHTTP(response, request)
		if response.Code != status {
			t.Errorf("a request at the host %q = %d, want %d", host, response.Code, status)
		}
	}
}
