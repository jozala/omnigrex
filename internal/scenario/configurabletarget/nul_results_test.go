package configurabletarget_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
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
			var expected any
			path := fmt.Sprintf("/repos/%s/%s/issues/%d", scenario.Owner, scenario.Repository, issue)
			var before int
			// Observe the controlled source independently before either MCP call.
			observeSource := scriptedagent.Hook(func(ctx context.Context) error {
				client, err := githubapi.NewAPIClient(nil, run.GitHub().URL())
				if err != nil {
					return err
				}
				app, _ := run.GitHub().App(scenario.DeveloperApp)
				token, err := client.CreateInstallationToken(ctx, run.GitHub().AppJWT(scenario.DeveloperApp), app.InstallationID)
				if err != nil {
					return err
				}
				source, err := client.GetIssue(ctx, token.Token, scenario.Owner, scenario.Repository, issue)
				if err != nil {
					return err
				}
				if source.Body != body {
					return fmt.Errorf("source body = %q", source.Body)
				}
				source.Body = sanitized
				raw, err := json.Marshal(source)
				if err != nil {
					return err
				}
				expected = decodeNULValue(t, raw)
				before = getReads(run)[path]
				return nil
			})
			verifyReexecution := scriptedagent.Hook(func(context.Context) error {
				if got := getReads(run)[path] - before; got != 2 {
					return fmt.Errorf("Issue read executions = %d, want 2", got)
				}
				return nil
			})
			run.Script(baseline.Developer, observeSource,
				scriptedagent.Read("get_issue", map[string]any{}), scriptedagent.Retry(), verifyReexecution,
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
				if call.Tool == "get_issue" {
					agents = append(agents, decodeNULValue(t, []byte(run.AgentResults()[i])))
				}
			}
			var recorded []any
			for _, r := range target.reads(t) {
				if r.ToolName != "get_issue" {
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
				if !reflect.DeepEqual(agents[i], expected) || !reflect.DeepEqual(recorded[i], expected) {
					t.Fatalf("invocation %d agent %#v and stored %#v, want %#v", i, agents[i], recorded[i], expected)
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
