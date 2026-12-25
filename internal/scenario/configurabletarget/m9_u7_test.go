package configurabletarget_test

// M9 slice U7 "Usage and cost" (M9 plan sections 2.6 and 4.1; design record
// UI-Q23, Q34, Q42, Q46; decisions 0039 and 0112). The scenarios run on every
// target (memory, and postgres in the integration tier), script the model calls
// that the agent runtime observes, and read Omnigrex through the API alone. They
// are written from the plan and the record before the implementation.
// agent/pi/usage_test.go covers what the runner reports of Pi's events, and
// ui/browser/usage.spec.ts what the pages show.
//
// The reading of the record that they take:
//
//   - A cost is a decimal number that is summed exactly, whatever Pi's floating
//     point numbers look like. How a page rounds it is the page's matter.
//   - A model without a price has tokens and no cost. In a sum with other models
//     the cost is that of the others, and the model stands beside it without one.
//   - Every finished call counts, also one of a Turn whose work was no longer
//     wanted, because it was made and paid for.
//   - A Stage is summed by its name over all Attempts and Workflows of the Work
//     Item.
//   - A Work Item none of whose Turns reported anything, such as one from before
//     the slice, has no usage, which is not a usage of zero.

import (
	"cmp"
	"math/big"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/runtime/agentevent"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

const usagePath = "/api/usage"

// The models of the scenarios: two with a price, and one without.
const (
	solModel   = "openai/gpt-6.1-sol"
	sparkModel = "opencode-go/muse-spark-1.3-contributor"
	localModel = "local/small"
)

// tokens are the four counts of a usage.
type tokens struct {
	Input      int `json:"input_tokens"`
	Output     int `json:"output_tokens"`
	CacheRead  int `json:"cache_read_tokens"`
	CacheWrite int `json:"cache_write_tokens"`
}

// modelUsage is what the calls of one model used, as the API returns it. Without
// a cost the model has no price.
type modelUsage struct {
	Model string `json:"model"`
	tokens
	Cost string `json:"cost"`
}

// shownUsage is a usage as the API returns it.
type shownUsage struct {
	tokens
	Cost   string       `json:"cost"`
	Models []modelUsage `json:"models"`
}

// stageUsage is the usage of one Stage on the page of a Work Item.
type stageUsage struct {
	Stage string     `json:"stage"`
	Usage shownUsage `json:"usage"`
}

// finished is a finished call of model, which used what tokens say and cost
// what cost says, "" for a model without a price.
func finished(call, model, cost string, used tokens) scriptedagent.Intent {
	return scriptedagent.ModelCall(agentevent.ModelUsage{
		Call: call, Model: model, CostUSD: cost, InputTokens: uint64(used.Input), OutputTokens: uint64(used.Output),
		CacheReadTokens: uint64(used.CacheRead), CacheWriteTokens: uint64(used.CacheWrite),
	})
}

// ofOneModel is the usage of calls of model alone.
func ofOneModel(model, cost string, used tokens) shownUsage {
	return shownUsage{tokens: used, Cost: cost, Models: []modelUsage{{Model: model, tokens: used, Cost: cost}}}
}

var decimalNumber = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)

// sameAmount tells whether got is a decimal number and exactly the amount want,
// however many zeros it ends with. "" is no amount.
func sameAmount(got, want string) bool {
	if got == "" || want == "" {
		return got == want
	}
	amount, valid := new(big.Rat).SetString(got)
	expected, _ := new(big.Rat).SetString(want)
	return valid && decimalNumber.MatchString(got) && amount.Cmp(expected) == 0
}

