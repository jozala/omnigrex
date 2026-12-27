package coordinator

import (
	"context"
	"errors"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/integration"
)

type outage struct{ error }

func (outage) Transient() bool { return true }

// During an outage each read may wait for its timeout. A person waits for one of
// them, whatever the rules read. A failure that lasts comes at once, and may concern
// only what was read.
func TestOneReadWaitsForACodeHostThatIsAway(t *testing.T) {
	gone := errors.New("gone")
	for err, want := range map[error]int{outage{errors.New("timed out")}: 1, gone: 3} {
		opened := 0
		reads := &codeHostReads{open: func() (integration.Reads, error) {
			opened++
			return nil, err
		}}
		for range 3 {
			_, failure := reads.Open(context.Background())
			if reason, failed := unread(failure, "which this needs"); !failed || reason == "" || !errors.Is(failure, err) {
				t.Errorf("a read after %v = %v with the reason %q, want a failure of the Code Host", err, failure, reason)
			}
		}
		if opened != want {
			t.Errorf("three reads tried %d times after %v, want %d", opened, err, want)
		}
	}
	if reason, failed := unread(gone, "which this needs"); failed {
		t.Errorf("a failure of Omnigrex is told as %q, want it kept apart from those of the Code Host", reason)
	}
}
