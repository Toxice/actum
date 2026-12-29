package parser

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/toxice/ostio-cli/internal/ast"
)

func parse(t *testing.T, src string) *ast.File {
	t.Helper()
	f, err := Parse("t.act", []byte(src))
	if err != nil {
		t.Fatalf("Parse(%q): %v (fix: %s)", src, err, err.Fix)
	}
	return f
}

func TestAppendixParses(t *testing.T) {
	files, _ := filepath.Glob("testdata/appendix/*.act")
	if len(files) != 20 {
		t.Fatalf("want the 20 appendix programs, found %d", len(files))
	}
	for _, path := range files {
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, e := Parse(path, src); e != nil {
			t.Errorf("%v (fix: %s)", e, e.Fix)
		}
		// CRLF and a BOM, as Windows editors write them
		crlf := "\xEF\xBB\xBF" + strings.ReplaceAll(string(src), "\n", "\r\n")
		if _, e := Parse(path, []byte(crlf)); e != nil {
			t.Errorf("CRLF %v", e)
		}
	}
}

func TestParseA2AActions(t *testing.T) {
	t.Parallel()
	a := parse(t, `server "s" { a2a { actions = [a,
  b], version = "1.0.0", turns = 5 } }`).Servers[0].A2A
	if !reflect.DeepEqual(a.Actions, []string{"a", "b"}) || a.Turns != 5 {
		t.Errorf("a2a %+v", a)
	}
	if a := parse(t, `server "s" { a2a { actions = [] } }`).Servers[0].A2A; a.Actions == nil || len(a.Actions) != 0 {
		t.Errorf("empty list %+v", a)
	}
	for _, c := range []struct{ attrs, fix string }{
		{`action = a, actions = [b]`, "keep actions"},
		{`actions = [a], action = b`, "keep actions"},
		{`actions = a`, "actions = ["},
		{`actions = ["a"]`, "actions = ["},
		{`turns = "5"`, "1 to 200"},
		{`turns = -1`, "1 to 200"},
		{`turns = 99999999999999999999`, "1 to 200"},
	} {
		_, err := Parse("t.act", []byte(`server "s" { a2a { `+c.attrs+` } }`))
		if err == nil || !strings.Contains(err.Fix, c.fix) {
			t.Errorf("%s: %v", c.attrs, err)
		}
	}
}

func TestParseBlocks(t *testing.T) {
	f := parse(t, `use "./other.act"
server "s" { description = "d", codemode = true
  a2a { action = act, version = "1.0.0", tags = ["a", "b"], examples = ["x"] } }
secret KEY
setting SKU = "sku-1"
setting N
type Row = {name: str, n: int?}`)
	if len(f.Uses) != 1 || f.Uses[0].Path != "./other.act" {
		t.Errorf("uses %+v", f.Uses)
	}
	s := f.Servers[0]
	if s.Name != "s" || s.Desc != "d" || !s.CodeMode {
		t.Errorf("server %+v", s)
	}
	want := &ast.A2A{Actions: []string{"act"}, Version: "1.0.0", Turns: 20, Tags: []string{"a", "b"}, Examples: []string{"x"}}
	want.Pos = s.A2A.Pos
	if !reflect.DeepEqual(s.A2A, want) {
		t.Errorf("a2a %+v", s.A2A)
	}
	if f.Secrets[0].Name != "KEY" {
		t.Errorf("secrets %+v", f.Secrets)
	}
	if st := f.Settings[0]; st.Name != "SKU" || !st.HasDefault || st.Default != "sku-1" {
		t.Errorf("setting %+v", st)
	}
	if st := f.Settings[1]; st.Name != "N" || st.HasDefault {
		t.Errorf("setting %+v", st)
	}
	if f.Types[0].Name != "Row" || dumpType(f.Types[0].Type) != "{name: str, n: int?}" {
		t.Errorf("type %+v", f.Types[0])
	}
}

