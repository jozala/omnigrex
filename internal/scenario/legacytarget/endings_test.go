package legacytarget

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/store"
)

// TestStoppedByClosureNeedsOnlyTheStopPath pins the error gates of
// stoppedByClosure: an error that lacks the stopped prompt or the lost
// fence, whatever its message says, or that carries any failure beyond the
// stop path's lines, is no closure stop, decided before any target state is
// read. The target-state gates are covered by closure-mid-activity and the
// TestLegacyFailsTheStep... integration tests of package scenario.
func TestStoppedByClosureNeedsOnlyTheStopPath(t *testing.T) {
	prompt := fmt.Errorf("prompt Agent Turn: %w", scriptedagent.ErrStopped)
	capture := fmt.Errorf("capture stopped Agent Turn workspace: admit terminal workspace capture: %w", store.ErrAgentTurnFenceLost)
	stopPath := errors.Join(prompt, store.ErrAgentTurnFenceLost, capture)
	for _, test := range []struct {
		name string
		err  error
	}{
		{"no error", nil},
		{"the stopped prompt alone", prompt},
		{"the lost fence alone", store.ErrAgentTurnFenceLost},
		{"a crash instead of a stop", errors.Join(fmt.Errorf("prompt Agent Turn: %w", scriptedagent.ErrCrashed), store.ErrAgentTurnFenceLost, capture)},
		{"the stop path's message without its causes", errors.New(stopPath.Error())},
		{"the stop path's message behind an opaque wrapper without its causes", opaque{message: stopPath.Error(), cause: errors.New("unrelated")}},
		{"an extra joined error", errors.Join(prompt, store.ErrAgentTurnFenceLost, capture, errors.New("remove Runtime Process: PROBE cleanup failed"))},
		{"an extra joined error behind an opaque wrapper", opaque{message: errors.Join(stopPath, errors.New("PROBE cleanup failed")).Error(), cause: stopPath}},
		{"another capture failure", errors.Join(prompt, store.ErrAgentTurnFenceLost, fmt.Errorf("capture stopped Agent Turn workspace: %w", errors.New("disk full")))},
		{"a repeated stop-path line", errors.Join(prompt, store.ErrAgentTurnFenceLost, store.ErrAgentTurnFenceLost, capture)},
		{"the fence and capture without the stopped prompt's line", opaque{message: errors.Join(store.ErrAgentTurnFenceLost, capture).Error(), cause: stopPath}},
	} {
		t.Run(test.name, func(t *testing.T) {
			// A target without runtime or database: the gate must decide
			// before reaching either.
			closed, err := (&target{}).stoppedByClosure(t.Context(), test.err)
			if closed || err != nil {
				t.Fatalf("stoppedByClosure(%v) = %v, %v, want false, nil", test.err, closed, err)
			}
		})
	}
}

// TestStoppedByClosureNeedsAClaimedTurn pins the first state gate: with the
// stop causes present, an error for no Turn that the target claimed is no
// closure stop.
func TestStoppedByClosureNeedsAClaimedTurn(t *testing.T) {
	stopPath := opaque{
		message: "prompt Agent Turn: stopped\nagent turn fence lost",
		cause:   errors.Join(scriptedagent.ErrStopped, store.ErrAgentTurnFenceLost),
	}
	closed, err := (&target{}).stoppedByClosure(t.Context(), stopPath)
	if closed || err != nil {
		t.Fatalf("stoppedByClosure() without a claimed Turn = %v, %v, want false, nil", closed, err)
	}
}

// opaque mirrors the execution worker's sanitized launch error: it keeps
// the message and errors.Is of its cause but does not unwrap.
type opaque struct {
	message string
	cause   error
}

func (err opaque) Error() string        { return err.message }
func (err opaque) Is(target error) bool { return errors.Is(err.cause, target) }

func TestOnlyStopPathAcceptsTheStopPathLines(t *testing.T) {
	prompt := fmt.Errorf("prompt Agent Turn: %w", scriptedagent.ErrStopped)
	capture := fmt.Errorf("capture stopped Agent Turn workspace: admit terminal workspace capture: %w", store.ErrAgentTurnFenceLost)
	for _, accepted := range []error{
		errors.Join(prompt, store.ErrAgentTurnFenceLost, capture),
		errors.Join(prompt, store.ErrAgentTurnFenceLost),
		prompt,
	} {
		if !onlyStopPath(accepted.Error()) {
			t.Errorf("onlyStopPath(%q) = false, want the stop path accepted", accepted)
		}
	}
}
