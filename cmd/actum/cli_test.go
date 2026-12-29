package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/toxice/actum/internal/bridge"
	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/hub/look"
)

var bin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "actumbin")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	bin = filepath.Join(dir, "actum.exe")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build failed: %v\n%s", err, out)
		os.RemoveAll(dir)
		os.Exit(1)
	}
	os.Setenv("ACTUM_HUB_DIR", filepath.Join(dir, "hub")) // never the real one
	// the tests may run inside an agent's session, where the hub shows no link
	for _, k := range bridge.AllEnvVars() {
		os.Unsetenv(k)
	}
	os.Unsetenv("TMUX_PANE")
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// run starts the binary; extraEnv entries are KEY=value.
func run(t *testing.T, extraEnv []string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Env = append(os.Environ(), extraEnv...)
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	err := cmd.Run()
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return o.String(), e.String(), code
}

func write(t *testing.T, src string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "prog.act")
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

const addProg = `action "add" {
  description = "Add a note."
  input {
    title: str "Note title"
    n: int = 1 "n"
  }
  output { id: str "id", n: int "n" }
  do { {id: GET("%s/note/{input.title}").json().get("id"), n: input.n} }
}
`

func apiServer(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"id":%q}`, strings.TrimPrefix(r.URL.Path, "/note/"))
	}))
	t.Cleanup(srv.Close)
	return srv
}

const badProg = "action \"a\" {\n  description = \"A.\"\n  output = int\n  do {\n    nope\n  }\n}\n"

type checkJSON struct {
	Errors []errs.Error
	Tools  []struct {
		Name        string
		Permissions []string
		Calls       []string
	}
}

func TestCheckJSON(t *testing.T) {
	out, _, code := run(t, nil, "check", write(t, badProg), "--json")
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	var got checkJSON
	if err := json.Unmarshal([]byte(out), &got); err != nil || len(got.Errors) == 0 || got.Errors[0].Code != "unknown_name" {
		t.Fatalf("stdout not {errors, tools} with unknown_name: %v %q", err, out)
	}
	out, _, code = run(t, nil, "check", "--json", "../../examples/notes.act")
	got = checkJSON{}
	if err := json.Unmarshal([]byte(out), &got); err != nil || code != 0 || len(got.Tools) != 2 {
		t.Fatalf("exit %d %v %q", code, err, out)
	}
	add := got.Tools[0]
	if add.Name != "add_note" || strings.Join(add.Permissions, ",") != "net api.notion.com" || add.Calls == nil {
		t.Fatalf("add_note: %+v", add)
	}
	out, _, _ = run(t, nil, "check", "--json", write(t, "action \"a\" {\n  description = \"A.\"\n  output = int\n  do { 1 }\n}\nscript \"s\" { do { a() } }\n"))
	if !strings.Contains(out, `"errors":[]`) || !strings.Contains(out, `"permissions":[]`) || !strings.Contains(out, `"calls":[]`) {
		t.Fatalf("empty lists must be arrays: %q", out)
	}
}

func TestCheckHuman(t *testing.T) {
	out, _, code := run(t, nil, "check", write(t, badProg))
	if code != 1 || !strings.Contains(out, "prog.act:5:5 error unknown_name:") || !strings.Contains(out, "(fix:") {
		t.Fatalf("exit %d out %q", code, out)
	}
}

func TestRunAction(t *testing.T) {
	srv := apiServer(t)
	f := write(t, fmt.Sprintf(addProg, srv.URL))
	out, stderr, code := run(t, nil, "run", f, "add", "--args", `{"title":"x"}`)
	if code != 0 || strings.TrimSpace(out) != `{"id":"x","n":1}` {
		t.Fatalf("exit %d out %q err %q", code, out, stderr)
	}
}

func TestRunKeyValueArgs(t *testing.T) {
	srv := apiServer(t)
	f := write(t, fmt.Sprintf(addProg, srv.URL))
	out, stderr, code := run(t, nil, "run", f, "add", "title=hello", "n=5")
	if code != 0 || strings.TrimSpace(out) != `{"id":"hello","n":5}` {
		t.Fatalf("exit %d out %q err %q", code, out, stderr)
	}
}

func TestRunScript(t *testing.T) {
	f := write(t, "script \"total\" { do { {sum: 1 + 2, s: \"שלום\"} } }\nscript \"quiet\" { do { null } }\n")
	out, stderr, code := run(t, nil, "run", f, "total")
	if code != 0 || strings.TrimSpace(out) != `{"sum":3,"s":"שלום"}` {
		t.Fatalf("exit %d out %q err %q", code, out, stderr)
	}
	// a script that gives nothing prints nothing
	out, _, code = run(t, nil, "run", f, "quiet")
	if code != 0 || out != "" {
		t.Fatalf("exit %d out %q", code, out)
	}
	// a hook answers a harness, not `run`
	out, stderr, code = run(t, nil, "run", write(t, "hook \"h\" { on = stop, do { 1 } }\n"), "h")
	if code != 1 || out != "" || !strings.Contains(stderr, "hook") {
		t.Fatalf("exit %d out %q err %q", code, out, stderr)
	}
}

func TestRunPreviewNote(t *testing.T) {
	out, stderr, code := run(t, nil, "run", "../../examples/notes.act", "preview_note", "title=Hi", "body=there")
	if code != 0 || strings.TrimSpace(out) != `{"line":"Hi: there"}` {
		t.Fatalf("exit %d out %q err %q", code, out, stderr)
	}
}

func TestRunRefusesCheckErrors(t *testing.T) {
	out, stderr, code := run(t, nil, "run", write(t, badProg), "a")
	if code != 1 || out != "" || !strings.Contains(stderr, "unknown_name") {
		t.Fatalf("exit %d out %q err %q", code, out, stderr)
	}
}

func TestRunMissingSetting(t *testing.T) {
	f := write(t, "setting ACTUM_SURELY_UNSET\nscript \"s\" { do { 1 } }\n")
	if out, _, code := run(t, nil, "check", f); code != 0 {
		t.Fatalf("check: exit %d out %q", code, out)
	}
	out, stderr, code := run(t, nil, "run", f, "s")
	if code != 1 || out != "" || !strings.Contains(stderr, "missing_setting") || !strings.Contains(stderr, "ACTUM_SURELY_UNSET") {
		t.Fatalf("exit %d out %q err %q", code, out, stderr)
	}
}

func TestTestCmd(t *testing.T) {
	f := write(t, "test \"sum\" {\n  expect 1 + 1 == 2\n}\n")
	out, _, code := run(t, nil, "test", f)
	if code != 0 || !strings.Contains(out, "PASS sum") || !strings.Contains(out, "1 passed, 0 failed") {
		t.Fatalf("exit %d out %q", code, out)
	}
	f = write(t, "test \"bad\" {\n  expect 1 == 2\n}\n")
	out, _, code = run(t, nil, "test", f)
	if code != 1 || !strings.Contains(out, "FAIL bad:") || !strings.Contains(out, "0 passed, 1 failed") {
		t.Fatalf("exit %d out %q", code, out)
	}
}

func TestTestCmdJSON(t *testing.T) {
	f := write(t, "test \"sum\" {\n  expect 1 + 1 == 2\n}\n\ntest \"bad\" {\n  expect 1 == 2\n}\n")
	out, stderr, code := run(t, nil, "test", "--json", f)
	var got struct {
		Passed, Failed int
		Results        []struct {
			Name  string
			OK    bool
			Error *errs.Error
		}
	}
	if code != 1 || stderr != "" || strings.Count(strings.TrimSpace(out), "\n") != 0 || json.Unmarshal([]byte(out), &got) != nil {
		t.Fatalf("exit %d out %q err %q", code, out, stderr)
	}
	if got.Passed != 1 || got.Failed != 1 || len(got.Results) != 2 || got.Results[0].Name != "sum" || !got.Results[0].OK || got.Results[0].Error != nil ||
		got.Results[1].OK || got.Results[1].Error == nil || got.Results[1].Error.Code == "" {
		t.Fatalf("record: %+v", got)
	}
	f = write(t, "test \"sum\" {\n  expect 1 + 1 == 2\n}\n")
	if out, _, code = run(t, nil, "test", "--json", f); code != 0 || !strings.Contains(out, `"failed":0`) {
		t.Fatalf("passing run: exit %d out %q", code, out)
	}
}

func TestTypesJSON(t *testing.T) {
	f := write(t, `server "notes" { description = "Notes" }

