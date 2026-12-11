package telemetry_test

// Phase-two slice V13 (plan section 3.15, LL4 and LL6): the observability
// guide maps every removed legacy series, operation, and pending category
// to its replacement, or to none, so that an operator can move a Grafana
// dashboard or alert. The application contract
// (docs/observability/application.md) holds the mapping as a Markdown table
// whose first cell names the removed item and whose second cell names its
// replacement in backticks or says "none"; it documents the coordinator's
// new instruments, operations, and pending categories. The operators' guide
// (docs/operators/observability.md) names the new coordinator series, and a
// decision record amends decision 0053, whose budget handoff counter the
// Human Handoff counter replaces.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// v13RemovedLegacy are the series, operations, and pending categories the
// legacy coordinator exported and the 2.0 coordinator removed.
var v13RemovedLegacy = []string{
	"omnigrex.workflow.count",
	"omnigrex.agent_turn.budget_handoffs",
	"agent_turn.prepare",
	"agent_turn.reconcile_outcome",
	"preparation",
	"historical_events",
	"corroboration",
	"label_provisioning",
}

// v13Replacements are the replacements the approved decisions name.
var v13Replacements = map[string]string{
	"omnigrex.workflow.count":             "omnigrex.coordinator.attempts",
	"omnigrex.agent_turn.budget_handoffs": "omnigrex.coordinator.handoffs",
}

func v13Document(t *testing.T, name string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

// tableCells returns the cells of every Markdown table row of content.
func tableCells(content string) [][]string {
	var rows [][]string
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "|") || !strings.HasSuffix(line, "|") {
			continue
		}
		var cells []string
		for _, cell := range strings.Split(strings.Trim(line, "|"), "|") {
			cells = append(cells, strings.TrimSpace(cell))
		}
		rows = append(rows, cells)
	}
	return rows
}

func TestTheGuideMapsEveryRemovedLegacySeries(t *testing.T) {
	content := v13Document(t, "docs/observability/application.md")
	rows := tableCells(content)
	for _, legacy := range v13RemovedLegacy {
		var mapped []string
		for _, cells := range rows {
			if len(cells) >= 2 && strings.Contains(cells[0], "`"+legacy+"`") {
				mapped = cells
				break
			}
		}
		if mapped == nil {
			t.Errorf("docs/observability/application.md maps no replacement for the removed `%s`", legacy)
			continue
		}
		replacement := mapped[1]
		if !strings.Contains(replacement, "`") && !strings.EqualFold(strings.TrimSpace(replacement), "none") {
			t.Errorf("the replacement of `%s` is %q, want a series, operation, or category in backticks, or none", legacy, replacement)
		}
		if want, named := v13Replacements[legacy]; named && !strings.Contains(replacement, "`"+want+"`") {
			t.Errorf("the replacement of `%s` is %q, want `%s`", legacy, replacement, want)
		}
	}
}

func TestTheGuideDocumentsTheCoordinatorSeries(t *testing.T) {
	application := v13Document(t, "docs/observability/application.md")
	for _, name := range []string{
		"omnigrex.coordinator.attempts", "omnigrex.coordinator.handoffs",
		"coordinator.submit_turn", "coordinator.consume_result", "coordinator.process_effect",
	} {
		if !strings.Contains(application, "`"+name+"`") {
			t.Errorf("docs/observability/application.md does not document `%s`", name)
		}
	}
	// The pending categories are rows of the queue category table, apart
	// from the coordinator tables whose rows they count.
	for _, category := range []string{"coordinator_results", "coordinator_effects"} {
		described := false
		for _, cells := range tableCells(application) {
			if len(cells) >= 2 && cells[0] == "`"+category+"`" && cells[1] != "" {
				described = true
			}
		}
		if !described {
			t.Errorf("docs/observability/application.md describes no pending category `%s` in a table row", category)
		}
	}
	if strings.Contains(application, "were removed with the legacy coordinator and have no replacement") {
		t.Error("docs/observability/application.md still says the legacy Workflow state gauge has no replacement")
	}
	operators := v13Document(t, "docs/operators/observability.md")
	for _, name := range []string{"omnigrex.coordinator.attempts", "omnigrex.coordinator.handoffs"} {
		if !strings.Contains(operators, "`"+name+"`") {
			t.Errorf("docs/operators/observability.md does not name `%s`", name)
		}
	}
}

func TestADecisionRecordAmendsTheBudgetHandoffDecision(t *testing.T) {
	records, err := filepath.Glob(filepath.Join("..", "..", "docs", "decisions", "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range records {
		if base := filepath.Base(record); strings.HasPrefix(base, "0053-") || base == "README.md" {
			continue
		}
		content, err := os.ReadFile(record)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(content), "0053-export-live-budget-observations-in-the-orchestrator.md") &&
			strings.Contains(string(content), "`omnigrex.coordinator.handoffs`") {
			return
		}
	}
	t.Error("no decision record links decision 0053 and records the `omnigrex.coordinator.handoffs` counter that replaces its budget handoffs")
}
