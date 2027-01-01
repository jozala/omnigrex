package environment

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/jozala/omnigrex/internal/startuptiming"
)

type toolDiagnostic struct{ tool, version, source string }

const sharedMiseInstalls = "/usr/local/share/mise/installs"

// Diagnostics are optional evidence, not a readiness condition. Probe only the
// activated executables, without runtime credentials, loader settings or a Go
// toolchain auto-download. Share one deadline across both probes, with no retries.
func diagnoseTools(ctx context.Context, data string, runtime, setup map[string]string, installed bool) []toolDiagnostic {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	environment := make(map[string]string, len(setup)+2)
	for key, value := range setup {
		environment[key] = value
	}
	environment["PATH"] = runtime["PATH"]
	environment["GOTOOLCHAIN"], environment["GOENV"] = "local", "off"
	result := make([]toolDiagnostic, 0, 2)
	for _, tool := range []string{"go", "node"} {
		result = append(result, inspectTool(ctx, tool, runtime["PATH"], setup["PATH"], sharedMiseInstalls, data, entries(environment), installed))
	}
	return result
}

func inspectTool(ctx context.Context, tool, activePATH, imagePATH, imageInstalls, data string, environment []string, installed bool) toolDiagnostic {
	result := toolDiagnostic{tool: tool, version: "unknown", source: "unknown"}
	executable := toolExecutable(tool, activePATH)
	if executable == "" {
		return result
	}
	if executable == toolExecutable(tool, imagePATH) || executableWithin(executable, imageInstalls) {
		result.source = "image"
	} else if installed {
		// Canonicalize the admitted data directory, not its installs child:
		// an installs symlink must not turn an outside target into a Turn tool.
		if root, err := filepath.EvalSymlinks(data); err == nil && executableWithin(executable, filepath.Join(root, "installs")) {
			result.source = "turn_install"
		}
	}
	argument := "--version"
	if tool == "go" {
		argument = "version"
	}
	command := exec.CommandContext(ctx, executable, argument)
	command.Dir, command.Env = data, environment
	command.WaitDelay = 100 * time.Millisecond
	output := boundedBuffer{limit: 128}
	command.Stdout, command.Stderr = &output, io.Discard
	if command.Run() != nil {
		return result
	}
	version := strings.TrimSpace(output.String())
	if tool == "go" {
		fields := strings.Fields(version)
		if len(fields) != 4 || fields[0] != "go" || fields[1] != "version" || !strings.HasPrefix(fields[2], "go") {
			return result
		}
		version = strings.TrimPrefix(fields[2], "go")
	} else {
		version = strings.TrimPrefix(version, "v")
	}
	if startuptiming.ValidToolVersion(tool, version) {
		result.version = version
	}
	return result
}

// The executable has already been resolved. Do not follow an installation-root
// symlink out of its designated folder or accept a sibling sharing its prefix.
func executableWithin(executable, directory string) bool {
	relative, err := filepath.Rel(directory, executable)
	return err == nil && relative != "." && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) && !filepath.IsAbs(relative)
}

// Resolve the actual activated PATH, not the bootstrap process's own PATH.
// Symlink resolution prevents a repository link from being mistaken for a Turn
// installation, or a link into the image from being mistaken for a fresh tool.
func toolExecutable(tool, path string) string {
	for _, directory := range filepath.SplitList(path) {
		if !filepath.IsAbs(directory) {
			continue
		}
		candidate := filepath.Join(directory, tool)
		info, err := os.Stat(candidate)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
			continue
		}
		if resolved, err := filepath.EvalSymlinks(candidate); err == nil {
			return resolved
		}
	}
	return ""
}