action "add_note" {
  description = "Save a note."
  input {
    title: str "The title"
    n: int = 1 "How many"
  }
  output { id: str }
  allow { net = ["api.notion.com"] }
  do { {id: "1"} }
}
`)
	out, stderr, code := run(t, nil, "types", "--json", f)
	var got []struct {
		Name, Signature, Description string
		InputSchema                  struct {
			Required   []string
			Properties map[string]struct{ Type, Description string }
		}
		OutputSchema map[string]any
	}
	if code != 0 || stderr != "" || json.Unmarshal([]byte(out), &got) != nil || len(got) != 1 {
		t.Fatalf("exit %d out %q err %q", code, out, stderr)
	}
	g := got[0]
	if g.Name != "add_note" || g.Description != "Save a note." || !strings.Contains(g.Signature, "[net api.notion.com]") ||
		strings.Join(g.InputSchema.Required, ",") != "title" || g.InputSchema.Properties["title"].Type != "string" || g.InputSchema.Properties["title"].Description != "The title" || g.OutputSchema["type"] != "object" {
		t.Fatalf("record: %+v", g)
	}
}

func TestTypes(t *testing.T) {
	f := write(t, `server "notes" { description = "Notes" }

action "add_note" {
  description = "Save a note."
  input {
    title: str "Title"
    body: str "Text"
  }
  output { id: str }
  allow { net = ["api.notion.com"] }
  do { {id: "1"} }
}

