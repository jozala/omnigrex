package ui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/coordinator/repository/memory"
)

type failingModelCalls struct{ repository.ModelCalls }

func (failingModelCalls) Sum(context.Context, []int64) ([]repository.ModelUsage, error) {
	return nil, errors.New("the store is away")
}

// No answer without usage hides that the usage could not be read. A person who
// leaves the page meanwhile makes no error.
func TestUsageThatCannotBeReadIsAFailure(t *testing.T) {
	repositories := memory.New()
	repositories.ModelCalls = failingModelCalls{}
	handler, log := handlerOf(t, repositories, nil)
	for _, path := range []string{"/api/usage", "/api/work-items"} {
		log.Reset()
		response := get(t, handler, path, map[string]string{"Remote-User": "ann"})
		var refused struct{ Error string }
		if err := json.NewDecoder(response.Body).Decode(&refused); err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != http.StatusInternalServerError || refused.Error == "" || strings.Contains(refused.Error, "the store is away") {
			t.Errorf("GET %s without the store = %d %q, want 500 with an error that keeps the cause to the log", path, response.StatusCode, refused.Error)
		}
		if !strings.Contains(log.String(), "the store is away") {
			t.Errorf("the log of GET %s is %q, want why it failed", path, log)
		}
		log.Reset()
		left, leave := context.WithCancel(t.Context())
		leave()
		request := httptest.NewRequestWithContext(left, http.MethodGet, path, nil)
		request.Header.Set("Remote-User", "ann")
		handler.ServeHTTP(httptest.NewRecorder(), request)
		if log.Len() != 0 {
			t.Errorf("the log of GET %s that the person gave up is %q, want nothing", path, log)
		}
	}
}
