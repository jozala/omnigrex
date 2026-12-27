package doctor

import (
	"errors"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/config"
)

// With the UI off, an address of it makes Omnigrex write links on GitHub that lead
// nowhere, also while people work on GitHub as intended (UI-Q43).
func TestDoctorReportsAnAddressOfAUIThatIsOff(t *testing.T) {
	err := (&productionState{settings: config.Config{UIURL: "https://omnigrex.example"}}).checkUI(t.Context())
	var notice Notice
	if !errors.As(err, &notice) || !strings.Contains(string(notice), "OMNIGREX_UI_URL") || !strings.Contains(string(notice), "OMNIGREX_UI_ADDR") {
		t.Errorf("the ui check = %v, want a notice of both settings", err)
	}
}

// doctor runs the check of the UI among its others.
func TestDoctorRunsTheCheckOfTheUI(t *testing.T) {
	state := &productionState{settings: config.Config{UIURL: "https://omnigrex.example"}}
	var notice Notice
	for _, check := range state.checks() {
		if check.Name == "ui" {
			errors.As(check.Run(t.Context()), &notice)
		}
	}
	if notice == "" {
		t.Error("doctor runs no check named ui that tells what the UI lacks")
	}
}
