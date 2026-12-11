package githubsettings_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/provider/github/githubsettings"
)

func TestParseReadsTheCompletedLabel(t *testing.T) {
	for name, tc := range map[string]struct{ content, want string }{
		"renamed":   {"version: 1\nlabels:\n  completed: done:shipped\n", "done:shipped"},
		"no labels": {"version: 1\n", githubsettings.DefaultCompletedLabel},
		"no rename": {"version: 1\nlabels: {}\n", githubsettings.DefaultCompletedLabel},
	} {
		settings, err := githubsettings.Parse([]byte(tc.content))
		if err != nil || settings.CompletedLabel != tc.want {
			t.Errorf("%s: Parse() = (%+v, %v), want the completed label %s", name, settings, err, tc.want)
		}
	}
}

func TestParseRejectsInvalidSettings(t *testing.T) {
	for name, content := range map[string]string{
		"empty":              "",
		"no version":         "labels:\n  completed: done\n",
		"another version":    "version: 2\n",
		"unknown member":     "version: 1\nlabels:\n  complete: done\n",
		"unknown top level":  "version: 1\nqueue: {}\n",
		"empty label":        "version: 1\nlabels:\n  completed: \"\"\n",
		"overlong label":     "version: 1\nlabels:\n  completed: " + strings.Repeat("x", 51) + "\n",
		"non-string label":   "version: 1\nlabels:\n  completed: [done]\n",
		"two documents":      "version: 1\n---\nversion: 1\n",
		"oversized document": "version: 1\n#" + strings.Repeat("x", githubsettings.MaxFileSize) + "\n",
	} {
		if _, err := githubsettings.Parse([]byte(content)); !errors.Is(err, githubsettings.ErrInvalid) {
			t.Errorf("%s: Parse() error = %v, want ErrInvalid", name, err)
		}
	}
}
