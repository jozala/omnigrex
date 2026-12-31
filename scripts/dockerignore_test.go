package scripts_test

import (
	"os"
	"strings"
	"testing"
)

func TestDockerignoreNegationsUseLiteralPaths(t *testing.T) {
	content, err := os.ReadFile("../.dockerignore")
	if err != nil {
		t.Fatal(err)
	}
	for index, line := range strings.Split(string(content), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "!") && strings.ContainsAny(line[1:], "*?[") {
			t.Errorf(".dockerignore:%d: use literal paths in negations, not %q: wildcard exceptions make Docker walk excluded directories such as node_modules", index+1, line)
		}
	}
}
