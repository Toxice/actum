package main

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/toxice/ostio-cli/internal/disk"
)

// The test program is also the fake claude and agy: it writes down how it was called.
func init() {
	log := os.Getenv("OSTIO_FAKE_CLI")
	name := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")
	if log == "" || name != "claude" && name != "agy" || len(os.Args) > 1 && os.Args[1] == "agentapi" {
		return
	}
	line := name + " " + strings.Join(os.Args[1:], " ")
	f, err := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		os.Exit(1)
	}
	f.WriteString(line + "\n")
	f.Close()
	if fail := os.Getenv("OSTIO_FAKE_FAIL"); fail != "" && strings.Contains(line, fail) {
		os.Exit(3)
	}
	os.Exit(0)
}

func copyProgram(t *testing.T, from, dir, name string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	data, err := os.ReadFile(from)
	if err == nil {
		err = os.MkdirAll(dir, 0o700)
	}
	to := filepath.Join(dir, name)
	if err == nil {
		err = os.WriteFile(to, data, 0o700)
	}
	if err != nil {
		t.Fatal(err)
	}
	return to
}

type setupWorld struct {
	home, self, log, fakes string
}

// newSetup is a temp home with a space in every path, ostio and the fake agents on the PATH.
func newSetup(t *testing.T, agents ...string) setupWorld {
	t.Helper()
	root := filepath.Join(t.TempDir(), "with space")
	w := setupWorld{home: filepath.Join(root, "home"), log: filepath.Join(root, "log"), fakes: filepath.Join(root, "fakes")}
	w.self = copyProgram(t, bin, filepath.Join(root, "the program"), "ostio")
	me, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range agents {
		copyProgram(t, me, w.fakes, a)
	}
	if err := os.MkdirAll(w.home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", w.home)
	t.Setenv("USERPROFILE", w.home)
	t.Setenv("PATH", filepath.Dir(w.self)+string(os.PathListSeparator)+w.fakes)
	t.Setenv("OSTIO_FAKE_CLI", w.log)
	t.Setenv("OSTIO_FAKE_FAIL", "")
	return w
}

func (w setupWorld) run(input string, tty bool, args ...string) (out string, code int) {
	var o bytes.Buffer
	code = cmdSetup(args, w.self, strings.NewReader(input), tty, &o, &o)
	return o.String(), code
}

func (w setupWorld) ran() string {
	data, _ := os.ReadFile(w.log)
	os.Remove(w.log)
	return string(data)
}

func (w setupWorld) files() (list []string) {
	filepath.WalkDir(w.home, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(w.home, path)
			list = append(list, filepath.ToSlash(rel))
		}
		return nil
	})
	return list
}

