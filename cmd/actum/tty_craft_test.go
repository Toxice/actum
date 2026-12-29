package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/toxice/actum/internal/hub/desk"
	"github.com/toxice/actum/internal/hub/look"
)

func withTTYLook(t *testing.T, color, dark bool) {
	t.Helper()
	old := look.Of
	look.Of = func(w io.Writer) (look.Look, func(string), bool) {
		return look.New(color, dark), func(s string) { io.WriteString(w, s) }, true
	}
	t.Cleanup(func() { look.Of = old })
}

func TestStep7PeopleJSONEvenOnTTY(t *testing.T) {
	rows := []peopleRow{
		{Name: "web_page", Agent: "Antigravity", Status: "working", Folder: "/repo/web", Remote: false},
		{Name: "alice/api", Agent: "Claude Code", Status: "idle", Remote: true},
	}
	var plain bytes.Buffer
	printPeople(&plain, rows)
	var parsed []peopleRow
	if err := json.Unmarshal(plain.Bytes(), &parsed); err != nil || len(parsed) != 2 || parsed[0] != rows[0] || parsed[1] != rows[1] {
		t.Fatalf("plain people JSON: %q err=%v parsed=%+v", plain.String(), err, parsed)
	}
	// Remote row must omit folder key.
	var rawMaps []map[string]any
	if err := json.Unmarshal(plain.Bytes(), &rawMaps); err != nil {
		t.Fatal(err)
	}
	if _, hasFolder := rawMaps[1]["folder"]; hasFolder {
		t.Fatalf("remote row should omit folder: %q", plain.String())
	}

	var emptyPlain bytes.Buffer
	printPeople(&emptyPlain, nil)
	if emptyPlain.String() != "[]\n" {
		t.Fatalf("plain empty people: got %q, want %q", emptyPlain.String(), "[]\n")
	}

	withTTYLook(t, true, true)
	var tty bytes.Buffer
	printPeople(&tty, rows)
	if strings.Contains(tty.String(), "\x1b[") {
		t.Fatalf("JSON people should never emit ANSI on TTY: %q", tty.String())
	}
	if tty.String() != plain.String() {
		t.Fatalf("TTY people should match plain JSON:\ngot  %q\nwant %q", tty.String(), plain.String())
	}
}

func TestStep7SessionActionsStyledVsPlain(t *testing.T) {
	var plain bytes.Buffer
	printShareOutcome(&plain, "api_work", "Wake note.")
	if !strings.HasPrefix(plain.String(), `Shared as "api_work".`) || strings.Contains(plain.String(), "\x1b[") {
		t.Fatalf("plain share: %q", plain.String())
	}
	plain.Reset()
	printSendOutcome(&plain, "web_page", "held")
	if plain.String() != "Sent. Waiting for your user to allow this conversation in Actum.\n" {
		t.Fatalf("plain send held: %q", plain.String())
	}
	plain.Reset()
	printUnshareOutcome(&plain)
	if plain.String() != "Session unshared.\n" {
		t.Fatalf("plain unshare: %q", plain.String())
	}

	withTTYLook(t, true, true)
	var tty bytes.Buffer
	printShareOutcome(&tty, "api_work", "Wake note.")
	if !strings.Contains(tty.String(), "\x1b[") || !strings.Contains(ansi.Strip(tty.String()), `✓ Shared as "api_work"`) {
		t.Fatalf("styled share: %q", tty.String())
	}
	tty.Reset()
	printSendOutcome(&tty, "web_page", "held")
	if !strings.Contains(tty.String(), "\x1b[") || !strings.Contains(ansi.Strip(tty.String()), "◆ Sent.") {
		t.Fatalf("styled send held should use semantic amber ◆: %q", tty.String())
	}
	tty.Reset()
	printSendOutcome(&tty, "web_page", "delivered")
	if !strings.Contains(tty.String(), "\x1b[") || !strings.Contains(ansi.Strip(tty.String()), "✓ Sent to web_page.") {
		t.Fatalf("styled send delivered: %q", tty.String())
	}
	tty.Reset()
	printUnshareOutcome(&tty)
	if !strings.Contains(tty.String(), "\x1b[") || !strings.Contains(ansi.Strip(tty.String()), "✓ Session unshared.") {
		t.Fatalf("styled unshare: %q", tty.String())
	}
}

