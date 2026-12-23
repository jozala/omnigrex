//go:build integration

package configurabletarget_test

import (
	"context"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/repository"
	"github.com/jozala/omnigrex/internal/mcp"
	"github.com/jozala/omnigrex/internal/scenario"
	"github.com/jozala/omnigrex/internal/scenario/configurabletarget"
	"github.com/jozala/omnigrex/internal/scenario/postgrestarget"
)

func init() {
	nulReadTargets["postgres"] = func(t *testing.T) nulReadTarget {
		var probe *postgrestarget.Probe
		return nulReadTarget{
			target: func(t *testing.T, intake *configurabletarget.Intake) (scenario.TargetFactory, workItemReader) {
				var factory scenario.TargetFactory
				factory, probe = postgrestarget.NewProbed(t, intake)
				return factory, func(ctx context.Context) (repository.WorkItem, error) {
					var id string
					if err := probe.Pool().QueryRow(ctx, `SELECT id FROM coordinator_work_items`).Scan(&id); err != nil {
						return repository.WorkItem{}, err
					}
					return probe.Database().CoordinatorRepositories().WorkItems.Get(ctx, id)
				}
			},
			reads: func(t *testing.T) []mcp.ReadEvidence {
				rows, err := probe.Pool().Query(t.Context(), `SELECT tool_name, state, request, result, COALESCE(last_error,'') FROM tool_invocations WHERE kind='READ' ORDER BY invocation_number`)
				if err != nil {
					t.Fatal(err)
				}
				defer rows.Close()
				var reads []mcp.ReadEvidence
				for rows.Next() {
					var r mcp.ReadEvidence
					var state string
					if err := rows.Scan(&r.ToolName, &state, &r.Request, &r.Result, &r.LastError); err != nil {
						t.Fatal(err)
					}
					if r.ToolName == "get_work_item" && state != "SUCCEEDED" {
						t.Fatalf("persisted read state = %s", state)
					}
					reads = append(reads, r)
				}
				if err := rows.Err(); err != nil {
					t.Fatal(err)
				}
				return reads
			},
		}
	}
}
