package main

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jozala/omnigrex/internal/config"
)

// The UI has a listener of its own at OMNIGREX_UI_ADDR, and without the address
// Omnigrex serves nothing (UI-Q20; M9 slice U1).
func TestTheUIHasItsOwnListenerOnlyWithAnAddress(t *testing.T) {
	handler := http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(response, "the UI") })
	// serve runs serveUI on address while check runs, and returns its log.
	serve := func(t *testing.T, address string, check func()) string {
		t.Helper()
		var log strings.Builder
		ctx, stop := context.WithCancel(t.Context())
		ended := make(chan error, 1)
		go func() {
			ended <- serveUI(ctx, config.Config{UIAddr: address, ShutdownTimeout: 5 * time.Second}, slog.New(slog.NewTextHandler(&log, nil)), handler)
		}()
		check()
		stop()
		if err := <-ended; err != nil {
			t.Errorf("serveUI at %q = %v, want nil once Omnigrex stops", address, err)
		}
		return log.String()
	}

	t.Run("with an address", func(t *testing.T) {
		free, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		address := free.Addr().String()
		if err := free.Close(); err != nil {
			t.Fatal(err)
		}
		serve(t, address, func() {
			var body string
			var failure error
			for deadline := time.Now().Add(5 * time.Second); body == "" && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
				response, err := http.Get("http://" + address + "/")
				if failure = err; err != nil {
					continue
				}
				content, _ := io.ReadAll(response.Body)
				_ = response.Body.Close()
				body = string(content)
			}
			if body != "the UI" {
				t.Errorf("the listener at OMNIGREX_UI_ADDR=%s served %q (%v), want the UI", address, body, failure)
			}
		})
	})
	t.Run("without an address", func(t *testing.T) {
		// server.RunHandler logs every listener that it starts.
		if log := serve(t, "", func() { time.Sleep(200 * time.Millisecond) }); log != "" {
			t.Errorf("without OMNIGREX_UI_ADDR serveUI logged %q, want no listener", log)
		}
	})
}

// The UI knows the address at OMNIGREX_UI_URL, whose host the single-user mode
// serves.
func TestTheUIGetsItsAddress(t *testing.T) {
	handler := uiHandler(config.Config{UISingleUser: "sam", UIURL: "https://omnigrex.corp.example"}, nil, slog.New(slog.DiscardHandler))
	for host, served := range map[string]bool{"omnigrex.corp.example": true, "elsewhere.example": false} {
		// The host is looked at first, and the origin before anything needs the core.
		request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "https://"+host+"/api/work-items/W-1/comments", nil)
		request.Header.Set("Sec-Fetch-Site", "cross-site")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if passed := strings.Contains(response.Body.String(), "another origin"); passed != served {
			t.Errorf("a write from another origin at the host %s = %d %q, want the host served: %t", host, response.Code, response.Body, served)
		}
	}
}

// go-build-works-without-ui-build (UI-Q35; M9 plan section 2.4): the
// orchestrator compiles from the sources alone, without the output of the
// application's build, which is in a directory named dist, as .gitignore has it,
// and without its node_modules. It leaves out Playwright's test-results too,
// because a browser suite that runs at the same time deletes files there. It is
// a guard: it was green before the application existed.
func TestGoBuildWorksWithoutTheApplication(t *testing.T) {
	source, clean := filepath.Join("..", ".."), t.TempDir()
	copied := map[string]bool{"cmd": true, "internal": true, "agent": true, "ui": true, "api": true, "go.mod": true, "go.sum": true}
	err := filepath.WalkDir(source, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(source, path)
		if err != nil || relative == "." {
			return err
		}
		top, _, _ := strings.Cut(filepath.ToSlash(relative), "/")
		if !copied[top] || entry.Name() == "dist" || entry.Name() == "node_modules" || entry.Name() == "test-results" {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		target := filepath.Join(clean, relative)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, content, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	// The copy differs from the sources that this test binary was compiled from
	// only by the files left out, and go list fails on a missing package or
	// embedded file, so nothing needs to be compiled again.
	list := exec.CommandContext(t.Context(), "go", "list", "-deps", "./cmd/omnigrex")
	list.Dir = clean
	if output, err := list.CombinedOutput(); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			t.Fatal(err)
		}
		t.Errorf("go list without the built application: %v\n%s", err, output)
	}
}
