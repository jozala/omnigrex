package fakegithub

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
)

// zeroSHA is the before SHA of a push that creates its branch.
const zeroSHA = "0000000000000000000000000000000000000000"

// commit is one snapshot of the repository's files.
type commit struct {
	sha    string
	parent string
	// merged is the second parent of a merge commit (MergeBranch), "" for
	// a commit on one parent.
	merged      string
	files       map[string]string
	committedAt time.Time
	// message is the commit message, "" for a commit that records none,
	// such as the initial one; app marks a commit an App wrote through the
	// contents API or created through the git data API.
	message string
	app     bool
}

// parents are the commit's parents, the first one first.
func (recorded *commit) parents() []string {
	var parents []string
	if recorded.parent != "" {
		parents = append(parents, recorded.parent)
	}
	if recorded.merged != "" {
		parents = append(parents, recorded.merged)
	}
	return parents
}

// recordCommit stores a commit of files on parent and returns its SHA. The
// SHA derives from the commit's position, parent, and contents. The commit
// is committed now, to the second, by the clock that also stamps the
// repository activity (UseCommentClock). Callers hold the mutex or
// construct.
func (server *Server) recordCommit(parent string, files map[string]string) string {
	server.commitCount++
	digest := sha1.New()
	fmt.Fprintf(digest, "commit %d\nparent %s\n", server.commitCount, parent)
	for _, path := range slices.Sorted(maps.Keys(files)) {
		fmt.Fprintf(digest, "%q %q\n", path, files[path])
	}
	sha := hex.EncodeToString(digest.Sum(nil))
	snapshot := map[string]string{}
	maps.Copy(snapshot, files)
	server.commits[sha] = &commit{sha: sha, parent: parent, files: snapshot, committedAt: server.commentTime().UTC().Truncate(time.Second)}
	return sha
}

// compare answers GET /compare/{base}...{head} from the commit history:
// each side is a branch or a commit, ahead_by counts the commits of head
// that base lacks, and behind_by those of base that head lacks. A head that
// SetMergeability made behind its open Pull Request's base branch is behind
// by at least one commit, so the comparison agrees with mergeable_state.
// Callers hold the mutex.
func (server *Server) compare(basehead string) (int, any, *apiError) {
	base, head, found := strings.Cut(basehead, "...")
	resolve := func(name string) string {
		if sha, branch := server.branches[name]; branch {
			return sha
		}
		if _, commit := server.commits[name]; commit {
			return name
		}
		return ""
	}
	baseSHA, headSHA := resolve(base), resolve(head)
	if !found || baseSHA == "" || headSHA == "" {
		return 0, nil, failure(http.StatusNotFound, "Not Found")
	}
	ahead, behind := server.missing(headSHA, baseSHA), server.missing(baseSHA, headSHA)
	for _, target := range server.items {
		if target.pull == nil || target.state != "open" || target.pull.headSHA != headSHA || target.pull.baseRef != base {
			continue
		}
		if state, _ := server.mergeableState(target); state == "behind" {
			behind = max(behind, 1)
		}
	}
	status := "identical"
	switch {
	case ahead > 0 && behind > 0:
		status = "diverged"
	case ahead > 0:
		status = "ahead"
	case behind > 0:
		status = "behind"
	}
	// Find a common ancestor from repository history, not the caller's
	// desired answer. Prefer a common ancestor not reachable from another
	// common ancestor (a merge base).
	baseHistory, headHistory := server.history(baseSHA), server.history(headSHA)
	common := []string{}
	for sha := range baseHistory {
		if headHistory[sha] {
			common = append(common, sha)
		}
	}
	slices.Sort(common)
	mergeBase := ""
	for _, candidate := range common {
		latest := true
		for _, other := range common {
			if candidate != other && server.history(other)[candidate] {
				latest = false
				break
			}
		}
		if latest {
			mergeBase = candidate
			break
		}
	}
	return ok(map[string]any{"status": status, "ahead_by": ahead, "behind_by": behind, "total_commits": ahead,
		"base_commit": map[string]any{"sha": baseSHA}, "merge_base_commit": map[string]any{"sha": mergeBase}})
}

