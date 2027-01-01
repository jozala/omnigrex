package environment

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/startuptiming"
)

func TestActiveToolVersionAndProvenance(t *testing.T) {
	for _, tool := range []string{"go", "node"} {
		for _, source := range []string{"image", "turn_install", "unknown", "symlink_to_image", "symlink_to_install", "escaped_install", "not_installed", "missing"} {
			t.Run(tool+"/"+source, func(t *testing.T) {
				root := t.TempDir()
				data, image, other := filepath.Join(root, "data"), filepath.Join(root, "image"), filepath.Join(root, "other")
				install := filepath.Join(data, "installs", tool, "version", "bin")
				for _, dir := range []string{image, other, install} {
					if err := os.MkdirAll(dir, 0700); err != nil {
						t.Fatal(err)
					}
				}
				version, reply := "24.14.1", "v24.14.1"
				if tool == "go" {
					version, reply = "1.27.0", "go version go1.27.0 linux/amd64"
				}
				script := fmt.Sprintf("#!/bin/sh\nprintf private-token >&2\nprintf '%%s\\n' %q\n", reply)
				for _, dir := range []string{image, other, install} {
					if err := os.WriteFile(filepath.Join(dir, tool), []byte(script), 0700); err != nil {
						t.Fatal(err)
					}
				}
				path, want, installed := image, "image", true
				switch source {
				case "turn_install":
					path, want = install, "turn_install"
				case "unknown":
					path, want = other, "unknown"
				case "not_installed":
					path, want, installed = install, "unknown", false
				case "missing":
					path, want, version = filepath.Join(root, "missing"), "unknown", "unknown"
				case "symlink_to_image", "symlink_to_install", "escaped_install":
					target := image
					path = other
					if source == "symlink_to_install" {
						target, want = install, "turn_install"
					}
					if source == "escaped_install" {
						path, target, want = install, other, "unknown"
					}
					if err := os.Remove(filepath.Join(path, tool)); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(filepath.Join(target, tool), filepath.Join(path, tool)); err != nil {
						t.Fatal(err)
					}
				}
				got := inspectTool(t.Context(), tool, path, image, filepath.Join(root, "shared-installs"), data, []string{"PATH=" + path}, installed)
				if got.tool != tool || got.version != version || got.source != want {
					t.Fatalf("got %+v, want version=%s source=%s", got, version, want)
				}
			})
		}
	}
}

func TestToolDiagnosticFailuresAreUnknownAndBounded(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"failure", "printf private-token; printf private-token >&2; exit 23"},
		{"repository_text", "printf 'v24.14.1 private-token'"},
		{"path", "printf '/private-token/node'"},
		{"oversized", "i=0; while [ $i -lt 200 ]; do printf x; i=$((i+1)); done"},
		{"timeout", "exec /bin/sleep 30"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			script := "#!/bin/sh\n" + tc.body + "\n"
			if err := os.WriteFile(filepath.Join(root, "node"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
			defer cancel()
			got := inspectTool(ctx, "node", root, root, filepath.Join(root, "shared-installs"), root, []string{"PATH=" + root}, false)
			if got.version != "unknown" || got.source != "image" {
				t.Fatalf("diagnostic failure altered evidence: %+v", got)
			}
		})
	}
}

