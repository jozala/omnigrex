package telemetry

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

var expectedMCPTools = []string{
	"assess_human_input", "get_collaboration_record", "get_issue", "list_issue_comments", "get_pull_request", "list_pull_request_reviews", "list_review_threads", "get_check_runs", "get_check_run_diagnostics", "list_ci_runs", "get_ci_run", "get_ci_job_logs", "search_ci_job_logs", "refresh_default_branch", "publish_changes", "open_pr", "submit_review", "comment_on_issue", "comment_on_pull_request", "complete_stage", "create_work_item", "get_plan", "list_work_items", "request_clarification", "resolve_clarification",
}
var expectedNativeTools = []string{"read", "edit", "write", "bash", "grep", "find", "ls"}

// removedMCPTools left the vocabulary with the Handoffs port (F2d): no
// capability group offers them, so their observations are discarded.
var removedMCPTools = []string{"request_review", "get_handoff"}

func TestObservationSeriesBudget(t *testing.T) {
	reader := budgetReader(t)
	ctx := context.Background()
	duration := time.Second
	for _, layer := range []string{"mcp_server", "mcp_client", "native"} {
		names := expectedMCPTools
		if layer == "native" {
			names = expectedNativeTools
		}
		if layer != "native" {
			names = append(slices.Clone(names), removedMCPTools...)
		}
		for _, name := range names {
			for _, outcome := range []Outcome{Success, DomainOutcome, Failure, Cancelled, Timeout} {
				RecordTool(ctx, layer, name, outcome, &duration)
			}
		}
	}
	for _, confirmed := range []bool{false, true} {
		RecordPromptDuration(ctx, duration, confirmed)
	}
	bytes := int64(4096)
	for _, resource := range storageResources {
		for _, status := range storageStatuses {
			RecordStorage(ctx, resource, status, &bytes)
		}
	}
	capacity := float64(1 << 30)
	RecordFilesystem(ctx, &capacity, &capacity, &capacity, &capacity, &capacity)
	RecordFilesystemUsed(ctx, &capacity)
	var data metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &data); err != nil {
		t.Fatal(err)
	}
	series := 0
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			switch v := m.Data.(type) {
			case metricdata.Sum[int64]:
				series += len(v.DataPoints)
			case metricdata.Histogram[float64]:
				for _, p := range v.DataPoints {
					series += len(p.BucketCounts) + 2
				}
			default:
				t.Fatalf("unexpected instrument %s: %T", m.Name, m.Data)
			}
		}
	}
	// The current tool vocabulary contributes 57 layer/tool pairs (25 MCP
	// tools on two layers, get_plan (M7 S6) and list_work_items (M7 S2)
	// included, and 7 native tools), 1026 series; the removed tools
	// contribute none. Prompt boundaries, storage statuses, storage
	// allocations, and filesystem histograms add 26 + 24 + 132 + 66. The
	// other application series are the 272-series baseline, which includes
	// the configurable coordinator's series (V13), the merge Stage's Human
	// Handoff causes (M7 S5), the publish Stage's (M7 S7), and the
	// DISPATCHER role (M7 S1), and the 595-series step-budget extension:
	// 272 + 595 = 867.
	if series != 1274 || series+867 > 2150 {
		t.Fatalf("extension=%d total=%d target=2150", series, series+867)
	}
}

func TestUnknownNamesAndMissingDurations(t *testing.T) {
	reader := budgetReader(t)
	ctx := context.Background()
	duration := time.Second
	RecordTool(ctx, "native", "sentinel-secret", Success, &duration)
	RecordTool(ctx, "sentinel-secret", "read", Success, &duration)
	RecordTool(ctx, "native", "read", Outcome("sentinel-secret"), &duration)
	RecordStorage(ctx, "sentinel-secret", "complete", nil)
	RecordStorage(ctx, "tmp", "sentinel-secret", nil)
	// An interrupted call is counted as cancelled without fabricating a duration.
	RecordTool(ctx, "native", "read", Cancelled, nil)
	RecordStorage(ctx, "tmp", "missing", nil)
	var data metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &data); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(fmt.Sprintf("%+v", data), "sentinel-secret") {
		t.Fatal("untrusted label escaped")
	}
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name == "omnigrex.tool.duration" || m.Name == "omnigrex.storage.allocated" {
				t.Fatalf("fabricated sample: %s", m.Name)
			}
			if v, ok := m.Data.(metricdata.Sum[int64]); !ok || len(v.DataPoints) != 1 || v.DataPoints[0].Value != 1 {
				t.Fatalf("calls: %+v", m)
			}
		}
	}
}

func TestStorageEmptyAndUnavailableAreDifferent(t *testing.T) {
	reader := budgetReader(t)
	ctx := context.Background()
	zero := int64(0)
	RecordStorage(ctx, "tmp", "complete", &zero)
	RecordStorage(ctx, "tmp", "missing", &zero)
	RecordStorage(ctx, "tmp", "unavailable", &zero)
	RecordStorage(ctx, "tmp", "partial", nil)
	var data metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &data); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name == "omnigrex.storage.allocated" {
				found = true
				h := m.Data.(metricdata.Histogram[float64])
				if len(h.DataPoints) != 1 || h.DataPoints[0].Count != 1 || h.DataPoints[0].Sum != 0 {
					t.Fatalf("false zero samples: %+v", h)
				}
				status, _ := h.DataPoints[0].Attributes.Value("status")
				if status.AsString() != "complete" {
					t.Fatalf("false status %s", status.AsString())
				}
			}
		}
	}
	if !found {
		t.Fatal("observed empty sample omitted")
	}
}
