package main

import (
	"encoding/json"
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
	if err := os.WriteFile(filepath.Join(dir, "actum-linux"), []byte("bin"), 0o755); err != nil {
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

func TestDeployWithoutLinuxBinaryStops(t *testing.T) {
	src := write(t, "secret STRIPE_KEY\n")
	dir := filepath.Dir(src)
	stdout, stderr, code := run(t, []string{"PATH=" + t.TempDir()}, "deploy", src)
	if code != 1 || stdout != "" || !strings.Contains(stderr, "missing_binary") || !strings.Contains(stderr, "scripts/build.sh") {
		t.Fatalf("code=%d\nstdout %q\nstderr %q", code, stdout, stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, "Dockerfile")); err == nil {
		t.Fatal("no Dockerfile may be written without the binary")
	}
}

func TestDeployJSON(t *testing.T) {
	src := write(t, "secret STRIPE_KEY\n")
	dir := filepath.Dir(src)
	if err := os.WriteFile(filepath.Join(dir, "actum-linux"), []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := run(t, []string{"PATH=" + t.TempDir()}, "deploy", "--json", src)
	var got struct {
		Wrote     []string `json:"wrote"`
		Variables []string `json:"variables"`
		Volume    string   `json:"volume"`
		Railway   string   `json:"railway"`
	}
	if code != 0 || json.Unmarshal([]byte(stdout), &got) != nil {
		t.Fatalf("code=%d\nstdout %q\nstderr %q", code, stdout, stderr)
	}
	if strings.Join(got.Wrote, ",") != "Dockerfile,.dockerignore,.railwayignore" || strings.Join(got.Variables, ",") != "ACTUM_TOKEN,STRIPE_KEY" || !strings.Contains(got.Volume, "railway volume add") || got.Railway != "not_found" {
		t.Fatalf("record: %+v", got)
	}
	if strings.Count(strings.TrimSpace(stdout), "\n") != 0 {
		t.Fatalf("stdout must be one JSON line: %q", stdout)
	}
}
