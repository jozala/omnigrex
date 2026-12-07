package legacytarget

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
	"github.com/jozala/omnigrex/internal/store"
)

var (
	stoppedPrompt  = fmt.Errorf("prompt Agent Turn: %w", scriptedagent.ErrStopped)
	refusedCapture = fmt.Errorf("capture stopped Agent Turn workspace: admit terminal workspace capture: %w", store.ErrAgentTurnFenceLost)
	stopPath       = errors.Join(stoppedPrompt, store.ErrAgentTurnFenceLost, refusedCapture)
)

// stateGate stands in for the scripted runtime behind the state gates of
// stoppedByClosure and records whether a case reached them. It reports no
// stop of the target's own, so a case that reaches it is rejected there and
// never reads the database.
type stateGate struct{ reached bool }

func (gate *stateGate) StoppedByTarget(string) bool {
	gate.reached = true
	return false
}

// TestStoppedByClosureNeedsOnlyTheStopPath pins the error gates of
// stoppedByClosure on a target with a claimed Turn: an error that lacks the
// stopped prompt or the lost fence, whatever its message says, or that
// carries any failure beyond the stop path's lines, is rejected before the
// state gates. The stop path itself passes the error gates and reaches
// them. The state gates are covered by closure-mid-activity and the
// TestLegacyFailsTheStep... integration tests of package scenario.
func TestStoppedByClosureNeedsOnlyTheStopPath(t *testing.T) {
	for _, test := range []struct {
		name string
		err  error
		// passes is whether err passes the error gates.
		passes bool
	}{
		{"the stop path", stopPath, true},
		{"the stop path behind an opaque sanitizing wrapper", opaque{message: stopPath.Error(), cause: stopPath}, true},
		{"no error", nil, false},
		{"without ErrStopped", opaque{message: stopPath.Error(), cause: store.ErrAgentTurnFenceLost}, false},
		{"without the lost fence", opaque{message: stopPath.Error(), cause: scriptedagent.ErrStopped}, false},
		{"a crash instead of a stop", errors.Join(fmt.Errorf("prompt Agent Turn: %w", scriptedagent.ErrCrashed), store.ErrAgentTurnFenceLost, refusedCapture), false},
		{"the stop path's message without its causes", errors.New(stopPath.Error()), false},
		{"an extra joined error", errors.Join(stopPath, errors.New("remove Runtime Process: PROBE cleanup failed")), false},
		{"an extra joined error behind an opaque wrapper", opaque{message: errors.Join(stopPath, errors.New("PROBE cleanup failed")).Error(), cause: stopPath}, false},
		{"another capture failure", errors.Join(stoppedPrompt, store.ErrAgentTurnFenceLost, fmt.Errorf("capture stopped Agent Turn workspace: %w", errors.New("disk full"))), false},
		{"a repeated stop-path line", errors.Join(stoppedPrompt, store.ErrAgentTurnFenceLost, store.ErrAgentTurnFenceLost, refusedCapture), false},
		{"the fence and capture without the stopped prompt's line", opaque{message: errors.Join(store.ErrAgentTurnFenceLost, refusedCapture).Error(), cause: stopPath}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			gate := &stateGate{}
			closed, err := (&target{claimed: "turn-1", stops: gate}).stoppedByClosure(t.Context(), test.err)
			if closed || err != nil {
				t.Fatalf("stoppedByClosure(%v) = %v, %v, want false, nil", test.err, closed, err)
			}
			if gate.reached != test.passes {
				t.Fatalf("stoppedByClosure(%v) reached the state gates = %v, want %v", test.err, gate.reached, test.passes)
			}
		})
	}
}

// TestStoppedByClosureNeedsAClaimedTurn pins the claimed gate: the real
// stop path of no Turn that the target claimed is no closure stop, and is
// rejected before the runtime's stop record is read.
func TestStoppedByClosureNeedsAClaimedTurn(t *testing.T) {
	gate := &stateGate{}
	closed, err := (&target{stops: gate}).stoppedByClosure(t.Context(), opaque{message: stopPath.Error(), cause: stopPath})
	if closed || err != nil {
		t.Fatalf("stoppedByClosure() without a claimed Turn = %v, %v, want false, nil", closed, err)
	}
	if gate.reached {
		t.Fatal("stoppedByClosure() without a claimed Turn read the runtime's stop record, want the claimed gate to reject it first")
	}
}

func TestOnlyStopPathAcceptsOnlyTheStopPathLines(t *testing.T) {
	for _, test := range []struct {
		name string
		err  error
		want bool
	}{
		{"the stop path", stopPath, true},
		{"the stopped prompt and the lost fence", errors.Join(stoppedPrompt, store.ErrAgentTurnFenceLost), true},
		{"the stopped prompt alone", stoppedPrompt, true},
		{"an extra line", errors.Join(stopPath, errors.New("PROBE cleanup failed")), false},
		{"an extra line first", errors.Join(errors.New("PROBE cleanup failed"), stopPath), false},
		{"another capture failure", errors.Join(stoppedPrompt, fmt.Errorf("capture stopped Agent Turn workspace: %w", errors.New("disk full"))), false},
		{"a repeated line", errors.Join(stoppedPrompt, stoppedPrompt), false},
		{"no stopped prompt's line", errors.Join(store.ErrAgentTurnFenceLost, refusedCapture), false},
		{"an empty message", errors.New(""), false},
		{"a stop-path line with a suffix", errors.New(stoppedPrompt.Error() + ": PROBE cleanup failed"), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := onlyStopPath(test.err.Error()); got != test.want {
				t.Fatalf("onlyStopPath(%q) = %v, want %v", test.err, got, test.want)
			}
		})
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
