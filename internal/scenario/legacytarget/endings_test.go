package legacytarget

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/store"
)

// TestStoppedByClosureAcceptsOnlyTheExactStopPath pins the execution worker
// errors that a live Turn stopped by the legacy closure may end with: only
// the exact stop-path combination is a scripted ending, and any other
// joined error still fails the Step.
func TestStoppedByClosureAcceptsOnlyTheExactStopPath(t *testing.T) {
	prompt := fmt.Errorf("prompt Agent Turn: %w", scriptedagent.ErrStopped)
	capture := fmt.Errorf("capture stopped Agent Turn workspace: admit terminal workspace capture: %w", store.ErrAgentTurnFenceLost)
	for _, test := range []struct {
		name string
		err  error
		want bool
	}{
		{"the stop path", errors.Join(prompt, store.ErrAgentTurnFenceLost, capture), true},
		{"the stop path behind an opaque sanitizing wrapper", opaque{errors.Join(prompt, store.ErrAgentTurnFenceLost, capture)}, true},
		{"no error", nil, false},
		{"the stopped prompt alone", prompt, false},
		{"an extra joined error", errors.Join(prompt, store.ErrAgentTurnFenceLost, capture, errors.New("remove Runtime Process")), false},
		{"another capture failure", errors.Join(prompt, store.ErrAgentTurnFenceLost, fmt.Errorf("capture stopped Agent Turn workspace: %w", errors.New("disk full"))), false},
		{"a crash instead of a stop", errors.Join(fmt.Errorf("prompt Agent Turn: %w", scriptedagent.ErrCrashed), store.ErrAgentTurnFenceLost, capture), false},
		{"the message without the stopped cause", errors.New(errors.Join(prompt, store.ErrAgentTurnFenceLost, capture).Error()), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := stoppedByClosure(test.err); got != test.want {
				t.Fatalf("stoppedByClosure(%v) = %v, want %v", test.err, got, test.want)
			}
		})
	}
}

// opaque mirrors the execution worker's sanitized launch error: it keeps
// the message and errors.Is of its cause but does not unwrap.
type opaque struct{ cause error }

func (err opaque) Error() string        { return err.cause.Error() }
func (err opaque) Is(target error) bool { return errors.Is(err.cause, target) }