func TestBootstrapForwardsActiveToolsWithoutOutputOrAuthority(t *testing.T) {
	for _, configured := range []bool{false, true} {
		t.Run(fmt.Sprint(configured), func(t *testing.T) {
			root := t.TempDir()
			checkout, data := filepath.Join(root, "checkout"), filepath.Join(root, "data")
			if err := os.Mkdir(checkout, 0700); err != nil {
				t.Fatal(err)
			}
			if configured {
				if err := os.WriteFile(filepath.Join(checkout, "mise.toml"), []byte("private-repository-text"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			mise := filepath.Join(root, "mise")
			// Both activated tools are installed by this bootstrap, not the test host.
			script := `#!/bin/sh
set -eu
if [ "$1" = install ]; then
 /bin/mkdir -p "$MISE_DATA_DIR/installs/go/1.27/bin" "$MISE_DATA_DIR/installs/node/24.14/bin"
 for tool in go node; do
  case "$tool" in go) version=1.27; output='go version go1.27.0 linux/amd64';; node) version=24.14; output=v24.14.1;; esac
  target="$MISE_DATA_DIR/installs/$tool/$version/bin/$tool"
  printf '#!/bin/sh\ntest -z "${OMNIGREX_TOKEN:-}" || exit 23\ntest "$GOTOOLCHAIN" = local || exit 24\ntest "$GOENV" = off || exit 25\nprintf private-token >&2\nprintf "%%s\\n" "%s"\n' "$output" > "$target"
  /bin/chmod 700 "$target"
 done
 printf private-mise-output >&2
else
 printf '{"PATH":"%s/installs/go/1.27/bin:%s/installs/node/24.14/bin"}' "$MISE_DATA_DIR" "$MISE_DATA_DIR"
fi
`
			if err := os.WriteFile(mise, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			var output bytes.Buffer
			writer := startuptiming.BootstrapWriter(t.Context(), slog.New(slog.NewJSONHandler(&output, nil)), "real-turn", 9)
			_, err := Bootstrap(t.Context(), checkout, data, mise, BindEnvironment([]string{"HOME=/tmp", "OMNIGREX_TOKEN=private-token"}), writer)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(output.String(), "private-") || strings.Contains(output.String(), root) {
				t.Fatalf("private data escaped: %s", output.String())
			}
			tools := map[string]struct {
				Version string
				Source  string
			}{}
			decoder := json.NewDecoder(&output)
			timingSteps := map[string]bool{}
			for decoder.More() {
				var row struct {
					Message string `json:"msg"`
					Step    string
					Tool    string
					Version string
					Source  string
					Turn    string `json:"agent_turn_id"`
					Epoch   int64  `json:"execution_epoch"`
				}
				if err := decoder.Decode(&row); err != nil {
					t.Fatal(err)
				}
				if row.Message != "repository tool active" {
					if row.Message == "startup step finished" {
						timingSteps[row.Step] = true
					}
					continue
				}
				if row.Turn != "real-turn" || row.Epoch != 9 {
					t.Fatalf("wrong correlation: %+v", row)
				}
				if _, duplicate := tools[row.Tool]; duplicate {
					t.Fatal("duplicate active tool")
				}
				tools[row.Tool] = struct {
					Version string
					Source  string
				}{row.Version, row.Source}
			}
			wantTimings := 6
			if configured {
				wantTimings = 9
			}
			if len(timingSteps) != wantTimings || !timingSteps["remove_scratch"] || !timingSteps["tool_diagnostics"] {
				t.Fatalf("missing startup timings: %v", timingSteps)
			}
			if len(tools) != 2 {
				t.Fatalf("missing tool diagnostics: %v", tools)
			}
			if configured && (tools["go"].Version != "1.27.0" || tools["node"].Version != "24.14.1" || tools["go"].Source != "turn_install" || tools["node"].Source != "turn_install") {
				t.Fatalf("wrong activated tool evidence: %v", tools)
			}
		})
	}
}

func TestBootstrapWithoutGoOrNodeKeepsWorking(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "mise.toml"), []byte("[tools]\nruby = '3'"), 0600); err != nil {
		t.Fatal(err)
	}
	mise := filepath.Join(root, "mise")
	script := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = env ]; then printf '{\"PATH\":\"%s/missing\"}'; fi\n", root)
	if err := os.WriteFile(mise, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	writer := startuptiming.BootstrapWriter(t.Context(), slog.New(slog.NewJSONHandler(&output, nil)), "turn", 1)
	values, err := Bootstrap(t.Context(), root, filepath.Join(root, "data"), mise, BindEnvironment([]string{"HOME=/tmp"}), writer)
	if err != nil || len(values) == 0 {
		t.Fatalf("optional missing tools broke bootstrap: %v", err)
	}
	tools := map[string]bool{}
	decoder := json.NewDecoder(&output)
	for decoder.More() {
		var row struct {
			Message               string `json:"msg"`
			Tool, Version, Source string
		}
		if err := decoder.Decode(&row); err != nil {
			t.Fatal(err)
		}
		if row.Message != "repository tool active" {
			continue
		}
		if row.Version != "unknown" || row.Source != "unknown" {
			t.Fatalf("invented missing tool evidence: %+v", row)
		}
		tools[row.Tool] = true
	}
	if !tools["go"] || !tools["node"] {
		t.Fatalf("missing tool diagnostics: %v", tools)
	}
}

func BenchmarkToolDiagnostics(b *testing.B) {
	path := os.Getenv("PATH")
	if toolExecutable("go", path) == "" || toolExecutable("node", path) == "" {
		b.Skip("requires Go and Node")
	}
	data := b.TempDir()
	setup := map[string]string{"PATH": path, "HOME": data}
	for b.Loop() {
		diagnoseTools(b.Context(), data, setup, setup, false)
	}
}

func TestSharedMiseToolProvenance(t *testing.T) {
	for _, tool := range []string{"go", "node"} {
		for _, layout := range []string{"shared", "link_to_shared", "escaped_shared", "escaped_turn", "shared_prefix_sibling", "shared_root_link", "turn_root_link"} {
			t.Run(tool+"/"+layout, func(t *testing.T) {
				root := t.TempDir()
				shared := filepath.Join(root, "usr", "local", "share", "mise", "installs")
				data := filepath.Join(root, "turn")
				locations := map[string]string{
					"shared":  filepath.Join(shared, tool, "version", "bin"),
					"turn":    filepath.Join(data, "installs", tool, "version", "bin"),
					"other":   filepath.Join(root, "other", "bin"),
					"sibling": filepath.Join(shared+"-other", tool, "version", "bin"),
				}
				version, reply := "24.14.1", "v24.14.1"
				if tool == "go" {
					version, reply = "1.27.0", "go version go1.27.0 linux/amd64"
				}
				for _, directory := range locations {
					if err := os.MkdirAll(directory, 0700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(directory, tool), []byte(fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' %q\n", reply)), 0700); err != nil {
						t.Fatal(err)
					}
				}
				active, want := locations["shared"], "image"
				link := func(directory, target string) {
					t.Helper()
					if err := os.Remove(filepath.Join(directory, tool)); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(filepath.Join(target, tool), filepath.Join(directory, tool)); err != nil {
						t.Fatal(err)
					}
				}
				switch layout {
				case "link_to_shared":
					active = locations["other"]
					link(active, locations["shared"])
				case "escaped_shared":
					want = "unknown"
					link(active, locations["other"])
				case "escaped_turn":
					active, want = locations["turn"], "unknown"
					link(active, locations["other"])
				case "shared_prefix_sibling":
					active, want = locations["sibling"], "unknown"
				case "shared_root_link", "turn_root_link":
					folder := shared
					if layout == "turn_root_link" {
						folder = filepath.Join(data, "installs")
					}
					if err := os.RemoveAll(folder); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(filepath.Dir(locations["other"]), folder); err != nil {
						t.Fatal(err)
					}
					active, want = filepath.Join(folder, "bin"), "unknown"
				}
				got := inspectTool(t.Context(), tool, active, filepath.Join(root, "bootstrap-bin"), shared, data, []string{"PATH=" + active}, true)
				if got.source != want || got.version != version {
					t.Fatalf("got %+v, want source=%s version=%s", got, want, version)
				}
			})
		}
	}
}

func TestMixedImageGoAndTurnNodeProvenance(t *testing.T) {
	root := t.TempDir()
	shared := filepath.Join(root, "usr", "local", "share", "mise", "installs")
	data := filepath.Join(root, "turn")
	goBin := filepath.Join(shared, "go", "1.27.0", "bin")
	nodeBin := filepath.Join(data, "installs", "node", "24.14.1", "bin")
	for _, tool := range []struct{ name, directory, reply string }{
		{"go", goBin, "go version go1.27.0 linux/amd64"},
		{"node", nodeBin, "v24.14.1"},
	} {
		if err := os.MkdirAll(tool.directory, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tool.directory, tool.name), []byte(fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' %q\n", tool.reply)), 0700); err != nil {
			t.Fatal(err)
		}
	}
	active := goBin + string(os.PathListSeparator) + nodeBin
	for _, tool := range []struct{ name, version, source string }{{"go", "1.27.0", "image"}, {"node", "24.14.1", "turn_install"}} {
		got := inspectTool(t.Context(), tool.name, active, filepath.Join(root, "bootstrap-bin"), shared, data, []string{"PATH=" + active}, true)
		if got.source != tool.source || got.version != tool.version {
			t.Fatalf("got %+v, want source=%s version=%s", got, tool.source, tool.version)
		}
	}
}