func TestParseAPIAndMCP(t *testing.T) {
	// attributes split by commas and by newlines
	for _, src := range []string{
		`api "gh" { base = "https://x.io", auth = KEY, headers = {"A": "b"}, timeout = 15s }`,
		"api \"gh\" {\n  base = \"https://x.io\"\n  auth = KEY\n  headers = {\"A\": \"b\"}\n  timeout = 15s\n}",
	} {
		a := parse(t, src).APIs[0]
		if a.Name != "gh" || a.Base != "https://x.io" || dump(a.Auth) != "KEY" || dump(a.Headers) != `{A:"b"}` || a.Timeout != 15*time.Second {
			t.Errorf("api %+v", a)
		}
	}
	f := parse(t, "mcp \"f\" { stdio = \"npx -y x\" }\nmcp \"h\" { http = \"https://x.io/mcp\", auth = KEY }")
	if m := f.MCPs[0]; m.Name != "f" || m.Kind != "stdio" || m.Target != "npx -y x" || m.Auth != "" {
		t.Errorf("mcp %+v", m)
	}
	if m := f.MCPs[1]; m.Kind != "http" || m.Auth != "KEY" {
		t.Errorf("mcp %+v", m)
	}
}

func TestParseActions(t *testing.T) {
	f := parse(t, `action "a" {
  description = "d"
  input {
    title: str "T"
    n: "x" | "y" = "x" "N"
    limit: int = -1
  }
  output { id: str "Id" }
  timeout = 20s
  allow { net = ["*.x.io"], run = ["git"] }
  do { GET("u") }
}
action "b" { output = list<str>, do { [] } }
script "s" { do { a() } }
hook "h" {
  description = "d", on = before_tool, match = "Bash", fail = open
  do { input.tool }
}`)
	a := f.Actions[0]
	if a.Kind != "action" || a.Name != "a" || a.Desc != "d" || a.Timeout != 20*time.Second || dump(a.Body) != `(. GET("u"))` {
		t.Errorf("action %+v", a)
	}
	var fields []string
	for _, in := range a.Input {
		d := ""
		if in.Default != nil {
			d = "=" + dump(in.Default)
		}
		fields = append(fields, in.Name+":"+dumpType(in.Type)+d+" "+in.Desc)
	}
	if got, want := strings.Join(fields, "; "), `title:str T; n:enum["x" "y"]="x" N; limit:int=-1 `; got != want {
		t.Errorf("input\n got %s\nwant %s", got, want)
	}
	out := a.Output.(*ast.RecordType)
	if out.Fields[0].Name != "id" || out.Fields[0].Desc != "Id" {
		t.Errorf("output %+v", out)
	}
	if len(a.Allows) != 2 || a.Allows[0].Kind != "net" || a.Allows[0].Values[0] != "*.x.io" || a.Allows[1].Kind != "run" {
		t.Errorf("allows %+v", a.Allows)
	}
	b := f.Actions[1]
	if b.Input != nil || dumpType(b.Output) != "list<str>" {
		t.Errorf("action b %+v", b)
	}
	if s := f.Actions[2]; s.Kind != "script" || s.Output != nil {
		t.Errorf("script %+v", s)
	}
	if h := f.Actions[3]; h.Kind != "hook" || h.On != "before_tool" || h.Match != "Bash" || h.Fail != "open" || dump(h.Body) != "input.tool" {
		t.Errorf("hook %+v", h)
	}
	if empty := parse(t, `action "a" { input { } }`).Actions[0]; empty.Input == nil {
		t.Error("an empty input block must differ from none")
	}
}

func TestParseLetBlock(t *testing.T) {
	f := parse(t, `action "a" {
  description = "d"
  output = int
  do {
    let x = 1 + 2
    let y = x * 3
    x + y
  }
}
action "single" {
  description = "d"
  output = int
  do { 1 }
}`)
	if got, want := dump(f.Actions[0].Body), `(block (let x (+ 1 2)) (let y (* x 3)) (+ x y))`; got != want {
		t.Fatalf("let block:\n got %s\nwant %s", got, want)
	}
	if _, isBlock := f.Actions[1].Body.(*ast.Block); isBlock {
		t.Fatal("single-chain do must not wrap in *ast.Block")
	}
	for _, bad := range []struct{ src, fix string }{
		{`action "a" { do { let x = 1 } }`, "final expression"},
		{`action "a" { do { let x = 1 let y = 2` + "\n" + `x } }`, "own line"},
		{`action "a" { do { let x` + "\n" + `x } }`, "let x ="},
	} {
		_, err := Parse("t.act", []byte(bad.src))
		if err == nil || err.Code != "parse_error" || !strings.Contains(err.Fix, bad.fix) {
			t.Errorf("%q: want parse_error with %q, got %+v", bad.src, bad.fix, err)
		}
	}
}

