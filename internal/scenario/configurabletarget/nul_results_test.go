package configurabletarget_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

type nulReadTarget struct {
	target readableTarget
	reads  func(*testing.T) []mcp.ReadEvidence
}

var nulReadTargets = map[string]func(*testing.T) nulReadTarget{
	"memory": func(t *testing.T) nulReadTarget {
		var built scenario.Target
		return nulReadTarget{
			target: func(t *testing.T, intake *configurabletarget.Intake) (scenario.TargetFactory, workItemReader) {
				factory, read := readableTargets["memory"](t, intake)
				return func(env scenario.Environment) (scenario.Target, error) {
					var err error
					built, err = factory(env)
					return built, err
				}, read
			},
			reads: func(t *testing.T) []mcp.ReadEvidence {
				t.Helper()
				return built.(interface{ Reads() []mcp.ReadEvidence }).Reads()
			},
		}
	},
}

func TestReadResultsWithNULMatchLedgerAndAgentOnEveryStore(t *testing.T) {
	t.Parallel()
	for name, newTarget := range nulReadTargets {
		t.Run(name, func(t *testing.T) {
			target := newTarget(t)
			run, maintainer, issue, read := readableRun(t, target.target, workflowFile(walkingSkeleton))
			const body = "a\x00b\x00 雪\n\t \\u0000\x00"
			const sanitized = "ab 雪\n\t \\u0000"
			run.EditIssueBody(maintainer, issue, body)
			// Observe the controlled source independently: GitHub holds the
			// NUL characters, before the first MCP call as before the second,
			// whose execution reads the description edited in between.
			observeSource := func(want string) scriptedagent.Intent {
				return scriptedagent.Hook(func(context.Context) error {
					if got := issueBody(t, run); got != want {
						return fmt.Errorf("source body = %q, want %q", got, want)
					}
					return nil
				})
			}
			run.Script(baseline.Developer, observeSource(body),
				scriptedagent.Read("get_work_item", nil),
				meanwhile(run, func() { run.EditIssueBody(maintainer, issue, body+" again") }), observeSource(body+" again"),
				scriptedagent.Read("get_work_item", nil),
				scriptedagent.OpenChangeProposal("Add a greeting", "Adds the greeting."),
				scriptedagent.Finish(baseline.OutcomePublished, "Added the greeting."))
			run.AddLabel(maintainer, issue, bindingLabelX)
			run.Step()
			settle(run)
			var agents []any
			for i, call := range run.AgentCalls() {
				if call.Status != "succeeded" {
					t.Fatalf("call %s failed: %s", call.Tool, run.AgentResults()[i])
				}
				if call.Tool == "get_work_item" {
					agents = append(agents, decodeNULValue(t, []byte(run.AgentResults()[i])))
				}
			}
			var recorded []any
			for _, r := range target.reads(t) {
				if r.ToolName != "get_work_item" {
					continue
				}
				if !reflect.DeepEqual(decodeNULValue(t, r.Request), map[string]any{}) {
					t.Fatalf("unexpected read request: %s", r.Request)
				}
				if r.LastError != "" {
					t.Fatalf("read failed: %+v", r)
				}
				recorded = append(recorded, decodeNULValue(t, r.Result))
			}
			if len(agents) != 2 || len(recorded) != 2 {
				t.Fatalf("agent results=%d recorded reads=%d, want two", len(agents), len(recorded))
			}
			for i := range agents {
				if !reflect.DeepEqual(agents[i], recorded[i]) {
					t.Fatalf("invocation %d agent %#v != stored %#v", i, agents[i], recorded[i])
				}
				expected := []string{sanitized, sanitized + " again"}[i]
				if got := agents[i].(map[string]any)["description"]; got != expected {
					t.Fatalf("invocation %d description %#v, want %#v", i, got, expected)
				}
			}
			item := mustRead(t, read)
			if len(item.Attempts) != 1 || len(item.Attempts[0].Activations) != 1 || item.Attempts[0].Activations[0].OutcomeSummary != "Added the greeting." {
				t.Fatalf("Stage did not finish normally: %+v", item)
			}
		})
	}
}

func decodeNULValue(t *testing.T, raw []byte) any {
	t.Helper()
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var value any
	if err := d.Decode(&value); err != nil {
		t.Fatal(err)
	}
	return value
}
