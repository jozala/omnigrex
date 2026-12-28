package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	piresources "github.com/jozala/omnigrex/agent/pi"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// CI publishes beside the tests, so a successful publication does not imply that the tests passed.
func TestEvidenceNamesEveryJobThatTheCandidateNeeds(t *testing.T) {
	data, err := os.ReadFile("../../.github/workflows/ci.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		Jobs map[string]struct {
			Needs yaml.Node `yaml:"needs"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &workflow); err != nil {
		t.Fatal(err)
	}
	var needs []string
	candidate := workflow.Jobs["release-candidate"]
	if err := candidate.Needs.Decode(&needs); err != nil || len(needs) == 0 {
		t.Fatalf("release-candidate needs %q: %v", needs, err)
	}
	for _, need := range needs {
		if !slices.Contains(requiredJobs, need) {
			t.Errorf("the release evidence does not name %s", need)
		}
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func mustWrite(t *testing.T, dir, name string, b []byte) {
	t.Helper()
	if e := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0755); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(dir, name), b, 0644); e != nil {
		t.Fatal(e)
	}
}
func copyLicenses(t *testing.T, dir string) {
	t.Helper()
	for _, name := range licenseFiles {
		data, err := os.ReadFile(filepath.Join("..", "..", name))
		if err != nil {
			t.Fatal(err)
		}
		mustWrite(t, dir, name, data)
	}
}
func fixtureBuild() Build {
	b := Build{SchemaVersion: 1, Repository: repository, Commit: strings.Repeat("a", 40), RunID: 17, Attempt: 2, Platform: "linux/amd64", Images: map[string]string{}}
	for i, n := range products {
		b.Images[n] = "ghcr.io/jozala/omnigrex/" + n + "@sha256:" + strings.Repeat(string(rune('0'+i)), 64)
	}
	return b
}
func packed(t *testing.T) (string, Manifest) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "candidate")
	if e := pack(dir, filepath.Join("..", ".."), fixtureBuild()); e != nil {
		t.Fatal(e)
	}
	m, _, e := verify(dir)
	if e != nil {
		t.Fatal(e)
	}
	return dir, m
}
func evidence() map[string]int64 {
	m := map[string]int64{}
	for i, n := range requiredJobs {
		m[n] = int64(i + 1)
	}
	return m
}
func qualified(t *testing.T) (string, Manifest) {
	t.Helper()
	dir, m := packed(t)
	m.Qualification = evidence()
	if e := writeJSON(dir, "candidate.json", m); e != nil {
		t.Fatal(e)
	}
	if e := writeChecksums(dir); e != nil {
		t.Fatal(e)
	}
	return dir, m
}
func assertError(t *testing.T, e error, contains string) {
	t.Helper()
	if e == nil || !strings.Contains(e.Error(), contains) {
		t.Fatalf("error = %v, want containing %q", e, contains)
	}
}
func TestPackIncludesLicensesAndAttribution(t *testing.T) {
	dir, _ := packed(t)
	_, files, err := verify(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"LICENSE", "THIRD_PARTY_NOTICES.md", "third-party/mattpocock-grilling/LICENSE", "third-party/shadcn-ui/LICENSE"} {
		want, err := os.ReadFile(filepath.Join("..", "..", name))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(files[name], want) {
			t.Errorf("payload must preserve %s verbatim", name)
		}
	}
	for _, want := range []string{"4ae2317ddb22b046e26455e4f9c9b3aaaf62212d", "internal/agentinstructions/planner.md", "third-party/mattpocock-grilling/LICENSE", "third-party/shadcn-ui/LICENSE"} {
		if !bytes.Contains(files["THIRD_PARTY_NOTICES.md"], []byte(want)) {
			t.Errorf("attribution missing %q", want)
		}
	}
	for _, want := range []string{"Copyright (c) 2026 Matt Pocock", "Permission is hereby granted", "THE SOFTWARE IS PROVIDED"} {
		if !bytes.Contains(files["third-party/mattpocock-grilling/LICENSE"], []byte(want)) {
			t.Errorf("upstream license missing %q", want)
		}
	}
}
func TestPackRejectsMissingLicenseFiles(t *testing.T) {
	for _, missing := range []string{"LICENSE", "THIRD_PARTY_NOTICES.md", "third-party/mattpocock-grilling/LICENSE", "third-party/shadcn-ui/LICENSE"} {
		t.Run(missing, func(t *testing.T) {
			source := t.TempDir()
			copyLicenses(t, source)
			for _, name := range deploymentFiles {
				data, err := os.ReadFile(filepath.Join("..", "..", "deploy", name))
				if err != nil {
					t.Fatal(err)
				}
				mustWrite(t, source, "deploy/"+name, data)
			}
			if err := os.Remove(filepath.Join(source, missing)); err != nil {
				t.Fatal(err)
			}
			assertError(t, pack(filepath.Join(t.TempDir(), "candidate"), source, fixtureBuild()), missing)
		})
	}
}
func TestPayloadLicenseValidationAndLegacyCompatibility(t *testing.T) {
	for _, kind := range []string{"legacy", "before-shadcn", "missing-shadcn", "partial-notices", "missing-license", "tampered-license"} {
		t.Run(kind, func(t *testing.T) {
			dir, m := packed(t)
			_, files, err := verify(dir)
			if err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "legacy":
				for _, name := range licenseFiles {
					delete(m.Files, name)
					delete(files, name)
				}
			case "before-shadcn":
				delete(m.Files, "third-party/shadcn-ui/LICENSE")
				delete(files, "third-party/shadcn-ui/LICENSE")
				notices := bytes.ReplaceAll(files["THIRD_PARTY_NOTICES.md"], []byte("third-party/shadcn-ui/LICENSE"), nil)
				files["THIRD_PARTY_NOTICES.md"], m.Files["THIRD_PARTY_NOTICES.md"] = notices, sum(notices)
			case "missing-shadcn":
				delete(m.Files, "third-party/shadcn-ui/LICENSE")
				delete(files, "third-party/shadcn-ui/LICENSE")
			case "partial-notices":
				delete(m.Files, "third-party/mattpocock-grilling/LICENSE")
				delete(files, "third-party/mattpocock-grilling/LICENSE")
			case "missing-license":
				delete(files, "third-party/mattpocock-grilling/LICENSE")
			case "tampered-license":
				files["third-party/mattpocock-grilling/LICENSE"] = []byte("altered license")
			}
			var payload bytes.Buffer
			gz := gzip.NewWriter(&payload)
			tw := tar.NewWriter(gz)
			for name, data := range files {
				if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0644, Size: int64(len(data)), Typeflag: tar.TypeReg}); err != nil {
					t.Fatal(err)
				}
				if _, err := tw.Write(data); err != nil {
					t.Fatal(err)
				}
			}
			if err := tw.Close(); err != nil {
				t.Fatal(err)
			}
			if err := gz.Close(); err != nil {
				t.Fatal(err)
			}
			_, err = validatePayload(payload.Bytes(), m)
			if kind == "legacy" || kind == "before-shadcn" {
				if err != nil {
					t.Fatalf("historical payload must remain verifiable: %v", err)
				}
			} else if err == nil {
				t.Fatal("invalid licensing files accepted")
			}
		})
	}
}
func TestPackVerifyNoCheckoutCompose(t *testing.T) {
	dir, m := packed(t)
	_, files, e := verify(dir)
	if e != nil {
		t.Fatal(e)
	}
	if len(files) != 10 || len(m.Images) != 3 || m.Images["development"] != "" {
		t.Fatal("unexpected product artifact set")
	}
	root := t.TempDir()
	if e := os.Mkdir(filepath.Join(root, "deploy"), 0755); e != nil {
		t.Fatal(e)
	}
	for n, data := range files {
		mustWrite(t, root, n, data)
	}
	env := append(os.Environ(), "OMNIGREX_PI_IMAGE="+m.Images["pi"], "OMNIGREX_PI_PLATFORM=linux/amd64", "OMNIGREX_DOCKER_GID=0", "OMNIGREX_SECRET_GID=1", "OMNIGREX_MICROSANDBOX_KVM_GID=2", "OMNIGREX_GITHUB_DEVELOPER_APP_ID=1", "OMNIGREX_GITHUB_REVIEWER_APP_ID=2")
	for _, n := range []string{"DATABASE_PASSWORD", "GITHUB_DEVELOPER_PRIVATE_KEY", "GITHUB_REVIEWER_PRIVATE_KEY", "GITHUB_WEBHOOK_SECRET", "PROVIDER_CREDENTIALS"} {
		env = append(env, "OMNIGREX_"+n+"_FILE=/dev/null")
	}
	for _, backend := range []string{"docker", "microsandbox"} {
		orchestrator := "orchestrator"
		if backend == "microsandbox" {
			orchestrator += "-microsandbox"
		}
		cmd := exec.Command("docker", "compose", "-f", "compose.pi.yaml", "-f", "compose.pi-"+backend+".yaml", "config", "--quiet")
		cmd.Dir = filepath.Join(root, "deploy")
		cmd.Env = append(env, "OMNIGREX_ORCHESTRATOR_IMAGE="+m.Images[orchestrator])
		if out, e := cmd.CombinedOutput(); e != nil {
			t.Fatalf("no-checkout %s configuration: %v %s", backend, e, out)
		}
	}
}
func TestPackExcludesInstallationSecrets(t *testing.T) {
	source := t.TempDir()
	copyLicenses(t, source)
	if e := os.MkdirAll(filepath.Join(source, "deploy", "secrets"), 0755); e != nil {
		t.Fatal(e)
	}
	for _, n := range deploymentFiles {
		b, e := os.ReadFile(filepath.Join("..", "..", "deploy", n))
		if e != nil {
			t.Fatal(e)
		}
		mustWrite(t, source, "deploy/"+n, b)
	}
	for _, n := range []string{".env", "secrets/key", "compatibility.json", "backup.tar", "private-installation.json"} {
		mustWrite(t, source, "deploy/"+n, []byte("private-test-sentinel"))
	}
	mustWrite(t, source, "third-party/private-installation.json", []byte("private-test-sentinel"))
	dir := filepath.Join(t.TempDir(), "candidate")
	if e := pack(dir, source, fixtureBuild()); e != nil {
		t.Fatal(e)
	}
	_, files, e := verify(dir)
	if e != nil {
		t.Fatal(e)
	}
	for n, b := range files {
		if bytes.Contains(b, []byte("private-test-sentinel")) {
			t.Fatalf("secret included: %s", n)
		}
	}
}
func TestTamperingAndIdentityMismatch(t *testing.T) {
	for _, name := range candidateAssets {
		t.Run(name, func(t *testing.T) {
			dir, _ := packed(t)
			b, e := readAsset(dir, name)
			if e != nil {
				t.Fatal(e)
			}
			mustWrite(t, dir, name, append(b, []byte("bad")...))
			if _, _, e := verify(dir); e == nil {
				t.Fatal("tampered asset accepted")
			}
		})
	}
	for _, kind := range []string{"digest", "commit", "run", "attempt", "platform", "repository", "development", "schema", "files"} {
		t.Run(kind, func(t *testing.T) {
			dir, m := packed(t)
			switch kind {
			case "digest":
				m.Images["pi"] = "ghcr.io/jozala/omnigrex/pi@sha256:" + strings.Repeat("f", 64)
			case "commit":
				m.Commit = strings.Repeat("b", 40)
			case "run":
				m.RunID++
			case "attempt":
				m.Attempt++
			case "platform":
				m.Platform = "linux/arm64"
			case "repository":
				m.Repository = "fork/omnigrex"
			case "development":
				m.Images["development"] = m.Images["pi"]
			case "schema":
				m.SchemaVersion = 2
			case "files":
				m.Files["deploy/.env"] = "bad"
			}
			if e := writeJSON(dir, "candidate.json", m); e != nil {
				t.Fatal(e)
			}
			if e := writeChecksums(dir); e != nil {
				t.Fatal(e)
			}
			if _, _, e := verify(dir); e == nil {
				t.Fatal("manifest mismatch accepted")
			}
		})
	}
}
func TestUnsafeArchivesRejectedEvenWithMatchingChecksums(t *testing.T) {
	for _, kind := range []string{"traversal", "secret", "symlink", "duplicate", "missing", "mode", "oversize"} {
		t.Run(kind, func(t *testing.T) {
			dir, m := packed(t)
			_, files, e := verify(dir)
			if e != nil {
				t.Fatal(e)
			}
			var payload bytes.Buffer
			gz := gzip.NewWriter(&payload)
			tw := tar.NewWriter(gz)
			put := func(h *tar.Header, b []byte) {
				t.Helper()
				if e := tw.WriteHeader(h); e != nil {
					t.Fatal(e)
				}
				if _, e := tw.Write(b); e != nil {
					t.Fatal(e)
				}
			}
			for n, b := range files {
				if kind == "missing" && n == "build.json" {
					continue
				}
				put(&tar.Header{Name: n, Mode: 0644, Typeflag: tar.TypeReg, Size: int64(len(b))}, b)
			}
			h := &tar.Header{Name: "deploy/compose.pi.yaml", Mode: 0644, Typeflag: tar.TypeReg}
			switch kind {
			case "traversal":
				h.Name = "../escape"
			case "secret":
				h.Name = "deploy/secrets/key"
			case "symlink":
				h.Typeflag = tar.TypeSymlink
				h.Linkname = "/tmp/escape"
			case "mode":
				h.Mode = 04755
			case "oversize":
				h.Size = 1<<20 + 1
			}
			if kind != "missing" {
				var b []byte
				if h.Size > 0 {
					b = make([]byte, h.Size)
				}
				put(h, b)
			}
			if e := tw.Close(); e != nil {
				t.Fatal(e)
			}
			if e := gz.Close(); e != nil {
				t.Fatal(e)
			}
			mustWrite(t, dir, "payload.tar.gz", payload.Bytes())
			m.PayloadSHA256 = sum(payload.Bytes())
			if e := writeJSON(dir, "candidate.json", m); e != nil {
				t.Fatal(e)
			}
			if e := writeChecksums(dir); e != nil {
				t.Fatal(e)
			}
			if _, _, e := verify(dir); e == nil {
				t.Fatal("unsafe archive accepted")
			}
		})
	}
}
func TestReadinessRequiresExactIdentityAndSuccessfulEvidence(t *testing.T) {
	dir, m := packed(t)
	api := apiFunc(func(ctx context.Context, method, path string, body any) ([]byte, error) {
		return jobsJSON(t, m.Build, allJobs(m.Build)), nil
	})
	before, _ := readAsset(dir, "payload.tar.gz")
	if e := ready(context.Background(), api, dir, m.Build); e != nil {
		t.Fatal(e)
	}
	actual, _, e := verify(dir)
	if e != nil {
		t.Fatal(e)
	}
	after, _ := readAsset(dir, "payload.tar.gz")
	if !bytes.Equal(before, after) || !reflect.DeepEqual(actual.Qualification, evidence()) {
		t.Fatal("readiness changed build or lost evidence")
	}
	identity := m.Build
	identity.Attempt++
	assertError(t, ready(context.Background(), api, dir, identity), "identity mismatch")
	empty := apiFunc(func(context.Context, string, string, any) ([]byte, error) { return []byte(`{"jobs":[]}`), nil })
	original, _ := readAsset(dir, "candidate.json")
	assertError(t, ready(context.Background(), empty, dir, m.Build), "qualification")
	current, _ := readAsset(dir, "candidate.json")
	if !bytes.Equal(original, current) {
		t.Fatal("failed qualification changed readiness evidence")
	}
}

func TestCommandPackAndVerifyUseActualCIEnvironment(t *testing.T) {
	b := fixtureBuild()
	root := t.TempDir()
	copyLicenses(t, root)
	if e := os.Mkdir(filepath.Join(root, "deploy"), 0755); e != nil {
		t.Fatal(e)
	}
	for _, n := range deploymentFiles {
		data, e := os.ReadFile(filepath.Join("..", "..", "deploy", n))
		if e != nil {
			t.Fatal(e)
		}
		mustWrite(t, root, "deploy/"+n, data)
	}
	t.Chdir(root)
	for k, v := range map[string]string{"GITHUB_REPOSITORY": repository, "GITHUB_SHA": b.Commit, "GITHUB_RUN_ID": "17", "GITHUB_RUN_ATTEMPT": "2"} {
		t.Setenv(k, v)
	}
	for _, n := range products {
		t.Setenv(strings.ToUpper(strings.ReplaceAll(n, "-", "_"))+"_IMAGE", b.Images[n])
	}
	if e := execute(context.Background(), []string{"pack", "candidate"}); e != nil {
		t.Fatal(e)
	}
	if e := execute(context.Background(), []string{"verify", "candidate"}); e != nil {
		t.Fatal(e)
	}
	m, _, e := verify("candidate")
	if e != nil {
		t.Fatal(e)
	}
	bundle, err := piresources.SelectedBundle("linux", "amd64")
	if err != nil {
		t.Fatal(err)
	}
	b.SchemaVersion = 2
	b.PiBundle = &bundle
	b.Images["pi"] = bundle.Image
	if !reflect.DeepEqual(m.Build, b) {
		t.Fatal("CI environment identity lost")
	}
}
func TestGzipFooterCorruptionIsRejectedWithSelfConsistentOuterChecksums(t *testing.T) {
	dir, m := packed(t)
	b, e := readAsset(dir, "payload.tar.gz")
	if e != nil {
		t.Fatal(e)
	}
	b[len(b)-1] ^= 1
	mustWrite(t, dir, "payload.tar.gz", b)
	m.PayloadSHA256 = sum(b)
	if e := writeJSON(dir, "candidate.json", m); e != nil {
		t.Fatal(e)
	}
	if e := writeChecksums(dir); e != nil {
		t.Fatal(e)
	}
	if _, _, e := verify(dir); e == nil {
		t.Fatal("malformed gzip accepted")
	}
}

func TestSelectedRuntimePackagingPreservesDistinctOrigin(t *testing.T) {
	b := fixtureBuild()
	bundle := fixtureBundle(t, 2)
	b.SchemaVersion = 2
	b.PiBundle = &bundle
	b.Images["pi"] = bundle.Image
	if b.Commit == bundle.SourceCommit {
		t.Fatal("fixture must exercise reused runtime")
	}
	dir := filepath.Join(t.TempDir(), "candidate")
	if err := pack(dir, filepath.Join("..", ".."), b); err != nil {
		t.Fatal(err)
	}
	m, _, err := verify(dir)
	if err != nil || !reflect.DeepEqual(m.Build, b) {
		t.Fatalf("selected provenance lost: %v", err)
	}
	b.Images["pi"] = "ghcr.io/jozala/omnigrex/pi@sha256:" + strings.Repeat("f", 64)
	if err := validateBuild(b); err == nil {
		t.Fatal("candidate substituted for selected digest")
	}
	b.Images["pi"] = bundle.Image
	b.PiBundle = nil
	if err := validateBuild(b); err == nil {
		t.Fatal("new schema lost runtime provenance")
	}
}