// wantUsage checks that what used is want, with its models in any order.
func (run *pageRun) wantUsage(what string, got *shownUsage, want shownUsage) {
	run.t.Helper()
	if got == nil {
		run.t.Errorf("%s has no usage, want %+v (UI-Q34)", what, want)
		return
	}
	byModel := func(left, right modelUsage) int { return cmp.Compare(left.Model, right.Model) }
	models, wanted := slices.SortedFunc(slices.Values(got.Models), byModel), slices.SortedFunc(slices.Values(want.Models), byModel)
	same := slices.EqualFunc(models, wanted, func(got, want modelUsage) bool {
		return got.Model == want.Model && got.tokens == want.tokens && sameAmount(got.Cost, want.Cost)
	})
	if got.tokens != want.tokens || !sameAmount(got.Cost, want.Cost) || !same {
		run.t.Errorf("%s used\n%+v\nwant\n%+v\n(UI-Q34)", what, *got, want)
	}
}

// usageOf reads the usage of the Work Item reference and of its Stages from its
// page, and checks that the overview, where it is listed in state, tells the same
// of it. It reports whether the API served both.
func (run *pageRun) usageOf(reference, state string) (*shownUsage, []stageUsage, bool) {
	run.t.Helper()
	var page struct {
		WorkItem struct {
			Usage *shownUsage `json:"usage"`
		} `json:"work_item"`
		StageUsage []stageUsage `json:"stage_usage"`
	}
	var list struct {
		WorkItems []struct {
			Reference string      `json:"reference"`
			Usage     *shownUsage `json:"usage"`
		} `json:"work_items"`
	}
	if !run.read(proxied, workItemsPath+"/"+reference, annSigned, &page) || !run.read(proxied, workItemsPath+"?state="+state, annSigned, &list) {
		return nil, nil, false
	}
	listed := false
	for _, row := range list.WorkItems {
		if row.Reference != reference {
			continue
		}
		listed = true
		if row.Usage != nil && page.WorkItem.Usage != nil {
			run.wantUsage("the row of "+reference+" in the overview", row.Usage, *page.WorkItem.Usage)
		} else if row.Usage != page.WorkItem.Usage {
			run.t.Errorf("the overview tells the usage %+v of %s, and its page %+v, want the same (UI-Q23)", row.Usage, reference, page.WorkItem.Usage)
		}
	}
	if !listed {
		run.t.Fatalf("the overview does not list %s as %s", reference, state)
	}
	return page.WorkItem.Usage, page.StageUsage, true
}

// wantItemUsage checks what the Work Item reference, which is in state, used in
// all, and in each of its Stages.
func (run *pageRun) wantItemUsage(reference, state string, total shownUsage, stages map[string]shownUsage) {
	run.t.Helper()
	used, byStage, served := run.usageOf(reference, state)
	if !served {
		return
	}
	run.wantUsage(reference, used, total)
	told := map[string]*shownUsage{}
	for _, stage := range byStage {
		if _, wanted := stages[stage.Stage]; !wanted || told[stage.Stage] != nil {
			run.t.Errorf("the page of %s tells the usage of the Stage %s, want one for each Stage that used something", reference, stage.Stage)
		}
		told[stage.Stage] = &stage.Usage
	}
	for stage, want := range stages {
		run.wantUsage("the Stage "+stage+" of "+reference, told[stage], want)
	}
}

// audits are the files of the audit, whose one Stage is look.
func audits() map[string]string {
	return map[string]string{".omnigrex/workflows/audit.yaml": strings.Replace(overviewAudit, "version: 1\n", "version: 1\n"+startedByHuman, 1)}
}

