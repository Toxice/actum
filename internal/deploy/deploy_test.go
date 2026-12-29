package deploy

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/program"
)

const localBinDockerfile = "FROM alpine:3.21\n" +
	"COPY ostio-linux /usr/local/bin/ostio\n" +
	"RUN chmod +x /usr/local/bin/ostio\n" +
	"WORKDIR /app\n" +
	"COPY . .\n" +
	"ENV OSTIO_DATA_DIR=/data\n" +
	"CMD [\"sh\", \"-c\", \"ostio serve app.act --http 0.0.0.0:${PORT:-8080}\"]\n"

func TestDockerfileWrittenOnce(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ostio-linux"), []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	wrote, err := WriteDockerfile(dir, "app.act")
	if err != nil || !wrote {
		t.Fatalf("first write: wrote=%v err=%v", wrote, err)
	}
	path := filepath.Join(dir, "Dockerfile")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != localBinDockerfile {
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

func TestDockerfileNeedsTheLocalBinary(t *testing.T) {
	dir := t.TempDir()
	wrote, err := WriteDockerfile(dir, "app.act")
	var e *errs.Error
	if !errors.As(err, &e) || e.Code != "missing_binary" || wrote || !strings.Contains(e.Fix, "scripts/build.sh") || !strings.Contains(e.Fix, "dist/ostio-linux") || !strings.Contains(e.Fix, "app.act") {
		t.Fatalf("want missing_binary with the build fix, got wrote=%v err=%v", wrote, err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "Dockerfile")); statErr == nil {
		t.Fatal("no Dockerfile may be written without the binary")
	}
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("mine"), 0o644); err != nil { // a Dockerfile of the user's own is kept, binary or not
		t.Fatal(err)
	}
	if wrote, err = WriteDockerfile(dir, "app.act"); err != nil || wrote {
		t.Fatalf("existing Dockerfile: wrote=%v err=%v", wrote, err)
	}
}

func TestDockerfileUsesLocalBinaryWhenPresent(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ostio-linux"), []byte("bin"), 0o755); err != nil {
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
	for _, want := range []string{"API_KEY", "STRIPE_KEY", "OSTIO_TOKEN", "railway variable set NAME=<value>", "railway volume add --mount-path /data"} {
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

// A setting with no default stops `serve` when it is unset, so it must be set on Railway too.
func TestVariablesListRequiredSettings(t *testing.T) {
	p := &program.Program{Secrets: map[string]bool{"API_KEY": true}, Settings: map[string]*ast.Setting{
		"SKU": {Name: "SKU"}, "REGION": {Name: "REGION", HasDefault: true, Default: "eu"},
	}}
	if got := strings.Join(Variables(p), ","); got != "API_KEY,OSTIO_TOKEN,SKU" {
		t.Fatalf("variables: %s", got)
	}
}

func TestWriteDockerfileRejectsLeadingDash(t *testing.T) {
	_, err := WriteDockerfile(t.TempDir(), "-x.act")
	var e *errs.Error
	if !errors.As(err, &e) || e.Code != "bad_entry" {
		t.Fatalf("want bad_entry for a leading dash, got %v", err)
	}
}

func TestIgnoreFilesWrittenOnce(t *testing.T) {
	dir := t.TempDir()
	wrote, err := WriteIgnoreFiles(dir)
	if err != nil || len(wrote) != 2 {
		t.Fatalf("first write: %v err=%v", wrote, err)
	}
	for _, name := range []string{".dockerignore", ".railwayignore"} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), ".env\n") || !strings.Contains(string(b), ".ostio/\n") {
			t.Fatalf("%s must list .env and .ostio/:\n%s", name, b)
		}
		if strings.Contains(string(b), "ostio-linux") {
			t.Fatalf("%s must not list ostio-linux:\n%s", name, b)
		}
	}
	path := filepath.Join(dir, ".railwayignore")
	if err := os.WriteFile(path, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	wrote, err = WriteIgnoreFiles(dir)
	if err != nil || len(wrote) != 0 {
		t.Fatalf("second write must write nothing: %v err=%v", wrote, err)
	}
	if b, _ := os.ReadFile(path); string(b) != "mine" {
		t.Fatalf("existing .railwayignore was overwritten: %q", b)
	}
}

func TestUpRefusesUnignoredEnv(t *testing.T) {
	cases := map[string]func(dir string){
		"existing .railwayignore lacks .env": func(dir string) {
			os.WriteFile(filepath.Join(dir, ".railwayignore"), []byte("other\n"), 0o644)
		},
		"no ignore file at all": func(string) {},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			os.WriteFile(filepath.Join(dir, ".env"), []byte("KEY=v\n"), 0o644)
			setup(dir)
			swapRailway(t,
				func(name string) (string, error) { return name, nil },
				func(*exec.Cmd) error {
					t.Fatal("railway up must not run while .env is unignored")
					return nil
				})
			_, err := Up(dir, io.Discard, io.Discard)
			var e *errs.Error
			if !errors.As(err, &e) || e.Code != "secret_upload" || e.Fix == "" {
				t.Fatalf("want secret_upload with a fix, got %v", err)
			}
		})
	}
}

