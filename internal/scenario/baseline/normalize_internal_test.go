package baseline

import (
	"bytes"
	"testing"
)

// TestDropCommentEditsNeedsAnOmnigrexAppEditor pins who edits: only an
// Omnigrex App's edit of an Omnigrex-class comment is dropped, and an edit
// by a human or another App stays even when the comment keeps its marker.
func TestDropCommentEditsNeedsAnOmnigrexAppEditor(t *testing.T) {
	transcript := []byte(`mutations:
  1. alice PATCH /repos/acme/widgets/issues/comments class="omnigrex" number="1"
  2. ci-helper[bot] PATCH /repos/acme/widgets/issues/comments class="omnigrex" number="1"
  3. omnigrex-developer[bot] PATCH /repos/acme/widgets/issues/comments class="omnigrex" number="1"
issues:
  (none)
`)
	want := []byte(`mutations:
  1. alice PATCH /repos/acme/widgets/issues/comments class="omnigrex" number="1"
  2. ci-helper[bot] PATCH /repos/acme/widgets/issues/comments class="omnigrex" number="1"
issues:
  (none)
`)
	if got := dropCommentEdits(transcript); !bytes.Equal(got, want) {
		t.Fatalf("dropCommentEdits() =\n%s\nwant\n%s", got, want)
	}
}
