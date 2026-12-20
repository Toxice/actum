package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/toxice/actum/internal/errs"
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
		os.Exit(1)
	}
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

const addProg = `server notes "Notes"

action add(title: str "Note title", n: int = 1) -> {id: str, n: int}
  "Add a note."
  allow net "127.0.0.1"
{
  let r = json.parse(http.get("%s/note/" + title))
  return {id: r.id, n: n}
}
`

func apiServer(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"id":%q}`, strings.TrimPrefix(r.URL.Path, "/note/"))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestCheckJSON(t *testing.T) {
	f := write(t, "server s \"s\"\n\naction a() -> int\n  \"A.\"\n{\n  return nope\n}\n")
	out, _, code := run(t, nil, "check", f, "--json")
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	var list []errs.Error
	if err := json.Unmarshal([]byte(out), &list); err != nil || len(list) == 0 || list[0].Code != "unknown_name" {
		t.Fatalf("stdout not []errs.Error with unknown_name: %v %q", err, out)
	}
}

func TestCheckHuman(t *testing.T) {
	f := write(t, "server s \"s\"\n\naction a() -> int\n  \"A.\"\n{\n  return nope\n}\n")
	out, _, code := run(t, nil, "check", f)
	if code != 1 || !strings.Contains(out, "prog.act:6:10 error unknown_name:") || !strings.Contains(out, "(fix:") {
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
	f := write(t, "return {sum: 1 + 2, s: \"שלום\"}\n")
	out, stderr, code := run(t, nil, "run", f)
	if code != 0 || strings.TrimSpace(out) != `{"sum":3,"s":"שלום"}` {
		t.Fatalf("exit %d out %q err %q", code, out, stderr)
	}
	// a script that returns nothing prints nothing
	out, _, code = run(t, nil, "run", write(t, "let x = 1\n"))
	if code != 0 || out != "" {
		t.Fatalf("exit %d out %q", code, out)
	}
}

func TestRunRefusesCheckErrors(t *testing.T) {
	out, stderr, code := run(t, nil, "run", write(t, "return nope\n"))
	if code != 1 || out != "" || !strings.Contains(stderr, "unknown_name") {
		t.Fatalf("exit %d out %q err %q", code, out, stderr)
	}
}

func TestTestCmd(t *testing.T) {
	f := write(t, `server t "t"

test "sum" {
  expect 1 + 1 == 2
}
`)
	out, _, code := run(t, nil, "test", f)
	if code != 0 || !strings.Contains(out, "PASS sum") || !strings.Contains(out, "1 passed, 0 failed") {
		t.Fatalf("exit %d out %q", code, out)
	}
	f = write(t, "server t \"t\"\n\ntest \"bad\" {\n  expect 1 == 2\n}\n")
	out, _, code = run(t, nil, "test", f)
	if code != 1 || !strings.Contains(out, "FAIL bad:") || !strings.Contains(out, "0 passed, 1 failed") {
		t.Fatalf("exit %d out %q", code, out)
	}
}

func TestTypes(t *testing.T) {
	f := write(t, `server notes "Notes"

action add_note(title: str, body: str) -> {id: str}
  "Save a note."
  allow net "api.notion.com"
{
  return {id: "1"}
}

action sh(cmd: str) -> str
  "Run a command."
  allow run "sh"
{
  return "x"
}
`)
	out, _, code := run(t, nil, "types", f)
	want := `add_note(title: str, body: str) -> {id: str}  // Save a note.  [net: api.notion.com]`
	if code != 0 || !strings.Contains(out, want) || !strings.Contains(out, "[unrestricted]") {
		t.Fatalf("exit %d out %q", code, out)
	}
}

func TestUsageExit2(t *testing.T) {
	for _, args := range [][]string{{}, {"bogus"}, {"check"}, {"run"}, {"types", "--nope", "x.act"}} {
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
	f := write(t, fmt.Sprintf(`server s "s"

secret KEY

action go() -> any
  "Call."
  allow net "127.0.0.1"
{
  return http.get("%s/x", auth: KEY)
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
