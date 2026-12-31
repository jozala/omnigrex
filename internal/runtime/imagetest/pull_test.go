package imagetest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fakePull(t *testing.T, body string) (string, string) {
	t.Helper()
	home := t.TempDir()
	path := filepath.Join(home, "msb")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nset -eu\n"+body), 0700); err != nil {
		t.Fatal(err)
	}
	return path, home
}

func TestPullRetryDiagnosticsAndRecovery(t *testing.T) {
	executable, home := fakePull(t, `test "$1 $2 $3" = 'image pull registry.example/test@sha256:abc'
n=0; if [ -f "$MSB_HOME/count" ]; then n=$(cat "$MSB_HOME/count"); fi
n=$((n+1)); echo "$n" > "$MSB_HOME/count"
if [ "$n" -lt 3 ]; then
 echo 'error decoding response body https://user:password@registry.example/layer?signature=secret&token=secret' >&2
 exit 7
fi
`)
	var logs strings.Builder
	err := pull(t.Context(), executable, home, "registry.example/test@sha256:abc", func(format string, args ...any) { fmt.Fprintf(&logs, format+"\n", args...) }, time.Second, []time.Duration{0, 0})
	if err != nil {
		t.Fatal(err)
	}
	log := logs.String()
	for _, want := range []string{"attempt 1/3", "attempt 2/3", "exit status 7", "elapsed=", "error decoding response body", "[URL redacted]"} {
		if !strings.Contains(log, want) {
			t.Errorf("missing %q: %s", want, log)
		}
	}
	for _, secret := range []string{"signature", "secret", "password", "registry.example/layer"} {
		if strings.Contains(log, secret) {
			t.Errorf("leaked %q", secret)
		}
	}
	count, _ := os.ReadFile(filepath.Join(home, "count"))
	if string(count) != "3\n" {
		t.Fatalf("attempts=%s", count)
	}
}

func TestPullFailureTimeoutAndCancellation(t *testing.T) {
	t.Run("exhaustion", func(t *testing.T) {
		executable, home := fakePull(t, "echo broken >&2; exit 9\n")
		var logs strings.Builder
		err := pull(t.Context(), executable, home, "image", func(f string, a ...any) { fmt.Fprintf(&logs, f, a...) }, time.Second, []time.Duration{0, 0})
		if err == nil || !strings.Contains(err.Error(), "3 attempts") || strings.Count(logs.String(), "exit status 9") != 3 {
			t.Fatalf("error=%v log=%s", err, &logs)
		}
	})
	t.Run("hung command", func(t *testing.T) {
		// exec keeps the hung process as the actual command, with no background
		// child to outlive the test process or retain its output descriptors.
		executable, home := fakePull(t, "exec sleep 300\n")
		var logs strings.Builder
		err := pull(t.Context(), executable, home, "image", func(f string, a ...any) { fmt.Fprintf(&logs, f, a...) }, time.Millisecond*20, []time.Duration{0, 0})
		if err == nil || strings.Count(logs.String(), "timeout=true") != 3 {
			t.Fatalf("error=%v log=%s", err, &logs)
		}
	})
	t.Run("cancel backoff", func(t *testing.T) {
		executable, home := fakePull(t, "exit 1\n")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		attempts := 0
		err := pull(ctx, executable, home, "image", func(f string, a ...any) {
			if strings.Contains(f, "failed:") {
				attempts++
			}
			if strings.Contains(f, "retry in") {
				cancel()
			}
		}, time.Second, []time.Duration{time.Hour, time.Hour})
		if err != context.Canceled || attempts != 1 {
			t.Fatalf("err=%v attempts=%d", err, attempts)
		}
	})
	t.Run("start failure", func(t *testing.T) {
		var logs strings.Builder
		err := pull(t.Context(), "/missing/private-password", "/missing", "image", func(f string, a ...any) { fmt.Fprintf(&logs, f, a...) }, time.Second, nil)
		if err == nil || strings.Contains(logs.String()+err.Error(), "private-password") {
			t.Fatalf("unsafe start failure: %v %s", err, &logs)
		}
	})
}

func TestSafeTailBoundsAndSplitURLs(t *testing.T) {
	out := &safeTail{}
	for _, chunk := range []string{strings.Repeat("old\n", 2000), "error: https://registry.example/?sig=", "secret\n", strings.Repeat("x", 9000), "secret\nlast error"} {
		_, _ = out.Write([]byte(chunk))
	}
	result := out.String()
	if len(result) > 4096 || strings.Contains(result, "secret") || strings.Contains(result, "https:") || !strings.HasSuffix(result, "last error") || !strings.Contains(result, "[oversized output line omitted]") {
		t.Fatalf("unsafe/unbounded tail: %q", result)
	}
}
