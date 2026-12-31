//go:build integration && microsandbox && cgo && linux

package microsandbox

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/superradcompany/microsandbox/sdk/go"
)

// Assert what is actually loaded/packaged, not only that go.mod and msb --version
// look plausible. A stale FFI or firmware can otherwise survive a CLI-only bump.
func TestNativeCoordinatedReleasePayload(t *testing.T) {
	backend, _, _ := nativeFixture(t)
	resolved, err := sdk.ResolveRuntime(sdk.RuntimeConfig{})
	if err != nil || resolved.MSBPath != backend.options.Executable || resolved.LibkrunfwPath != backend.options.Firmware {
		t.Fatalf("explicit deployment runtime overrides lost: %+v, %v", resolved, err)
	}
	if selected, err := sdk.ConfiguredContext(); err != nil || selected.Kind() != sdk.ContextLocal {
		t.Fatalf("context: %+v, %v", selected, err)
	}
	assertReleaseSHA256(t, backend.options.Executable, "bb2eca72f33bd845c65c7f693d4e12a2e1c0bab3d6c931aef84af6173b15fc5e")
	assertReleaseSHA256(t, backend.options.Firmware, "2b7ac057570c7b83ea418ddb88e5b6f1767427c3bf341837cc47123fdc83e161")
	maps, err := os.ReadFile("/proc/self/maps")
	if err != nil {
		t.Fatal(err)
	}
	libraries := map[string]bool{}
	for _, line := range strings.Split(string(maps), "\n") {
		if !strings.Contains(line, "libmicrosandbox_go_ffi") {
			continue
		}
		fields := strings.Fields(line)
		path := fields[len(fields)-1]
		if !strings.HasPrefix(path, backend.options.Home+"/lib/v0.8.7/") {
			t.Fatalf("unexpected loaded SDK FFI: %s", path)
		}
		libraries[path] = true
	}
	if len(libraries) != 1 {
		t.Fatalf("loaded FFI libraries: %d, want exactly one", len(libraries))
	}
	for path := range libraries {
		assertReleaseSHA256(t, path, "76b4593b62cc2899e5913328af1c8b815dad7bf55f05c577fd258f98b55b713b")
	}
	agentd := os.Getenv("MSB_AGENTD_PATH")
	if agentd != "/usr/local/lib/omnigrex/agentd" {
		t.Fatalf("patched external agentd override: %q", agentd)
	}
	data, err := os.ReadFile("/usr/share/omnigrex/microsandbox-agentd-source")
	if err != nil || strings.TrimSpace(string(data)) != "0d33a45a4f2aaea690da2aeef0d5b8a81317dbd0 patched-domain-cgroups" {
		t.Fatalf("patched source provenance: %q, %v", data, err)
	}
	if stat, err := os.Stat(agentd); err != nil || stat.Mode()&0111 == 0 {
		t.Fatal("patched agentd payload is not executable")
	}
	t.Log("COORDINATED RELEASE PASS: sdk=0.8.7 cli_sha256=pass firmware_sha256=pass loaded_ffi_sha256=pass backend=local explicit_paths=preserved agentd=patched-v0.8.7")
}

func assertReleaseSHA256(t *testing.T, path, expected string) {
	t.Helper()
	file, err := os.Open(filepath.Clean(path))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%x", digest.Sum(nil)); got != expected {
		t.Fatalf("release payload checksum for %s: got %s want %s", path, got, expected)
	}
}
