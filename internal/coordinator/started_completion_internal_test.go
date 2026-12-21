package coordinator

import (
	"testing"
	"time"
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
