package definition_test

// The Definition snapshot of an Attempt (Q8, plan section 3.1): canonical
// JSON with its content hash and source commit, stored content-addressed like
// runtime_profile_contracts, so every activation of the Attempt uses it even
// after the default branch changes.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/coordinator/definition"
	"github.com/jozala/omnigrex/internal/role"
)

// reformatted is walkingSkeleton with other key order, flow and block styles,
// quoting, and comments: the same Definition.
const reformatted = `# The walking skeleton, written differently.
stages:
  development:
    outcomes: { published: { ends_attempt: true, kind: "change_proposal_published" } }
    triggers: [ { omnigrex_event: workflow.started } ]
    inputs:
      - issue
    instructions: "Implement the Issue and open one Change Proposal."
    profile: developer   # bound Agent Profile
version: 1
`

func snapshotOf(t *testing.T, content, commit string) definition.Snapshot {
	t.Helper()
	snapshot, err := mustParse(t, definitionX, content).Snapshot(commit)
	if err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}
	return snapshot
}

func TestSnapshotIsCanonicalJSONWithItsContentHash(t *testing.T) {
	snapshot := snapshotOf(t, walkingSkeleton, commitA)
	var object map[string]json.RawMessage
	if err := json.Unmarshal(snapshot.Canonical, &object); err != nil || len(object) == 0 {
		t.Fatalf("Canonical = %s is not a non-empty JSON object: %v", snapshot.Canonical, err)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, snapshot.Canonical); err != nil || !bytes.Equal(compact.Bytes(), snapshot.Canonical) {
		t.Errorf("Canonical = %s is not compact JSON", snapshot.Canonical)
	}
	digest := sha256.Sum256(snapshot.Canonical)
	if snapshot.Hash != hex.EncodeToString(digest[:]) {
		t.Errorf("Hash = %s, want the lowercase hex SHA-256 of Canonical %s", snapshot.Hash, hex.EncodeToString(digest[:]))
	}
	if snapshot.SourceCommit != commitA {
		t.Errorf("SourceCommit = %q, want %s", snapshot.SourceCommit, commitA)
	}
	if again := snapshotOf(t, walkingSkeleton, commitA); !bytes.Equal(again.Canonical, snapshot.Canonical) || again.Hash != snapshot.Hash {
		t.Error("Snapshot() is not deterministic")
	}
}

// Equal Definitions have one snapshot content, whatever their formatting,
// and the content does not depend on the commit it was loaded from, so the
// content-addressed table stores it once.
func TestSnapshotContentIsIndependentOfFormattingAndCommit(t *testing.T) {
	original := snapshotOf(t, walkingSkeleton, commitA)
	if other := snapshotOf(t, reformatted, commitB); !bytes.Equal(other.Canonical, original.Canonical) || other.Hash != original.Hash {
		t.Errorf("reformatted Definition at another commit has content\n%s\nwant\n%s", other.Canonical, original.Canonical)
	} else if other.SourceCommit != commitB {
		t.Errorf("SourceCommit = %q, want %s", other.SourceCommit, commitB)
	}
	if bytes.Contains(original.Canonical, []byte(commitA)) {
		t.Error("Canonical content contains the source commit")
	}
}

func TestSnapshotContentChangesWithTheDefinition(t *testing.T) {
	original := snapshotOf(t, walkingSkeleton, commitA)
	for name, changed := range map[string]string{
		"instructions": strings.Replace(walkingSkeleton, "open one Change Proposal", "open a Change Proposal", 1),
		"profile":      strings.Replace(walkingSkeleton, "profile: developer", "profile: implementer", 1),
		"outcome name": strings.Replace(walkingSkeleton, "published:", "opened:", 1),
		"ends_attempt": strings.Replace(walkingSkeleton, "ends_attempt: true", "ends_attempt: false", 1),
		"inputs":       strings.Replace(walkingSkeleton, "    inputs: [issue]\n", "", 1),
	} {
		if snapshot := snapshotOf(t, changed, commitA); snapshot.Hash == original.Hash {
			t.Errorf("changing the %s keeps the snapshot hash", name)
		}
	}
}

func TestSnapshotNeedsASourceCommit(t *testing.T) {
	for _, commit := range []string{"", "main", strings.Repeat("A", 40)} {
		if _, err := mustParse(t, definitionX, walkingSkeleton).Snapshot(commit); err == nil {
			t.Errorf("Snapshot(%q) succeeded without an exact lowercase commit SHA", commit)
		}
	}
}

