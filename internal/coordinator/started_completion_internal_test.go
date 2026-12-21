package coordinator

import (
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
)

// M7 S1 fix round 3: the effect worker looks for unbound Started Work
// Items at most once a minute, unless a consumed Turn result expedites the
// next look, which then runs at once.
func TestStartCompletionLooksOnceAMinuteUnlessExpedited(t *testing.T) {
	completion := &startCompletion{}
	start := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	for _, look := range []struct {
		after     time.Duration
		expedited bool
		due       bool
	}{
		{after: 0, due: true},
		{after: time.Second},
		{after: startCompletionInterval - time.Nanosecond},
		{after: startCompletionInterval, due: true},
		{after: startCompletionInterval + time.Second, expedited: true, due: true},
		{after: startCompletionInterval + 2*time.Second},
		{after: 2*startCompletionInterval + time.Second, due: true},
	} {
		if look.expedited {
			completion.expedite()
		}
		if due := completion.due(start.Add(look.after)); due != look.due {
			t.Errorf("due() %s after the first look, expedited %t = %t, want %t", look.after, look.expedited, due, look.due)
		}
	}
}

// M7 S1 fix round 5: a lookup that misses a reserved key counts toward its
// retirement only with an earlier miss since the same latest call, so a
// miss before a call again never counts, even when the effect worker kept
// it, as it does while more links wait than one run reads.
func TestStartCompletionCountsMissesSinceTheLatestCall(t *testing.T) {
	completion := &startCompletion{missed: map[string]time.Time{}}
	reserved := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	link := repository.StartedWorkItem{Source: "source-1", Key: "S1", Reserved: reserved, Called: reserved}
	calledAgain := link
	calledAgain.Called = reserved.Add(3 * time.Hour)
	for index, look := range []struct {
		link  repository.StartedWorkItem
		again bool
	}{
		{link: link},
		{link: calledAgain},
		{link: calledAgain, again: true},
	} {
		if again := completion.miss(look.link); again != look.again {
			t.Errorf("miss %d of the link called at %s = %t, want %t", index+1, look.link.Called, again, look.again)
		}
	}
}
