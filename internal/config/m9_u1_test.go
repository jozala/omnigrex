package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/config"
)

// uiSettings are the settings of the UI's listener (M9 slice U1; UI-Q19, Q20)
// with their values in settings.
func uiSettings(settings config.Config) map[string]string {
	return map[string]string{
		"OMNIGREX_UI_ADDR":         settings.UIAddr,
		"OMNIGREX_UI_SINGLE_USER":  settings.UISingleUser,
		"OMNIGREX_UI_USER_HEADER":  settings.UIUserHeader,
		"OMNIGREX_UI_NAME_HEADER":  settings.UINameHeader,
		"OMNIGREX_UI_EMAIL_HEADER": settings.UIEmailHeader,
	}
}

// The listener and the single-user mode are off by default (UI-Q20), the headers
// have Authelia's names by default, and every setting can be changed (UI-Q19).
func TestLoadUISettings(t *testing.T) {
	for name, tc := range map[string]struct{ set, want map[string]string }{
		"by default": {want: map[string]string{
			"OMNIGREX_UI_ADDR": "", "OMNIGREX_UI_SINGLE_USER": "",
			"OMNIGREX_UI_USER_HEADER": "Remote-User", "OMNIGREX_UI_NAME_HEADER": "Remote-Name", "OMNIGREX_UI_EMAIL_HEADER": "Remote-Email",
		}},
		"as set": {
			set: map[string]string{
				"OMNIGREX_UI_ADDR": "127.0.0.1:9002", "OMNIGREX_UI_SINGLE_USER": "sam",
				"OMNIGREX_UI_USER_HEADER": "X-Auth-User", "OMNIGREX_UI_NAME_HEADER": "X-Auth-Name", "OMNIGREX_UI_EMAIL_HEADER": "X-Auth-Email",
			},
			want: map[string]string{
				"OMNIGREX_UI_ADDR": "127.0.0.1:9002", "OMNIGREX_UI_SINGLE_USER": "sam",
				"OMNIGREX_UI_USER_HEADER": "X-Auth-User", "OMNIGREX_UI_NAME_HEADER": "X-Auth-Name", "OMNIGREX_UI_EMAIL_HEADER": "X-Auth-Email",
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			settings, err := config.Load(environment(tc.set))
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			for setting, got := range uiSettings(settings) {
				if got != tc.want[setting] {
					t.Errorf("%s = %q, want %q", setting, got, tc.want[setting])
				}
			}
		})
	}
}

// Every setting is documented and reaches the control plane in both Compose
// deployments.
func TestUISettingsAreDocumentedAndDeployed(t *testing.T) {
	for _, name := range []string{"docs/reference/deployment-configuration.md", ".env.example", "compose.yaml", "deploy/compose.pi.yaml", "deploy/.env.pi.example"} {
		content, err := os.ReadFile(filepath.Join("..", "..", name))
		if err != nil {
			t.Fatal(err)
		}
		for setting := range uiSettings(config.Config{}) {
			if !strings.Contains(string(content), setting) {
				t.Errorf("%s does not name %s", name, setting)
			}
		}
	}
}
