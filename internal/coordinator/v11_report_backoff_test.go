package coordinator_test

// Slice V11 nit pass (integrity N4): a safety report that keeps failing is
// tried again like an effect, after firstEffectRetry and twice as long
// after every further failed try, so a failing GitHub sees ever fewer
// tries rather than its whole budget at once.

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/scenario/fakegithub"
	"github.com/jozala/omnigrex/internal/turnexecution"
)

func TestAFailingSafetyReportBacksOffLikeAnEffect(t *testing.T) {
	h := newHarness(t)
	clock := &testClock{at: time.Now()}
	h.config.Core.Now = clock.now
	exhaustions := h.withExhaustions()
	issue := h.openIssue()
	request := h.bind(issue)
	hits := h.github.InjectFault(fakegithub.Fault{
		Method: http.MethodPost, Path: fmt.Sprintf("/repos/acme/widgets/issues/%d/comments", issue), Body: "safety-report-",
		Status: http.StatusBadGateway, Times: -1,
	})
	job := turnexecution.ExhaustedJob{
		ID: "6a1e0000-0000-4000-8000-000000000003", Kind: turnexecution.ExhaustedResultDelivery,
		RequestID: request.ID, Diagnostic: "the consumer's database is unavailable",
	}
	exhaustions.notify(job)

	// The clock moves a minute at a time and every due notice is handled at
	// once, so the tries happen exactly on the schedule.
	var tries []time.Time
	for range 6 * 60 {
		for handled := 0; ; handled++ {
			if handled == 10 {
				t.Fatal("ReportExhaustions never ran out of due notices")
			}
			before := hits()
			reported, err := h.coordinator.ReportExhaustions(context.Background())
			if err != nil {
				t.Fatalf("ReportExhaustions() error = %v", err)
			}
			if hits() > before {
				tries = append(tries, clock.now())
			}
			if !reported {
				break
			}
		}
		clock.advance(time.Minute)
	}

	if len(tries) < 4 {
		t.Fatalf("tries of the failing safety report = %d, want it retried with backoff", len(tries))
	}
	var gaps []time.Duration
	for index := 1; index < len(tries); index++ {
		gaps = append(gaps, tries[index].Sub(tries[index-1]))
	}
	if gaps[0] < time.Minute || gaps[0] > 2*time.Minute {
		t.Errorf("delay before the first retry = %s, want about a minute (gaps %v)", gaps[0], gaps)
	}
	for index := 1; index < len(gaps); index++ {
		if gaps[index] < 2*gaps[index-1] {
			t.Errorf("delay before retry %d = %s after %s, want it doubled for every further try (gaps %v)", index+1, gaps[index], gaps[index-1], gaps)
		}
	}
	if comments := h.developerComments(issue); len(comments) != 0 {
		t.Errorf("comments = %q, want no report published", comments)
	}
}
