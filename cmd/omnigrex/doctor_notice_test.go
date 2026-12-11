package main

// Phase-two slice F2d: a doctor check may pass with a Notice, such as a
// repository without Workflow Definitions; the command prints it after PASS
// and still succeeds.

import (
	"bytes"
	"context"
	"testing"

	"github.com/jozala/omnigrex/internal/config"
	"github.com/jozala/omnigrex/internal/doctor"
)

func TestDoctorCommandPrintsANoticeAndPasses(t *testing.T) {
	var stdout, stderr bytes.Buffer
	exitCode := runDoctorCommand(context.Background(), []string{"--repository=jozala/omnigrex"}, doctorTestEnvironment, &stdout, &stderr,
		func(context.Context, config.Config, doctor.Repository) ([]doctor.Result, error) {
			return []doctor.Result{{Name: "agent-profiles", Notice: "no Workflow Definitions"}, {Name: "docker"}}, nil
		})
	if exitCode != 0 || stderr.Len() != 0 {
		t.Fatalf("exit code = %d, stderr = %s", exitCode, stderr.String())
	}
	if !bytes.Contains(stdout.Bytes(), []byte("PASS agent-profiles: no Workflow Definitions\n")) || !bytes.Contains(stdout.Bytes(), []byte("PASS docker\n")) {
		t.Fatalf("stdout = %s, want the notice after PASS", stdout.String())
	}
}
