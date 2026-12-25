package ui

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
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
// anything else of the request is looked at: here there is no Work Item.
func TestABodyThatTheContractDoesNotDescribeIsRefused(t *testing.T) {
	sized := func(size int) string {
		return fmt.Sprintf(`{"text": %q}`, strings.Repeat("a", size-len(`{"text": ""}`)))
	}
	handler, _ := handlerOf(t, memory.New(), nil)
	for body, reason := range map[string]string{
		`{}`:               "",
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

// failingWorkItems fail every reading of a Work Item.
type failingWorkItems struct{ repository.WorkItems }

func (failingWorkItems) Numbered(context.Context, int64) (string, error) {
	return "", errors.New("the store is away")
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
	log.Reset()
	leave()
	post(ctx, handler, "/comments", `{"text": "Yes."}`)
	if log.Len() != 0 {
		t.Errorf("the log of a write that was given up is %q, want nothing", log)
	}
}