action "sh" {
  description = "Run a command."
  input { cmd: str "Command" }
  output = str
  allow { run = ["sh", "bash"] }
  do { "x" }
}

script "helper" { do { 1 } }
`)
	out, _, code := run(t, nil, "types", f)
	want := `add_note(title: str, body: str) -> {id: str}  // Save a note.  [net api.notion.com]` + "\n"
	if code != 0 || !strings.Contains(out, want) || !strings.Contains(out, "// Run a command.  [run bash] [run sh] [unrestricted]\n") || strings.Contains(out, "helper") {
		t.Fatalf("exit %d out %q", code, out)
	}
}

func TestUsageExit2(t *testing.T) {
	for _, args := range [][]string{{}, {"bogus"}, {"check"}, {"run"}, {"run", "x.act"}, {"types", "--nope", "x.act"}} {
		if _, stderr, code := run(t, nil, args...); code != 2 || stderr == "" {
			t.Errorf("%v: exit %d stderr %q, want 2 and a message", args, code, stderr)
		}
	}
}

func TestVersionAndGuide(t *testing.T) {
	if out, _, code := run(t, nil, "version"); code != 0 || !strings.HasPrefix(out, "actum ") {
		t.Fatalf("version: %d %q", code, out)
	}
	if out, _, code := run(t, nil, "guide"); code != 0 || strings.TrimSpace(out) == "" {
		t.Fatalf("guide: %d %q", code, out)
	}
	if out, _, code := run(t, nil, "guide", "--full"); code != 0 || strings.TrimSpace(out) == "" {
		t.Fatalf("guide --full: %d %q", code, out)
	}
}

func TestSecretNeverPrinted(t *testing.T) {
	const secret = "s3cr3t-value-123"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		fmt.Fprint(w, "you sent "+r.Header.Get("Authorization")) // the server echoes the key back
	}))
	defer srv.Close()
	f := write(t, fmt.Sprintf(`secret KEY

action "go" {
  description = "Call."
  output = any
  do { GET("%s/x").auth(KEY) }
}
`, srv.URL))
	for _, extra := range [][]string{nil, {"--json"}} {
		args := append([]string{"run", f, "go"}, extra...)
		out, stderr, code := run(t, []string{"KEY=" + secret}, args...)
		if code != 1 || !strings.Contains(stderr, "http_error") {
			t.Fatalf("%v: exit %d stderr %q", args, code, stderr)
		}
		if strings.Contains(out+stderr, secret) {
			t.Fatalf("%v: secret printed:\nstdout %q\nstderr %q", args, out, stderr)
		}
	}
}

