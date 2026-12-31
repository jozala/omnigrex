package startuptiming

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestSequenceDurationsCorrelationAndFailures(t *testing.T) {
	for _, tc := range []struct {
		err     error
		outcome string
	}{
		{nil, "success"}, {errors.New("private repository text and credentials"), "failure"},
		{fmt.Errorf("private: %w", context.Canceled), "cancelled"}, {context.DeadlineExceeded, "timeout"},
	} {
		t.Run(tc.outcome, func(t *testing.T) {
			var output bytes.Buffer
			s := New(context.Background(), slog.New(slog.NewJSONHandler(&output, nil)), "test")
			now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
			s.now = func() time.Time { return now }
			s.Next("first")
			now = now.Add(2 * time.Second)
			s.Next("second")
			now = now.Add(3 * time.Second)
			if output.Len() != 0 {
				t.Fatal("timing performed I/O before completion")
			}
			err := tc.err
			s.Finish(&err, "agent_turn_id", "accepted-turn")
			s.Finish(&err)
			if err != tc.err {
				t.Fatal("timing changed the returned error")
			}
			decoder := json.NewDecoder(&output)
			for i, wantDuration := range []float64{2, 3} {
				var row map[string]any
				if err := decoder.Decode(&row); err != nil {
					t.Fatal(err)
				}
				wantOutcome := "success"
				if i == 1 {
					wantOutcome = tc.outcome
				}
				if row["duration_seconds"] != wantDuration || row["agent_turn_id"] != "accepted-turn" || row["outcome"] != wantOutcome {
					t.Fatalf("unexpected timing: %v", row)
				}
				for key := range row {
					if !strings.Contains("time level msg component step started_at duration_seconds outcome agent_turn_id", key) {
						t.Fatalf("unexpected field %s", key)
					}
				}
			}
			var extra any
			if err := decoder.Decode(&extra); err != io.EOF {
				t.Fatalf("Finish emitted more than once: %v", err)
			}
		})
	}
}

func TestBootstrapWriterAcceptsOnlySafeBoundedTiming(t *testing.T) {
	var output bytes.Buffer
	writer := BootstrapWriter(context.Background(), slog.New(slog.NewJSONHandler(&output, nil)), "real-turn", 7)
	valid := `{"msg":"startup step finished","component":"repository_environment","step":"mise_install","duration_seconds":1.25,"outcome":"success","install_ran":true,"agent_turn_id":"forged","error":"private-token"}`
	garbage := []string{"private-token", strings.Repeat("x", bootstrapLineLimit+1) + valid,
		strings.Replace(valid, `"mise_install"`, `"private-token"`, 1), strings.Replace(valid, `"success"`, `"private-token"`, 1),
		strings.Replace(valid, `1.25`, `-1`, 1), strings.Replace(valid, `1.25`, `1e1000`, 1),
		strings.Replace(valid, `"install_ran":true,`, "", 1), strings.Replace(valid, `"repository_environment"`, `"launcher"`, 1),
	}
	for _, line := range garbage {
		_, _ = io.WriteString(writer, line+"\n")
	}
	if output.Len() != 0 {
		t.Fatalf("untrusted stderr forwarded: %s", output.String())
	}
	// Backend chunks need not coincide with complete lines.
	for _, chunk := range []string{valid[:41], valid[41:] + "\n"} {
		_, _ = io.WriteString(writer, chunk)
	}
	var row map[string]any
	if err := json.Unmarshal(output.Bytes(), &row); err != nil {
		t.Fatal(err)
	}
	if row["agent_turn_id"] != "real-turn" || row["execution_epoch"] != float64(7) || row["duration_seconds"] != 1.25 || row["install_ran"] != true {
		t.Fatalf("unexpected forwarded record: %v", row)
	}
	if strings.Contains(output.String(), "private-token") || strings.Contains(output.String(), "forged") {
		t.Fatal("guest text or correlation escaped")
	}
}

func BenchmarkStartupSequence(b *testing.B) {
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	for b.Loop() {
		s := New(context.Background(), logger, "launcher")
		for range 16 {
			s.Next("phase")
		}
		var err error
		s.Finish(&err, "agent_turn_id", "turn", "execution_epoch", int64(1))
	}
}
