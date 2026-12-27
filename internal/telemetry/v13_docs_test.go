package telemetry_test

// The application contract (docs/observability/application.md) documents the
// coordinator's instruments, operations, and pending categories, the
// operators' guide (docs/operators/observability.md) names the coordinator
// series, and a decision record amends decision 0053, whose budget handoff
// counter the Human Handoff counter replaces.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
