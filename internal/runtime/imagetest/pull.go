// Package imagetest provisions registry images for integration tests only.
package imagetest

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Pull retries only the provisioning command, never verification or test assertions.
// Two minutes per attempt plus 5s/20s backoff bounds a pull to 6m25s (plus
// bounded process cleanup), below the 15/18 minute integration test limits.
func Pull(ctx context.Context, executable, home, image string, logf func(string, ...any)) error {
	return pull(ctx, executable, home, image, logf, 2*time.Minute, []time.Duration{5 * time.Second, 20 * time.Second})
}

func pull(ctx context.Context, executable, home, image string, logf func(string, ...any), timeout time.Duration, delays []time.Duration) error {
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		started := time.Now()
		attemptCtx, cancel := context.WithTimeout(ctx, timeout)
		command := exec.CommandContext(attemptCtx, executable, "image", "pull", image)
		command.Env = append(os.Environ(), "MSB_HOME="+home, "NO_COLOR=1")
		command.WaitDelay = 2 * time.Second
		output := &safeTail{}
		command.Stdout, command.Stderr = output, output
		err := command.Run()
		timedOut := attemptCtx.Err() == context.DeadlineExceeded
		cancel()
		if err == nil {
			return nil
		}
		// Do not format exec errors: a start failure may contain secret-bearing paths.
		status := command.ProcessState
		exit := -1
		if status != nil {
			exit = status.ExitCode()
		}
		logf("msb image pull attempt %d/%d failed: exit status %d, timeout=%t, elapsed=%s\n%s", attempt+1, len(delays)+1, exit, timedOut, time.Since(started).Round(time.Millisecond), output.String())
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if attempt == len(delays) {
			return fmt.Errorf("msb image pull failed after %d attempts (exit status %d, timeout=%t)", attempt+1, exit, timedOut)
		}
		logf("msb image pull retry in %s", delays[attempt])
		timer := time.NewTimer(delays[attempt])
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

var downloadURL = regexp.MustCompile(`(?i)https?://[^\s<>"']+`)

// Sanitize complete lines BEFORE retaining the tail. Truncating raw bytes first
// could leave an orphaned signed query without its URL prefix. Oversized lines
// are omitted entirely; memory remains bounded even for unterminated output.
type safeTail struct {
	mu       sync.Mutex
	line     []byte
	tail     string
	overflow bool
}

func (out *safeTail) appendLine() {
	line := downloadURL.ReplaceAllString(string(out.line), "[URL redacted]")
	if out.overflow {
		line = "[oversized output line omitted]"
	}
	out.tail += line + "\n"
	if len(out.tail) > 4096 {
		out.tail = out.tail[len(out.tail)-4096:]
	}
	out.line, out.overflow = out.line[:0], false
}

func (out *safeTail) Write(data []byte) (int, error) {
	out.mu.Lock()
	defer out.mu.Unlock()
	for _, b := range data {
		if b == '\n' || b == '\r' {
			out.appendLine()
			continue
		}
		if len(out.line) >= 8192 {
			out.overflow = true
		}
		if !out.overflow {
			out.line = append(out.line, b)
		}
	}
	return len(data), nil
}

func (out *safeTail) String() string {
	out.mu.Lock()
	defer out.mu.Unlock()
	if len(out.line) != 0 || out.overflow {
		out.appendLine()
	}
	return strings.TrimSpace(out.tail)
}
