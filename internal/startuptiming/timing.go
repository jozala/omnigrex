// Package startuptiming records bounded, code-defined startup phases without
// inspecting errors, commands, credentials, or repository content.
package startuptiming

import (
	"context"
	"errors"
	"log/slog"
	"time"
)

type phase struct {
	name     string
	started  time.Time
	duration time.Duration
	outcome  string
}

// Sequence measures consecutive, non-overlapping phases of one component.
// Finish emits the completed phases together, allowing submission to attach the
// Turn ID only assigned by acceptance. It performs no I/O while phases run.
// A Sequence belongs to one goroutine; names and attributes must be trusted.
type Sequence struct {
	ctx       context.Context
	logger    *slog.Logger
	component string
	started   time.Time
	current   string
	phases    []phase
	finished  bool
	now       func() time.Time
}

func New(ctx context.Context, logger *slog.Logger, component string) *Sequence {
	return &Sequence{ctx: ctx, logger: logger, component: component, now: time.Now}
}

func (s *Sequence) Next(name string) {
	now := s.now()
	s.end(now, nil)
	s.current, s.started = name, now
}

// Finish classifies only the active phase, never logs error text, and is safe
// to defer on every return path. Repeated calls emit nothing.
func (s *Sequence) Finish(err *error, attrs ...any) {
	if s.finished {
		return
	}
	s.finished = true
	s.end(s.now(), *err)
	for _, p := range s.phases {
		fields := []any{"component", s.component, "step", p.name, "started_at", p.started.UTC(), "duration_seconds", p.duration.Seconds(), "outcome", p.outcome}
		fields = append(fields, attrs...)
		s.logger.InfoContext(s.ctx, "startup step finished", fields...)
	}
}

func (s *Sequence) end(now time.Time, err error) {
	if s.current == "" {
		return
	}
	outcome := "success"
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		outcome = "timeout"
	case errors.Is(err, context.Canceled):
		outcome = "cancelled"
	case err != nil:
		outcome = "failure"
	}
	s.phases = append(s.phases, phase{s.current, s.started, now.Sub(s.started), outcome})
	s.current = ""
}

type loggerKey struct{}

// WithLogger propagates safe correlation fields through workspace preparation.
func WithLogger(ctx context.Context, logger *slog.Logger) context.Context {
	return context.WithValue(ctx, loggerKey{}, logger)
}

func Logger(ctx context.Context) *slog.Logger {
	if logger, ok := ctx.Value(loggerKey{}).(*slog.Logger); ok {
		return logger
	}
	return slog.Default()
}
