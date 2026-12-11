package githubsettings_test

// Phase-two slice V3 (plan sections 3.10 and 3.11; Q12, Q19): Human Handoff
// is a built-in coordinator state that the GitHub adapter projects
// level-based as a label on the Issue, like COMPLETED. The settings file may
// rename it with labels.human_handoff; the default name
// omnigrex:human-handoff is reserved like omnigrex:completed. Written from
// the plan before the implementation.
//
// Expected API of package internal/provider/github/githubsettings, beside V2's:
//
//	// DefaultHumanHandoffLabel projects an Attempt in Human Handoff on the
//	// Issue unless the settings file renames it (Q12).
//	const DefaultHumanHandoffLabel = "omnigrex:human-handoff"
//	// Settings gains the Human Handoff label.
//	type Settings struct { CompletedLabel, HumanHandoffLabel string }
//
// Builtin(label) also reports the default Human Handoff label, in any case.
// labels.human_handoff follows the rules of labels.completed: a label name
// of 1 to 50 characters that is no other label Omnigrex owns (a binding
// label, a legacy label, or the default COMPLETED label), and the two
// projected labels never name one label, in any case, since a Work Item is
// never COMPLETED and in Human Handoff at once.

import (
	"errors"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/provider/github/githubsettings"
)

func TestTheDefaultHumanHandoffLabel(t *testing.T) {
	if githubsettings.DefaultHumanHandoffLabel != "omnigrex:human-handoff" {
		t.Errorf("DefaultHumanHandoffLabel = %q, want omnigrex:human-handoff", githubsettings.DefaultHumanHandoffLabel)
	}
	if got := githubsettings.Default(); got.HumanHandoffLabel != githubsettings.DefaultHumanHandoffLabel || got.CompletedLabel != githubsettings.DefaultCompletedLabel {
		t.Errorf("Default() = %+v, want the default COMPLETED and Human Handoff labels", got)
	}
	for _, label := range []string{"omnigrex:human-handoff", "Omnigrex:Human-Handoff", "OMNIGREX:HUMAN-HANDOFF"} {
		if !githubsettings.Builtin(label) {
			t.Errorf("Builtin(%s) = false, want the default Human Handoff label reserved", label)
		}
	}
	for _, label := range []string{"omnigrex:human-handoff-review", "work:human-handoff", "omnigrex:needs-human"} {
		if githubsettings.Builtin(label) {
			t.Errorf("Builtin(%s) = true, want a label that only resembles Omnigrex's own", label)
		}
	}
}

func TestParseReadsTheHumanHandoffLabel(t *testing.T) {
	for name, tc := range map[string]struct {
		content            string
		completed, handoff string
	}{
		"renamed":          {"version: 1\nlabels:\n  human_handoff: omnigrex:needs-human\n", githubsettings.DefaultCompletedLabel, "omnigrex:needs-human"},
		"both renamed":     {"version: 1\nlabels:\n  completed: omnigrex:pr-ready\n  human_handoff: omnigrex:needs-human\n", "omnigrex:pr-ready", "omnigrex:needs-human"},
		"no labels":        {"version: 1\n", githubsettings.DefaultCompletedLabel, githubsettings.DefaultHumanHandoffLabel},
		"completed only":   {"version: 1\nlabels:\n  completed: done:shipped\n", "done:shipped", githubsettings.DefaultHumanHandoffLabel},
		"the default name": {"version: 1\nlabels:\n  human_handoff: omnigrex:human-handoff\n", githubsettings.DefaultCompletedLabel, githubsettings.DefaultHumanHandoffLabel},
	} {
		settings, err := githubsettings.Parse([]byte(tc.content))
		if err != nil || settings.CompletedLabel != tc.completed || settings.HumanHandoffLabel != tc.handoff {
			t.Errorf("%s: Parse() = (%+v, %v), want COMPLETED %s and Human Handoff %s", name, settings, err, tc.completed, tc.handoff)
		}
	}
}

func TestParseRejectsAnInvalidHumanHandoffLabel(t *testing.T) {
	for name, content := range map[string]string{
		"empty":                      "version: 1\nlabels:\n  human_handoff: \"\"\n",
		"overlong":                   "version: 1\nlabels:\n  human_handoff: " + strings.Repeat("x", 51) + "\n",
		"not a string":               "version: 1\nlabels:\n  human_handoff: [stop]\n",
		"misspelled":                 "version: 1\nlabels:\n  human-handoff: stop\n",
		"a binding label":            "version: 1\nlabels:\n  human_handoff: omnigrex:workflow:x\n",
		"a legacy label":             "version: 1\nlabels:\n  human_handoff: Omnigrex:Run\n",
		"the default COMPLETED":      "version: 1\nlabels:\n  human_handoff: omnigrex:completed\n",
		"the configured COMPLETED":   "version: 1\nlabels:\n  completed: done:shipped\n  human_handoff: Done:Shipped\n",
		"COMPLETED as handoff label": "version: 1\nlabels:\n  completed: omnigrex:human-handoff\n",
		"COMPLETED as handoff, case": "version: 1\nlabels:\n  completed: Omnigrex:Human-Handoff\n",
	} {
		if _, err := githubsettings.Parse([]byte(content)); !errors.Is(err, githubsettings.ErrInvalid) {
			t.Errorf("%s: Parse() error = %v, want ErrInvalid", name, err)
		}
	}
}
