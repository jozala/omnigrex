package ui

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/coordinator/repository/memory"
)

type unreadableWorkItems struct{ repository.WorkItems }

func (unreadableWorkItems) Get(context.Context, string) (repository.WorkItem, error) {
	return repository.WorkItem{}, errors.New("the store is away")
}

// A creation is checked as the writes to a Work Item are, though it names none, and
// a failed one is logged without its key and what the person wrote.
func TestACreationIsCheckedAndLoggedWithoutItsTexts(t *testing.T) {
	repositories := memory.New()
	repositories.WorkItems = unreadableWorkItems{repositories.WorkItems}
	handler, log := handlerOf(t, repositories, nil)
	const title = `"title": "Greet Olga"`
	for body, want := range map[string]struct {
		status int
		reason string
	}{
		`{"repository": "acme/widgets", ` + title + `}`: {http.StatusInternalServerError, "Omnigrex could not do this. Try again."},
		`{` + title + `}`: {http.StatusBadRequest, "The request names no repository."},
		`{"repository": "acme/widgets", ` + title + `, "workflow": null}`:                                      {http.StatusBadRequest, "The request is not the JSON that the API describes: it has a null."},
		`{"repository": "acme/widgets", ` + title + `, "mirror": 1}`:                                           {http.StatusBadRequest, "The request is not the JSON that the API describes: mirror cannot be a number."},
		`{"repository": "acme/widgets", ` + title + `, "description": "` + strings.Repeat("a", maxBody) + `"}`: {http.StatusBadRequest, "The request is larger than 256 KiB."},
	} {
		log.Reset()
		request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "https://omnigrex.example/api/work-items", strings.NewReader(body))
		request.Header.Set("Remote-User", "ann")
		request.Header.Set("Idempotency-Key", "ask-jan-kowalski")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != want.status || !strings.Contains(response.Body.String(), `"`+want.reason+`"`) {
			t.Errorf("a creation with %.90s = %d %s, want %d with %q", body, response.Code, response.Body, want.status, want.reason)
		}
		if want.status == http.StatusInternalServerError && !strings.Contains(log.String(), "the store is away") {
			t.Errorf("the log is %q, want why the creation failed", log)
		}
		if strings.Contains(log.String(), "kowalski") || strings.Contains(log.String(), "Olga") {
			t.Errorf("the log is %q, want neither the key nor the title", log)
		}
	}
}
