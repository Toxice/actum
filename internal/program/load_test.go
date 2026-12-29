package program

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/toxice/ostio-cli/internal/errs"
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
script "double" { input { x: int }, output = int, do { then(input.x * 2) } }
action "list_rows" { description = "List rows", output = list<Row>, do { [] } }
`

func TestLoadUse(t *testing.T) {
	p, es := load(t, map[string]string{
		"a.act": `server "notes" { description = "Notes" }
use "./b.act"
setting LIMIT = 5
action "hello" { description = "Say hi", output = str, do { "hi" } }
schedule "s" { every = 5m, action = hello }
test "t" { expect true }
`,
		"b.act": bAct + "api \"gh\" { base = \"https://api.github.com\" }\nmcp \"files\" { stdio = \"x\" }\n",
	})
	if len(es) != 0 {
		t.Fatal(es)
	}
	if p.Actions["list_rows"] == nil || p.Actions["hello"] == nil || p.Actions["double"] == nil {
		t.Fatalf("symbols missing: %v", p.Actions)
	}
	if p.Types["Row"] == nil || p.Types["Row"].String() != "{name: str, age: int}" {
		t.Fatalf("type Row: %v", p.Types["Row"])
	}
	if !p.Secrets["NOTE_KEY"] || p.Settings["LIMIT"] == nil || p.APIs["gh"] == nil || p.MCPs["files"] == nil {
		t.Fatal("secret, setting, api or mcp not visible")
	}
	if p.Server == nil || p.Server.Name != "notes" || p.Entry != p.Files[len(p.Files)-1] || len(p.Files) != 2 {
		t.Fatalf("entry/server/files wrong: %+v", p.Files)
	}
	if len(p.Schedules) != 1 || len(p.Tests) != 1 || len(p.Webhooks) != 0 || len(p.Warnings) != 0 {
		t.Fatalf("schedules %d tests %d warnings %v", len(p.Schedules), len(p.Tests), p.Warnings)
	}
	var tools []string
	for _, a := range p.Tools() {
		tools = append(tools, a.Name)
	}
	if !slices.Equal(tools, []string{"hello", "list_rows"}) {
		t.Fatalf("tools %v", tools)
	}
	if p.Dir == "" || !filepath.IsAbs(p.Dir) {
		t.Fatalf("Dir %q", p.Dir)
	}
}

func TestLoadUsedBlocksAreIgnored(t *testing.T) {
	p, es := load(t, map[string]string{
		"a.act": `use "./b.act"`,
		"b.act": `server "lib" { description = "Lib" }
schedule "s" { every = 1m, action = x }
webhook "/w" { token = T, action = x }
hook "h" { on = stop, do { 1 } }
test "t" { expect true }
`,
	})
	if len(es) != 0 {
		t.Fatal(es)
	}
	if len(p.Warnings) != 5 {
		t.Fatalf("want 5 warnings, got %v", p.Warnings)
	}
	for _, w := range p.Warnings {
		if !w.Warning || w.Code != "ignored_block" || w.Fix == "" || !strings.HasPrefix(w.Where, "b.act:") {
			t.Fatalf("bad warning %+v", w)
		}
	}
	if p.Server != nil || len(p.Schedules)+len(p.Webhooks)+len(p.Tests)+len(p.Actions) != 0 {
		t.Fatalf("ignored blocks were loaded: %+v", p)
	}
}

func TestLoadSameFileOnce(t *testing.T) {
	// a diamond a -> b, c -> d, written with CRLF, a backslash path and a differently spelled path
	crlf := func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }
	p, es := load(t, map[string]string{
		// in .act source a backslash is written \\, so a Windows path is ".\\b.act"
		"a.act":     crlf(`use ".\\b.act"` + "\nuse \"./sub/c.act\"\n"),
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
		"a.act": "use \"./b.act\"\nscript \"list_rows\" { do { 1 } }\ntype Row = int\n",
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
	_, es := load(t, map[string]string{"a.act": `script "go" { do { 1 } }
action "go" { do { 1 } }
hook "go" { do { 1 } }
`})
	if codes(es) != "duplicate_name,duplicate_name" {
		t.Fatalf("got %v", es)
	}
}

func TestLoadDuplicateBlocks(t *testing.T) {
	for _, src := range []string{
		"server \"a\" { }\nserver \"b\" { }",
		"api \"x\" { base = \"https://a\" }\napi \"x\" { base = \"https://b\" }",
		"mcp \"x\" { stdio = \"a\" }\nmcp \"x\" { stdio = \"b\" }",
		"setting X = 1\nsetting X = 2",
		"setting X\nsecret X",
		"secret X\nsetting X",
	} {
		if _, es := load(t, map[string]string{"a.act": src}); codes(es) != "duplicate_name" || es[0].Fix == "" {
			t.Errorf("%q: got %v", src, es)
		}
	}
}

func TestLoadSecretDeclaredTwice(t *testing.T) {
	p, es := load(t, map[string]string{
		"a.act": "use \"./b.act\"\nsecret NOTE_KEY\nsetting N = 1\n",
		"b.act": "secret NOTE_KEY\nsetting N = 1\n",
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
