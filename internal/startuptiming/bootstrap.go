package startuptiming

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"math"
	"regexp"
	"slices"
	"sync"
)

// BootstrapWriter forwards only fixed timing and tool-diagnostic schemas from
// untrusted guest stderr. Each process can forward at most one timing batch and
// one record per tool. Raw bytes, parse errors, guest correlation and mise output
// are discarded. Backend diagnostic delivery already uses bounded queues.
func BootstrapWriter(ctx context.Context, logger *slog.Logger, turnID string, epoch int64) io.Writer {
	return &bootstrapWriter{ctx: ctx, logger: logger, turnID: turnID, epoch: epoch}
}

type bootstrapWriter struct {
	mu          sync.Mutex
	ctx         context.Context
	logger      *slog.Logger
	turnID      string
	epoch       int64
	line        []byte
	oversized   bool
	timings     int
	timingsDone bool
	tools       [2]bool
}

const bootstrapLineLimit = 1024

var bootstrapSteps = []string{"environment", "reset_tools", "tool_scratch", "configuration", "mise_install", "mise_env", "activation", "tool_diagnostics", "remove_scratch"}
var goVersion = regexp.MustCompile(`^[0-9]{1,3}\.[0-9]{1,3}(\.[0-9]{1,3}|(beta|rc)[0-9]{1,3})$`)
var nodeVersion = regexp.MustCompile(`^[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}$`)

// ValidToolVersion accepts only short release identifiers, never command prose,
// paths or arbitrary repository-provided strings. Unsupported formats are unknown.
func ValidToolVersion(tool, version string) bool {
	switch tool {
	case "go":
		return version == "unknown" || goVersion.MatchString(version)
	case "node":
		return version == "unknown" || nodeVersion.MatchString(version)
	default:
		return false
	}
}

func (w *bootstrapWriter) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.timingsDone && w.tools[0] && w.tools[1] {
		return len(data), nil
	}
	for _, b := range data {
		if b == '\n' {
			if !w.oversized {
				w.emit()
			}
			w.line, w.oversized = w.line[:0], false
		} else if !w.oversized {
			if len(w.line) == bootstrapLineLimit {
				w.oversized = true
			} else {
				w.line = append(w.line, b)
			}
		}
	}
	return len(data), nil
}

func (w *bootstrapWriter) emit() {
	var row struct {
		Message    string   `json:"msg"`
		Component  string   `json:"component"`
		Step       string   `json:"step"`
		Duration   *float64 `json:"duration_seconds"`
		Outcome    string   `json:"outcome"`
		InstallRan *bool    `json:"install_ran"`
		Tool       string   `json:"tool"`
		Version    string   `json:"version"`
		Source     string   `json:"source"`
	}
	if json.Unmarshal(w.line, &row) != nil || row.Component != "repository_environment" {
		return
	}
	switch row.Message {
	case "startup step finished":
		if w.timingsDone || !slices.Contains(bootstrapSteps, row.Step) || !slices.Contains([]string{"success", "failure", "cancelled", "timeout"}, row.Outcome) ||
			row.Duration == nil || math.IsNaN(*row.Duration) || math.IsInf(*row.Duration, 0) || *row.Duration < 0 || row.InstallRan == nil {
			return
		}
		w.timings++
		w.timingsDone = row.Step == "remove_scratch" || row.Outcome != "success" || w.timings == len(bootstrapSteps)
		w.logger.InfoContext(w.ctx, "startup step finished", "component", "repository_environment", "step", row.Step,
			"duration_seconds", *row.Duration, "outcome", row.Outcome, "install_ran", *row.InstallRan,
			"agent_turn_id", w.turnID, "execution_epoch", w.epoch)
	case "repository tool active":
		if !ValidToolVersion(row.Tool, row.Version) || !slices.Contains([]string{"image", "turn_install", "unknown"}, row.Source) {
			return
		}
		index := 0
		if row.Tool == "node" {
			index = 1
		}
		if w.tools[index] {
			return
		}
		w.tools[index] = true
		w.logger.InfoContext(w.ctx, "repository tool active", "component", "repository_environment", "tool", row.Tool, "version", row.Version, "source", row.Source,
			"agent_turn_id", w.turnID, "execution_epoch", w.epoch)
	}
}