func TestSetup(t *testing.T) {
	w := newSetup(t, "claude", "agy")
	claudeDir := filepath.Join(w.home, ".ostio", "plugins", "claude")
	agyDir := filepath.Join(w.home, ".ostio", "plugins", "antigravity")

	for _, c := range []struct {
		input string
		tty   bool
		code  int
		want  string
	}{{"n\n", true, 0, "Cancelled; no changes made."}, {"", true, 0, "Cancelled; no changes made."}, {"y\n", false, 1, "--yes"}} {
		out, code := w.run(c.input, c.tty)
		if code != c.code || !strings.Contains(out, c.want) || w.ran() != "" || len(w.files()) != 0 {
			t.Fatalf("%+v: %d %q %v", c, code, out, w.files())
		}
	}

	out, code := w.run("y\n", true)
	want := "claude plugin marketplace add " + claudeDir + "\nclaude plugin install ostio@ostio\nagy plugin install " + agyDir + "\n"
	if got := w.ran(); code != 0 || got != want {
		t.Fatalf("%d ran %q\n%s", code, got, out)
	}
	for _, say := range []string{"Continue? [y/N]", `claude plugin marketplace add "` + claudeDir + `"`, "claude plugin install ostio@ostio",
		`agy plugin install "` + agyDir + `"`, filepath.Join(claudeDir, "ostio", "hooks", "hooks.json"), filepath.Join(agyDir, "hooks.json"),
		"Restart", "/plugin"} {
		if !strings.Contains(out, say) {
			t.Errorf("no %q in:\n%s", say, out)
		}
	}
	if n := len(w.files()); n != 9 {
		t.Fatal(w.files())
	}

	// the installed commands work although their path has spaces
	read := func(path string, v any) {
		data, err := os.ReadFile(path)
		if err == nil {
			err = json.Unmarshal(data, v)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	type command struct {
		Command string
		Args    []string
	}
	var claude struct {
		Hooks map[string][]struct{ Hooks []command }
	}
	var agy map[string]map[string][]command
	read(filepath.Join(claudeDir, "ostio", "hooks", "hooks.json"), &claude)
	read(filepath.Join(agyDir, "hooks.json"), &agy)
	c := claude.Hooks["SessionEnd"][0].Hooks[0]
	if c.Command != w.self {
		t.Fatal(c)
	}
	t.Setenv("OSTIO_HUB_DIR", t.TempDir())
	if got, err := exec.Command(c.Command, c.Args...).CombinedOutput(); err != nil || len(got) != 0 {
		t.Error(err, string(got))
	}
	line := agy["ostio"]["Stop"][0].Command
	shell := exec.Command("/bin/sh", "-c", line) // the PATH holds only ostio and the fake agents
	if runtime.GOOS == "windows" {
		script := filepath.Join(t.TempDir(), "hook.cmd")
		if err := os.WriteFile(script, []byte("@"+line+"\r\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		shell = exec.Command(os.Getenv("ComSpec"), "/c", script)
	}
	if got, err := shell.CombinedOutput(); err != nil || strings.TrimSpace(string(got)) != "{}" {
		t.Error(line, err, string(got))
	}

	out, code = w.run("", false, "--remove", "--yes")
	want = "claude plugin uninstall ostio@ostio\nclaude plugin marketplace remove ostio\nagy plugin uninstall ostio\n"
	if got := w.ran(); code != 0 || got != want || len(w.files()) != 0 {
		t.Fatalf("%d ran %q, left %v\n%s", code, got, w.files(), out)
	}

	// one command fails: it is named, the other agent is still set up
	t.Setenv("OSTIO_FAKE_FAIL", "marketplace add")
	out, code = w.run("", false, "--yes")
	want = "claude plugin marketplace add " + claudeDir + "\nagy plugin install " + agyDir + "\n"
	if got := w.ran(); code != 1 || got != want || !strings.Contains(out, "failed: claude plugin marketplace add") {
		t.Fatalf("%d ran %q\n%s", code, got, out)
	}
}

func TestSetupWithOneAgent(t *testing.T) {
	w := newSetup(t, "agy")
	out, code := w.run("", false, "--yes")
	if got := w.ran(); code != 0 || !strings.HasPrefix(got, "agy plugin install ") || strings.Contains(got, "claude") ||
		!strings.Contains(out, "Claude Code is not installed") || len(w.files()) != 2+2 {
		t.Fatal(code, out, got, w.files())
	}
	w = newSetup(t)
	if out, code := w.run("", false, "--yes"); code != 0 || !strings.Contains(out, "Claude Code is not installed") ||
		!strings.Contains(out, "Antigravity is not installed") || len(w.files()) != 0 {
		t.Fatal(code, out)
	}
}

func TestSetupNeedsThisOstioOnThePath(t *testing.T) {
	w := newSetup(t, "claude", "agy")
	other := copyProgram(t, bin, filepath.Join(t.TempDir(), "old"), "ostio")
	for path, want := range map[string]string{w.fakes: "no ostio on the PATH", filepath.Dir(other) + string(os.PathListSeparator) + w.fakes: "another program"} {
		t.Setenv("PATH", path)
		out, code := w.run("", false, "--yes")
		if code != 1 || !strings.Contains(out, want) || !strings.Contains(out, filepath.Dir(w.self)) || w.ran() != "" || len(w.files()) != 0 {
			t.Error(want, code, out)
		}
	}
	// removing does not need it
	if out, code := w.run("", false, "--remove", "--yes"); code != 0 {
		t.Error(code, out)
	}
	if out, code := w.run("", false, "extra"); code != 2 {
		t.Error(code, out)
	}
}

func TestSessionHookNeverExits2ByMistake(t *testing.T) {
	// Claude Code reads 2 as "block the prompt"
	for _, args := range [][]string{{"session-hook"}, {"session-hook", "claude"}, {"session-hook", "a", "b", "--x"}} {
		if out, errOut, code := run(t, nil, args...); code != 0 || out+errOut != "" {
			t.Error(args, code, out, errOut)
		}
	}
	if strings.Contains(usage, "session-hook") || !strings.Contains(usage, "setup [--remove] [--yes]") {
		t.Error(usage)
	}
}

func TestSetupRefusesAnAgyBatchFile(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("a batch file is a thing of Windows")
	}
	w := newSetup(t, "claude")
	if err := os.WriteFile(filepath.Join(w.fakes, "agy.cmd"), []byte("@exit 0\r\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	out, code := w.run("", false, "--yes")
	if got := w.ran(); code != 1 || !strings.Contains(out, ".exe") || strings.Contains(out, "agy plugin") || !strings.HasPrefix(got, "claude ") {
		t.Fatal(code, out, got)
	}
	for _, f := range w.files() {
		if strings.Contains(f, "antigravity") {
			t.Fatal(w.files())
		}
	}
}

func TestSetupMultiHarness(t *testing.T) {
	w := newSetup(t, "codex", "gemini")
	out, code := w.run("", false, "--yes")
	if code != 0 || !strings.Contains(out, "codex") || !strings.Contains(out, "gemini") {
		t.Fatalf("install: %d\n%s", code, out)
	}
	files := w.files()
	if len(files) != 6 {
		t.Fatalf("expected 6 files (codex + gemini hooks & skills), got %v", files)
	}
	// --remove removes them cleanly
	out, code = w.run("", false, "--remove", "--yes")
	if code != 0 || len(w.files()) != 0 {
		t.Fatalf("remove: %d left %v\n%s", code, w.files(), out)
	}
	// --agent filters to a single harness
	out, code = w.run("", false, "--agent", "codex", "--yes")
	if code != 0 || len(w.files()) != 3 {
		t.Fatalf("--agent codex: %d files %v\n%s", code, w.files(), out)
	}
	// unknown --agent fails with usage code 2
	if _, code := w.run("", false, "--agent", "nope", "--yes"); code != 2 {
		t.Fatalf("unknown --agent: code %d, want 2", code)
	}
}

// Two plugins would both answer the same session, so the one of the old version goes.
func TestSetupRemovesTheOldPlugin(t *testing.T) {
	w := newSetup(t, "claude")
	old := filepath.Join(w.home, "."+disk.OldName, "plugins", "claude", "hooks.json")
	if err := os.MkdirAll(filepath.Dir(old), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, code := w.run("n\n", true); code != 0 || !strings.Contains(out, "removes the plugin of the old version: "+filepath.Dir(old)) {
		t.Fatal(code, out)
	}
	if _, err := os.Stat(old); err != nil {
		t.Fatal("removed without a yes")
	}
	out, code := w.run("y\n", true)
	ran := w.ran()
	name := disk.OldName
	if code != 0 || !strings.HasPrefix(ran, "claude plugin uninstall "+name+"@"+name+"\nclaude plugin marketplace remove "+name+"\nclaude plugin marketplace add ") {
		t.Fatal(code, ran, out)
	}
	if _, err := os.Stat(filepath.Dir(old)); err == nil {
		t.Fatal("the old plugin is still there")
	}
}
