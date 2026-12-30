package documentation_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	legacyDecisionCount   = 129
	highestLegacyDecision = 129
	conversationDecision  = "0062-use-short-conversation-references-and-explicit-assessments"
)

var (
	numberedDecision = regexp.MustCompile(`^([0-9]{4})-[a-z][a-z0-9]*(?:-[a-z0-9]+)*$`)
	datedDecision    = regexp.MustCompile(`^([0-9]{4}-[0-9]{2}-[0-9]{2})-([a-z0-9]+(?:-[a-z0-9]+)*)$`)
	decisionToken    = regexp.MustCompile(`[A-Za-z0-9]+(?:-[A-Za-z0-9]+)*`)
	referenceStart   = regexp.MustCompile(`^[0-9]{4}(?:-|$)`)
	bareDate         = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)
	adrReference     = regexp.MustCompile(`\bADR\s+[0-9]{4}\b`)
	statusStart      = regexp.MustCompile(`^(Proposed|Accepted|Rejected|Superseded)(\b)`)
	statusLink       = regexp.MustCompile(`\[[^\]]*\](?:\(|\[)`)
)

func TestDocumentationDecisions(t *testing.T) {
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate documentation test")
	}
	for _, err := range checkDecisionRecords(filepath.Join(filepath.Dir(source), "../../docs/decisions")) {
		t.Error(err)
	}
}

// Only the supplied decisions directory is read, including in the reduced docs CI context.
// Numbered paths remain historical; new identifiers are full dated filenames.
func checkDecisionRecords(dir string) []error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []error{err}
	}
	var problems []error
	problem := func(name, message string) { problems = append(problems, fmt.Errorf("%s: %s", name, message)) }
	statuses := map[string]string{}
	dated := map[string]bool{}
	aliases := map[string]string{}
	count := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() {
			problem(name, "unexpected directory")
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			problems = append(problems, err)
			continue
		}
		text := string(data)
		if name == "README.md" {
			for _, line := range strings.Split(text, "\n") {
				if strings.HasPrefix(line, "status:") {
					problem(name, "README must not appear in the status index")
				}
			}
			continue
		}
		id := strings.TrimSuffix(name, ".md")
		if !strings.HasSuffix(name, ".md") {
			problem(name, "record must have .md extension")
		}
		if match := numberedDecision.FindStringSubmatch(id); match != nil {
			count++
			number, _ := strconv.Atoi(match[1])
			if number == 0 || number == 35 || number > highestLegacyDecision {
				problem(name, "number outside frozen legacy set")
			}
			if previous, exists := aliases[match[1]]; exists && match[1] != "0062" {
				problem(name, "duplicate legacy number: "+previous)
			}
			aliases[match[1]] = id
		} else {
			dated[id] = true
			match := datedDecision.FindStringSubmatch(id)
			if match == nil {
				problem(name, "expected YYYY-MM-DD-lowercase-kebab-title")
			} else {
				if _, err := time.Parse("2006-01-02", match[1]); err != nil {
					problem(name, "invalid calendar date")
				}
				if len(match[2]) > 40 {
					problem(name, "dated title exceeds 40 characters")
				}
			}
		}
		if strings.Contains(text, "\r") {
			problem(name, "carriage return")
		}
		lines := strings.Split(text, "\n")
		end := -1
		if lines[0] == "---" {
			for i := 1; i < len(lines); i++ {
				if lines[i] == "---" {
					end = i
					break
				}
			}
		}
		if end < 0 {
			problem(name, "missing front matter")
		}
		statusCount := 0
		fields := map[string]bool{}
		for i, line := range lines {
			if i > 0 && i < end {
				for _, field := range []string{"status", "date", "decision-makers"} {
					if strings.HasPrefix(line, field+":") && strings.TrimSpace(strings.TrimPrefix(line, field+":")) != "" {
						fields[field] = true
					}
				}
			}
			if !strings.HasPrefix(line, "status:") {
				continue
			}
			statusCount++
			if i == 0 || i >= end {
				problem(name, "status must be in front matter")
			}
			value := strings.TrimSpace(strings.TrimPrefix(line, "status:"))
			statuses[id] = value
			if !statusStart.MatchString(value) || strings.Contains(value, ": ") || strings.Contains(value, " #") || statusLink.MatchString(value) {
				problem(name, "invalid single-line unquoted status")
			}
			for next := i + 1; next < end; next++ {
				following := lines[next]
				if strings.TrimSpace(following) == "" || strings.HasPrefix(following, "#") {
					continue
				}
				if !strings.HasPrefix(following, " ") && !strings.HasPrefix(following, "\t") && strings.Contains(following, ":") {
					break // Next front-matter field.
				}
				problem(name, "status must not have continuation lines")
				break
			}
		}
		if statusCount != 1 {
			problem(name, "expected exactly one status line")
		}
		for _, field := range []string{"status", "date", "decision-makers"} {
			if !fields[field] {
				problem(name, "missing "+field)
			}
		}
	}
	if count != legacyDecisionCount {
		problem(dir, fmt.Sprintf("expected %d numbered records, got %d", legacyDecisionCount, count))
	}
	// The two historical 0062 paths are intentionally not interchangeable.
	aliases["0062"] = conversationDecision
	references := map[string]map[string]bool{}
	for id, status := range statuses {
		references[id] = map[string]bool{}
		for _, token := range decisionToken.FindAllString(adrReference.ReplaceAllString(status, ""), -1) {
			if !referenceStart.MatchString(token) {
				continue
			}
			if bareDate.MatchString(token) {
				problem(id, "date without title: "+token)
				continue
			}
			target := token
			if alias, ok := aliases[token]; ok {
				target = alias
			}
			if _, ok := statuses[target]; !ok {
				problem(id, "unknown decision: "+token)
				continue
			}
			references[id][target] = true
		}
	}
	for id, targets := range references {
		for target := range targets {
			if (dated[id] || dated[target]) && !references[target][id] {
				problem(id, "missing reciprocal status reference from "+target)
			}
		}
	}
	return problems
}

