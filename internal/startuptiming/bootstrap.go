package startuptiming

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"math"
	"slices"
	"sync"
)

// BootstrapWriter forwards only the fixed repository-environment timing schema
// from untrusted guest stderr. It discards every other line and never logs raw
// bytes, parse errors, guest correlation fields, or mise output. The backends
// already deliver stderr independently of the protocol through bounded queues.
func BootstrapWriter(ctx context.Context, logger *slog.Logger, turnID string, epoch int64) io.Writer {
	return &bootstrapWriter{ctx: ctx, logger: logger, turnID: turnID, epoch: epoch}
}

type bootstrapWriter struct {
	mu        sync.Mutex
	ctx       context.Context
	logger    *slog.Logger
	turnID    string
	epoch     int64
	line      []byte
	oversized bool
}

const bootstrapLineLimit = 1024

var bootstrapSteps = []string{"environment", "reset_tools", "tool_scratch", "configuration", "mise_install", "mise_env", "activation", "remove_scratch"}

func (w *bootstrapWriter) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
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
	}
	if json.Unmarshal(w.line, &row) != nil || row.Message != "startup step finished" || row.Component != "repository_environment" ||
		!slices.Contains(bootstrapSteps, row.Step) || !slices.Contains([]string{"success", "failure", "cancelled", "timeout"}, row.Outcome) ||
		row.Duration == nil || math.IsNaN(*row.Duration) || math.IsInf(*row.Duration, 0) || *row.Duration < 0 || row.InstallRan == nil {
		return
	}
	w.logger.InfoContext(w.ctx, "startup step finished", "component", "repository_environment", "step", row.Step,
		"duration_seconds", *row.Duration, "outcome", row.Outcome, "install_ran", *row.InstallRan,
		"agent_turn_id", w.turnID, "execution_epoch", w.epoch)
}
