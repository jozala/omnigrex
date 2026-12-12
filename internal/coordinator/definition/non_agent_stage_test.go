package definition_test

// Phase-two slice F2e-3a (plan section 3.14, Q29: non-agent Stage kinds,
// evaluation that returns an outcome or not yet decided): the core runs a
// Stage of a kind its provider evaluates, such as the GitHub provider's
// github_checks, without knowing the kind. The Stage says that its provider
// evaluates it, so it runs no Turn and holds no Participant, and what its
// activation's deadline is; the provider decides its outcome.
//
// Expected API, written before it exists:
//
//	// Evaluated reports a Stage of a kind its provider evaluates (a
//	// non-agent Stage): it runs no Turn and holds no Participant.
//	func (Stage) Evaluated() bool
//	// Deadline is the deadline of an evaluated Stage's activation, from its
//	// start, and 0 for an agent Stage.
//	func (Stage) Deadline() time.Duration

import (
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
)

func TestAnEvaluatedStageSaysSoWithItsDeadline(t *testing.T) {
	parsed := mustParse(t, definitionX, withDeadline(t, "    deadline: 15m\n"))
	snapshot, err := parsed.Snapshot("0123456789abcdef0123456789abcdef01234567")
	if err != nil {
		t.Fatal(err)
	}
	restored, err := definition.Restore(snapshot.Hash, snapshot.Canonical)
	if err != nil {
		t.Fatal(err)
	}
	for name, loaded := range map[string]definition.Definition{"parsed": parsed, "restored": restored} {
		ci, found := loaded.Stage("ci")
		if !found || !ci.Evaluated() || ci.Deadline() != 15*time.Minute {
			t.Errorf("%s ci = evaluated %t, deadline %v, want an evaluated Stage with the deadline 15m", name, ci.Evaluated(), ci.Deadline())
		}
		for _, agent := range []string{"development", "review"} {
			stage, found := loaded.Stage(agent)
			if !found || stage.Evaluated() || stage.Deadline() != 0 {
				t.Errorf("%s %s = found %t, evaluated %t, deadline %v, want an agent Stage without a deadline", name, agent, found, stage.Evaluated(), stage.Deadline())
			}
		}
	}
}