func decisionFixture(t *testing.T) (string, string, string) {
	t.Helper()
	dir := t.TempDir()
	first := "0001-legacy.md"
	dated := "2026-12-30-cache-ui.md"
	for i := 1; i <= highestLegacyDecision; i++ {
		if i == 35 {
			continue
		}
		name := fmt.Sprintf("%04d-legacy.md", i)
		if i == 62 {
			name = conversationDecision + ".md"
		}
		writeDecisionFixture(t, dir, name, "Accepted")
	}
	writeDecisionFixture(t, dir, "0062-sample-mounted-storage-without-fleet-accounting.md", "Accepted")
	writeDecisionFixture(t, dir, dated, "Accepted")
	return dir, first, dated
}

func writeDecisionFixture(t *testing.T, dir, name, status string) {
	t.Helper()
	content := "---\nstatus: " + status + "\ndate: 2026-01-01\ndecision-makers: [Human]\n---\n# Decision\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestDecisionRecordRules(t *testing.T) {
	cases := []struct {
		name, want string
		change     func(*testing.T, string, string, string)
	}{
		{"missing legacy", "expected 129", func(t *testing.T, d, n, _ string) {
			if err := os.Remove(filepath.Join(d, n)); err != nil {
				t.Fatal(err)
			}
		}},
		{"new numbered", "number outside frozen", func(t *testing.T, d, _, _ string) { writeDecisionFixture(t, d, "0130-new.md", "Accepted") }},
		{"unused number", "number outside frozen", func(t *testing.T, d, n, _ string) { renameFixture(t, d, n, "0035-unused.md") }},
		{"duplicate number", "duplicate legacy", func(t *testing.T, d, _, _ string) { writeDecisionFixture(t, d, "0001-other.md", "Accepted") }},
		{"invalid date", "invalid calendar", func(t *testing.T, d, _, n string) { renameFixture(t, d, n, "2026-02-30-title.md") }},
		{"uppercase", "lowercase-kebab", func(t *testing.T, d, _, n string) { renameFixture(t, d, n, "2026-12-30-Title.md") }},
		{"not kebab", "lowercase-kebab", func(t *testing.T, d, _, n string) { renameFixture(t, d, n, "2026-12-30-bad--title.md") }},
		{"long title", "exceeds 40", func(t *testing.T, d, _, n string) {
			renameFixture(t, d, n, "2026-12-30-"+strings.Repeat("a", 41)+".md")
		}},
		{"extension", ".md extension", func(t *testing.T, d, _, n string) { renameFixture(t, d, n, "2026-12-30-title.txt") }},
		{"missing front matter", "missing front matter", replaceFixture("---\n", "")},
		{"missing status", "missing status", replaceFixture("status: Accepted\n", "")},
		{"missing date", "missing date", replaceFixture("date: 2026-01-01\n", "")},
		{"missing makers", "missing decision-makers", replaceFixture("decision-makers: [Human]\n", "")},
		{"duplicate status", "exactly one status", replaceFixture("# Decision", "status: Accepted")},
		{"body status", "status must be in front matter", replaceFixture("status: Accepted\n", "# Decision\n---\nstatus: Accepted\n")},
		{"unknown state", "invalid single-line", replaceFixture("status: Accepted", "status: Pending")},
		{"quoted", "invalid single-line", replaceFixture("status: Accepted", "status: 'Accepted'")},
		{"multiline scalar", "invalid single-line", replaceFixture("status: Accepted", "status: |\n  Accepted")},
		{"continuation", "continuation lines", replaceFixture("status: Accepted", "status: Accepted\n  amends 0001")},
		{"blank then continuation", "continuation lines", replaceFixture("status: Accepted", "status: Accepted\n\n  amends 0001")},
		{"double quoted", "invalid single-line", replaceFixture("status: Accepted", "status: \"Accepted\"")},
		{"reference link", "invalid single-line", replaceFixture("status: Accepted", "status: Accepted; amends [0001][earlier]")},
		{"markdown link", "invalid single-line", replaceFixture("status: Accepted", "status: Accepted; amends [0001](0001-legacy.md)")},
		{"colon", "invalid single-line", replaceFixture("status: Accepted", "status: Accepted; reason: yes")},
		{"comment", "invalid single-line", replaceFixture("status: Accepted", "status: Accepted # comment")},
		{"carriage return", "carriage return", replaceFixture("# Decision", "# Decision\r")},
		{"unknown numbered", "unknown decision: 0999", replaceFixture("status: Accepted", "status: Accepted; amends 0999")},
		{"unknown dated", "unknown decision: 2026-12-30-cache-ui-build", replaceFixture("status: Accepted", "status: Accepted; amends 2026-12-30-cache-ui-build")},
		{"bare date", "date without title", replaceFixture("status: Accepted", "status: Accepted; amends 2026-12-30")},
		{"short identifier is not long identifier", "unknown decision: 2026-12-30-cache", replaceFixture("status: Accepted", "status: Accepted; amends 2026-12-30-cache")},
		{"plain 0062 is not storage", "missing reciprocal", func(t *testing.T, d, _, n string) {
			writeDecisionFixture(t, d, n, "Accepted; amends 0062")
			writeDecisionFixture(t, d, "0062-sample-mounted-storage-without-fleet-accounting.md", "Accepted; amended by 2026-12-30-cache-ui")
		}},
		{"one-way dated to numbered", "missing reciprocal", func(t *testing.T, d, _, n string) { writeDecisionFixture(t, d, n, "Accepted; amends 0001") }},
		{"one-way numbered to dated", "missing reciprocal", func(t *testing.T, d, n, _ string) {
			writeDecisionFixture(t, d, n, "Accepted; amended by 2026-12-30-cache-ui")
		}},
		{"same-day one-way", "missing reciprocal", func(t *testing.T, d, _, n string) {
			writeDecisionFixture(t, d, n, "Accepted; amended by 2026-12-30-cache-ui-build")
			writeDecisionFixture(t, d, "2026-12-30-cache-ui-build.md", "Accepted")
		}},
		{"README status", "README must not", func(t *testing.T, d, _, _ string) { writeDecisionFixture(t, d, "README.md", "Accepted") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir, first, dated := decisionFixture(t)
			tc.change(t, dir, first, dated)
			errors := checkDecisionRecords(dir)
			for _, err := range errors {
				if strings.Contains(err.Error(), tc.want) {
					return
				}
			}
			t.Fatalf("want %q, got %v", tc.want, errors)
		})
	}
}

