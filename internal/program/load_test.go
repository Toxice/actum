package program

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/toxice/actum/internal/errs"
)

// write creates the files (name -> content) in a temp dir and returns the dir.
func write(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, src := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func load(t *testing.T, files map[string]string) (*Program, []*errs.Error) {
	t.Helper()
	dir := write(t, files)
	return Load(filepath.Join(dir, "a.act"))
}

func codes(es []*errs.Error) string {
	var out []string
	for _, e := range es {
		out = append(out, e.Code)
	}
	return strings.Join(out, ",")
}

const bAct = `
type Row = {name: str, age: int}
secret NOTE_KEY
fn double(x: int) -> int { return x * 2 }
action list_rows(limit: int) -> list<Row> "List rows" {
  return []
}
`

func TestLoadUse(t *testing.T) {
	p, es := load(t, map[string]string{
		"a.act": "server notes \"Notes\"\nuse \"./b.act\"\nlet LIMIT = 5\naction hello() -> str \"Say hi\" { return \"hi\" }\nevery 5m do hello()\ntest \"t\" { expect true }\n",
		"b.act": "server lib \"Lib\"\n" + bAct + "let B_CONST = 1\n",
	})
	if len(es) != 0 {
		t.Fatal(es)
	}
	if p.Actions["list_rows"] == nil || p.Actions["hello"] == nil || p.Fns["double"] == nil {
		t.Fatalf("symbols missing: %v %v", p.Actions, p.Fns)
	}
	if p.Types["Row"] == nil || p.Types["Row"].String() != "{name: str, age: int}" {
		t.Fatalf("type Row: %v", p.Types["Row"])
	}
	if !p.Secrets["NOTE_KEY"] {
		t.Fatal("secret from b not visible")
	}
	if p.Server == nil || p.Server.Name != "notes" || p.Entry != p.Files[len(p.Files)-1] || len(p.Files) != 2 {
		t.Fatalf("entry/server/files wrong: %+v", p.Files)
	}
	if len(p.Consts) != 2 || p.Consts[0].Name != "B_CONST" || p.Consts[1].Name != "LIMIT" {
		t.Fatalf("consts (dependencies first): %+v", p.Consts)
	}
	if len(p.Schedules) != 1 || len(p.Tests) != 1 || len(p.Webhooks) != 0 {
		t.Fatalf("schedules %d tests %d", len(p.Schedules), len(p.Tests))
	}
	if p.Dir == "" || !filepath.IsAbs(p.Dir) {
		t.Fatalf("Dir %q", p.Dir)
	}
}

func TestLoadSameFileOnce(t *testing.T) {
	// a diamond a -> b, c -> d, written with CRLF, a backslash path and a differently spelled path
	crlf := func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }
	p, es := load(t, map[string]string{
		// in .act source a backslash is written \\ (spec 5.2), so a Windows path is ".\\b.act"
		"a.act":     crlf("server s \"S\"\n" + `use ".\\b.act"` + "\nuse \"./sub/c.act\"\n"),
		"b.act":     crlf("use \"./sub/d.act\"\n"),
		"sub/c.act": crlf("use \"../sub/d.act\"\n"),
		"sub/d.act": crlf("type D = int\n"),
	})
	if len(es) != 0 {
		t.Fatal(es)
	}
	if len(p.Files) != 4 || p.Types["D"] == nil {
		t.Fatalf("files %d types %v", len(p.Files), p.Types)
	}
}

func TestLoadCycle(t *testing.T) {
	_, es := load(t, map[string]string{
		"a.act": "use \"./b.act\"\n",
		"b.act": "use \"./a.act\"\n",
	})
	if len(es) != 1 || es[0].Code != "parse_error" || es[0].Message != "use cycle: a.act -> b.act -> a.act" || es[0].Fix == "" {
		t.Fatalf("got %+v", es)
	}
	if !strings.HasPrefix(es[0].Where, "b.act:1:1") {
		t.Fatalf("where %q", es[0].Where)
	}
}