// missing counts the commits of the history of from that the history of
// other lacks, along every parent. Callers hold the mutex.
func (server *Server) missing(from, other string) int {
	history := server.history(other)
	count := 0
	for sha := range server.history(from) {
		if !history[sha] {
			count++
		}
	}
	return count
}

// history is the set of the commit sha and its ancestors, along every
// parent. Callers hold the mutex.
func (server *Server) history(sha string) map[string]bool {
	seen := map[string]bool{}
	pending := []string{sha}
	for len(pending) > 0 {
		next := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		recorded := server.commits[next]
		if recorded == nil || seen[next] {
			continue
		}
		seen[next] = true
		pending = append(pending, recorded.parents()...)
	}
	return seen
}

// DefaultBranchHead returns the head commit of the default branch.
func (server *Server) DefaultBranchHead() string {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	return server.branches[server.defaultBranch]
}

// CommitDefaultBranch pushes one commit that writes files onto the default
// branch as user and returns its SHA.
func (server *Server) CommitDefaultBranch(user User, files map[string]string) (string, error) {
	return server.push(user, server.defaultBranch, "Update "+server.defaultBranch, files)
}

// RemoveDefaultBranchFiles pushes one commit that removes the files at paths
// from the default branch as user and returns its SHA.
func (server *Server) RemoveDefaultBranchFiles(user User, paths ...string) (string, error) {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	pusher, err := server.human(user)
	if err != nil {
		return "", err
	}
	parent := server.branches[server.defaultBranch]
	snapshot := maps.Clone(server.commits[parent].files)
	for _, path := range paths {
		if _, present := snapshot[path]; !present {
			return "", fmt.Errorf("fakegithub: no file %q on the default branch", path)
		}
		delete(snapshot, path)
	}
	head := server.recordCommit(parent, snapshot)
	server.advanceBranch(pusher, server.defaultBranch, head, "push")
	return head, nil
}

// PushBranch pushes one commit that writes files onto branch as user and
// returns its SHA. A new branch starts at the default branch head; an open
// Pull Request from branch is synchronized to the new head.
func (server *Server) PushBranch(user User, branch string, files map[string]string) (string, error) {
	return server.push(user, branch, "Update "+branch, files)
}

// PushCommit pushes one commit with message that writes files onto branch
// as user, as PushBranch does, and returns its SHA.
func (server *Server) PushCommit(user User, branch, message string, files map[string]string) (string, error) {
	return server.push(user, branch, message, files)
}

func (server *Server) push(user User, branch, message string, files map[string]string) (string, error) {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	pusher, err := server.human(user)
	if err != nil {
		return "", err
	}
	if !validBranch(branch) {
		return "", fmt.Errorf("fakegithub: invalid branch %q", branch)
	}
	parent, exists := server.branches[branch]
	if !exists {
		if conflict := server.refConflict(branch); conflict != "" {
			return "", fmt.Errorf("fakegithub: cannot lock ref 'refs/heads/%s': 'refs/heads/%s' exists", branch, conflict)
		}
		parent = server.branches[server.defaultBranch]
	}
	head, err := server.writeCommit(parent, files)
	if err != nil {
		return "", err
	}
	server.commits[head].message = message
	server.advanceBranch(pusher, branch, head, "push")
	return head, nil
}

// MergeBranch pushes onto branch, as user, a merge commit with message
// whose first parent is the head of branch and whose second is the head of
// from, as git merge --no-ff does, and returns its SHA. The merge holds the
// files of branch with those of from written over them; the fake models no
// deletion and no conflict.
func (server *Server) MergeBranch(user User, branch, from, message string) (string, error) {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	pusher, err := server.human(user)
	if err != nil {
		return "", err
	}
	parent, exists := server.branches[branch]
	merged, found := server.branches[from]
	if !exists || !found || parent == merged {
		return "", fmt.Errorf("fakegithub: cannot merge %q into %q", from, branch)
	}
	snapshot := maps.Clone(server.commits[parent].files)
	maps.Copy(snapshot, server.commits[merged].files)
	head := server.recordCommit(parent, snapshot)
	server.commits[head].merged, server.commits[head].message = merged, message
	server.advanceBranch(pusher, branch, head, "push")
	return head, nil
}

