package telemetry_test

// Phase-two slice F2e-3b, LL8 (plan section 3.15): the
// composed_guidance_sha256 span attribute is removed. Nothing in the
// configurable coordinator's launch composes the legacy guidance it
// fingerprinted, so no production source sets it, and the observability
// guides no longer document it: neither the application contract
// (docs/observability/application.md) nor the operators' guide
// (docs/operators/observability.md), which named it the composed-guidance
// fingerprint.

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTheComposedGuidanceFingerprintIsGone(t *testing.T) {
	root := filepath.Join("..", "..")
	for _, name := range []string{"docs/observability/application.md", "docs/operators/observability.md"} {
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		for _, mention := range []string{"composed_guidance_sha256", "composed-guidance", "composed guidance"} {
			if strings.Contains(strings.ToLower(string(content)), mention) {
				t.Errorf("%s still documents the %s attribute", name, mention)
			}
		}
	}
	checked := 0
	for _, tree := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, tree), func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			content, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			checked++
			if strings.Contains(string(content), "composed_guidance") {
				t.Errorf("%s sets the removed composed_guidance_sha256 attribute", path)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if checked == 0 {
		t.Fatal("no production source was checked")
	}
}
