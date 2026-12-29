package interp

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/toxice/ostio-cli/internal/host"
)

// TestLocalHelper is not a test: RUN starts this binary again with OSTIO_HELPER set.
func TestLocalHelper(t *testing.T) {
	switch os.Getenv("OSTIO_HELPER") {
	case "echo":
		wd, _ := os.Getwd()
		in, _ := io.ReadAll(os.Stdin)
		fmt.Printf("%s|%s|%s\xff", filepath.Base(wd), in, os.Getenv("TOK"))
		os.Exit(0)
	case "env": // which of these names the child can see
		out := "set:"
		for _, n := range []string{"STRIPE_KEY", "FORM_TOKEN", "OSTIO_TOKEN", "OSTIO_A2A_TOKEN", "ANTHROPIC_API_KEY", "TOK", "Mixed_Case_Key", "PLAIN_VAR"} {
			if os.Getenv(n) != "" {
				out += " " + n
			}
		}
		fmt.Print(out)
		os.Exit(0)
	case "fail":
		fmt.Fprintf(os.Stderr, "%s token=%s THE END", strings.Repeat("x", 5000), os.Getenv("TOK"))
		os.Exit(3)
	}
}

// helper is a RUN of this test binary in the given mode, with opts after it.
func helper(mode, opts string) string {
	return `RUN(` + strconv.Quote(filepath.ToSlash(os.Args[0])) + `, ["-test.run=^TestLocalHelper$"]).env({OSTIO_HELPER: "` + mode + `", TOK: TOK})` + opts
}

// folder writes t.act and the given files into one temp folder and builds a real runtime there.
func folder(t *testing.T, src string, files map[string]string) (*Runtime, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "my project") // a space in the path
	for name, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	os.MkdirAll(dir, 0o755)
	path := filepath.Join(dir, "t.act")
	os.WriteFile(path, []byte(src), 0o644)
	p := loadFile(t, path)
	rt := New(p, host.NewReal(filepath.Join(dir, ".ostio"), map[string]string{"TOK": "tok-123"}))
	rt.Log = io.Discard
	return rt, dir
}

func TestRun(t *testing.T) {
	rt, _ := folder(t, `secret TOK
`+one(`[RUN("go", ["version"]).starts_with("go version"), RUN("go", ["env", "-json"]).json().get("GOOS") != null,
		RUN("go", ["nosuchsubcommand"]).catch(_.code), RUN("go", ["version"]).timeout(1ms).catch(_.code)]`), nil)
	if got := call(t, rt, "t", ""); got != `[true,true,"run_failed","timeout"]` {
		t.Errorf("got %s", got)
	}
}

func TestRunOptions(t *testing.T) {
	rt, dir := folder(t, "secret TOK\n"+one(`[`+helper("echo", `.stdin("in")`)+`, `+helper("echo", `.cwd("./sub")`)+`]`),
		map[string]string{"sub/a": ""})
	v, err := rt.Call(context.Background(), "t", nil)
	if err != nil {
		t.Fatal(err)
	}
	// stdout is returned as text, with bytes that are not UTF-8 replaced; it runs in the .act folder by default
	out := v.([]any)
	if out[0] != filepath.Base(dir)+"|in|tok-123?" || out[1] != "sub||tok-123?" {
		t.Errorf("got %q", out)
	}
}

func TestRunFailedCarriesStderrTail(t *testing.T) {
	rt, _ := folder(t, "secret TOK\n"+one(helper("fail", "")), nil)
	_, err := rt.Call(context.Background(), "t", nil)
	if err == nil || err.Code != "run_failed" || err.Retryable || !strings.Contains(err.Message, "THE END") ||
		!strings.Contains(err.Message, "token=***") || len(err.Message) > 2300 {
		t.Fatalf("err = %+v", err)
	}
}

func TestRunRefuses(t *testing.T) {
	rt, _ := folder(t, `secret TOK
action "leak" { description = "d", output = any, do { RUN("go", [TOK]) } }
action "built" { description = "d", input { p: str "p" }, output = any, do { RUN(input.p, ["version"]) } }
action "record" { description = "d", output = any, do { RUN("go", [{a: 1}]) } }
`, nil)
	if got := call(t, rt, "leak", ""); got != "!secret_leak" {
		t.Errorf("leak: %s", got)
	}
	if got := call(t, rt, "record", ""); got != "!type_error" {
		t.Errorf("record: %s", got)
	}
	_, err := rt.Call(context.Background(), "built", obj(t, `{"p":"go"}`))
	if err == nil || err.Code != "permission_denied" || !strings.Contains(err.Fix, `allow { run = ["go"] }`) {
		t.Errorf("built: %+v", err)
	}
}

type runHost struct {
	fakeHost
	reqs []host.RunRequest
	code int
}