func TestLoadDuplicate(t *testing.T) {
	_, es := load(t, map[string]string{
		"a.act": "use \"./b.act\"\naction list_rows() -> int \"dup\" { return 1 }\ntype Row = int\n",
		"b.act": bAct,
	})
	if codes(es) != "duplicate_name,duplicate_name" {
		t.Fatalf("got %v", es)
	}
	for _, e := range es {
		if e.Fix == "" || !strings.Contains(e.Message, "b.act:") || !strings.HasPrefix(e.Where, "a.act:") {
			t.Fatalf("bad duplicate error %+v", e)
		}
	}
}

func TestLoadDuplicateAcrossKinds(t *testing.T) {
	_, es := load(t, map[string]string{"a.act": "server s \"S\"\nfn go(x: int) -> int { return x }\naction go() -> int \"d\" { return 1 }\nlet go = 1\n"})
	if codes(es) != "duplicate_name,duplicate_name" {
		t.Fatalf("got %v", es)
	}
}

func TestLoadSecretDeclaredTwice(t *testing.T) {
	p, es := load(t, map[string]string{
		"a.act": "use \"./b.act\"\nsecret NOTE_KEY\n",
		"b.act": "secret NOTE_KEY\n",
	})
	if len(es) != 0 || !p.Secrets["NOTE_KEY"] {
		t.Fatalf("got %v", es)
	}
}

func TestLoadTypeResolution(t *testing.T) {
	// forward reference works; an unknown name is reported with a fix
	p, es := load(t, map[string]string{"a.act": "type A = list<B>\ntype B = {n: int}\n"})
	if len(es) != 0 || p.Types["A"].String() != "list<{n: int}>" {
		t.Fatalf("got %v %v", es, p.Types)
	}
	_, es = load(t, map[string]string{"a.act": "type Row = {n: int}\ntype L = list<Rwo>\n"})
	if len(es) != 1 || es[0].Code != "unknown_name" || !strings.Contains(es[0].Fix, `"Row"`) {
		t.Fatalf("got %+v", es)
	}
	_, es = load(t, map[string]string{"a.act": "type T = {kids: list<T>}\n"})
	if len(es) != 1 || es[0].Code != "unknown_name" {
		t.Fatalf("self reference: %+v", es)
	}
}

func TestLoadErrors(t *testing.T) {
	_, es := Load(filepath.Join(t.TempDir(), "missing.act"))
	if len(es) != 1 || es[0].Code != "not_found" || es[0].Fix == "" {
		t.Fatalf("missing entry: %+v", es)
	}
	_, es = load(t, map[string]string{"a.act": "use \"./nope.act\"\n"})
	if len(es) != 1 || es[0].Code != "not_found" || !strings.HasPrefix(es[0].Where, "a.act:1:1") || es[0].Fix == "" {
		t.Fatalf("missing use: %+v", es)
	}
	// a syntax error in a used file is reported, and the rest still loads
	p, es := load(t, map[string]string{"a.act": "use \"./b.act\"\ntype A = int\n", "b.act": "type = \n"})
	if len(es) != 1 || es[0].Code != "parse_error" || !strings.HasPrefix(es[0].Where, "b.act:") || p.Types["A"] == nil {
		t.Fatalf("syntax error in use: %+v", es)
	}
}

func TestLoadUseScript(t *testing.T) {
	// top-level lets of a used file are constants; any other statement or allow is an error
	p, es := load(t, map[string]string{
		"a.act": "server s \"S\"\nuse \"./b.act\"\nlet B_CONST = 2\n",
		"b.act": "allow net \"x.com\"\nlet B_CONST = 1\nlet OK = 1\nlog(\"hi\")\n",
	})
	if codes(es) != "use_script,use_script,duplicate_name" {
		t.Fatalf("got %v", es)
	}
	for _, e := range es[:2] {
		if e.Fix == "" || !strings.HasPrefix(e.Where, "b.act:") {
			t.Fatalf("bad error %+v", e)
		}
	}
	if len(p.Consts) != 2 || p.Consts[0].Name != "B_CONST" || p.Consts[1].Name != "OK" {
		t.Fatalf("consts %+v", p.Consts)
	}
}