// ResetBranch force-pushes branch, as user, to the commit sha, which any
// branch may hold, as a human resets a branch to another commit.
func (server *Server) ResetBranch(user User, branch, sha string) error {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	pusher, err := server.human(user)
	if err != nil {
		return err
	}
	if _, exists := server.branches[branch]; !exists || server.commits[sha] == nil {
		return fmt.Errorf("fakegithub: cannot reset %q to %q", branch, sha)
	}
	server.advanceBranch(pusher, branch, sha, "force_push")
	return nil
}

// RenameFile pushes onto branch, as user, a commit that moves the file
// from to the path to, unchanged, and returns its SHA; GitHub lists the
// move as a rename.
func (server *Server) RenameFile(user User, branch, from, to string) (string, error) {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	pusher, err := server.human(user)
	if err != nil {
		return "", err
	}
	parent, exists := server.branches[branch]
	if !exists {
		return "", fmt.Errorf("fakegithub: no branch %q", branch)
	}
	snapshot := maps.Clone(server.commits[parent].files)
	content, found := snapshot[from]
	if !found || !validPath(to) || from == to {
		return "", fmt.Errorf("fakegithub: cannot move %q to %q", from, to)
	}
	delete(snapshot, from)
	snapshot[to] = content
	head := server.recordCommit(parent, snapshot)
	server.advanceBranch(pusher, branch, head, "push")
	return head, nil
}

// writeCommit stores the commit that writes files onto parent. Callers hold
// the mutex.
func (server *Server) writeCommit(parent string, files map[string]string) (string, error) {
	base := server.commits[parent]
	if base == nil {
		return "", fmt.Errorf("fakegithub: unknown commit %q", parent)
	}
	snapshot := maps.Clone(base.files)
	changed := false
	for _, path := range slices.Sorted(maps.Keys(files)) {
		if !validPath(path) {
			return "", fmt.Errorf("fakegithub: invalid file path %q", path)
		}
		previous, present := snapshot[path]
		changed = changed || !present || previous != files[path]
		snapshot[path] = files[path]
	}
	if !changed {
		return "", errors.New("fakegithub: the commit changes nothing")
	}
	return server.recordCommit(parent, snapshot), nil
}

// advanceBranch moves branch to head as pusher, records the push, and emits
// its push delivery and the pull_request.synchronize of every open Pull
// Request from branch. Callers hold the mutex.
func (server *Server) advanceBranch(pusher *account, branch, head, kind string) {
	before, exists := server.branches[branch]
	if !exists {
		before = zeroSHA
	}
	parent := server.commits[head].parent
	var previous map[string]string
	if base := server.commits[parent]; base != nil {
		previous = base.files
	}
	server.branches[branch] = head
	server.recordActivity(pusher, branch, before, head, kind)
	server.logMutation(pusher, "PUSH", server.repositoryPath("/git/refs/heads/"+branch), map[string]string{
		"branch": branch, "before": before, "after": head,
	})
	var added, modified, removed []string
	current := server.commits[head].files
	for _, path := range slices.Sorted(maps.Keys(current)) {
		content, present := previous[path]
		switch {
		case !present:
			added = append(added, path)
		case content != current[path]:
			modified = append(modified, path)
		}
	}
	for _, path := range slices.Sorted(maps.Keys(previous)) {
		if _, present := current[path]; !present {
			removed = append(removed, path)
		}
	}
	headCommit := map[string]any{
		"id": head, "tree_id": head, "message": "Update " + branch, "timestamp": server.now(),
		"added": nonNil(added), "modified": nonNil(modified), "removed": nonNil(removed),
		"author":    map[string]any{"name": pusher.login, "username": pusher.login},
		"committer": map[string]any{"name": pusher.login, "username": pusher.login},
	}
	server.emit("push", "", pusher, map[string]any{
		"ref": "refs/heads/" + branch, "before": before, "after": head, "created": !exists, "deleted": false, "forced": false,
		"base_ref": nil, "compare": fmt.Sprintf("%s/%s/%s/compare/%s...%s", htmlBase, server.owner, server.repository, before[:12], head[:12]),
		"pusher": map[string]any{"name": pusher.login}, "head_commit": headCommit, "commits": []any{headCommit},
	})
	for number := 1; number <= server.nextNumber; number++ {
		open := server.items[number]
		if open.pull == nil || open.state != "open" || open.pull.headRef != branch {
			continue
		}
		open.pull.headSHA = head
		server.emit("pull_request", "synchronize", pusher, map[string]any{
			"number": open.number, "before": before, "after": head, "pull_request": server.pullRequestPayload(open),
		})
	}
}

