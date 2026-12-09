package scriptedagent_test

import (
	"testing"

	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

func TestQueueAcceptsOnlyScriptsEndingWithTheirOnlyFinish(t *testing.T) {
	finish := scriptedagent.Finish("done", "Finished.")
	comment := scriptedagent.Comment("Hello.")
	for name, tc := range map[string]struct {
		profile string
		intents []scriptedagent.Intent
		valid   bool
	}{
		"finish only":         {"developer", []scriptedagent.Intent{finish}, true},
		"calls then finish":   {"developer", []scriptedagent.Intent{comment, scriptedagent.OpenChangeProposal("Title", "Body"), finish}, true},
		"declare then finish": {"developer", []scriptedagent.Intent{scriptedagent.Declare("done", "Declared early."), comment, finish}, true},
		"declare only":        {"developer", []scriptedagent.Intent{scriptedagent.Declare("done", "Declared early.")}, false},
		"ask then finish":     {"developer", []scriptedagent.Intent{scriptedagent.Ask("colour", "Which colour?"), scriptedagent.AssessInputUncertain("Unclear."), finish}, true},
		"ask only":            {"developer", []scriptedagent.Intent{scriptedagent.Ask("colour", "Which colour?")}, false},
		"no profile":          {"", []scriptedagent.Intent{finish}, false},
		"no intents":          {"developer", nil, false},
		"no finish":           {"developer", []scriptedagent.Intent{comment}, false},
		"finish before calls": {"developer", []scriptedagent.Intent{finish, comment, finish}, false},
		"unknown kind":        {"developer", []scriptedagent.Intent{{Kind: "dance"}, finish}, false},
		"outlast stop first":  {"developer", []scriptedagent.Intent{scriptedagent.OutlastStop(), comment, finish}, true},
		"outlast stop later":  {"developer", []scriptedagent.Intent{comment, scriptedagent.OutlastStop(), finish}, false},
		"outlast stop only":   {"developer", []scriptedagent.Intent{scriptedagent.OutlastStop()}, false},
	} {
		err := scriptedagent.New().Queue(tc.profile, tc.intents)
		if (err == nil) != tc.valid {
			t.Errorf("%s: Queue() error = %v, want valid %t", name, err, tc.valid)
		}
	}
}
