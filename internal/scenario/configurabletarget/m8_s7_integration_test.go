//go:build integration

package configurabletarget_test

import (
	"context"
	"fmt"
	"regexp"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/baseline"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/postgrestarget"
	"github.com/jozala/omnigrex/internal/scenario/scriptedagent"
)

// dispatcher-starts-work-item-without-issue, the transaction (M8 plan section
// 2.7): the creation of a Work Item, its relation to the source with the pinned
// plans, and its start are one transaction. The database refuses one of them, so
// create_work_item fails and leaves nothing: no Work Item, no key in
// list_work_items, and no call to GitHub. The same call then creates and starts
// the Work Item. Only a database can refuse a part of a transaction, so the
// scenario runs on PostgreSQL alone.
func TestAStartThatFailsLeavesNothing(t *testing.T) {
	t.Parallel()
	for refused, table := range map[string]string{
		"the Work Item":              "coordinator_work_items",
		"the relation to its source": "coordinator_started_work_items",
		"its first Attempt":          "coordinator_attempts",
	} {
		t.Run(refused, func(t *testing.T) {
			t.Parallel()
			var probe *postgrestarget.Probe
			target := func(t *testing.T, observed *configurabletarget.Intake) (scenario.TargetFactory, func() repository.Repositories) {
				var factory scenario.TargetFactory
				factory, probe = postgrestarget.NewProbed(t, observed)
				return factory, func() repository.Repositories { return probe.Database().CoordinatorRepositories() }
			}
			run := &creatingRun{&lifecycleRun{newMirrorRun(t, target, creatingFiles(t), "")}}
			run.create(false)
			condition := ""
			if table == "coordinator_attempts" {
				// The Attempts of W-1 are saved the same way.
				condition = fmt.Sprintf("WHEN (NEW.work_item_id <> '%s') ", run.item(1).ID)
			}
			refuse := scriptedagent.Hook(func(ctx context.Context) error {
				_, err := probe.Pool().Exec(ctx, `CREATE FUNCTION refuse_start() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'injected: refused'; END $$;
CREATE TRIGGER refuse_start BEFORE INSERT ON `+table+` FOR EACH ROW `+condition+`EXECUTE FUNCTION refuse_start();`)
				return err
			})
			var left []configurabletarget.NativeWorkItem
			var calls []string
			allow := scriptedagent.Hook(func(ctx context.Context) (err error) {
				calls = run.issueCalls()
				if left, err = run.stored(ctx); err != nil {
					return err
				}
				_, err = probe.Pool().Exec(ctx, "DROP TRIGGER refuse_start ON "+table)
				return err
			})
			run.Script(dispatcher, refuse, createNative(), allow, listWorkItems(), createNative(), scriptedagent.Finish("dispatched", dispatchedSum))
			run.Script(baseline.Developer, scriptedagent.Finish("implemented", implementedSum))
			run.start(milestoneFlow, ann)

			if len(left) != 1 || len(calls) != 0 {
				t.Errorf("after the refusal Omnigrex has %q and had called %q, want W-1 alone and no call about an Issue (M8 plan section 2.7)", describedItems(left), calls)
			}
			if listed := wantToolAnswers(t, run.Run, dispatcher, toolListWorkItems, nil)[0].Text; regexp.MustCompile(`"key"`).MatchString(listed) {
				t.Errorf("list_work_items after the refusal = %s, want nothing", listed)
			}
			made := run.created(1)[0]
			answers := wantToolAnswers(t, run.Run, dispatcher, toolCreateWorkItem, regexp.MustCompile(`.`), nil)
			wantNames(t, "create_work_item again", answers[1].Text, made.Reference)
			run.wantWritten(made, nativeTitle, nativeBody)
			run.ran(made.Reference, sliceFlow, repository.AttemptCompleted)
			run.wantStages("dispatch", "implement")
			run.wantGitHubLeftAlone()
		})
	}
}
