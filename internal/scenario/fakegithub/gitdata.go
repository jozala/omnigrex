package fakegithub

import (
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
)

// The git data API: blobs, trees, commits, and branch updates, as GitHub
// answers them. A tree is a snapshot of the repository's files, named by
// a digest of its entries; every recorded commit has the tree of its
// files. A commit created through the API reaches no branch until a
// branch is created at it or updated to it, and a branch update without
// force moves the branch only as a fast-forward.

// treeOf records the tree of files and returns its SHA. Callers hold the
// mutex.
func (server *Server) treeOf(files map[string]string) string {
	digest := sha1.New()
	fmt.Fprint(digest, "tree\n")
	for _, path := range slices.Sorted(maps.Keys(files)) {
		fmt.Fprintf(digest, "%q %s\n", path, blobSHA(files[path]))
	}
	sha := hex.EncodeToString(digest.Sum(nil))
	if server.trees[sha] == nil {
		server.trees[sha] = maps.Clone(files)
	}
	return sha
}

// createBlob answers POST /git/blobs with the blob of the content, base64
// or utf-8.
func (server *Server) createBlob(call *request) (int, any, *apiError) {
	var input struct {
		Content  *string `json:"content"`
		Encoding string  `json:"encoding"`
	}
	if err := json.Unmarshal(call.body, &input); err != nil || input.Content == nil {
		return 0, nil, failure(http.StatusUnprocessableEntity, "Invalid request: content is required")
	}
	content := *input.Content
	switch input.Encoding {
	case "base64":
		decoded, err := base64.StdEncoding.DecodeString(content)
		if err != nil {
			return 0, nil, failure(http.StatusUnprocessableEntity, "Invalid request: content is not base64")
		}
		content = string(decoded)
	case "", "utf-8":
	default:
		return 0, nil, failure(http.StatusUnprocessableEntity, "Invalid request: unknown encoding %q", input.Encoding)
	}
	sha := blobSHA(content)
	server.blobs[sha] = content
	call.details = map[string]string{"sha": sha}
	return http.StatusCreated, map[string]any{"sha": sha, "url": server.apiURL("/git/blobs/" + sha)}, nil
}

// createTree answers POST /git/trees with the tree of base_tree whose
// blob entries the request sets.
func (server *Server) createTree(call *request) (int, any, *apiError) {
	var input struct {
		BaseTree string `json:"base_tree"`
		Tree     []struct {
			Path string `json:"path"`
			Mode string `json:"mode"`
			Type string `json:"type"`
			SHA  string `json:"sha"`
		} `json:"tree"`
	}
	if err := json.Unmarshal(call.body, &input); err != nil || len(input.Tree) == 0 {
		return 0, nil, failure(http.StatusUnprocessableEntity, "Invalid tree info")
	}
	base, found := server.trees[input.BaseTree]
	if input.BaseTree != "" && !found {
		return 0, nil, failure(http.StatusUnprocessableEntity, "base_tree is not a valid tree oid")
	}
	files := maps.Clone(base)
	if files == nil {
		files = map[string]string{}
	}
	for _, entry := range input.Tree {
		content, known := server.blobs[entry.SHA]
		if !validPath(entry.Path) || entry.Mode != "100644" || entry.Type != "blob" || !known {
			return 0, nil, failure(http.StatusUnprocessableEntity, "Invalid tree info")
		}
		if conflict := pathConflict(files, entry.Path); conflict != "" {
			// git holds no file and directory of one name, and GitHub
			// refuses such a tree with 422; its exact message here is
			// unverified.
			return 0, nil, failure(http.StatusUnprocessableEntity, "GitError: %s and %s cannot both be in a tree", entry.Path, conflict)
		}
		files[entry.Path] = content
	}
	sha := server.treeOf(files)
	call.details = map[string]string{"sha": sha}
	return http.StatusCreated, map[string]any{"sha": sha, "url": server.apiURL("/git/trees/" + sha)}, nil
}

// pathConflict is a path of files that a file at path cannot sit beside
// in a git tree: a file at one of its parent directories, or a file under
// path as a directory; "" when there is none.
func pathConflict(files map[string]string, path string) string {
	for index := range len(path) {
		if path[index] == '/' {
			if _, file := files[path[:index]]; file {
				return path[:index]
			}
		}
	}
	for existing := range files {
		if strings.HasPrefix(existing, path+"/") {
			return existing
		}
	}
	return ""
}

// createGitCommit answers POST /git/commits with a commit of the tree on
// one parent, which no branch reaches yet.
func (server *Server) createGitCommit(call *request) (int, any, *apiError) {
	var input struct {
		Message string   `json:"message"`
		Tree    string   `json:"tree"`
		Parents []string `json:"parents"`
	}
	if err := json.Unmarshal(call.body, &input); err != nil || input.Message == "" {
		return 0, nil, failure(http.StatusUnprocessableEntity, "Invalid request: message is required")
	}
	files, found := server.trees[input.Tree]
	if !found {
		return 0, nil, failure(http.StatusUnprocessableEntity, "Tree SHA does not exist")
	}
	if len(input.Parents) != 1 || server.commits[input.Parents[0]] == nil {
		return 0, nil, failure(http.StatusUnprocessableEntity, "Parent SHA does not exist or is not a commit object")
	}
	sha := server.recordCommit(input.Parents[0], files)
	server.commits[sha].message, server.commits[sha].app = input.Message, true
	call.details = map[string]string{"sha": sha, "parent": input.Parents[0], "message": input.Message}
	object, _ := server.gitCommit(sha)
	return http.StatusCreated, object, nil
}

// updateBranchAsApp answers PATCH /git/refs/heads/{branch}: it moves the
// branch to the commit, without force only when the commit contains the
// branch's head, and records the push. The default branch takes changes
// only through a pull request.
func (server *Server) updateBranchAsApp(call *request, branch string) (int, any, *apiError) {
	var input struct {
		SHA   string `json:"sha"`
		Force bool   `json:"force"`
	}
	if err := json.Unmarshal(call.body, &input); err != nil {
		return 0, nil, failure(http.StatusUnprocessableEntity, "Invalid request")
	}
	head, exists := server.branches[branch]
	switch {
	case !exists:
		return 0, nil, failure(http.StatusUnprocessableEntity, "Reference does not exist")
	case server.commits[input.SHA] == nil:
		return 0, nil, failure(http.StatusUnprocessableEntity, "Object does not exist")
	case branch == server.defaultBranch:
		return 0, nil, failure(http.StatusUnprocessableEntity, "Protected branch update failed for refs/heads/%s.", branch)
	case !input.Force && !server.history(input.SHA)[head]:
		return 0, nil, failure(http.StatusUnprocessableEntity, "Update is not a fast forward")
	}
	if input.SHA != head {
		kind := "push"
		if !server.history(input.SHA)[head] {
			kind = "force_push"
		}
		server.advanceBranch(call.actor, branch, input.SHA, kind)
	}
	call.details = map[string]string{"branch": branch, "sha": input.SHA, "force": fmt.Sprint(input.Force)}
	return http.StatusOK, map[string]any{
		"ref": "refs/heads/" + branch, "node_id": "REF_" + branch, "url": server.apiURL("/git/refs/heads/" + branch),
		"object": map[string]any{"type": "commit", "sha": input.SHA, "url": server.apiURL("/git/commits/" + input.SHA)},
	}, nil
}