// turn-usage-stored (UI-Q34; decision 0112): one Turn makes three calls of a model
// with a price, the last of which is a summary, and one of a model without a
// price. Omnigrex stores their sum by model: every token once, and a cost with
// all of its digits, which floating point numbers would lose. The model without a
// price has tokens and no cost. An event that is read again adds nothing.
func TestTurnUsageStored(t *testing.T) {
	t.Parallel()
	pageScenario(t, "turn-usage-stored", audits(), func(t *testing.T, run *pageRun) {
		run.create()
		again := finished("call-2", solModel, "0.2", tokens{Input: 90, Output: 25, CacheRead: 1100, CacheWrite: 60})
		run.Script(baseline.Developer,
			finished("call-1", solModel, "0.1", tokens{Input: 1200, Output: 340}), again, again,
			finished("call-3", solModel, "0.00042699999999999997", tokens{Input: 2100, Output: 310}),
			finished("call-4", localModel, "", tokens{Input: 700, Output: 80}),
			scriptedagent.Finish("noted", "Looked at it."))
		run.acts(configurabletarget.ActionStart, "audit", "")
		run.inState(1, repository.AttemptActive)

		const cost = "0.30042699999999999997"
		want := shownUsage{
			tokens: tokens{Input: 4090, Output: 755, CacheRead: 1100, CacheWrite: 60}, Cost: cost,
			Models: []modelUsage{
				{Model: solModel, tokens: tokens{Input: 3390, Output: 675, CacheRead: 1100, CacheWrite: 60}, Cost: cost},
				{Model: localModel, tokens: tokens{Input: 700, Output: 80}},
			},
		}
		run.wantItemUsage("W-1", "idle", want, map[string]shownUsage{"look": want})
	})
}

// failed-turn-usage-stored (UI-Q34; decision 0112): whatever becomes of a Turn,
// Omnigrex keeps what its calls used until then: when the Runtime Process
// crashes, also when the Turn is tried again, when the agent never answers, when
// the work is cancelled, when the Turn goes on after its work was given up, and
// when the orchestrator that ran it is gone and another one ends it. Calls with
// the same identity in two Turns are two calls.
func TestFailedTurnUsageStored(t *testing.T) {
	t.Parallel()
	first := finished("call-1", solModel, "0.1", tokens{Input: 1200, Output: 340})
	second := finished("call-2", solModel, "0.2", tokens{Input: 90, Output: 25, CacheRead: 1100})
	one := ofOneModel(solModel, "0.1", tokens{Input: 1200, Output: 340})
	both := ofOneModel(solModel, "0.3", tokens{Input: 1290, Output: 365, CacheRead: 1100})
	closes := func(run *pageRun) scriptedagent.Intent {
		return meanwhile(run.Run, func() { run.must(run.core.Close(run.t.Context(), ann, "W-1")) })
	}
	start := func(run *pageRun, turn ...scriptedagent.Intent) {
		run.Script(baseline.Developer, turn...)
		run.acts(configurabletarget.ActionStart, "audit", "")
		settle(run.Run)
	}
	for name, tc := range map[string]struct {
		play    func(run *pageRun)
		attempt repository.AttemptState
		state   string
		want    shownUsage
	}{
		"that crashed": {func(run *pageRun) { start(run, first, second, scriptedagent.Crash()) },
			repository.AttemptHumanHandoff, "human_handoff", both},
		"that never answered": {func(run *pageRun) { start(run, first, second, scriptedagent.Hang()) },
			repository.AttemptHumanHandoff, "human_handoff", both},
		"that was tried again": {func(run *pageRun) {
			run.must(run.observed.Restart(func(deployment *scenario.Deployment) { deployment.InfrastructureRetryLimit = 1 }))
			run.Script(baseline.Developer, first, scriptedagent.Crash())
			start(run, first, scriptedagent.Finish("noted", "Looked at it."))
			if admitted := len(run.Effects().Admissions); admitted != 2 {
				run.t.Fatalf("Omnigrex admitted %d Turns, want the one that crashed and its retry", admitted)
			}
		}, repository.AttemptActive, "idle", ofOneModel(solModel, "0.2", tokens{Input: 2400, Output: 680})},
		"that was cancelled": {func(run *pageRun) {
			start(run, first, closes(run), second, scriptedagent.Finish("noted", "Looked at it."))
		}, repository.AttemptCancelled, "closed", one},
		"that went on after its work was given up": {func(run *pageRun) {
			start(run, scriptedagent.OutlastStop(), first, closes(run), second, scriptedagent.Finish("noted", "Looked at it."))
		}, repository.AttemptCancelled, "closed", both},
		"whose orchestrator restarted": {func(run *pageRun) {
			run.Script(baseline.Developer, first, second, second, scriptedagent.WorkerLost())
			run.acts(configurabletarget.ActionStart, "audit", "")
			// Nobody ended the Turn yet when the next orchestrator starts.
			run.inState(1, repository.AttemptActive)
			run.must(run.observed.Restart(func(*scenario.Deployment) {}))
			// A day is longer than any execution lease of the targets.
			run.AdvanceClock(24 * time.Hour)
			run.Step()
			settle(run.Run)
		}, repository.AttemptHumanHandoff, "human_handoff", both},
	} {
		pageScenario(t, "failed-turn-usage-stored of a Turn "+name, audits(), func(t *testing.T, run *pageRun) {
			run.create()
			tc.play(run)
			run.inState(1, tc.attempt)
			run.wantItemUsage("W-1", tc.state, tc.want, map[string]shownUsage{"look": tc.want})
		})
	}
}

