package development_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
)

// Use the real selected bootstrap and mise in the image. Empty writable state,
// disabled networking and a read-only root are imposed by the caller, not mocks.
func TestImageToolchainsSurviveTurnResetWithoutWritableCopies(t *testing.T) {
	if os.Getenv("OMNIGREX_DEVELOPMENT_CACHE_TEST") != "1" {
		t.Skip("run mise run test-development-image-cache")
	}
	goVersion, nodeVersion := os.Getenv("OMNIGREX_EXPECT_GO"), os.Getenv("OMNIGREX_EXPECT_NODE")
	if goVersion == "" || nodeVersion == "" {
		t.Fatal("pass current checkout pins as OMNIGREX_EXPECT_GO and OMNIGREX_EXPECT_NODE")
	}
	selection, err := os.ReadFile("/opt/qualification/selected-bundle.json")
	if err != nil {
		t.Fatal(err)
	}
	var selected struct {
		Resources struct {
			NodeVersion string `json:"node_version"`
		} `json:"resources"`
	}
	if err := json.Unmarshal(selection, &selected); err != nil || selected.Resources.NodeVersion == "" {
		t.Fatalf("missing checkout-selected runtime Node version: %v", err)
	}
	checkout, data := "/workspace", "/home/omnigrex/.local/share/mise"
	if err := os.MkdirAll(checkout, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(checkout, "mise.toml"), []byte(fmt.Sprintf("[tools]\ngo = %q\nnode = %q\n", goVersion, nodeVersion)), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"go", "node"} {
		version := goVersion
		if tool == "node" {
			version = nodeVersion
		}
		root := "/usr/local/share/mise/installs/" + tool + "/" + version
		if err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if stat, ok := info.Sys().(*syscall.Stat_t); !ok || stat.Uid != 0 || stat.Gid != 0 {
				return fmt.Errorf("image distribution not root-owned: %s", path)
			}
			if info.Mode()&os.ModeSymlink == 0 && info.Mode().Perm()&0222 != 0 {
				return fmt.Errorf("writable image distribution: %s", path)
			}
			if info.Mode()&os.ModeSymlink != 0 {
				if target, err := filepath.EvalSymlinks(path); err != nil || !strings.HasPrefix(target, root+"/") {
					return fmt.Errorf("link leaves the image distribution: %s -> %s, %v", path, target, err)
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	for turn := 1; turn <= 2; turn++ {
		t.Logf("matching-pin reset Turn %d", turn)
		// Selected image bootstrap is executed, not a checkout-built substitute.
		command := fmt.Sprintf(`
set -eu
[ "$(command -v go)" = /usr/local/share/mise/installs/go/%s/bin/go ]
[ "$(command -v node)" = /usr/local/share/mise/installs/node/%s/bin/node ]
[ "$(go env GOROOT)" = /usr/local/share/mise/installs/go/%s ]
[ "$(go version)" = "go version go%s linux/amd64" ]
[ "$(node --version)" = v%s ]
[ "$(/usr/local/bin/node --version)" = %s ]
/usr/local/bin/mise ls --current --json | jq -e --arg go "$(go env GOROOT)" --arg node "$(dirname "$(dirname "$(command -v node)")")" \
  '(.go | any(.active and .installed and .install_path == $go)) and (.node | any(.active and .installed and .install_path == $node))' >/dev/null
`, goVersion, nodeVersion, goVersion, goVersion, nodeVersion, selected.Resources.NodeVersion)
		// The selected executable runs both setup and the assertions.
		output := imageBootstrap(t, command)
		for _, tool := range []string{"go", "node"} {
			version := goVersion
			if tool == "node" {
				version = nodeVersion
			}
			assertToolDiagnostic(t, output, tool, version, "image")
		}

		if !strings.Contains(output, "repository environment ready") {
			t.Fatal("missing readiness marker")
		}
		entries, err := os.ReadDir(filepath.Join(data, "installs"))
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("distribution copied into writable storage: %v", entries)
		}
		// Seed an obsolete writable install; the next Turn must discard it.
		if err := os.MkdirAll(filepath.Join(data, "installs", "stale", "0.0.1"), 0700); err != nil {
			t.Fatal(err)
		}
	}
}

func imageBootstrap(t *testing.T, script string) string {
	t.Helper()
	command := exec.CommandContext(t.Context(), "/usr/local/bin/omnigrex-environment", "run", "/bin/sh", "-ec", script)
	command.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/tmp", `OMNIGREX_RUNTIME_ENV_KEYS=["HOME"]`}
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("selected bootstrap: %v\n%s", err, output)
	}
	return string(output)
}

// Only the mirror serves synthetic distributions. This exercises the real core
// installers without large downloads or changes to production verification.
func TestImageToolchainFallbackIsIndependentAndDisposable(t *testing.T) {
	if os.Getenv("OMNIGREX_DEVELOPMENT_CACHE_TEST") != "1" {
		t.Skip("run mise run test-development-image-cache")
	}
	goImage, nodeImage := os.Getenv("OMNIGREX_EXPECT_GO"), os.Getenv("OMNIGREX_EXPECT_NODE")
	if goImage == "" || nodeImage == "" {
		t.Fatal("pass current checkout tool pins")
	}
	const goFallback = "1.26.9"
	const nodeFallback = "24.21.1"
	// Go's core backend resolves release tags independently of its archive
	// mirror. A local Git fixture prevents even version lookup using GitHub.
	repo := t.TempDir()
	gitEnv := []string{"PATH=/usr/bin:/bin", "HOME=" + repo}
	run(t, repo, gitEnv, "/usr/bin/git", "init", "--quiet")
	run(t, repo, gitEnv, "/usr/bin/git", "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "--quiet", "--allow-empty", "-m", "fixture")
	for _, version := range []string{goFallback, goImage} {
		run(t, repo, gitEnv, "/usr/bin/git", "tag", "go"+version)
	}
	goArchive := fixtureDistribution(t, "go", goFallback)
	nodeArchive := fixtureDistribution(t, "node", nodeFallback)
	var requests, goDownloads, nodeDownloads atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch r.URL.Path {
		case "/index.json":
			_, _ = w.Write([]byte(`[{"version":"v24.21.1","date":"2027-01-01","files":["linux-x64"],"npm":"11.0.0","v8":"13.0.0","uv":"1.0.0","zlib":"1.0.0","openssl":"3.0.0","modules":"137","lts":false,"security":false}]`))
		case "/go1.26.9.linux-amd64.tar.gz":
			goDownloads.Add(1)
			_, _ = w.Write(goArchive)
		case "/go1.26.9.linux-amd64.tar.gz.sha256":
			fmt.Fprintf(w, "%x", sha256.Sum256(goArchive))
		case "/v24.21.1/node-v24.21.1-linux-x64.tar.gz":
			nodeDownloads.Add(1)
			_, _ = w.Write(nodeArchive)
		case "/v24.21.1/SHASUMS256.txt":
			fmt.Fprintf(w, "%x  node-v24.21.1-linux-x64.tar.gz\n", sha256.Sum256(nodeArchive))
		default:
			t.Logf("unexpected local mirror request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	for _, pins := range [][2]string{{goFallback, nodeImage}, {goImage, nodeFallback}, {goFallback, nodeFallback}, {goImage, nodeImage}} {
		t.Run(pins[0]+"/"+pins[1], func(t *testing.T) {
			config := fmt.Sprintf(`[tools]
go = %q
node = %q
[settings]
use_versions_host = false
[settings.go]
repo = %q
download_mirror = %q
[settings.node]
mirror_url = %q
# The synthetic mirror has checksum files but no release-signing identity.
verify = false
`, pins[0], pins[1], repo, server.URL, server.URL)
			if err := os.WriteFile("/workspace/mise.toml", []byte(config), 0600); err != nil {
				t.Fatal(err)
			}
			before := requests.Load()
			downloadsBefore := [2]int64{goDownloads.Load(), nodeDownloads.Load()}
			script := fmt.Sprintf(`set -eu
[ "$(go version)" = 'go version go%s linux/amd64' ]
[ "$(node --version)" = v%s ]
printf 'go-path=%%s\nnode-path=%%s\n' "$(command -v go)" "$(command -v node)"
`, pins[0], pins[1])
			output := imageBootstrap(t, script)
			for i, tool := range []string{"go", "node"} {
				root := "/usr/local/share/mise/installs/"
				source := "image"
				if pins[i] != [2]string{goImage, nodeImage}[i] {
					root = "/home/omnigrex/.local/share/mise/installs/"
					source = "turn_install"
				}
				want := root + tool + "/" + pins[i] + "/bin/" + tool
				if !strings.Contains(output, tool+"-path="+want+"\n") {
					t.Fatalf("wrong activated %s path:\n%s", tool, output)
				}
				assertToolDiagnostic(t, output, tool, pins[i], source)
				downloads := [2]int64{goDownloads.Load(), nodeDownloads.Load()}[i] - downloadsBefore[i]
				if (downloads > 0) != (source == "turn_install") {
					t.Fatalf("%s downloads=%d source=%s; matching tools must remain local and fallback must reinstall after reset", tool, downloads, source)
				}
				// Reset must have discarded all installations from the preceding Turn.
				old := goFallback
				if tool == "node" {
					old = nodeFallback
				}
				if source == "image" {
					if _, err := os.Stat("/home/omnigrex/.local/share/mise/installs/" + tool + "/" + old); !os.IsNotExist(err) {
						t.Fatalf("stale %s installation survived reset: %v", tool, err)
					}
				}
			}
			matching := pins == [2]string{goImage, nodeImage}
			if matching && requests.Load() != before {
				t.Fatal("matching pins contacted a distribution mirror")
			}
			if !matching && requests.Load() == before {
				t.Fatal("fallback did not install from the controlled mirror")
			}
		})
	}
}

func assertToolDiagnostic(t *testing.T, output, tool, version, source string) {
	t.Helper()
	for _, line := range strings.Split(output, "\n") {
		var row struct {
			Message string `json:"msg"`
			Tool    string `json:"tool"`
			Version string `json:"version"`
			Source  string `json:"source"`
		}
		if json.Unmarshal([]byte(line), &row) == nil && row.Message == "repository tool active" && row.Tool == tool && row.Version == version && row.Source == source {
			return
		}
	}
	t.Fatalf("missing %s %s %s diagnostic:\n%s", tool, version, source, output)
}

func fixtureDistribution(t *testing.T, tool, version string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	compressed := gzip.NewWriter(&buffer)
	archive := tar.NewWriter(compressed)
	prefix := "go"
	script := "#!/bin/sh\necho 'go version go" + version + " linux/amd64'\n"
	if tool == "node" {
		prefix = "node-v" + version + "-linux-x64"
		script = "#!/bin/sh\necho v" + version + "\n"
	}
	files := map[string]string{"bin/" + tool: script}
	if tool == "node" {
		files["lib/node_modules/npm/bin/npm-cli.js"] = "// synthetic fixture\n"
	}
	for name, content := range files {
		if err := archive.WriteHeader(&tar.Header{Name: prefix + "/" + name, Mode: 0755, Size: int64(len(content))}); err != nil {
			t.Fatal(err)
		}
		if _, err := archive.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := compressed.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}
