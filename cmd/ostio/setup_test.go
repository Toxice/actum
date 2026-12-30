package main

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/toxice/ostio-cli/internal/bridge"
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
	if strings.HasSuffix(line, " plugin list --json") { // asked, not changed: not in the log
		list, _ := os.ReadFile(os.Getenv("OSTIO_FAKE_LIST"))
		if string(list) == "hang" {
			time.Sleep(time.Minute)
		}
		os.Stdout.Write(list)
		os.Exit(0)
	}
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
	t.Setenv("OSTIO_FAKE_LIST", filepath.Join(root, "list"))
	w.lists("[]")
	return w
}

func (w setupWorld) run(input string, tty bool, args ...string) (out string, code int) {
	var o bytes.Buffer
	code = cmdSetup(args, w.self, strings.NewReader(input), tty, &o, &o)
	return o.String(), code
}

// lists is what each fake agent says about its plugins from now on.
func (w setupWorld) lists(s string) {
	if err := os.WriteFile(filepath.Join(filepath.Dir(w.home), "list"), []byte(s), 0o600); err != nil {
		panic(err)
	}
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

// The desktop app starts setup in its own folder, where its Ostio.exe is. Windows looks there before the PATH.
func TestSetupInTheFolderOfTheDesktopApp(t *testing.T) {
	w := newSetup(t, "claude")
	app := filepath.Join(t.TempDir(), "app")
	copyProgram(t, w.self, app, "Ostio")
	t.Chdir(app)
	t.Setenv("NoDefaultCurrentDirectoryInExePath", "") // so that it is put back
	os.Unsetenv("NoDefaultCurrentDirectoryInExePath")  // some shells set it, and it hides the problem
	if out, code := w.run("", false, "--agent", "claude", "--yes"); code != 0 || w.ran() == "" {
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

// status is what --status says about one agent.
func (w setupWorld) status(t *testing.T, id string) (a agentStatus) {
	t.Helper()
	var o, e bytes.Buffer
	code := cmdSetup([]string{"--status", "--agent", id}, w.self, strings.NewReader(""), false, &o, &e)
	var list []agentStatus
	if err := json.Unmarshal(o.Bytes(), &list); code != 0 || err != nil || len(list) != 1 || list[0].ID != id || e.Len() != 0 {
		t.Fatal(code, err, o.String(), e.String())
	}
	return list[0]
}

func TestSetupStatus(t *testing.T) {
	for _, c := range []struct{ id, program, entry string }{
		{"claude", "claude", `{"id":"ostio@ostio","scope":"user","version":"%v","enabled":%e}`},
		{"antigravity", "agy", `{"name":"ostio","version":"%v","enabled":%e}`},
	} {
		t.Run(c.id, func(t *testing.T) {
			w := newSetup(t, c.program)
			listed := func(v, enabled string) string {
				return `[{"id":"other@x","name":"other","version":"1.0.0","enabled":true,"scope":"user"},` +
					strings.NewReplacer("%v", v, "%e", enabled).Replace(c.entry) + "]"
			}
			if out, code := w.run("", false, "--agent", c.id, "--yes"); code != 0 {
				t.Fatal(code, out)
			}
			w.ran()
			files := w.files()
			for _, s := range []struct{ list, want string }{
				{"[]", "off"}, {listed(version, "false"), "off"}, {"nonsense", "unknown"}, {"", "unknown"},
				{listed(version, "true"), "on"}, {listed("0.5.1", "true"), "old"}, {listed("99.0.0", "true"), "on"},
			} {
				w.lists(s.list)
				a := w.status(t, c.id)
				if a.State != s.want || (a.Problem != "") != (s.want == "unknown") {
					t.Errorf("%s: %+v, want %s", s.list, a, s.want)
				}
			}
			a := w.status(t, c.id)
			if a.Folder != filepath.Join(w.home, ".ostio", "plugins", c.id) || len(a.Commands) == 0 || !strings.HasPrefix(a.Commands[0], c.program+" plugin ") ||
				!strings.HasPrefix(a.After, "Restart the ") || (a.Note != "") != (c.id == "antigravity") {
				t.Errorf("%+v", a)
			}
			if got := w.ran(); got != "" || !slices.Equal(files, w.files()) {
				t.Fatal("asking changed something:", got, w.files())
			}

			// the same version, but its files are not what we write: this program moved, say
			w.lists(listed(version, "true"))
			hooks := filepath.Join(w.home, ".ostio", "plugins", c.id, "hooks.json")
			if c.id == "claude" {
				hooks = filepath.Join(w.home, ".ostio", "plugins", "claude", "ostio", "hooks", "hooks.json")
			}
			if err := os.WriteFile(hooks, []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
			if a := w.status(t, c.id); a.State != "old" {
				t.Errorf("%+v", a)
			}
		})
	}
}

func TestSetupStatusOfOtherAgents(t *testing.T) {
	w := newSetup(t, "codex")
	if a := w.status(t, "codex"); a.State != "manual" || a.After == "" {
		t.Errorf("%+v", a)
	}
	if a := w.status(t, "claude"); a.State != "missing" {
		t.Errorf("%+v", a)
	}
	for _, args := range [][]string{{"--status", "--remove"}, {"--status", "--agent", "nope"}} {
		if _, code := w.run("", false, args...); code != 2 {
			t.Error(args, code)
		}
	}
	if len(w.files()) != 0 {
		t.Error(w.files())
	}
}

func TestSetupStatusOnlyCountsTheUsersPlugin(t *testing.T) {
	w := newSetup(t, "claude")
	w.lists(`[{"id":"ostio@ostio","scope":"project","version":"` + version + `","enabled":true}]`)
	if a := w.status(t, "claude"); a.State != "off" {
		t.Errorf("%+v", a)
	}
}

func TestSetupStatusDoesNotWait(t *testing.T) {
	w := newSetup(t, "claude")
	w.lists("hang")
	old := listWait
	listWait = 200 * time.Millisecond
	defer func() { listWait = old }()
	start := time.Now()
	if a := w.status(t, "claude"); a.State != "unknown" || time.Since(start) > 5*time.Second {
		t.Errorf("%+v after %v", a, time.Since(start))
	}
}

// An agent keeps the plugin that it has, so an old one goes first.
func TestSetupReplacesAnOldPlugin(t *testing.T) {
	w := newSetup(t, "claude")
	w.lists(`[{"id":"ostio@ostio","scope":"user","version":"0.5.1","enabled":true}]`)
	dir := filepath.Join(w.home, ".ostio", "plugins", "claude")
	out, code := w.run("", false, "--agent", "claude", "--yes")
	want := "claude plugin uninstall ostio@ostio\nclaude plugin marketplace remove ostio\nclaude plugin marketplace add " + dir + "\nclaude plugin install ostio@ostio\n"
	if got := w.ran(); code != 0 || got != want || !strings.Contains(out, "claude plugin uninstall ostio@ostio") {
		t.Fatalf("%d ran %q\n%s", code, got, out)
	}
	// that the old one is gone already stops nothing
	t.Setenv("OSTIO_FAKE_FAIL", "uninstall")
	if out, code := w.run("", false, "--agent", "claude", "--yes"); code != 0 || w.ran() != want {
		t.Fatal(code, out)
	}
}

func TestThePluginsHaveOurVersion(t *testing.T) {
	n := 0
	for name, data := range bridge.PluginFiles("ostio") {
		if filepath.Base(name) == "plugin.json" {
			n++
			var p struct{ Version string }
			if err := json.Unmarshal(data, &p); err != nil || p.Version != version {
				t.Error(name, p.Version, "want", version, err)
			}
		}
	}
	if n != 2 {
		t.Error(n)
	}
}

func TestOlder(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"0.5.1", "0.6.0", true}, {"0.6.0", "0.6.0", false}, {"0.10.0", "0.9.9", false}, {"0.6.0-dev", "0.6.0", false}, {"0.6.0", "0.6.1-dev", true}, {"", "0.1.0", true}, {"x", "0.1.0", true}} {
		if older(c.a, c.b) != c.want {
			t.Error(c)
		}
	}
}

// An update that breaks off must not look finished, nor as if the user had never connected the agent.
func TestSetupRemembersAnUnfinishedUpdate(t *testing.T) {
	entry := func(v string) string {
		return `[{"id":"ostio@ostio","scope":"user","version":"` + v + `","enabled":true}]`
	}
	for _, c := range []struct{ fail, then string }{
		{"marketplace add", "[]"},  // the old one is gone, the new one is not there
		{"plugin", entry(version)}, // nothing worked: the agent has the plugin that it had
		{"plugin install", "[]"},
	} {
		w := newSetup(t, "claude")
		w.lists(entry(version))
		t.Setenv("OSTIO_FAKE_FAIL", c.fail)
		if out, code := w.run("", false, "--agent", "claude", "--yes"); code != 1 {
			t.Fatal(c.fail, code, out)
		}
		w.lists(c.then)
		if a := w.status(t, "claude"); a.State != "old" {
			t.Errorf("%s: %+v", c.fail, a)
		}
		t.Setenv("OSTIO_FAKE_FAIL", "")
		if out, code := w.run("", false, "--agent", "claude", "--yes"); code != 0 {
			t.Fatal(c.fail, code, out)
		}
		w.lists(entry(version))
		if a := w.status(t, "claude"); a.State != "on" {
			t.Errorf("%s, then well: %+v", c.fail, a)
		}
	}

	// the first connection is another thing: nobody allowed a retry
	w := newSetup(t, "claude")
	t.Setenv("OSTIO_FAKE_FAIL", "plugin install")
	w.run("", false, "--agent", "claude", "--yes")
	if a := w.status(t, "claude"); a.State != "off" {
		t.Errorf("%+v", a)
	}

	// and a user who disconnects after a broken update stays disconnected
	w = newSetup(t, "claude")
	w.lists(entry("0.5.1"))
	t.Setenv("OSTIO_FAKE_FAIL", "marketplace add")
	w.run("", false, "--agent", "claude", "--yes")
	t.Setenv("OSTIO_FAKE_FAIL", "")
	w.lists("[]")
	if out, code := w.run("", false, "--agent", "claude", "--remove", "--yes"); code != 0 || len(w.files()) != 0 {
		t.Fatal(code, out, w.files())
	}
	if a := w.status(t, "claude"); a.State != "off" {
		t.Errorf("%+v", a)
	}
}

// The user may have it from a newer ostio, and may have turned it off.
func TestSetupKeepsANewerPlugin(t *testing.T) {
	w := newSetup(t, "claude")
	for _, c := range []struct {
		enabled, state string
		code           int
	}{{"false", "off", 1}, {"true", "on", 0}} {
		w.lists(`[{"id":"ostio@ostio","scope":"user","version":"99.0.0","enabled":` + c.enabled + `}]`)
		a := w.status(t, "claude")
		if a.State != c.state || strings.Contains(a.Problem, "99.0.0") != (c.enabled == "false") {
			t.Errorf("%+v", a)
		}
		out, code := w.run("", false, "--agent", "claude", "--yes")
		if got := w.ran(); code != c.code || got != "" || len(w.files()) != 0 || !strings.Contains(out, "a newer Ostio plugin (99.0.0)") {
			t.Errorf("%s: %d ran %q %v\n%s", c.enabled, code, got, w.files(), out)
		}
	}
	if _, code := w.run("", false, "--agent", "claude", "--remove", "--yes"); code != 0 || !strings.Contains(w.ran(), "uninstall") {
		t.Error("it cannot be removed", code)
	}
}