// echoProg returns the Authorization header the server saw, with status 200, so a secret reaches stdout.
func echoProg(url, auth string) string {
	return fmt.Sprintf(`secret KEY
secret KEY2

action "go" {
  description = "Call."
  output = any
  do { GET("%s/x").auth(%s).json() }
}
`, url, auth)
}

func echoServer(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"seen": r.Header.Get("Authorization")})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestSecretScrubbedInResult(t *testing.T) {
	srv := echoServer(t)
	// the JSON-escaped form of this secret differs from the raw one (& " < >)
	const tricky = `p&ss"<1>`
	out, stderr, code := run(t, []string{"KEY=" + tricky, "KEY2=x"}, "run", write(t, echoProg(srv.URL, "KEY")), "go")
	if code != 0 || strings.Contains(out+stderr, tricky) || strings.Contains(out, `p\u0026ss`) || !strings.Contains(out, "***") {
		t.Fatalf("exit %d out %q err %q", code, out, stderr)
	}
}

func TestBasicAuthScrubbedInResult(t *testing.T) {
	srv := echoServer(t)
	out, stderr, code := run(t, []string{"KEY=bob", "KEY2=hunter2"}, "run", write(t, echoProg(srv.URL, "basic(KEY, KEY2)")), "go")
	b64 := base64.StdEncoding.EncodeToString([]byte("bob:hunter2"))
	if code != 0 || strings.Contains(out+stderr, b64) || strings.Contains(out+stderr, "hunter2") {
		t.Fatalf("exit %d out %q err %q", code, out, stderr)
	}
}

func TestOverlappingSecretsScrubbedLongestFirst(t *testing.T) {
	srv := echoServer(t)
	prog := echoProg(srv.URL, "KEY2")
	out, _, code := run(t, []string{"KEY=abc", "KEY2=abcdef"}, "run", write(t, prog), "go")
	if code != 0 || strings.Contains(out, "def") {
		t.Fatalf("exit %d out %q", code, out)
	}
}

func TestWarningsUnderJSON(t *testing.T) {
	// KEY is declared but not set: a missing_secret warning, and the run itself succeeds
	f := write(t, "secret KEY\n\naction \"go\" {\n  description = \"Go.\"\n  output = int\n  do { 1 }\n}\n")
	out, stderr, code := run(t, nil, "run", f, "go", "--json")
	var list []errs.Error
	if code != 0 || strings.TrimSpace(out) != "1" || json.Unmarshal([]byte(stderr), &list) != nil || len(list) == 0 || !list[0].Warning {
		t.Fatalf("exit %d out %q stderr %q", code, out, stderr)
	}
}

func TestDotEnvErrorUnderJSON(t *testing.T) {
	f := write(t, "script \"s\" { do { 1 } }\n")
	if err := os.Mkdir(filepath.Join(filepath.Dir(f), ".env"), 0o755); err != nil { // a folder: unreadable as a file
		t.Fatal(err)
	}
	_, stderr, code := run(t, nil, "run", f, "s", "--json")
	var list []errs.Error
	if code != 1 || json.Unmarshal([]byte(stderr), &list) != nil || len(list) != 1 {
		t.Fatalf("exit %d stderr %q", code, stderr)
	}
}

func TestFailLineScrubbed(t *testing.T) {
	f := write(t, `secret KEY

test "leaky" {
  expect KEY == "never"
}
`)
	out, _, _ := run(t, []string{"KEY=realvalue99"}, "test", f)
	if strings.Contains(out, "realvalue99") {
		t.Fatalf("secret printed: %q", out)
	}
}

func hookCmd(t *testing.T, stdin string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Stdin = strings.NewReader(stdin)
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	err := cmd.Run()
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return o.String(), e.String(), code
}

const bashEvent = `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"%s","timeout":5}}`