// work-item-cost-sums-its-turns (UI-Q23, Q34, Q46; M9 plan section 2.6): W-1 is
// developed and reviewed, and audited in another Workflow afterwards. W-2 is
// audited in the other repository and closed, W-3 by a model without a price, and
// W-4 by an agent that reports nothing, as an older Agent Image and a Turn from
// before the slice do. The overview and the page of a Work Item tell the sum of
// its Turns, the page also that of each Stage, and the usage is listed by
// repository and Work Item, those that are closed included. What has no usage
// is told without one, and not as zero. The title that holds a credential of the
// deployment is answered without it.
func TestWorkItemCostSumsItsTurns(t *testing.T) {
	t.Parallel()
	files := audits()
	files[".omnigrex/workflows/delivery.yaml"] = strings.Replace(overviewDelivery, "version: 1\n", "version: 1\n"+startedByHuman, 1)
	pageScenario(t, "work-item-cost-sums-its-turns", files, func(t *testing.T, run *pageRun) {
		const widgets, other = scenario.Owner + "/" + scenario.Repository, scenario.Owner + "/" + gadgets
		second := run.AddRepository(gadgets, run.files)
		noted := scriptedagent.Finish("noted", "Looked at it.")

		run.create()
		run.Script(baseline.Developer, finished("call-1", solModel, "0.1", tokens{Input: 1200, Output: 340}),
			scriptedagent.OpenChangeProposal("Add the greeting", "Adds it."),
			finished("call-2", solModel, "0.2", tokens{Input: 90, Output: 25, CacheRead: 1100}), scriptedagent.Finish("published", "Added it."))
		run.acts(configurabletarget.ActionStart, "delivery", "")
		run.Script(baseline.Reviewer, finished("call-1", sparkModel, "0.05", tokens{Input: 800, Output: 60}), scriptedagent.Finish(baseline.OutcomeApproved, "It is right."))
		pulls := run.pullRequestsOf(run.GitHub(), scenario.Repository)
		if len(pulls) != 1 {
			t.Fatalf("Pull Requests = %q, want the one Change Proposal", describedPulls(pulls))
		}
		run.decideCI(pulls[0], "success")
		run.attemptsIn(repository.AttemptCompleted)
		run.Script(baseline.Developer, finished("call-1", solModel, "0.7", tokens{Input: 10, Output: 5, CacheRead: 2000, CacheWrite: 40}), noted)
		run.acts(configurabletarget.ActionStart, "audit", "")
		run.attemptsIn(repository.AttemptCompleted, repository.AttemptActive)

		run.Script(baseline.Developer, finished("call-1", sparkModel, "1.25", tokens{Input: 5000, Output: 700}), noted)
		run.bind(second, run.openIssueAfter(second, 0, "Look at the gadget", "Please."), bindingLabelOf("audit"))
		run.must(run.core.Close(t.Context(), ann, "W-2"))
		run.Step()
		run.Script(baseline.Developer, finished("call-1", localModel, "", tokens{Input: 400, Output: 30}), noted)
		run.bind(run.GitHub(), run.openIssueAfter(run.GitHub(), 0, "Look at the key "+scenario.ProviderAPIKey, "Please."), bindingLabelOf("audit"))
		run.audit("Look at the docs", "noted")
		for number, state := range map[int64]repository.AttemptState{2: repository.AttemptCancelled, 3: repository.AttemptActive, 4: repository.AttemptActive} {
			run.inState(number, state)
		}

		greeting := shownUsage{
			tokens: tokens{Input: 2100, Output: 430, CacheRead: 3100, CacheWrite: 40}, Cost: "1.05",
			Models: []modelUsage{
				{Model: solModel, tokens: tokens{Input: 1300, Output: 370, CacheRead: 3100, CacheWrite: 40}, Cost: "1"},
				{Model: sparkModel, tokens: tokens{Input: 800, Output: 60}, Cost: "0.05"},
			},
		}
		gadget := ofOneModel(sparkModel, "1.25", tokens{Input: 5000, Output: 700})
		unpriced := ofOneModel(localModel, "", tokens{Input: 400, Output: 30})
		run.wantItemUsage("W-1", "idle", greeting, map[string]shownUsage{
			"develop": ofOneModel(solModel, "0.3", tokens{Input: 1290, Output: 365, CacheRead: 1100}),
			"review":  ofOneModel(sparkModel, "0.05", tokens{Input: 800, Output: 60}),
			"look":    ofOneModel(solModel, "0.7", tokens{Input: 10, Output: 5, CacheRead: 2000, CacheWrite: 40}),
		})
		run.wantItemUsage("W-2", "closed", gadget, map[string]shownUsage{"look": gadget})
		run.wantItemUsage("W-3", "idle", unpriced, map[string]shownUsage{"look": unpriced})
		if used, stages, served := run.usageOf("W-4", "idle"); served && (used != nil || len(stages) != 0) {
			t.Errorf("W-4 has the usage %+v and that of the Stages %+v, want none, because its agent reported none", used, stages)
		}

		type itemUsage struct {
			Reference string     `json:"reference"`
			Title     string     `json:"title"`
			Usage     shownUsage `json:"usage"`
		}
		var listed struct {
			Repositories []struct {
				Repository string      `json:"repository"`
				Usage      shownUsage  `json:"usage"`
				WorkItems  []itemUsage `json:"work_items"`
			} `json:"repositories"`
		}
		if !run.read(proxied, usagePath, annSigned, &listed) {
			return
		}
		type repositoryUsage struct {
			usage shownUsage
			items map[string]itemUsage
		}
		want := map[string]repositoryUsage{
			widgets: {
				usage: shownUsage{
					tokens: tokens{Input: 2500, Output: 460, CacheRead: 3100, CacheWrite: 40}, Cost: "1.05",
					Models: append(slices.Clone(greeting.Models), unpriced.Models...),
				},
				items: map[string]itemUsage{"W-1": {Title: unlinkedTitle, Usage: greeting}, "W-3": {Title: "Look at the key " + redacted, Usage: unpriced}},
			},
			other: {usage: gadget, items: map[string]itemUsage{"W-2": {Title: "Look at the gadget", Usage: gadget}}},
		}
		if len(listed.Repositories) != len(want) {
			t.Errorf("the usage lists %+v, want one entry for each of %s and %s", listed.Repositories, widgets, other)
		}
		for _, repository := range listed.Repositories {
			wanted, known := want[repository.Repository]
			if !known {
				t.Errorf("the usage lists the repository %q, want %s and %s", repository.Repository, widgets, other)
				continue
			}
			run.wantUsage(repository.Repository, &repository.Usage, wanted.usage)
			if len(repository.WorkItems) != len(wanted.items) {
				t.Errorf("the usage of %s lists the Work Items %+v, want each one that used something once", repository.Repository, repository.WorkItems)
			}
			for _, item := range repository.WorkItems {
				expected, known := wanted.items[item.Reference]
				if !known || item.Title != expected.Title {
					t.Errorf("the usage of %s lists %s %q, want %+v", repository.Repository, item.Reference, item.Title, wanted.items)
					continue
				}
				run.wantUsage(item.Reference+" on the usage page", &item.Usage, expected.Usage)
			}
		}
	})
}
