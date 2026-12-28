//go:build integration

package store_test

// Phase-two slice F2e (plan sections 3.13 and 3.14, Q21, Q29): coordinator
// tables are provider-neutral. The Work Item collaboration table keys a
// collaboration by its owner and its provider-qualified channel
// (repository.CollaborationChannel), never by a GitHub repository or Issue
// identity, which the GitHub provider keeps in its own state. The
// collaboration conformance suite (repositorytest) pins the behavior on
// PostgreSQL; this pins the table itself.

import (
	"strings"
	"testing"
)

func TestWorkItemCollaborationTableHoldsNoGitHubIdentity(t *testing.T) {
	t.Parallel()
	_, pool := openCleanStore(t, conformanceRoute)
	rows, err := pool.Query(t.Context(), `
SELECT column_name FROM information_schema.columns
WHERE table_schema = 'public' AND table_name = 'work_item_collaboration'
ORDER BY ordinal_position`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var columns []string
	for rows.Next() {
		var column string
		if err := rows.Scan(&column); err != nil {
			t.Fatal(err)
		}
		columns = append(columns, column)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(columns) == 0 {
		t.Fatal("the work_item_collaboration table does not exist")
	}
	for _, column := range columns {
		if strings.HasPrefix(column, "repository_") || strings.HasPrefix(column, "issue_") || strings.Contains(column, "github") || strings.Contains(column, "pull_request") {
			t.Errorf("work_item_collaboration has the GitHub-specific column %s (columns %q)", column, columns)
		}
	}
}