func nonNil(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

// contents resolves path at ref: a file's content, or a directory's direct
// children as (path, type) pairs. Callers hold the mutex.
func (server *Server) contents(path, ref string) (content string, file bool, children [][2]string, err error) {
	snapshot := server.commits[server.resolveRef(ref)]
	if snapshot == nil {
		return "", false, nil, errNotFound
	}
	if content, found := snapshot.files[path]; found {
		return content, true, nil, nil
	}
	prefix := path + "/"
	seen := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(snapshot.files)) {
		rest, inside := strings.CutPrefix(name, prefix)
		if !inside {
			continue
		}
		child, _, nested := strings.Cut(rest, "/")
		if seen[child] {
			continue
		}
		seen[child] = true
		kind := "file"
		if nested {
			kind = "dir"
		}
		children = append(children, [2]string{prefix + child, kind})
	}
	if len(children) == 0 {
		return "", false, nil, errNotFound
	}
	return "", false, children, nil
}

// resolveRef resolves a branch name or commit SHA. Callers hold the mutex.
func (server *Server) resolveRef(ref string) string {
	if ref == "" {
		ref = server.defaultBranch
	}
	if head, found := server.branches[ref]; found {
		return head
	}
	if server.commits[ref] != nil {
		return ref
	}
	if _, found := server.merges[ref]; found {
		return ref
	}
	return ""
}

// testMerge is the test merge commit of an open Pull Request from head onto
// the current tip of base, which GitHub computes for every mergeable open
// Pull Request. The fake repository has no conflicts, so every open Pull
// Request is mergeable. Test merge commits have no files and take no part in
// the commit sequence: their SHA derives only from their parents, and they
// never appear in the mutation log. Callers hold the mutex.
func (server *Server) testMerge(base, head string) string {
	digest := sha1.New()
	fmt.Fprintf(digest, "test merge\nbase %s\nhead %s\n", base, head)
	sha := hex.EncodeToString(digest.Sum(nil))
	server.merges[sha] = [2]string{base, head}
	return sha
}

// gitCommit is the Git commit object of sha with its parents. Callers hold
// the mutex.
func (server *Server) gitCommit(sha string) (map[string]any, bool) {
	var parents []string
	if merge, found := server.merges[sha]; found {
		parents = merge[:]
	} else if snapshot := server.commits[sha]; snapshot != nil {
		parents = snapshot.parents()
	} else {
		return nil, false
	}
	listed := make([]any, 0, len(parents))
	for _, parent := range parents {
		listed = append(listed, map[string]any{"sha": parent, "url": server.apiURL("/git/commits/" + parent)})
	}
	object := map[string]any{"sha": sha, "node_id": "C_" + sha, "url": server.apiURL("/git/commits/" + sha), "parents": listed}
	if snapshot := server.commits[sha]; snapshot != nil {
		object["tree"] = map[string]any{"sha": server.treeOf(snapshot.files)}
		object["message"] = snapshot.message
	}
	return object, true
}

