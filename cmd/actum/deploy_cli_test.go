package main

import (
	"os"
	"path/filepath"
	"testing"
)

// Only the check-error path is tested through the binary: it exits before the Railway lookup, so no real railway runs.
func TestDeployRefusesCheckErrors(t *testing.T) {
	src := write(t, "garbage that does not parse")
	_, stderr, code := run(t, nil, "deploy", src)
	if code != 1 || stderr == "" {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(src), "Dockerfile")); err == nil {
		t.Fatal("no Dockerfile may be written when the program has errors")
	}
}
