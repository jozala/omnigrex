package config_test

import (
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/config"
)

// The setting of M8 slice S9 (UI-Q13, Q49; M8 plan section 2.8): on or off for
// the whole deployment, on by default. Any other value refuses the start with
// the name of the setting and its two values.
func TestLoadGitHubCollaboration(t *testing.T) {
	const setting = "OMNIGREX_GITHUB_COLLABORATION"
	load := func(value string) config.Config {
		t.Helper()
		settings, err := config.Load(environment(map[string]string{setting: value}))
		if err != nil {
			t.Fatalf("%s=%q: Load() error = %v, want it accepted", setting, value, err)
		}
		return settings
	}
	unset, on, off := load(""), load("on"), load("off")
	if !reflect.DeepEqual(unset, on) {
		t.Errorf("without %s the settings are\n%+v\nwant those of on, the default (UI-Q49)\n%+v", setting, unset, on)
	}
	if reflect.DeepEqual(on, off) {
		t.Errorf("%s=off loads the same settings as on, want it to turn the integration off (UI-Q13)", setting)
	}
	values := regexp.MustCompile(`\bon\b.*\boff\b`)
	for _, value := range []string{"maybe", "false"} {
		_, err := config.Load(environment(map[string]string{setting: value}))
		if err == nil || !strings.Contains(err.Error(), setting) || !values.MatchString(err.Error()) {
			t.Errorf("%s=%q: Load() error = %v, want one that says %s must be on or off", setting, value, err, setting)
		}
	}
}
