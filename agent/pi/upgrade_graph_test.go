package piresources

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"testing"
)

func TestPiUpgradePreservesFormerLockedGraph(t *testing.T) {
	// Digest of the source lock copied before #301, not a newly resolved 1.4.0 graph.
	data, err := os.ReadFile("upgrade-source/package-lock.json")
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != "3c0c44f0a87f0aef74d87fafe5770792980c842c779add1f6615075a35a6fa03" {
		t.Fatal("historical 1.4.0 dependency graph changed")
	}
	for _, tc := range []struct{ path, version string }{{"package.json", "1.10.0"}, {"upgrade-source/package.json", "1.4.0"}} {
		data, err := os.ReadFile(tc.path)
		if err != nil {
			t.Fatal(err)
		}
		var manifest struct{ Dependencies map[string]string }
		if err := json.Unmarshal(data, &manifest); err != nil {
			t.Fatal(err)
		}
		if manifest.Dependencies["@earendil-works/pi-coding-agent"] != tc.version {
			t.Fatalf("%s is not pinned to %s", tc.path, tc.version)
		}
	}
}
