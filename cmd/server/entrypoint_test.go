//go:build !windows

package main

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestDockerEntrypointScript(t *testing.T) {
	scriptPath := filepath.Join("..", "..", "scripts", "docker-entrypoint.sh")
	testScriptPath := filepath.Join("..", "..", "scripts", "docker-entrypoint_test.sh")

	if out, err := exec.Command("sh", "-n", scriptPath).CombinedOutput(); err != nil {
		t.Fatalf("sh -n %s failed: %v\n%s", scriptPath, err, out)
	}

	if out, err := exec.Command("sh", testScriptPath).CombinedOutput(); err != nil {
		t.Fatalf("sh %s failed: %v\n%s", testScriptPath, err, out)
	}
}