func TestUpProceedsWhenGitignoreListsEnv(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, ".env"), []byte("KEY=v\n"), 0o644)
	os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("bin/\r\n/.env\r\n"), 0o644)
	ran := false
	swapRailway(t,
		func(name string) (string, error) { return name, nil },
		func(*exec.Cmd) error { ran = true; return nil })
	found, err := Up(dir, io.Discard, io.Discard)
	if err != nil || !found || !ran {
		t.Fatalf("found=%v ran=%v err=%v", found, ran, err)
	}
}

// swapRailway replaces the PATH lookup and the command runner, and restores them when the test ends.
func swapRailway(t *testing.T, look func(string) (string, error), run func(*exec.Cmd) error) {
	t.Helper()
	oldLook, oldRun := lookPath, runCmd
	lookPath, runCmd = look, run
	t.Cleanup(func() { lookPath, runCmd = oldLook, oldRun })
}

func TestUpSkipsWhenRailwayMissing(t *testing.T) {
	swapRailway(t,
		func(string) (string, error) { return "", errors.New("not found") },
		func(*exec.Cmd) error {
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
	var got *exec.Cmd
	t.Setenv("APP_KEY", "made-up")
	t.Setenv("PLAIN_VAR", "kept")
	swapRailway(t,
		func(name string) (string, error) { return name, nil },
		func(c *exec.Cmd) error { got = c; return nil })
	found, err := Up(dir, io.Discard, io.Discard, "APP_KEY")
	if err != nil || !found {
		t.Fatalf("found=%v err=%v", found, err)
	}
	if got.Dir != dir || len(got.Args) != 2 || got.Args[0] != "railway" || got.Args[1] != "up" {
		t.Fatalf("ran %v in %q", got.Args, got.Dir)
	}
	if env := strings.Join(got.Env, "\n"); strings.Contains(env, "APP_KEY=") || !strings.Contains(env, "PLAIN_VAR=kept") {
		t.Fatal("the child must not get the program's secrets")
	}
}

func TestUpReportsFailure(t *testing.T) {
	swapRailway(t,
		func(name string) (string, error) { return name, nil },
		func(*exec.Cmd) error { return errors.New("exit status 1") })
	_, err := Up(t.TempDir(), io.Discard, io.Discard)
	var e *errs.Error
	if !errors.As(err, &e) || e.Code != "railway_failed" || e.Fix == "" {
		t.Fatalf("want railway_failed with a fix, got %v", err)
	}
}

func TestVariablesListTheServerModelKey(t *testing.T) {
	for model, want := range map[string]string{
		"openai/m": "OPENAI_API_KEY,OSTIO_TOKEN", "claude-x": "ANTHROPIC_API_KEY,OSTIO_TOKEN", "ollama/m": "OSTIO_TOKEN", "": "OSTIO_TOKEN",
	} {
		p := &program.Program{Server: &ast.Server{Model: model}}
		if got := strings.Join(Variables(p), ","); got != want {
			t.Errorf("%q: %s, want %s", model, got, want)
		}
	}
	p := &program.Program{Server: &ast.Server{Model: "gemini/m"}, Secrets: map[string]bool{"GEMINI_API_KEY": true}}
	if got := strings.Join(Variables(p), ","); got != "GEMINI_API_KEY,OSTIO_TOKEN" {
		t.Errorf("declared too: %s", got)
	}
}