func TestParseSchedulesAndWebhooks(t *testing.T) {
	f := parse(t, `schedule "a" { every = 30m, action = x }
schedule "b" { at = "09:00 UTC", action = x, with = {n: 1} }
schedule "c" { cron = "0 9 * * 1", action = x }
webhook "/form" { token = TOK, action = x }`)
	if s := f.Schedules[0]; s.Name != "a" || s.Every != 30*time.Minute || s.Action != "x" {
		t.Errorf("every %+v", s)
	}
	if s := f.Schedules[1]; s.At != "09:00 UTC" || dump(s.With) != "{n:1}" {
		t.Errorf("at %+v", s)
	}
	if s := f.Schedules[2]; s.Cron != "0 9 * * 1" {
		t.Errorf("cron %+v", s)
	}
	if w := f.Webhooks[0]; w.Path != "/form" || w.Token != "TOK" || w.Action != "x" {
		t.Errorf("webhook %+v", w)
	}
}

func TestParseTestLines(t *testing.T) {
	f := parse(t, `test "t" {
  mock GET "x.io/*" = {a: 1}
  mock HEAD "h" = null
  mock OPTIONS "h" = null
  mock DELETE "h" fails "http_error"
  mock POST "h" = 1
  mock PUT "h" = 1
  mock PATCH "h" = 1
  mock GRPC "h/p.S/M" = {}
  mock ASK "h" = "text"
  mock TOOL "s/t" = "text"
  mock RUN "git" = "out"
  mock READ "a.txt" = "x"
  mock WRITE "out.txt"
  mock KV "k" = []
  mock LLM = "r"
  mock NOW = "2026-01-01T00:00:00Z"
  mock UUID = ["a"]
  mock secret KEY = "t"
  mock setting SKU = "s", call f()
  expect f(x: 1) fails "code"   // why
  expect a == b
}`)
	var got []string
	for _, l := range f.Tests[0].Lines {
		s := l.Kind + " " + l.Target
		if l.Pattern != "" {
			s += " " + l.Pattern
		}
		if l.HasValue {
			s += " =" + dump(l.X)
		} else if l.Kind != "mock" {
			s += " " + dump(l.X)
		}
		if l.FailCode != "" {
			s += " fails " + l.FailCode
		}
		got = append(got, strings.Join(strings.Fields(s), " "))
	}
	want := []string{
		"mock GET x.io/* ={a:1}", "mock HEAD h =null", "mock OPTIONS h =null", "mock DELETE h fails http_error",
		"mock POST h =1", "mock PUT h =1", "mock PATCH h =1", "mock GRPC h/p.S/M ={}", `mock ASK h ="text"`,
		`mock TOOL s/t ="text"`, `mock RUN git ="out"`, `mock READ a.txt ="x"`, "mock WRITE out.txt", "mock KV k =[]",
		`mock LLM ="r"`, `mock NOW ="2026-01-01T00:00:00Z"`, `mock UUID =["a"]`, `mock secret KEY ="t"`,
		`mock setting SKU ="s"`, "call (. f())", "expect (. f(x=1)) fails code", "expect (== a b)",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("lines\n got %q\nwant %q", got, want)
	}
	lines := f.Tests[0].Lines
	if src := lines[len(lines)-1].Src; src != "expect a == b" {
		t.Errorf("Src %q", src)
	}
	if src := lines[0].Src; src != `mock GET "x.io/*" = {a: 1}` {
		t.Errorf("Src %q", src)
	}
	if src := parse(t, "test \"t\" { expect a == b }").Tests[0].Lines[0].Src; src != "expect a == b" {
		t.Errorf("Src %q", src)
	}
}

