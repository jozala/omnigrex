package configurabletarget_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	repositorymemory "github.com/jozala/omnigrex/internal/coordinator/repository/memory"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/ui"
)

// What the reviews of M9 slice U4 found.

// failingSaves fails each save of a Work Item with failure once it is set.
type failingSaves struct {
	repository.WorkItems
	failure error
}

func (items *failingSaves) Save(ctx context.Context, item repository.WorkItem) (repository.WorkItem, error) {
	if items.failure != nil {
		return repository.WorkItem{}, items.failure
	}
	return items.WorkItems.Save(ctx, item)
}

// The key of a write is text of the caller, so it stays out of the log, also when
// the write fails after the core made its operation of it.
func TestAFailedWriteIsLoggedWithoutItsKey(t *testing.T) {
	t.Parallel()
	repositories := repositorymemory.New()
	items := &failingSaves{WorkItems: repositories.WorkItems}
	repositories.WorkItems = items
	composed := &composition{repositories: repositories}
	run, maintainer, issue := composedRun(t, composed, actionFiles())
	run.Script(baseline.Developer, scriptedagent.Finish("looked", "Looked at the greeting."))
	run.AddLabel(maintainer, issue, bindingLabelX)
	run.Step()
	settle(run)
	var log bytes.Buffer
	handler := ui.NewHandler(ui.Config{Coordinator: composed.coordinator(), Identity: proxied, Logger: slog.New(slog.NewTextHandler(&log, nil))})
	for _, items.failure = range []error{repository.ErrStale, errors.New("the store is away")} {
		for path, body := range map[string]string{
			actionsPath + "/polish":      `{}`,
			reviewsPath:                  `{"verdict": "approved"}`,
			workItemsPath + "/W-1/close": ``,
		} {
			log.Reset()
			request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "https://omnigrex.example"+path, strings.NewReader(body))
			for name, value := range annSigned {
				request.Header.Set(name, value)
			}
			request.Header.Set("Idempotency-Key", "ask-jan-kowalski")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != http.StatusInternalServerError || !strings.Contains(log.String(), "a UI request failed") {
				t.Errorf("POST %s = %d %s with the log %q, want a failure of the store", path, response.Code, response.Body, &log)
			}
			if strings.Contains(log.String()+response.Body.String(), "kowalski") {
				t.Errorf("POST %s has the log %q and answers %s, want no key of the caller", path, &log, response.Body)
			}
		}
	}
}
