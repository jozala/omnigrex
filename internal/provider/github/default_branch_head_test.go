package github

import (
	"strings"
	"testing"
	"time"

	githubapi "github.com/jozala/omnigrex/internal/github"
)

// A github_checks Stage on the default branch evaluates the head that the
// branch had when its activation started (M7-Q66), which headAt tells from
// the branch's current head, with its commit time, and its activity newest
// first.
func TestHeadAtTellsTheBranchHeadWhenTheActivationStarted(t *testing.T) {
	const (
		zero   = "0000000000000000000000000000000000000000"
		first  = "1111111111111111111111111111111111111111"
		second = "2222222222222222222222222222222222222222"
		third  = "3333333333333333333333333333333333333333"
	)
	started := time.Date(2026, 12, 21, 12, 0, 0, 500_000_000, time.UTC)
	change := func(before, after string, at time.Duration) githubapi.BranchActivity {
		return githubapi.BranchActivity{Before: before, After: after, Timestamp: started.Truncate(time.Second).Add(at)}
	}
	for name, tc := range map[string]struct {
		current    string
		committed  time.Time
		activities []githubapi.BranchActivity
		want       string
	}{
		"no change since": {current: second, activities: []githubapi.BranchActivity{change(first, second, -time.Hour)}, want: second},
		"no recorded change, committed before the start": {current: second, committed: started.Add(-time.Hour), want: second},
		"no recorded change, committed at the start":     {current: second, committed: started, want: second},
		"changes since":               {current: third, activities: []githubapi.BranchActivity{change(second, third, time.Minute), change(first, second, 30*time.Second), change(zero, first, -time.Minute)}, want: first},
		"changes since, none before":  {current: third, activities: []githubapi.BranchActivity{change(second, third, time.Minute), change(first, second, 30*time.Second)}, want: first},
		"a change in the same second": {current: second, activities: []githubapi.BranchActivity{change(first, second, 0)}, want: second},
	} {
		if got, err := headAt(githubapi.DefaultBranch{Name: "main", CommitSHA: tc.current, CommittedAt: tc.committed}, tc.activities, started); err != nil || got != tc.want {
			t.Errorf("%s: headAt() = %q, %v, want %s", name, got, err, tc.want)
		}
	}
	for name, tc := range map[string]struct {
		current    string
		committed  time.Time
		activities []githubapi.BranchActivity
		want       string
	}{
		// GitHub has not recorded the newest change yet.
		"a change not yet recorded": {current: third, activities: []githubapi.BranchActivity{change(first, second, -time.Minute)}, want: "not have recorded"},
		"a gap in the changes":      {current: third, activities: []githubapi.BranchActivity{change(second, third, time.Minute), change(zero, first, -time.Minute)}, want: "not have recorded"},
		"a branch created since":    {current: first, activities: []githubapi.BranchActivity{change(zero, first, time.Minute)}, want: "did not exist"},
		// A head committed after the start may have landed after it
		// without GitHub having recorded the change yet.
		"no recorded change, committed after the start": {current: second, committed: started.Add(time.Minute), want: "not have recorded"},
		"no recorded change at an unknown time":         {current: second, want: "not have recorded"},
	} {
		if got, err := headAt(githubapi.DefaultBranch{Name: "main", CommitSHA: tc.current, CommittedAt: tc.committed}, tc.activities, started); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: headAt() = %q, %v, want an error naming %q", name, got, err, tc.want)
		}
	}
}
