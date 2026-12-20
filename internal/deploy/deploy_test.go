package deploy

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/program"
)

const goBuildDockerfile = "FROM golang:1.27-alpine AS build\n" +
	"RUN go install github.com/toxice/actum/cmd/actum@latest\n" +
	"FROM alpine:3.21\n" +
	"COPY --from=build /go/bin/actum /usr/local/bin/actum\n" +
	"WORKDIR /app\n" +
	"COPY . .\n" +
	"ENV ACTUM_DATA_DIR=/data\n" +
	"CMD [\"sh\", \"-c\", \"actum serve app.act --http 0.0.0.0:${PORT:-8080}\"]\n"

const localBinDockerfile = "FROM alpine:3.21\n" +
	"COPY actum-linux /usr/local/bin/actum\n" +
	"RUN chmod +x /usr/local/bin/actum\n" +
	"WORKDIR /app\n" +
	"COPY . .\n" +
	"ENV ACTUM_DATA_DIR=/data\n" +
	"CMD [\"sh\", \"-c\", \"actum serve app.act --http 0.0.0.0:${PORT:-8080}\"]\n"

func TestDockerfileWrittenOnce(t *testing.T) {
	dir := t.TempDir()
	wrote, err := WriteDockerfile(dir, "app.act")
	if err != nil || !wrote {
		t.Fatalf("first write: wrote=%v err=%v", wrote, err)
	}
	path := filepath.Join(dir, "Dockerfile")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != goBuildDockerfile {
		t.Fatalf("Dockerfile text:\n%s", b)
	}
	if strings.Contains(string(b), "\r") {
		t.Fatal("Dockerfile must use \\n line endings")
	}
	if err := os.WriteFile(path, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	wrote, err = WriteDockerfile(dir, "app.act")
	if err != nil || wrote {
		t.Fatalf("second write must keep the file: wrote=%v err=%v", wrote, err)
	}
	if b, _ := os.ReadFile(path); string(b) != "mine" {
		t.Fatalf("existing Dockerfile was overwritten: %q", b)
	}
}

func TestDockerfileUsesLocalBinaryWhenPresent(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "actum-linux"), []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteDockerfile(dir, "app.act"); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != localBinDockerfile {
		t.Fatalf("Dockerfile text:\n%s", b)
	}
}

func TestDockerfileRejectsEntryOutsideSafeSet(t *testing.T) {
	dir := t.TempDir()
	_, err := WriteDockerfile(dir, "my app.act")
	var e *errs.Error
	if !errors.As(err, &e) || e.Code != "bad_entry" || e.Fix == "" {
		t.Fatalf("want bad_entry with a fix, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "Dockerfile")); statErr == nil {
		t.Fatal("no Dockerfile may be written for a bad entry")
	}
}

func TestInstructionsListSecretsNotValues(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("STRIPE_KEY=SECRET_VALUE_XYZ\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := &program.Program{Dir: dir, Secrets: map[string]bool{"STRIPE_KEY": true, "API_KEY": true}}
	out := Instructions(p)
	for _, want := range []string{"API_KEY", "STRIPE_KEY", "ACTUM_TOKEN", "railway volume add --mount-path /data"} {
		if !strings.Contains(out, want) {
			t.Errorf("instructions lack %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "SECRET_VALUE_XYZ") {
		t.Fatalf("a secret value leaked into the instructions:\n%s", out)
	}
	if strings.Index(out, "API_KEY") > strings.Index(out, "STRIPE_KEY") {
		t.Fatalf("secret names must be sorted:\n%s", out)
	}
}

// swapRailway replaces the PATH lookup and the command runner, and restores them when the test ends.
func swapRailway(t *testing.T, look func(string) (string, error), run func(string, io.Writer, io.Writer, string, ...string) error) {
	t.Helper()
	oldLook, oldRun := lookPath, runCmd
	lookPath, runCmd = look, run
	t.Cleanup(func() { lookPath, runCmd = oldLook, oldRun })
}

func TestUpSkipsWhenRailwayMissing(t *testing.T) {
	swapRailway(t,
		func(string) (string, error) { return "", errors.New("not found") },
		func(string, io.Writer, io.Writer, string, ...string) error {
			t.Fatal("railway must not run when it is not on PATH")
			return nil
		})
	found, err := Up(t.TempDir(), io.Discard, io.Discard)
	if err != nil || found {
		t.Fatalf("found=%v err=%v", found, err)
	}
}

func TestUpRunsRailwayUpInDir(t *testing.T) {
	dir := t.TempDir()
	var gotDir, gotName string
	var gotArgs []string
	swapRailway(t,
		func(name string) (string, error) { return name, nil },
		func(d string, _, _ io.Writer, name string, args ...string) error {
			gotDir, gotName, gotArgs = d, name, args
			return nil
		})
	found, err := Up(dir, io.Discard, io.Discard)
	if err != nil || !found {
		t.Fatalf("found=%v err=%v", found, err)
	}
	if gotDir != dir || gotName != "railway" || len(gotArgs) != 1 || gotArgs[0] != "up" {
		t.Fatalf("ran %q %v in %q", gotName, gotArgs, gotDir)
	}
}

func TestUpReportsFailure(t *testing.T) {
	swapRailway(t,
		func(name string) (string, error) { return name, nil },
		func(string, io.Writer, io.Writer, string, ...string) error { return errors.New("exit status 1") })
	_, err := Up(t.TempDir(), io.Discard, io.Discard)
	var e *errs.Error
	if !errors.As(err, &e) || e.Code != "railway_failed" || e.Fix == "" {
		t.Fatalf("want railway_failed with a fix, got %v", err)
	}
}