func TestHookCommandGuard(t *testing.T) {
	const pre = `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":`
	for _, c := range []struct{ name, command, want string }{
		{"block_danger", "rm -rf /", pre + `"deny","permissionDecisionReason":"Blocked: rm -rf /"}}` + "\n"},
		{"block_danger", "DROP TABLE t", pre + `"ask","permissionDecisionReason":"This command deletes data: DROP TABLE t"}}` + "\n"},
		{"safer_installs", "npm install x", pre + `"ask","updatedInput":{"command":"npm install x --ignore-scripts","timeout":5}}}` + "\n"},
		{"block_danger", "ls", ""},
	} {
		out, errOut, code := hookCmd(t, fmt.Sprintf(bashEvent, c.command), "hook", "../../examples/guard.act", c.name)
		if out != c.want || code != 0 {
			t.Errorf("%s: exit %d out %q err %q, want %q", c.command, code, out, errOut, c.want)
		}
	}
}

// Every failure on a PreToolUse event blocks; none on a Stop event does.
func TestHookCommandFailures(t *testing.T) {
	broken := write(t, `hook "h" { do {`)
	unchecked := write(t, "hook \"h\" {\n description = \"d\"\n on = before_tool\n match = \"x\"\n do { nothing } }\n")
	missing := filepath.Join(t.TempDir(), "no.act")
	pre, stop := fmt.Sprintf(bashEvent, "ls"), `{"hook_event_name":"Stop"}`
	for _, c := range []struct {
		stdin string
		args  []string
		want  int
	}{
		{pre, []string{"hook", broken, "h"}, 2},
		{pre, []string{"hook", unchecked, "h"}, 2},
		{pre, []string{"hook", missing, "h"}, 2},
		{pre, []string{"hook", missing}, 2},
		{pre, []string{"hook", "../../examples/guard.act", "nope"}, 2},
		{"", []string{"hook", broken, "h"}, 2},
		{stop, []string{"hook", broken, "h"}, 1},
		{stop, []string{"hook", unchecked, "h"}, 1},
		{stop, []string{"hook", missing, "h"}, 1},
		{stop, []string{"hook", missing}, 1},
		{`{"hook_event_name":"Stop",`, []string{"hook", broken, "h"}, 1},
		{`{"hook_event_name":"Stop","stop_hook_active":true}`, []string{"hook", missing, "h"}, 0},
	} {
		out, errOut, code := hookCmd(t, c.stdin, c.args...)
		if code != c.want || out != "" || (c.want != 0 && errOut == "") {
			t.Errorf("%q %v: exit %d out %q err %q, want %d", c.stdin, c.args, code, out, errOut, c.want)
		}
	}
}

func TestHooksPrint(t *testing.T) {
	out, errOut, code := run(t, nil, "hooks", "print", "../../examples/guard.act", "--target", "claude-code")
	if code != 0 || !json.Valid([]byte(out)) || !strings.Contains(out, `"block_danger"`) || !strings.Contains(errOut, "2.1.295") || !strings.Contains(errOut, "--bare") {
		t.Errorf("claude-code: exit %d\n%s\n%s", code, out, errOut)
	}
	for _, target := range []string{"gemini-cli", "codex", "cursor", "antigravity"} {
		out, errOut, code := run(t, nil, "hooks", "print", "../../examples/guard.act", "--target", target)
		if code != 0 || !json.Valid([]byte(out)) || !strings.Contains(out, "block_danger") || errOut == "" {
			t.Errorf("%s: exit %d\n%s\n%s", target, code, out, errOut)
		}
	}
	if _, errOut, code := run(t, nil, "hooks", "print", "../../examples/guard.act", "--target", "unknown-harness"); code != 2 || !strings.Contains(errOut, "gemini-cli") {
		t.Errorf("unknown target: exit %d %q, want 2", code, errOut)
	}
}

func TestGuardExample(t *testing.T) {
	for _, cmd := range []string{"check", "test"} {
		if out, errOut, code := run(t, nil, cmd, "../../examples/guard.act"); code != 0 {
			t.Errorf("%s: exit %d %s %s", cmd, code, out, errOut)
		}
	}
}