// An activation reads its Stage from the restored snapshot, never from the
// default branch.
func TestRestoreReturnsTheSnapshottedDefinition(t *testing.T) {
	snapshot := snapshotOf(t, walkingSkeleton, commitA)
	restored, err := definition.Restore(snapshot.Hash, bytes.Clone(snapshot.Canonical))
	if err != nil {
		t.Fatalf("Restore() error = %v", err)
	}
	if restored.Name() != "x" {
		t.Errorf("restored Name() = %q, want x", restored.Name())
	}
	again, err := restored.Snapshot(commitA)
	if err != nil || !bytes.Equal(again.Canonical, snapshot.Canonical) || again.Hash != snapshot.Hash {
		t.Fatalf("restored Snapshot() = (%s, %v), want the original content", again.Canonical, err)
	}
	stage, found := restored.Stage("development")
	if !found || stage.Profile() != "developer" {
		t.Fatalf("restored Stage(development) = (%+v, %t)", stage, found)
	}
	source := &evidence{proposal: definition.ChangeProposalEvidence{Associated: true, Open: true, Head: publishedHead, PublishedHead: publishedHead}}
	if declaration, err := stage.Declare(t.Context(), role.Developer, "published", source); err != nil || !declaration.EndsAttempt {
		t.Fatalf("restored Declare() = (%+v, %v), want the published outcome that ends the Attempt", declaration, err)
	}
}

func contentHash(content []byte) string {
	digest := sha256.Sum256(content)
	return hex.EncodeToString(digest[:])
}

// Restore verifies the content hash and rejects content it cannot decode
// into the Definition model: the stored snapshot is corrupt (C10).
func TestRestoreRejectsContentItCannotDecode(t *testing.T) {
	snapshot := snapshotOf(t, walkingSkeleton, commitA)
	for name, content := range map[string][]byte{
		"empty":          nil,
		"not JSON":       []byte("version: 1"),
		"not an object":  []byte(`[1]`),
		"truncated":      snapshot.Canonical[:len(snapshot.Canonical)-1],
		"unknown member": append(append([]byte(`{"unexpected":true,`), snapshot.Canonical[1:len(snapshot.Canonical)-1]...), '}'),
		"unregistered":   bytes.Replace(snapshot.Canonical, []byte("change_proposal_published"), []byte("review_changes_requested"), 1),
		"no Workflow":    bytes.Replace(snapshot.Canonical, []byte(`"name":"x"`), []byte(`"name":""`), 1),
	} {
		if _, err := definition.Restore(contentHash(content), content); !errors.Is(err, definition.ErrInvalidDefinition) {
			t.Errorf("%s: Restore() error = %v, want ErrInvalidDefinition", name, err)
		}
	}
	for name, hash := range map[string]string{
		"another content's hash": snapshotOf(t, strings.Replace(walkingSkeleton, "Implement the Issue", "Implement it", 1), commitA).Hash,
		"uppercase hash":         strings.ToUpper(snapshot.Hash),
		"no hash":                "",
	} {
		if _, err := definition.Restore(hash, snapshot.Canonical); !errors.Is(err, definition.ErrInvalidDefinition) {
			t.Errorf("%s: Restore() error = %v, want ErrInvalidDefinition", name, err)
		}
	}
}

// A snapshot that load-time rules reject today, such as one stored before a
// rule tightened, still restores: an in-flight Attempt keeps running on the
// Definition it started with (Q8, C10). Here its Stage subscribes to an
// event that nothing emits, which Parse rejects.
func TestRestoreKeepsASnapshotThatLaterRulesReject(t *testing.T) {
	snapshot := snapshotOf(t, walkingSkeleton, commitA)
	tightened := bytes.Replace(snapshot.Canonical, []byte(`"workflow.started"`), []byte(`"proposal.published"`), 1)
	if bytes.Equal(tightened, snapshot.Canonical) {
		t.Fatalf("the canonical content %s names no workflow.started event", snapshot.Canonical)
	}
	if _, err := definition.Parse(definitionX, []byte(strings.Replace(walkingSkeleton, "workflow.started", "proposal.published", 1))); !errors.Is(err, definition.ErrInvalidDefinition) {
		t.Fatalf("Parse() of the same Definition error = %v, want ErrInvalidDefinition", err)
	}
	restored, err := definition.Restore(contentHash(tightened), tightened)
	if err != nil {
		t.Fatalf("Restore() error = %v", err)
	}
	stage, found := restored.Stage("development")
	if !found || stage.Profile() != "developer" {
		t.Fatalf("restored Stage(development) = (%+v, %t)", stage, found)
	}
	source := &evidence{proposal: definition.ChangeProposalEvidence{Associated: true, Open: true, Head: publishedHead, PublishedHead: publishedHead}}
	if declaration, err := stage.Declare(t.Context(), role.Developer, "published", source); err != nil || !declaration.EndsAttempt {
		t.Fatalf("restored Declare() = (%+v, %v), want the published outcome that ends the Attempt", declaration, err)
	}
}
