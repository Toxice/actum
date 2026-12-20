package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The success path runs with an empty PATH, so railway cannot be found and nothing real runs.
func TestDeploySucceedsWithoutRailway(t *testing.T) {
	const secretValue = "SECRETVALUE123"
	src := write(t, "secret STRIPE_KEY\n")
	dir := filepath.Dir(src)
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("STRIPE_KEY="+secretValue+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := run(t, []string{"PATH=" + t.TempDir()}, "deploy", src)
	if code != 0 {
		t.Fatalf("exit %d\nstdout %q\nstderr %q", code, stdout, stderr)
	}
	for _, name := range []string{"Dockerfile", ".dockerignore", ".railwayignore"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("%s not written: %v", name, err)
		}
	}
	for _, want := range []string{"STRIPE_KEY", "ACTUM_TOKEN", "install the Railway CLI, then run: railway up"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout lacks %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout+stderr, secretValue) {
		t.Fatalf("a .env value reached the output:\nstdout %q\nstderr %q", stdout, stderr)
	}
}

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