func TestTypesA2A(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/agent-card.json" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `{"name":"partner","description":"Reads\u001b[31m pages","version":"2.0","skills":[{"id":"sum","name":"Summarize","description":"Sums\nup","tags":["web"],"examples":["sum this"]}]}`)
	}))
	defer s.Close()
	out, errOut, code := run(t, nil, "types", "--a2a", s.URL)
	want := "partner 2.0  // Reads[31m pages\nsum: Sums up [web]\n"
	if code != 0 || out != want {
		t.Errorf("exit %d out %q err %q, want %q", code, out, errOut, want)
	}
	out, _, code = run(t, nil, "types", "--a2a", s.URL, "--json")
	if code != 0 || !json.Valid([]byte(out)) || !strings.Contains(out, `"sum"`) {
		t.Errorf("json: exit %d %q", code, out)
	}
	if _, errOut, code := run(t, nil, "types", "--a2a", s.URL+"0"); code != 1 || !strings.Contains(errOut, "a2a_error") {
		t.Errorf("unreachable: exit %d %q", code, errOut)
	}
}

// A test run checks first: a passing test on a program that cannot be served misleads. Warnings do not stop it.
func TestTestCmdChecksFirst(t *testing.T) {
	f := write(t, "hook \"bad_stop\" {\n  description = \"d\"\n  on = stop\n  do { CONFIRM(\"no\") }\n}\ntest \"t\" { expect bad_stop(tool: \"x\").get(\"decision\") == \"ask\" }\n")
	out, stderr, code := run(t, nil, "test", f)
	if code != 1 || !strings.Contains(stderr, "bad_hook") || strings.Contains(out, "PASS") {
		t.Fatalf("exit %d out %q err %q", code, out, stderr)
	}
	f = write(t, "secret K\ntest \"t\" { expect true }\n")
	if out, stderr, code := run(t, nil, "test", f); code != 0 || !strings.Contains(out, "PASS t") {
		t.Fatalf("a warning: exit %d out %q err %q", code, out, stderr)
	}
}

// A fix must be something its block can do: a hook takes no allow (L9).
func TestHookFixDoesNotAskForAllow(t *testing.T) {
	f := write(t, "hook \"audit\" {\n  description = \"d\"\n  on = after_tool\n  match = \"WebFetch\"\n  do { GET(input.args.url) }\n}\n")
	out, stderr, code := run(t, nil, "check", f)
	if all := out + stderr; code != 1 || strings.Contains(all, "add: allow") || !strings.Contains(all, "script") {
		t.Fatalf("exit %d %s", code, all)
	}
}

func TestRootHelpAndVersion(t *testing.T) {
	for _, flag := range []string{"--help", "-h", "help"} {
		out, errOut, code := run(t, nil, flag)
		if code != 0 || errOut != "" {
			t.Fatalf("%s: exit %d stderr %q", flag, code, errOut)
		}
		for _, want := range []string{"Hub & Sessions:", "Inside an Agent Session:", "Actum Language (.act files):", "actum hub", "actum check"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: stdout missing %q:\n%s", flag, want, out)
			}
		}
		if strings.Contains(out, "session-hook") {
			t.Errorf("%s: must not expose session-hook", flag)
		}
	}
	for _, flag := range []string{"--version", "-v"} {
		out, errOut, code := run(t, nil, flag)
		if code != 0 || errOut != "" || strings.TrimSpace(out) != "actum "+version {
			t.Fatalf("%s: exit %d out %q err %q", flag, code, out, errOut)
		}
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"check"}, "usage: actum check"},
		{[]string{"open", "extra"}, "usage: actum open"},
		{[]string{"connect"}, "usage: actum connect"},
	} {
		_, errOut, code := run(t, nil, tc.args...)
		if code != 2 || !strings.HasPrefix(errOut, tc.want) || strings.Contains(errOut, "Actum Language (.act files):") {
			t.Errorf("%v: exit %d stderr %q, want concise prefix %q", tc.args, code, errOut, tc.want)
		}
	}
}