func replaceFixture(old, replacement string) func(*testing.T, string, string, string) {
	return func(t *testing.T, dir, _, name string) {
		t.Helper()
		path := filepath.Join(dir, name)
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(strings.ReplaceAll(string(content), old, replacement)), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func renameFixture(t *testing.T, dir, old, name string) {
	t.Helper()
	if err := os.Rename(filepath.Join(dir, old), filepath.Join(dir, name)); err != nil {
		t.Fatal(err)
	}
}

func TestDecisionRecordValidRelationships(t *testing.T) {
	dir, first, dated := decisionFixture(t)
	writeDecisionFixture(t, dir, first, "Accepted; amended by 2026-12-30-cache-ui")
	writeDecisionFixture(t, dir, dated, "Accepted; amends 0001 and 0062; amended by 2026-12-30-cache-ui-build")
	writeDecisionFixture(t, dir, "2026-12-30-cache-ui-build.md", "Accepted; amends 2026-12-30-cache-ui")
	writeDecisionFixture(t, dir, conversationDecision+".md", "Accepted; amended by 2026-12-30-cache-ui")
	// Historical pairs need no backfill; ADR identifiers are not decisions.
	writeDecisionFixture(t, dir, "0002-legacy.md", "Accepted; amends ADR 0999 and 0062 and 0062-sample-mounted-storage-without-fleet-accounting")
	renameFixture(t, dir, "0003-legacy.md", "0003-"+strings.Repeat("a", 60)+".md")
	writeDecisionFixture(t, dir, "2024-02-29-"+strings.Repeat("a", 40)+".md", "Proposed")
	if problems := checkDecisionRecords(dir); len(problems) != 0 {
		t.Fatalf("valid records rejected: %v", problems)
	}
}
