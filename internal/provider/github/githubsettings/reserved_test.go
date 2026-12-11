package githubsettings_test

// Phase-two V2 review fix round 1, test T-C2 (plan section 3.11; Q9, Q19,
// Q28), written before the fix: labels.completed renames only the COMPLETED
// label. It never names another label that Omnigrex owns: a binding label
// omnigrex:workflow:<name> (Q9) or a legacy label omnigrex:run or
// omnigrex:plan, in any case, since GitHub compares label names without
// regard to case. The default name omnigrex:completed stays valid.

import (
	"errors"
	"testing"

	"github.com/jozala/omnigrex/internal/provider/github/githubsettings"
)

func TestParseRejectsACompletedLabelThatIsAnotherBuiltinLabel(t *testing.T) {
	for _, label := range []string{
		"omnigrex:workflow:x", "omnigrex:workflow:review", "Omnigrex:Workflow:x",
		"omnigrex:run", "OMNIGREX:RUN", "omnigrex:plan", "Omnigrex:Plan",
	} {
		content := "version: 1\nlabels:\n  completed: " + label + "\n"
		if _, err := githubsettings.Parse([]byte(content)); !errors.Is(err, githubsettings.ErrInvalid) {
			t.Errorf("labels.completed %s: Parse() error = %v, want ErrInvalid", label, err)
		}
	}
}

func TestParseAcceptsTheDefaultCompletedLabelByName(t *testing.T) {
	settings, err := githubsettings.Parse([]byte("version: 1\nlabels:\n  completed: omnigrex:completed\n"))
	if err != nil || settings.CompletedLabel != githubsettings.DefaultCompletedLabel {
		t.Errorf("Parse() = (%+v, %v), want the default completed label", settings, err)
	}
}