func TestStep7TypesDeployHooksHubStyledVsPlain(t *testing.T) {
	f := write(t, `action "add_note" {
  description = "Save a note."
  input { title: str "Title" }
  output { id: str }
  allow { net = ["api.notion.com"] }
  do { {id: "1"} }
}
`)
	// TTY types: styled text, but --json stays pure valid JSON with zero ANSI.
	withTTYLook(t, true, true)
	var o, e bytes.Buffer
	if code := cmdTypes([]string{f}, &o, &e); code != 0 || !strings.Contains(o.String(), "\x1b[") || !strings.Contains(ansi.Strip(o.String()), "add_note(title: str)") {
		t.Fatalf("styled types: code=%d out=%q err=%q", code, o.String(), e.String())
	}
	o.Reset()
	e.Reset()
	if code := cmdTypes([]string{"--json", f}, &o, &e); code != 0 || strings.Contains(o.String(), "\x1b[") || !json.Valid(o.Bytes()) {
		t.Fatalf("types --json on tty: code=%d out=%q err=%q", code, o.String(), e.String())
	}

	// hooks print: stdout stays raw valid JSON even on TTY, stderr note gets styled.
	o.Reset()
	e.Reset()
	if code := cmdHooks([]string{"print", "../../examples/guard.act", "--target", "claude-code"}, &o, &e); code != 0 ||
		strings.Contains(o.String(), "\x1b[") || !json.Valid(o.Bytes()) || !strings.Contains(e.String(), "\x1b[") {
		t.Fatalf("hooks print on tty: code=%d out=%q err=%q", code, o.String(), e.String())
	}

	// deploy: styled TTY output with ✓ markers, --json stays pure valid JSON.
	dir := filepath.Dir(f)
	if err := os.WriteFile(filepath.Join(dir, "actum-linux"), []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	o.Reset()
	e.Reset()
	if code := cmdDeploy([]string{f}, &o, &e); code != 0 || !strings.Contains(o.String(), "\x1b[") || !strings.Contains(ansi.Strip(o.String()), "✓ wrote Dockerfile") {
		t.Fatalf("styled deploy: code=%d out=%q err=%q", code, o.String(), e.String())
	}
	o.Reset()
	e.Reset()
	if code := cmdDeploy([]string{"--json", f}, &o, &e); code != 0 || strings.Contains(o.String(), "\x1b[") || !json.Valid(o.Bytes()) {
		t.Fatalf("deploy --json on tty: code=%d out=%q err=%q", code, o.String(), e.String())
	}

	// hub --install / --uninstall styled on TTY.
	root := t.TempDir()
	oldFind := desk.Find
	desk.Find = func() (desk.Folders, error) {
		at := func(name string) string { return filepath.Join(root, name) }
		return desk.Folders{Home: root, Menu: at("menu"), Desktop: at("desktop"), Login: at("login"), Icons: at("icons")}, nil
	}
	oldExe := iconExe
	iconExe = filepath.Join(root, "bin", "actum")
	t.Cleanup(func() { desk.Find, iconExe = oldFind, oldExe })
	o.Reset()
	e.Reset()
	if code := cmdHub([]string{"--install", f}, &o, &e); code != 0 || !strings.Contains(o.String(), "\x1b[") || !strings.Contains(ansi.Strip(o.String()), "✓ Made: ") {
		t.Fatalf("styled hub --install: code=%d out=%q err=%q", code, o.String(), e.String())
	}
	o.Reset()
	e.Reset()
	if code := cmdHub([]string{"--uninstall"}, &o, &e); code != 0 || !strings.Contains(o.String(), "\x1b[") || !strings.Contains(ansi.Strip(o.String()), "✓ Removed: ") {
		t.Fatalf("styled hub --uninstall: code=%d out=%q err=%q", code, o.String(), e.String())
	}
}