func (h *runHost) Run(_ context.Context, r host.RunRequest) (*host.RunResult, error) {
	h.reqs = append(h.reqs, r)
	return &host.RunResult{Code: h.code}, nil
}

// An allow by path names one file. It must be that file that runs, whatever cwd is.
func TestRunPathIsAbsolute(t *testing.T) {
	h := &runHost{}
	rt := newRT(t, one(`RUN("tools/x.sh").cwd("./out")`), h)
	if got := call(t, rt, "t", ""); got != `""` {
		t.Fatalf("got %s", got)
	}
	r := h.reqs[0]
	if r.Cmd != filepath.Join(rt.Prog.Dir, "tools", "x.sh") || r.Cwd != filepath.Join(rt.Prog.Dir, "out") {
		t.Errorf("request = %+v", r)
	}
}

func TestRunRetry(t *testing.T) {
	for _, c := range []struct {
		opts       string
		code, want int
	}{{".retry(2, safe)", 126, 3}, {".retry(2, safe)", 3, 1}, {"", 126, 1}} {
		h := &runHost{code: c.code}
		rt := newRT(t, one(`RUN("x")`+c.opts), h)
		rt.SetRetrySleep(func(time.Duration) {})
		if got := call(t, rt, "t", ""); got != "!run_failed" || len(h.reqs) != c.want {
			t.Errorf("%q exit %d: %s after %d tries, want %d", c.opts, c.code, got, len(h.reqs), c.want)
		}
	}
}

const files = `action "read" { description = "d", input { p: str "p" }, output = str, do { READ("./docs/{input.p}") } }
action "write" { description = "d", input { p: str "p" }, output = str, do { WRITE("./out/{input.p}", "hi") } }
action "any" { description = "d", input { p: str "p" }, output = str, do { READ(input.p) } }
script "both" { do { [WRITE("out/a.txt", "hi"), READ("out/a.txt"), READ("data/x.csv")] } }
`

func TestReadWrite(t *testing.T) {
	rt, dir := folder(t, files, map[string]string{"data/x.csv": "a,b\xff", "docs/in.md": "doc", "secret.txt": "hidden"})
	if got := call(t, rt, "both", ""); got != `["hi","hi","a,b?"]` {
		t.Errorf("both: %s", got)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "out", "a.txt")); string(got) != "hi" {
		t.Errorf("file not written: %q", got)
	}
	for _, p := range []string{"in.md", `sub\\..\\in.md`} {
		if got := call(t, rt, "read", `{"p":"`+p+`"}`); got != `"doc"` {
			t.Errorf("%s: %s", p, got)
		}
	}
	if got := call(t, rt, "read", `{"p":"none"}`); got != "!not_found" {
		t.Errorf("none: %s", got)
	}
	for _, p := range []string{"../secret.txt", "a/../../secret.txt", `..\\secret.txt`, `a\\..\\..\\secret.txt`,
		"/etc/passwd", `\\secret.txt`, "C:/secret.txt", `C:\\secret.txt`, "C:secret.txt", `\\\\server\\share\\x`} {
		if got := call(t, rt, "read", `{"p":"`+p+`"}`); got != "!permission_denied" {
			t.Errorf("read %s: %s", p, got)
		}
		if got := call(t, rt, "write", `{"p":"`+p+`"}`); got != "!permission_denied" {
			t.Errorf("write %s: %s", p, got)
		}
	}
	// spellings that only some systems fold into "..": whatever happens, nothing outside is read
	for _, p := range []string{".. /secret.txt", ".../secret.txt", "a/.. ./../secret.txt", "..::$DATA/secret.txt"} {
		if got := call(t, rt, "read", `{"p":"`+p+`"}`); !strings.HasPrefix(got, "!") {
			t.Errorf("read %q escaped: %s", p, got)
		}
	}
	_, err := rt.Call(context.Background(), "any", obj(t, `{"p":"data/x.csv"}`))
	if err == nil || err.Code != "permission_denied" || err.Fix != `add: allow { read = ["./data"] }` {
		t.Errorf("any: %+v", err)
	}
}

// Records the known limit: the check reads the path's text, so a link that already sits in an allowed folder is
// followed, as in v1. No step of the language can make one.
func TestLinkInAllowedFolderIsFollowed(t *testing.T) {
	rt, dir := folder(t, files, map[string]string{"docs/keep": "", "elsewhere/x": "linked"})
	link, target := filepath.Join(dir, "docs", "out"), filepath.Join(dir, "elsewhere")
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS != "windows" || exec.Command("cmd", "/c", "mklink", "/J", link, target).Run() != nil {
			t.Skip("cannot make a link here: ", err)
		}
	}
	if got := call(t, rt, "read", `{"p":"out/x"}`); got != `"linked"` {
		t.Errorf("got %s", got)
	}
}
