package definition_test

// Phase-two slice V4: the accessors of the github_checks Stage members,
// which the coordinator reads to evaluate the checks (Q10). The vocabulary
// is v4_test.go's.
//
// Expected API of package internal/coordinator/definition, beside V3's:
//
//	// Kind is the Stage kind: agent, or github_checks (section 6.5).
//	func (Stage) Kind() string
//
// and of the GitHub provider, internal/provider/github, which owns the
// github_checks Stage kind and its settings (F2e, Q30):
//
//	// Checks is the check selection of a github_checks Stage, the zero
//	// value for an agent Stage.
//	func Checks(definition.Stage) CheckSelection
//	// Required selects the checks the base branch requires; otherwise
//	// Checks lists the explicit selectors in Definition order.
//	type CheckSelection struct {
//		Required bool
//		Checks   []CheckSelector
//	}
//	// CheckSelector names a check run or commit status context; Source is
//	// "check", "status", or "" for either, and AppID is 0 for any App.
//	type CheckSelector struct {
//		Name, Source string
//		AppID        int64
//	}
//	// Deadline is the github_checks Stage's deadline, 0 for an agent Stage.
//	func Deadline(definition.Stage) time.Duration

import (
	"slices"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
)

func TestStageKindsAndChecksConfiguration(t *testing.T) {
	parsed := mustParse(t, definitionX, ciGate)
	ci, _ := parsed.Stage("ci")
	development, _ := parsed.Stage("development")
	if ci.Kind() != "github_checks" || development.Kind() != "agent" {
		t.Errorf("kinds = ci %q, development %q, want github_checks and agent", ci.Kind(), development.Kind())
	}
	if got := githubprovider.Checks(ci); !got.Required || len(got.Checks) != 0 {
		t.Errorf("ci Checks() = %+v, want the required checks", got)
	}
	if got := githubprovider.Deadline(ci); got != 60*time.Minute {
		t.Errorf("ci Deadline() = %v, want 60m", got)
	}
	if got := githubprovider.Checks(development); got.Required || got.Checks != nil {
		t.Errorf("development Checks() = %+v, want none", got)
	}
	if got := githubprovider.Deadline(development); got != 0 {
		t.Errorf("development Deadline() = %v, want none", got)
	}

	explicit := mustParse(t, definitionX, withSelection(t, "    checks:\n      - name: build\n      - { name: lint, source: status }\n      - { name: build, source: check, app_id: 15368 }\n"))
	ci, _ = explicit.Stage("ci")
	want := []githubprovider.CheckSelector{
		{Name: "build"},
		{Name: "lint", Source: "status"},
		{Name: "build", Source: "check", AppID: 15368},
	}
	if got := githubprovider.Checks(ci); got.Required || !slices.Equal(got.Checks, want) {
		t.Errorf("explicit Checks() = %+v, want %+v in Definition order", got, want)
	}
	for deadline, want := range map[string]time.Duration{"1s": time.Second, "2h": 2 * time.Hour, "1h30m": 90 * time.Minute} {
		parsed := mustParse(t, definitionX, withDeadline(t, "    deadline: "+deadline+"\n"))
		if ci, _ := parsed.Stage("ci"); githubprovider.Deadline(ci) != want {
			t.Errorf("deadline %s: Deadline() = %v, want %v", deadline, githubprovider.Deadline(ci), want)
		}
	}
}

// The restored snapshot of an in-flight Attempt keeps the selection and the
// deadline it was loaded with (Q8).
func TestRestoreKeepsTheChecksConfiguration(t *testing.T) {
	parsed := mustParse(t, definitionX, withDeadline(t, "    deadline: 15m\n"))
	snapshot, err := parsed.Snapshot("0123456789abcdef0123456789abcdef01234567")
	if err != nil {
		t.Fatal(err)
	}
	restored, err := definition.Restore(snapshot.Hash, snapshot.Canonical)
	if err != nil {
		t.Fatal(err)
	}
	ci, found := restored.Stage("ci")
	if !found || ci.Kind() != "github_checks" || !githubprovider.Checks(ci).Required || githubprovider.Deadline(ci) != 15*time.Minute {
		t.Errorf("restored ci = kind %q checks %+v deadline %v, want github_checks, required, 15m", ci.Kind(), githubprovider.Checks(ci), githubprovider.Deadline(ci))
	}
}
