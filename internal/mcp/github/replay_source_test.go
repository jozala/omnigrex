package github_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jozala/omnigrex/internal/mcp"
	mcpgithub "github.com/jozala/omnigrex/internal/mcp/github"
	"github.com/jozala/omnigrex/internal/mcp/legacyworkflow"
	"github.com/jozala/omnigrex/internal/mcp/mcptest"
	"github.com/jozala/omnigrex/internal/runtime/execution"
	"github.com/jozala/omnigrex/internal/store"
	"github.com/jozala/omnigrex/internal/workflow"
)

// replaySourceLedger returns one legacy record for the replay source the
// gateway hands to a GitHub mutation, whether or not it matches.
type replaySourceLedger struct {
	record store.MutationReservation
	found  bool
}

func (replaySourceLedger) Authority() execution.TurnAuthority { return execution.TurnAuthority{} }

func (ledger replaySourceLedger) ReplaySource(string) (mcpgithub.PublicationRecord, bool) {
	return legacyworkflow.PublicationRecord(ledger.record), ledger.found
}

// A replayed GitHub mutation restores provider state only from the bound
// ledger's own record of exactly the source reservation the gateway admitted.
// Any disagreement in identity, provenance, tool, operation, or state is a
// precondition failure that restores nothing.
func TestReplayRestorationRejectsLedgerRecordThatDiffersFromTheSource(t *testing.T) {
	scope := mcptest.ToolScope(workflow.RoleDeveloper)
	scope.PullRequest = nil
	source := mcptest.ReplayMutation("54000000-0000-4000-8000-000000000001", mcp.ToolPublishChanges,
		`{"operation_id":"publish-first","message":"First"}`, "git", "9123:"+scope.Branch, mcptest.HeadSHA,
		`{"head":"5123456789abcdef0123456789abcdef01234567","branch":"`+scope.Branch+`","changed":true}`)
	for _, test := range []struct {
		name   string
		mutate func(*store.MutationReservation)
		found  bool
		err    error
	}{
		{name: "exact record restores", mutate: func(*store.MutationReservation) {}, found: true},
		{name: "missing record", mutate: func(*store.MutationReservation) {}, err: mcp.ErrToolPrecondition},
		{name: "other reservation", mutate: func(record *store.MutationReservation) { record.ID = "54000000-0000-4000-8000-000000000002" }, found: true, err: mcp.ErrToolPrecondition},
		{name: "other Agent Turn", mutate: func(record *store.MutationReservation) { record.AgentTurnID = "other-turn" }, found: true, err: mcp.ErrToolPrecondition},
		{name: "other execution epoch", mutate: func(record *store.MutationReservation) { record.ExecutionEpoch++ }, found: true, err: mcp.ErrToolPrecondition},
		{name: "other tool", mutate: func(record *store.MutationReservation) { record.ToolName = mcp.ToolOpenPR }, found: true, err: mcp.ErrToolPrecondition},
		{name: "other operation", mutate: func(record *store.MutationReservation) { record.OperationID = "publish-other" }, found: true, err: mcp.ErrToolPrecondition},
		{name: "other state", mutate: func(record *store.MutationReservation) { record.State = store.MutationUnknown }, found: true, err: mcp.ErrToolPrecondition},
	} {
		t.Run(test.name, func(t *testing.T) {
			provider, err := mcpgithub.NewProvider(mcpgithub.ProviderConfig{
				GitHub: &mcptest.GitHub{}, Credentials: &mcptest.Credentials{Developer: "developer-secret"}, Publisher: &mcptest.Publisher{}, Workflow: &mcptest.Workflow{},
				Publications: &mcptest.ReconciliationPublications{},
			})
			if err != nil {
				t.Fatal(err)
			}
			restorer, ok := mcptest.ComposedCapability(t, provider, mcp.ToolPublishChanges).(mcp.MutationReplayRestorer)
			if !ok {
				t.Fatal("publish_changes does not restore replays")
			}
			record := source
			test.mutate(&record)
			invocation := mcptest.ReplayInvocation(mcptest.Bind(scope), source)
			invocation.Ports = replaySourceLedger{record: record, found: test.found}
			err = restorer.RestoreMutationReplay(context.Background(), invocation, mcptest.NeutralReservation(source))
			if test.err == nil && err != nil || test.err != nil && !errors.Is(err, test.err) {
				t.Fatalf("RestoreMutationReplay() error = %v, want %v", err, test.err)
			}
			want := source.ExpectedSHA
			if test.err == nil {
				want = "5123456789abcdef0123456789abcdef01234567"
			}
			if head := provider.PublishedHead(mcptest.Bind(scope)); head != want {
				t.Fatalf("published head = %s, want %s", head, want)
			}
		})
	}
}
