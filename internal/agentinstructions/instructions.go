// Package agentinstructions composes current-deployment guidance without persisting it as session authority.
package agentinstructions

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jozala/omnigrex/internal/role"
)

const (
	maxFileBytes         = 64 << 10
	maxOperatorJSONBytes = 64 << 10
)

//go:embed platform.md
var platform string

// ciEvidence is the platform guidance on reading CI, and defaultBranch on
// refreshing the default branch: each names tools that not every Role is
// granted, such as the Dispatcher (M7-Q19), so each replaces its marker in
// the platform instructions only of a Role granted its tools.
//
//go:embed ci.md
var ciEvidence string

//go:embed default_branch.md
var defaultBranch string

const (
	ciMarker            = "{{ci_evidence}}"
	defaultBranchMarker = "{{default_branch}}"
)

// Attribution and licensing for the adapted procedure live in THIRD_PARTY_NOTICES.md.
//
//go:embed planner.md
var plannerDiscovery string

// developerPublication is the Developer's publication guidance, and
// reviewerEvidence the Reviewer's review evidence guidance: each names only
// tools its own Role is granted, so neither is composed for another Role.
//
//go:embed developer.md
var developerPublication string

//go:embed reviewer.md
var reviewerEvidence string

// clarification is the guidance of the clarification group: how to ask a
// human and how to continue with the answers. It names the group's tools, so
// it is composed only for a Role the group is granted to.
//
//go:embed clarification.md
var clarification string

// Operator is an immutable startup-loaded set of deployment instructions.
// Its zero value adds no operator guidance.
type Operator struct {
	common string
	roles  map[role.ID]string
}

// Load reads optional common.md and roles/<ROLE>.md files once, validating them against the deployment catalog.
func Load(directory string, policies role.PolicyCatalog) (Operator, error) {
	if directory == "" {
		return Operator{}, nil
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return Operator{}, fmt.Errorf("read agent instructions directory: %w", err)
	}
	result := Operator{roles: make(map[role.ID]string)}
	for _, entry := range entries {
		switch entry.Name() {
		case "common.md":
			result.common, err = readFile(filepath.Join(directory, entry.Name()))
		case "roles":
			var files []os.DirEntry
			files, err = os.ReadDir(filepath.Join(directory, entry.Name()))
			if err != nil {
				break
			}
			for _, file := range files {
				id := role.ID(strings.TrimSuffix(file.Name(), ".md"))
				if _, known := policies.Lookup(id); !known || file.Name() != string(id)+".md" {
					return Operator{}, fmt.Errorf("unknown agent instructions Role file %q", file.Name())
				}
				result.roles[id], err = readFile(filepath.Join(directory, "roles", file.Name()))
				if err != nil {
					break
				}
			}
		default:
			return Operator{}, fmt.Errorf("unexpected agent instructions entry %q", entry.Name())
		}
		if err != nil {
			return Operator{}, fmt.Errorf("load agent instructions %s: %w", entry.Name(), err)
		}
	}
	// Bound the escaped operator contribution as well as each file's raw bytes,
	// leaving room for platform, Stage, Profile, and tool configuration.
	// The Pi adapter separately checks the complete serialized configuration.
	for _, id := range policies.Roles() {
		encoded, err := json.Marshal(result.common + "\n\n" + result.roles[id])
		if err != nil || len(encoded) > maxOperatorJSONBytes {
			return Operator{}, fmt.Errorf("combined common and %s instructions exceed the %d-byte JSON-encoded budget", id, maxOperatorJSONBytes)
		}
	}
	return result, nil
}

func readFile(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s must be a regular file", filepath.Base(path))
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	info, err = file.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s must be a regular file", filepath.Base(path))
	}
	content, err := io.ReadAll(io.LimitReader(file, maxFileBytes+1))
	if err != nil {
		return "", err
	}
	if len(content) > maxFileBytes || !utf8.Valid(content) || strings.ContainsRune(string(content), '\x00') {
		return "", fmt.Errorf("%s must be UTF-8 text without NUL and at most %d bytes", filepath.Base(path), maxFileBytes)
	}
	return strings.TrimSpace(string(content)), nil
}

// platformText is the platform guidance of policy: the CI evidence lines
// and the default-branch paragraph stay at their places in it for a Role
// granted their tools and are left out for any other.
func platformText(policy role.Policy) string {
	ci, refresh := "", ""
	if slices.Contains(policy.MCPTools, "get_check_runs") {
		ci = ciEvidence
	}
	if slices.Contains(policy.MCPTools, "refresh_default_branch") {
		refresh = strings.TrimSpace(defaultBranch) + "\n\n"
	}
	text := strings.Replace(platform, ciMarker+"\n", ci, 1)
	text = strings.Replace(text, defaultBranchMarker+"\n\n", refresh, 1)
	return strings.TrimSpace(text)
}

// Stage is the coordinator guidance of the Stage one Turn serves: the Stage
// identity, Role, and instructions. The coordinator that owns the Stage
// supplies it; the zero Stage adds no Stage guidance. Guidance that holds
// whatever Stage a Role serves is the Role's own (LL2).
type Stage struct {
	ID           string
	Role         role.ID
	Instructions string
}

// Compose uses the running binary's platform/Stage guidance and startup-loaded operator files.
// Repository Profile provenance is separate; never reload a composed historical prompt here.
func (operator Operator) Compose(policy role.Policy, stage Stage, repositoryInstructions string) string {
	sections := []string{platformText(policy)}
	appendSection := func(title, content string) {
		if strings.TrimSpace(content) != "" {
			sections = append(sections, "## "+title+"\n\n"+strings.TrimSpace(content))
		}
	}
	if !policy.AllowFileEdits {
		appendSection("Role workspace constraints", "Inspect and verify without intentionally modifying tracked repository files.")
	}
	if policy.DiscardWorkspace {
		appendSection("Workspace lifetime", "Verification may create temporary files; Omnigrex discards workspace changes after the Agent Turn.")
	}
	switch policy.Role {
	case role.Planner:
		appendSection("Built-in Planner discovery", plannerDiscovery)
	case role.Developer:
		appendSection("Developer publication", developerPublication)
	case role.Reviewer:
		appendSection("Reviewer evidence", reviewerEvidence)
	}
	if slices.Contains(policy.MCPTools, "request_clarification") {
		appendSection("Asking a human", clarification)
	}
	appendSection("Current Stage: "+stage.ID, stage.Instructions)
	appendSection("Operator common guidance", operator.common)
	appendSection("Operator Role guidance: "+string(policy.Role), operator.roles[policy.Role])
	appendSection("Repository Agent Profile", repositoryInstructions)
	return strings.Join(sections, "\n\n")
}
