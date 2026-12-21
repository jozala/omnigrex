package fakegithub

import (
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// blobSHA is the Git blob SHA of content, which the contents API reports
// for a file and expects back to update it.
func blobSHA(content string) string {
	digest := sha1.New()
	fmt.Fprintf(digest, "blob %d\x00%s", len(content), content)
	return hex.EncodeToString(digest.Sum(nil))
}

// CommitMessage returns the message of the commit sha that an App wrote
// through the contents API or created through the git data API, and
// whether it is such a commit.
func (server *Server) CommitMessage(sha string) (string, bool) {
	server.mutex.Lock()
	defer server.mutex.Unlock()
	written := server.commits[sha]
	if written == nil || !written.app {
		return "", false
	}
	return written.message, true
}

// createBranchAsApp answers POST /git/refs the way GitHub does for a branch:
// the ref is refs/heads/<branch> of a valid name that does not exist yet,
// at a commit of the repository. The creation is recorded as a push that
// creates the branch, with its webhook, so the mutation log records both
// the call and the push.
func (server *Server) createBranchAsApp(call *request) (int, any, *apiError) {
	var input struct {
		Ref string `json:"ref"`
		SHA string `json:"sha"`
	}
	if err := json.Unmarshal(call.body, &input); err != nil {
		return 0, nil, failure(http.StatusUnprocessableEntity, "Invalid request")
	}
	branch, isBranch := strings.CutPrefix(input.Ref, "refs/heads/")
	if !isBranch || !validBranch(branch) {
		return 0, nil, failure(http.StatusUnprocessableEntity, "Reference name is invalid")
	}
	if server.commits[input.SHA] == nil {
		return 0, nil, failure(http.StatusUnprocessableEntity, "Object does not exist")
	}
	// GitHub refuses a branch that git cannot hold beside an existing one,
	// whose name is a directory of it or the other way round, as it
	// refuses an existing branch.
	if _, exists := server.branches[branch]; exists || server.refConflict(branch) != "" {
		return 0, nil, failure(http.StatusUnprocessableEntity, "Reference already exists")
	}
	server.advanceBranch(call.actor, branch, input.SHA, "push")
	call.details = map[string]string{"branch": branch, "sha": input.SHA}
	return http.StatusCreated, map[string]any{
		"ref": input.Ref, "node_id": "REF_" + branch, "url": server.apiURL("/git/refs/heads/" + branch),
		"object": map[string]any{"type": "commit", "sha": input.SHA, "url": server.apiURL("/git/commits/" + input.SHA)},
	}, nil
}

// writeContentsAsApp answers PUT /contents/{path} the way GitHub does: it
// commits the base64 content of the file at path, with the message, onto
// the head of branch, the default branch when none is named, and pushes the
// commit as a fast-forward, with its webhook and the synchronization of
// every open Pull Request from branch. Updating an existing file needs its
// blob sha, which a stale or missing sha fails. The fake refuses an App's
// write to the default branch, as a protected branch refuses a direct push,
// and a write that changes nothing, which it does not model. A write
// records the branch, the path, and the message.
func (server *Server) writeContentsAsApp(call *request, path string) (int, any, *apiError) {
	var input struct {
		Message string `json:"message"`
		Content string `json:"content"`
		SHA     string `json:"sha"`
		Branch  string `json:"branch"`
	}
	if err := json.Unmarshal(call.body, &input); err != nil || strings.TrimSpace(input.Message) == "" {
		return 0, nil, failure(http.StatusUnprocessableEntity, "Invalid request: message is required")
	}
	content, err := base64.StdEncoding.DecodeString(input.Content)
	if err != nil {
		return 0, nil, failure(http.StatusUnprocessableEntity, "Invalid request: content is not valid Base64")
	}
	if !validPath(path) {
		return 0, nil, failure(http.StatusUnprocessableEntity, "Invalid request: path is invalid")
	}
	branch := input.Branch
	if branch == "" {
		branch = server.defaultBranch
	}
	parent, exists := server.branches[branch]
	switch {
	case !exists:
		return 0, nil, failure(http.StatusNotFound, "Branch %s not found", branch)
	case branch == server.defaultBranch:
		return 0, nil, failure(http.StatusConflict, "fakegithub: Changes must be made through a pull request.")
	}
	previous, present := server.commits[parent].files[path]
	switch {
	case present && input.SHA == "":
		return 0, nil, failure(http.StatusUnprocessableEntity, "Invalid request: \"sha\" wasn't supplied.")
	case present && input.SHA != blobSHA(previous):
		return 0, nil, failure(http.StatusConflict, "%s does not match %s", path, input.SHA)
	}
	head, err := server.writeCommit(parent, map[string]string{path: string(content)})
	if err != nil {
		return 0, nil, failure(http.StatusUnprocessableEntity, "fakegithub: %v", err)
	}
	server.commits[head].message, server.commits[head].app = input.Message, true
	server.advanceBranch(call.actor, branch, head, "push")
	call.details = map[string]string{"branch": branch, "path": path, "message": input.Message}
	status := http.StatusCreated
	if present {
		status = http.StatusOK
	}
	name := path[strings.LastIndex(path, "/")+1:]
	return status, map[string]any{
		"content": map[string]any{"type": "file", "name": name, "path": path, "sha": blobSHA(string(content)), "size": len(content)},
		"commit": map[string]any{
			"sha": head, "message": input.Message, "url": server.apiURL("/git/commits/" + head),
			"parents": []any{map[string]any{"sha": parent, "url": server.apiURL("/git/commits/" + parent)}},
		},
	}, nil
}
