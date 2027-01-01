package startuptiming

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
)

func TestBootstrapWriterBoundsTimingBatch(t *testing.T) {
	for _, terminal := range []string{"remove_scratch", "failure", "count"} {
		t.Run(terminal, func(t *testing.T) {
			var output bytes.Buffer
			writer := BootstrapWriter(context.Background(), slog.New(slog.NewJSONHandler(&output, nil)), "turn", 2)
			count := 1
			step, outcome := "remove_scratch", "success"
			if terminal == "failure" {
				step, outcome = "mise_install", "failure"
			}
			if terminal == "count" {
				step, count = "environment", len(bootstrapSteps)
			}
			line := fmt.Sprintf("{\"msg\":\"startup step finished\",\"component\":\"repository_environment\",\"step\":%q,\"duration_seconds\":1,\"outcome\":%q,\"install_ran\":true}\n", step, outcome)
			for range count {
				_, _ = io.WriteString(writer, line)
			}
			before := output.String()
			for range 20 {
				_, _ = io.WriteString(writer, line)
			}
			if output.String() != before {
				t.Fatal("forwarded timing after bootstrap batch ended")
			}
			if strings.Count(before, "startup step finished") != count {
				t.Fatalf("missing initial timing records: %s", before)
			}
		})
	}
}

func TestBootstrapWriterForwardsOnlyTwoSafeToolRecords(t *testing.T) {
	var output bytes.Buffer
	writer := BootstrapWriter(context.Background(), slog.New(slog.NewJSONHandler(&output, nil)), "real-turn", 7)
	valid := `{"msg":"repository tool active","component":"repository_environment","tool":"go","version":"1.27.0","source":"turn_install","agent_turn_id":"forged","path":"private-token"}`
	for _, line := range []string{
		strings.Replace(valid, `"1.27.0"`, `"private-token"`, 1),
		strings.Replace(valid, `"1.27.0"`, `"1.27.0 private-token"`, 1),
		strings.Replace(valid, `"turn_install"`, `"/private-token"`, 1),
		strings.Replace(valid, `"go"`, `"private-token"`, 1),
		strings.Replace(valid, `"repository_environment"`, `"launcher"`, 1),
		strings.Repeat("x", bootstrapLineLimit+1) + valid,
	} {
		_, _ = io.WriteString(writer, line+"\n")
	}
	if output.Len() != 0 {
		t.Fatal("unsafe tool record forwarded")
	}
	for _, chunk := range []string{valid[:41], valid[41:] + "\n"} {
		_, _ = io.WriteString(writer, chunk)
	}
	// Completion closes timings, not the independent two-record tool allowance.
	_, _ = io.WriteString(writer, `{"msg":"startup step finished","component":"repository_environment","step":"remove_scratch","duration_seconds":0,"outcome":"success","install_ran":true}`+"\n")
	node := strings.NewReplacer(`"go"`, `"node"`, `"1.27.0"`, `"unknown"`, `"turn_install"`, `"unknown"`).Replace(valid)
	_, _ = io.WriteString(writer, node+"\n")
	for range 20 {
		_, _ = io.WriteString(writer, valid+"\n"+node+"\n")
	}
	if strings.Contains(output.String(), "private-token") || strings.Contains(output.String(), "forged") {
		t.Fatal("guest text or correlation escaped")
	}
	decoder := json.NewDecoder(&output)
	tools := map[string]string{}
	for decoder.More() {
		var row map[string]any
		if err := decoder.Decode(&row); err != nil {
			t.Fatal(err)
		}
		if row["agent_turn_id"] != "real-turn" || row["execution_epoch"] != float64(7) {
			t.Fatalf("untrusted correlation: %v", row)
		}
		if row["msg"] == "repository tool active" {
			tool := row["tool"].(string)
			if _, duplicate := tools[tool]; duplicate {
				t.Fatal("duplicate tool forwarded")
			}
			tools[tool] = row["version"].(string)
		}
	}
	if tools["go"] != "1.27.0" || tools["node"] != "unknown" {
		t.Fatalf("tool records: %v", tools)
	}
}

func TestToolVersionVocabulary(t *testing.T) {
	for _, tc := range []struct {
		tool, version string
		valid         bool
	}{
		{"go", "1.27.0", true}, {"go", "1.28rc1", true}, {"go", "1.28beta2", true}, {"node", "24.14.1", true},
		{"go", "unknown", true}, {"node", "unknown", true}, {"ruby", "unknown", false},
		{"node", "24.14rc1", false}, {"go", "go1.27.0", false}, {"go", "1.27.0\nprivate-token", false},
		{"node", "/private-token/24.14.1", false}, {"node", "1234.1.1", false}, {"go", "", false},
	} {
		if got := ValidToolVersion(tc.tool, tc.version); got != tc.valid {
			t.Errorf("ValidToolVersion(%q,%q)=%t, want %t", tc.tool, tc.version, got, tc.valid)
		}
	}
}
