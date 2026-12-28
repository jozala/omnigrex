package github_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	githubapi "github.com/jozala/omnigrex/internal/github"
)

func TestCITargetIndependentBranchTip(t *testing.T) {
	for _, scenario := range []string{"stable", "stable current base", "ancestor", "ancestor stale PR base", "ancestry denied", "ancestry malformed", "ancestry wrong identity", "ancestry diverged", "ancestry behind", "ancestry missing counts", "ancestry wrong merge base", "ancestor branch moved", "ancestor merge moved", "ancestor head moved", "ancestry invalid JSON", "ancestry missing base", "ancestry missing merge base", "ancestry negative", "ancestry zero ahead", "ancestry wrong total", "invalid parent", "branch moved", "base moved", "head moved", "head ref moved", "base ref moved", "repo moved", "repo name moved", "PR moved", "merge moved", "closed", "merged", "unmergeable", "unknown mergeability", "reversed parents", "wrong base", "wrong head", "one parent", "three parents", "wrong commit", "invalid branch", "wrong branch", "PR unavailable", "branch unavailable", "commit unavailable", "fresh PR unavailable", "fresh branch unavailable"} {
		t.Run(scenario, func(t *testing.T) {
			head, base, tip, merge := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40), strings.Repeat("d", 40)
			if scenario == "stable current base" || scenario == "ancestor stale PR base" {
				base = tip
			}
			prReads, branchReads := 0, 0
			client, done := ciClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var response any
				switch r.URL.Path {
				case "/repos/acme/widgets/pulls/17":
					prReads++
					if scenario == "PR unavailable" || scenario == "fresh PR unavailable" && prReads == 2 {
						http.Error(w, "unavailable", 403)
						return
					}
					pr := githubapi.PullRequest{ID: 17, NodeID: "PR_17", Number: 17, Title: "fixture", State: "open", HTMLURL: "https://github.test/acme/widgets/pull/17"}
					// Decode the fixture to avoid coupling to nested API field type names.
					raw := `{"head":{"ref":"feature","sha":"` + head + `"},"base":{"ref":"main","sha":"` + base + `","repo":{"id":9123,"full_name":"acme/widgets"}},"mergeable":true,"merge_commit_sha":"` + merge + `"}`
					if err := json.Unmarshal([]byte(raw), &pr); err != nil {
						t.Error(err)
						return
					}
					if prReads == 2 {
						switch scenario {
						case "base moved":
							pr.Base.SHA = tip
						case "head moved", "ancestor head moved":
							pr.Head.SHA = tip
						case "head ref moved":
							pr.Head.Ref = "other"
						case "base ref moved":
							pr.Base.Ref = "other"
						case "repo moved":
							pr.Base.Repository.ID++
						case "repo name moved":
							pr.Base.Repository.FullName = "acme/other"
						case "PR moved":
							pr.ID++
						case "merge moved", "ancestor merge moved":
							pr.MergeCommitSHA = &base
						case "closed":
							pr.State = "closed"
						case "merged":
							pr.Merged = true
						case "unmergeable":
							v := false
							pr.Mergeable = &v
						case "unknown mergeability":
							pr.Mergeable = nil
						}
					}
					response = pr
				case "/repos/acme/widgets/branches/main":
					branchReads++
					if scenario == "branch unavailable" || scenario == "fresh branch unavailable" && branchReads == 2 {
						http.Error(w, "unavailable", 403)
						return
					}
					sha, name := tip, "main"
					if (scenario == "branch moved" || scenario == "ancestor branch moved") && branchReads == 2 {
						sha = base
					}
					if scenario == "invalid branch" {
						sha = "invalid"
					}
					if scenario == "wrong branch" {
						name = "other"
					}
					response = map[string]any{"name": name, "commit": map[string]string{"sha": sha}}
				case "/repos/acme/widgets/git/commits/" + merge:
					if scenario == "commit unavailable" {
						http.Error(w, "unavailable", 403)
						return
					}
					parents, sha := []string{tip, head}, merge
					switch scenario {
					case "reversed parents":
						parents = []string{head, tip}
					case "invalid parent":
						parents[0] = "invalid"
					case "wrong base", "ancestor", "ancestor stale PR base", "ancestry denied", "ancestry malformed", "ancestry wrong identity", "ancestry diverged", "ancestry behind", "ancestry missing counts", "ancestry wrong merge base", "ancestor branch moved", "ancestor merge moved", "ancestor head moved", "ancestry invalid JSON", "ancestry missing base", "ancestry missing merge base", "ancestry negative", "ancestry zero ahead", "ancestry wrong total":
						parents[0] = strings.Repeat("b", 40)
					case "wrong head":
						parents[1] = base
					case "one parent":
						parents = parents[:1]
					case "three parents":
						parents = append(parents, base)
					case "wrong commit":
						sha = base
					}
					values := []map[string]string{}
					for _, p := range parents {
						values = append(values, map[string]string{"sha": p})
					}
					response = map[string]any{"sha": sha, "parents": values}
				case "/repos/acme/widgets/compare/" + strings.Repeat("b", 40) + "..." + tip:
					if scenario == "wrong base" || scenario == "ancestry denied" {
						http.Error(w, "secret provider body", 403)
						return
					}
					if r.URL.Query().Get("per_page") != "1" {
						t.Error("unbounded compare")
					}
					if scenario == "ancestry invalid JSON" {
						fmt.Fprint(w, `{"status":`)
						return
					}
					b := strings.Repeat("b", 40)
					cmp := map[string]any{"status": "ahead", "ahead_by": 2, "behind_by": 0, "total_commits": 2, "base_commit": map[string]string{"sha": b}, "merge_base_commit": map[string]string{"sha": b}}
					switch scenario {
					case "ancestry missing base":
						delete(cmp, "base_commit")
					case "ancestry missing merge base":
						delete(cmp, "merge_base_commit")
					case "ancestry negative":
						cmp["behind_by"] = -1
					case "ancestry zero ahead":
						cmp["ahead_by"] = 0
					case "ancestry wrong total":
						cmp["total_commits"] = 3
					case "ancestry malformed":
						cmp["status"] = ""
					case "ancestry wrong identity":
						cmp["base_commit"] = map[string]string{"sha": head}
					case "ancestry diverged":
						cmp["status"] = "diverged"
						cmp["behind_by"] = 1
					case "ancestry behind":
						cmp["status"] = "behind"
						cmp["ahead_by"] = 0
						cmp["behind_by"] = 2
					case "ancestry missing counts":
						delete(cmp, "behind_by")
					case "ancestry wrong merge base":
						cmp["merge_base_commit"] = map[string]string{"sha": head}
					}
					response = cmp
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
					http.NotFound(w, r)
					return
				}
				if err := json.NewEncoder(w).Encode(response); err != nil {
					t.Error(err)
				}
			}))
			defer done()
			mapping := client.VerifyCITarget(context.Background(), "token", "acme", "widgets", 9123, 17, 17, head, "feature", "main")
			if scenario == "stable" || scenario == "stable current base" || scenario == "ancestor" || scenario == "ancestor stale PR base" {
				wantParent := tip
				if strings.HasPrefix(scenario, "ancestor") {
					wantParent = strings.Repeat("b", 40)
				}
				if mapping.TestMergeBaseSHA != wantParent {
					t.Fatalf("merge base provenance=%q, want %q", mapping.TestMergeBaseSHA, wantParent)
				}
				if mapping.State != "verified" || mapping.BaseSHA != tip || mapping.TestMergeSHA != merge || prReads != 2 || branchReads != 2 {
					t.Fatalf("mapping=%+v reads=%d/%d", mapping, prReads, branchReads)
				}
			} else if mapping.State == "verified" || mapping.TestMergeSHA != "" {
				t.Fatalf("unsafe mapping: %+v", mapping)
			} else if len(mapping.Failures) == 0 {
				t.Fatalf("unexplained mapping rejection: %+v", mapping)
			}
			// A continuation from an earlier authorized merge read is not
			// permission to read that commit after a failed re-verification.
			cursor := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"v":1,"kind":"ci_runs","repo":9123,"head":%q,"id":0,"offset":1}`, merge)))
			got, err := githubapi.CICursorReadHead(cursor, mapping)
			if mapping.State == "verified" {
				if err != nil || got != merge {
					t.Fatalf("verified continuation: %q %v", got, err)
				}
				mapping.TestMergeSHA = base
				if _, err := githubapi.CICursorReadHead(cursor, mapping); err == nil {
					t.Fatal("obsolete merge continuation authorized after replacement")
				}
			} else if err == nil {
				t.Fatal("failed verification authorized merge continuation")
			}
		})
	}
}

// A known unmergeable PR has no test merge to authorize, but its head-only
// checks retain their existing effect; the CI verifier does not decide merge
// policy. Unknown mergeability, in contrast, is incomplete mapping evidence.
func TestCITargetKnownUnmergeablePreservesHeadOnlyEvidence(t *testing.T) {
	head, base := strings.Repeat("a", 40), strings.Repeat("b", 40)
	client, done := ciClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/acme/widgets/pulls/17" {
			t.Errorf("unexpected read %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `{"id":17,"node_id":"PR_17","number":17,"title":"fixture","state":"open","html_url":"https://github.test/acme/widgets/pull/17","head":{"ref":"feature","sha":%q},"base":{"ref":"main","sha":%q,"repo":{"id":9123,"full_name":"acme/widgets"}},"mergeable":false}`, head, base)
	}))
	defer done()
	mapping := client.VerifyCITarget(context.Background(), "token", "acme", "widgets", 9123, 17, 17, head, "feature", "main")
	if mapping.State != "head_only" || mapping.TestMergeSHA != "" || len(mapping.Failures) != 0 {
		t.Fatalf("head-only policy changed: %+v", mapping)
	}
}