// commitPayload answers GET /commits/{ref} for the commit sha: a recorded
// commit carries its message and its committer's date, as GitHub's commit
// object does, its parents, and the files it changes from its first
// parent; a test merge commit carries none, as nothing reads it. Callers
// hold the mutex.
func (server *Server) commitPayload(sha string) map[string]any {
	payload := map[string]any{"sha": sha, "node_id": "C_" + sha}
	if recorded := server.commits[sha]; recorded != nil {
		payload["commit"] = map[string]any{"message": recorded.message, "committer": map[string]any{"name": "GitHub", "date": recorded.committedAt.Format(time.RFC3339)}}
		parents := []any{}
		for _, parent := range recorded.parents() {
			parents = append(parents, map[string]any{"sha": parent})
		}
		var base map[string]string
		if parent := server.commits[recorded.parent]; parent != nil {
			base = parent.files
		}
		payload["parents"], payload["files"] = parents, fileChanges(base, recorded.files)
	}
	return payload
}

var errNotFound = errors.New("not found")

// refConflict is the existing branch that git cannot hold beside a new
// branch name, since one names a directory of the other, as
// omnigrex/w-1 and omnigrex/w-1/notes do, or "" for none. Callers
// hold the mutex.
func (server *Server) refConflict(name string) string {
	for existing := range server.branches {
		if strings.HasPrefix(name, existing+"/") || strings.HasPrefix(existing, name+"/") {
			return existing
		}
	}
	return ""
}

func validBranch(value string) bool {
	if value == "" || strings.TrimSpace(value) != value || strings.HasPrefix(value, "/") || strings.HasSuffix(value, "/") ||
		strings.HasSuffix(value, ".") || strings.Contains(value, "..") || strings.Contains(value, "//") || strings.Contains(value, "@{") {
		return false
	}
	for _, character := range value {
		if unicode.IsSpace(character) || unicode.IsControl(character) || strings.ContainsRune("~^:?*[\\", character) {
			return false
		}
	}
	return true
}

func validPath(value string) bool {
	if value == "" || strings.HasPrefix(value, "/") || strings.HasSuffix(value, "/") || strings.Contains(value, "\\") {
		return false
	}
	for _, segment := range strings.Split(value, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

// changedFiles are the files a Pull Request changes from its base commit to
// its head (fileChanges). Callers hold the mutex.
func (server *Server) changedFiles(target *item) []any {
	base, head := server.commits[target.pull.baseSHA].files, server.commits[target.pull.headSHA].files
	changes := fileChanges(base, head)
	if server.reportsPatches {
		addPatches(changes, base, head)
	}
	return changes
}

// fileChanges are the files that head changes from base, in path order,
// as GitHub lists them: added, modified, removed, and, for a removed file
// whose content an added one holds, renamed with its previous_filename.
// The fake reports no textual patch, as GitHub does for files without a
// diff, so they offer no commentable lines, unless ReportPatches asks for
// the patches of a Pull Request's files.
func fileChanges(base, head map[string]string) []any {
	removed := map[string]string{}
	for _, path := range slices.Sorted(maps.Keys(base)) {
		if _, present := head[path]; !present {
			removed[path] = base[path]
		}
	}
	changed := []any{}
	for _, path := range slices.Sorted(maps.Keys(head)) {
		previous, present := base[path]
		switch {
		case !present:
			change := map[string]any{"filename": path, "status": "added", "patch": nil}
			for _, from := range slices.Sorted(maps.Keys(removed)) {
				if removed[from] == head[path] {
					change["status"], change["previous_filename"] = "renamed", from
					delete(removed, from)
					break
				}
			}
			changed = append(changed, change)
		case previous != head[path]:
			changed = append(changed, map[string]any{"filename": path, "status": "modified", "patch": nil})
		}
	}
	for _, path := range slices.Sorted(maps.Keys(removed)) {
		changed = append(changed, map[string]any{"filename": path, "status": "removed", "patch": nil})
	}
	return changed
}