func TestSubcommandHelpAllCommands(t *testing.T) {
	cmds := []string{
		"hub", "open", "connect", "setup",
		"share", "unshare", "people", "talks", "send", "read",
		"check", "test", "run", "serve", "deploy", "types", "hooks", "hook", "guide",
	}
	for _, cmd := range cmds {
		for _, args := range [][]string{{cmd, "--help"}, {cmd, "-h"}, {"help", cmd}} {
			var o, e bytes.Buffer
			code := realMain(args, &o, &e)
			out, errOut := o.String(), e.String()
			if code != 0 || errOut != "" {
				t.Fatalf("%v: exit %d stderr %q", args, code, errOut)
			}
			if !strings.Contains(out, "actum "+cmd+" - ") || !strings.Contains(out, "Usage:") || strings.Contains(out, "\x1b[") {
				t.Errorf("%v: bad plain help stdout:\n%s", args, out)
			}
		}
	}
	// Subprocess smoke check for send, hook (must not hang on stdin), and help <cmd>.
	for _, args := range [][]string{{"send", "--help"}, {"hook", "--help"}, {"help", "check"}} {
		out, errOut, code := run(t, nil, args...)
		if code != 0 || errOut != "" || !strings.Contains(out, "Usage:") {
			t.Fatalf("subprocess %v: exit %d out=%q err=%q", args, code, out, errOut)
		}
	}
	// Styled TTY per-command help includes Dialogue mark and ANSI escapes.
	old := look.Of
	look.Of = func(w io.Writer) (look.Look, func(string), bool) {
		return look.New(true, true), func(s string) { io.WriteString(w, s) }, true
	}
	t.Cleanup(func() { look.Of = old })
	var o, e bytes.Buffer
	if code := realMain([]string{"share", "--help"}, &o, &e); code != 0 || e.Len() != 0 || !strings.Contains(o.String(), "\x1b[") || !strings.Contains(ansi.Strip(o.String()), "❯❮ Actum share — ") {
		t.Fatalf("styled share --help: code=%d err=%q out=%q", code, e.String(), o.String())
	}
}

func TestCLIStyledTTYCraft(t *testing.T) {
	f := write(t, "test \"ok_case\" { expect true }\n")

	// Plain piped output has zero ANSI escapes.
	var o, e bytes.Buffer
	if code := cmdCheck([]string{f}, &o, &e); code != 0 || o.String() != "ok\n" {
		t.Fatalf("plain check: %d %q %q", code, o.String(), e.String())
	}
	o.Reset()
	if code := cmdTest([]string{f}, &o, &e); code != 0 || strings.Contains(o.String(), "\x1b[") || !strings.Contains(o.String(), "PASS ok_case\n1 passed, 0 failed\n") {
		t.Fatalf("plain test: %d %q", code, o.String())
	}

	// Styled TTY output uses look.Of colors and markers.
	old := look.Of
	look.Of = func(w io.Writer) (look.Look, func(string), bool) {
		return look.New(true, true), func(s string) { io.WriteString(w, s) }, true
	}
	t.Cleanup(func() { look.Of = old })

	o.Reset()
	if code := cmdCheck([]string{f}, &o, &e); code != 0 || !strings.Contains(o.String(), "\x1b[") || ansi.Strip(o.String()) != "✓ ok\n" {
		t.Fatalf("styled check: %d %q", code, o.String())
	}
	o.Reset()
	if code := cmdTest([]string{f}, &o, &e); code != 0 || !strings.Contains(o.String(), "\x1b[") || !strings.Contains(ansi.Strip(o.String()), "PASS ok_case\n1 passed, 0 failed\n") {
		t.Fatalf("styled test: %d %q", code, o.String())
	}
	// JSON mode stays pure valid JSON even on a TTY.
	o.Reset()
	if code := cmdCheck([]string{"--json", f}, &o, &e); code != 0 || strings.Contains(o.String(), "\x1b[") {
		t.Fatalf("json check on tty: %d %q", code, o.String())
	}
	// Styled error/warning formatting preserves text and adds color.
	e.Reset()
	printErrs(&e, []*errs.Error{
		{Code: "bad_syntax", Message: "boom", Where: "a.act:1:1", Fix: "fix it"},
		{Code: "unused", Message: "note", Warning: true},
	}, nil, false)
	if !strings.Contains(e.String(), "\x1b[") || !strings.Contains(ansi.Strip(e.String()), "a.act:1:1 error bad_syntax: boom (fix: fix it)") ||
		!strings.Contains(ansi.Strip(e.String()), "warning unused: note") {
		t.Fatalf("styled printErrs: %q", e.String())
	}
}