func TestParseBlockErrors(t *testing.T) {
	for _, c := range []struct{ src, code, fix string }{
		{`action "a" { timeout 20s }`, "parse_error", "timeout = 20s"},
		{`action "a" { timeout = 1s, timeout = 2s }`, "bad_block", "once"},
		{`action "a" { retries = 2 }`, "bad_block", "timeout"},
		{`action add_note { }`, "parse_error", `action "add_note"`},
		{`action "a" { input { title str "T" } }`, "parse_error", "title: str"},
		{`let x = 1`, "parse_error", ".as("},
		{`api "gh" { base = "https://{H}" }`, "bad_block", "literal"},
		{`schedule "s" { every = 1m, at = "09:00 UTC", action = a }`, "bad_block", "one of"},
		{`schedule "s" { action = a }`, "bad_block", "one of"},
		{`schedule "s" { every = 1m }`, "bad_block", "action"},
		{`webhook "/x" { token = T }`, "bad_block", "action"},
		{`mcp "m" { auth = K }`, "bad_block", "one of"},
		{`api "a" { timeout = 1s }`, "bad_block", "base"},
		{`hook "h" { fail = maybe, do { 1 } }`, "bad_block", "open"},
		{`hook "h" { timeout = 1s }`, "bad_block", "description, on, match, fail, do"},
		{`hook "h" { allow { net = ["x.com"] } }`, "bad_block", "description, on, match, fail, do"},
		{`action "a" { allow { fs = ["x"] } }`, "bad_block", "net"},
		{`servr "x" { }`, "parse_error", "server"},
		{`test "t" { mock SAVE "k" }`, "parse_error", "KV"},
		{`test "t" { mock GET "x" }`, "parse_error", "fails"},
		{`test "t" { f() }`, "parse_error", "expect"},
		{`test "t" { expect a == b fails "x" }`, "parse_error", "call"},
		{"action \"a\" { do { a()\n b() } }", "parse_error", "dot"},
		{`action "a" { do { a == b } }`, "parse_error", "then("},
		{`action "a" { do { } }`, "parse_error", "step"},
		{`action "a" { do { 1 } } secret K`, "parse_error", "line"},
		{`action "a" { output { n: int = 1 } }`, "parse_error", "default"},
		{`action "a" { input { n: int = x } }`, "parse_error", "literal"},
	} {
		_, err := Parse("t.act", []byte(c.src))
		if err == nil || err.Code != c.code || !strings.Contains(err.Fix, c.fix) || err.Where == "" {
			t.Errorf("%q: want %s with %q in the fix, got %+v", c.src, c.code, c.fix, err)
		}
	}
}

func TestParseErrorFix(t *testing.T) {
	_, err := Parse("t.act", []byte("mcp = 3"))
	if err == nil {
		t.Fatal("want error")
	}
	if err.Code != "parse_error" || !strings.Contains(err.Fix, "name") || err.Where != "t.act:1:5" {
		t.Fatalf("got %+v", err)
	}
}

func TestTruncatedFileNeverPanics(t *testing.T) {
	src, err := os.ReadFile("testdata/appendix/github.act")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i <= len(src); i++ {
		if _, err := Parse("t.act", src[:i]); err != nil && (err.Code == "" || err.Fix == "") {
			t.Errorf("prefix %q: bad error %+v", src[:i], err)
		}
	}
}

func TestParseLLMBlockAndServerModel(t *testing.T) {
	f := parse(t, `server "s" { model = "openai/MODEL" }
secret GROQ_KEY
llm "groq" { base = "https://api.groq.com/openai/v1", auth = GROQ_KEY }
llm "local" {
  base = "http://127.0.0.1:9000/v1"
}`)
	if s := f.Servers[0]; s.Model != "openai/MODEL" || s.ModelPos.Line != 1 {
		t.Errorf("server %+v", s)
	}
	if len(f.LLMs) != 2 {
		t.Fatalf("llms %+v", f.LLMs)
	}
	if l := f.LLMs[0]; l.Name != "groq" || l.Base != "https://api.groq.com/openai/v1" || l.Auth != "GROQ_KEY" || l.Pos.Line != 3 {
		t.Errorf("llm %+v", l)
	}
	if l := f.LLMs[1]; l.Name != "local" || l.Auth != "" {
		t.Errorf("llm %+v", l)
	}
	for src, want := range map[string]string{
		`llm "x" { }`: "base",
		`llm "x" { base = "https://h", key = K }`:         "llm has no 'key'",
		`server "s" { model = "a{b}" }`:                   "run time",
		`llm "x" { base = "https://h", auth = "secret" }`: "secret name",
	} {
		if _, err := Parse("t.act", []byte(src)); err == nil || !strings.Contains(err.Message+err.Fix, want) {
			t.Errorf("%s: %v", src, err)
		}
	}
	if _, err := Parse("t.act", []byte(`llm "x" { }`)); err.Code != "bad_block" {
		t.Errorf("code %s", err.Code)
	}
}
