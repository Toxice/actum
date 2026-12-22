package parser

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/toxice/actum/internal/v1/ast"
)

func parseOK(t *testing.T, src string) *ast.File {
	t.Helper()
	f, err := Parse("t.act", []byte(src))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return f
}

func parseFail(t *testing.T, src, wantMsg string) {
	t.Helper()
	_, err := Parse("t.act", []byte(src))
	if err == nil {
		t.Fatalf("expected a parse error containing %q for:\n%s", wantMsg, src)
	}
	if err.Code != "parse_error" || err.Fix == "" || err.Where == "" || !strings.Contains(err.Message, wantMsg) {
		t.Errorf("error = %+v, want parse_error with fix and position containing %q", err, wantMsg)
	}
}

func TestParseFullExample(t *testing.T) {
	src, err := os.ReadFile("testdata/full.act")
	if err != nil {
		t.Fatal(err)
	}
	f := parseOK(t, string(src))
	if f.Server == nil || f.Server.Name != "notes" || f.Server.Desc != "Notes tools for agents" || f.Server.CodeMode {
		t.Errorf("server = %+v", f.Server)
	}
	if len(f.Secrets) != 1 || f.Secrets[0].Name != "NOTION_KEY" || len(f.Types) != 1 || f.Types[0].Name != "Row" {
		t.Errorf("secrets %+v types %+v", f.Secrets, f.Types)
	}
	if len(f.Actions) != 2 {
		t.Fatalf("actions = %d", len(f.Actions))
	}
	a := f.Actions[0]
	if a.Name != "add_note" || a.Retry != 3 || !a.RetrySafe || a.Timeout != 20*time.Second {
		t.Errorf("add_note = %+v", a)
	}
	if a.Desc != "Save a note to Notion. Returns the new note's id." {
		t.Errorf("desc = %q", a.Desc)
	}
	if len(a.Allows) != 1 || a.Allows[0].Kind != "net" || len(a.Allows[0].Values) != 1 || a.Allows[0].Values[0] != "api.notion.com" {
		t.Errorf("allows = %+v", a.Allows)
	}
	if len(a.Params) != 2 || a.Params[0].Name != "title" || a.Params[0].Desc != "Note title" || a.Params[1].Desc != "" {
		t.Errorf("params = %+v", a.Params)
	}
	if a.Ret == nil || a.Body == nil || len(a.Body.Stmts) != 2 {
		t.Errorf("ret %v body %+v", a.Ret, a.Body)
	}
	c := f.Actions[1]
	if c.Name != "clean_csv" || c.Retry != 0 || c.Timeout != 0 || c.Allows[0].Kind != "run" {
		t.Errorf("clean_csv = %+v", c)
	}
	if len(f.Schedules) != 1 || f.Schedules[0].Spec != "09:00 Asia/Jerusalem" || f.Schedules[0].IsDuration {
		t.Errorf("schedules = %+v", f.Schedules)
	}
	if len(f.Tests) != 1 || f.Tests[0].Name != "add_note returns the id" || len(f.Tests[0].Body.Stmts) != 2 {
		t.Fatalf("tests = %+v", f.Tests)
	}
	m, ok := f.Tests[0].Body.Stmts[0].(*ast.Mock)
	if !ok || m.Target != "http.post" || m.Pattern != "api.notion.com/*" || len(m.Values) != 1 {
		t.Errorf("mock = %+v", f.Tests[0].Body.Stmts[0])
	}
	if len(f.Stmts) != 0 || len(f.Allows) != 0 {
		t.Errorf("a server file has no top-level stmts: %+v %+v", f.Stmts, f.Allows)
	}
}

func TestParseMCPDecl(t *testing.T) {
	f := parseOK(t, `mcp github = stdio "npx -y @modelcontextprotocol/server-github"
mcp search = http "https://example.com/mcp" auth SEARCH_KEY
`)
	if len(f.MCPs) != 2 {
		t.Fatalf("mcps = %+v", f.MCPs)
	}
	if g := f.MCPs[0]; g.Name != "github" || g.Kind != "stdio" || g.Target != "npx -y @modelcontextprotocol/server-github" || g.Auth != "" {
		t.Errorf("github = %+v", g)
	}
	if s := f.MCPs[1]; s.Name != "search" || s.Kind != "http" || s.Target != "https://example.com/mcp" || s.Auth != "SEARCH_KEY" {
		t.Errorf("search = %+v", s)
	}
	parseFail(t, `mcp x = ssh "host"`, "stdio or http")
	parseFail(t, `mcp x = stdio`, "in quotes")
}

func TestParseWebhook(t *testing.T) {
	f := parseOK(t, "secret HOOK_TOKEN\nwebhook \"/notion\" do add_note token HOOK_TOKEN\nwebhook \"/open\" do ping\n")
	if len(f.Webhooks) != 2 {
		t.Fatalf("webhooks = %+v", f.Webhooks)
	}
	if w := f.Webhooks[0]; w.Path != "/notion" || w.Action != "add_note" || w.Token != "HOOK_TOKEN" {
		t.Errorf("webhook = %+v", w)
	}
	if w := f.Webhooks[1]; w.Action != "ping" || w.Token != "" { // a missing token is the checker's error
		t.Errorf("webhook = %+v", w)
	}
	parseFail(t, `webhook "/x" add_note`, "'do'")
}

func TestParseSchedules(t *testing.T) {
	f := parseOK(t, `every 5m do sync_inbox()
every "09:00 Asia/Jerusalem" do add_note("Daily", "New day")
every "cron 0 9 * * 1" do weekly_report()     // cron is in UTC
`)
	if len(f.Schedules) != 3 {
		t.Fatalf("schedules = %+v", f.Schedules)
	}
	s := f.Schedules
	if !s[0].IsDuration || s[0].Spec != "5m" || s[0].Dur != 5*time.Minute || s[0].Call == nil {
		t.Errorf("s0 = %+v", s[0])
	}
	if s[1].IsDuration || s[1].Spec != "09:00 Asia/Jerusalem" || len(s[1].Call.Args) != 2 {
		t.Errorf("s1 = %+v", s[1])
	}
	if s[2].IsDuration || s[2].Spec != "cron 0 9 * * 1" {
		t.Errorf("s2 = %+v", s[2])
	}
	parseFail(t, `every 5m do x`, "call")
	parseFail(t, `every 5m x()`, "'do'")
}

func TestParseMocks(t *testing.T) {
	f := parseOK(t, `test "all mock forms" {
  mock http.post "api.x.com/*" -> {id: "p1"}
  mock http.get "api.x.com/a" fail("http_error", "boom")
  mock run "python" -> {code: 0, out: "[]", err: ""}
  mock mcp github.create_issue -> {number: 7}
  mock llm -> "hello"
  mock llm fail("llm_error", "overloaded")
  mock secret NOTION_KEY = "test"
  mock time "2026-01-01T09:00:00Z"
  mock uuid "id-1", "id-2"
  mock env HOME_DIR = "/tmp/x"
  mock fs.read "data/in.csv" -> "a,b"
  if true {
    mock llm -> "nested"
  }
}
`)
	body := f.Tests[0].Body.Stmts
	type want struct {
		target, pattern string
		values          int
		fail            bool
	}
	wants := []want{
		{"http.post", "api.x.com/*", 1, false},
		{"http.get", "api.x.com/a", 0, true},
		{"run", "python", 1, false},
		{"mcp", "github.create_issue", 1, false},
		{"llm", "", 1, false},
		{"llm", "", 0, true},
		{"secret", "NOTION_KEY", 1, false},
		{"time", "", 1, false},
		{"uuid", "", 2, false},
		{"env", "HOME_DIR", 1, false},
		{"fs.read", "data/in.csv", 1, false},
	}
	if len(body) != len(wants)+1 {
		t.Fatalf("stmts = %d", len(body))
	}
	for i, w := range wants {
		m, ok := body[i].(*ast.Mock)
		if !ok {
			t.Fatalf("stmt %d is %T", i, body[i])
		}
		if m.Target != w.target || m.Pattern != w.pattern || len(m.Values) != w.values || (m.FailCode != nil) != w.fail || (m.FailMsg != nil) != w.fail {
			t.Errorf("mock %d = %+v, want %+v", i, m, w)
		}
	}
	if sx(f.Tests[0].Body.Stmts[1].(*ast.Mock).FailCode) != `(str "http_error")` {
		t.Errorf("fail code = %s", sx(f.Tests[0].Body.Stmts[1].(*ast.Mock).FailCode))
	}
	if _, ok := body[len(wants)].(*ast.If); !ok {
		t.Errorf("last stmt = %T", body[len(wants)])
	}
	parseFail(t, `mock llm -> "x"`, "only inside a test")
	parseFail(t, `test "t" { mock smtp "x" -> 1 }`, "mock")
	parseFail(t, `test "t" { mock http.post "x" }`, "'->'")
	parseFail(t, `test "t" { mock time fail("a", "b") }`, "fail")
	parseFail(t, `test "t" { mock uuid }`, "value")
}

func TestParseScript(t *testing.T) {
	f := parseOK(t, `allow net "x.com"
allow read "./data"
use "./notes.act"
let rows = http.get("https://x.com/a")
for r in rows {
  log(r)
}
add_note("a", "b")
`)
	if len(f.Allows) != 2 || f.Allows[0].Kind != "net" || f.Allows[1].Kind != "read" {
		t.Errorf("allows = %+v", f.Allows)
	}
	if len(f.Uses) != 1 || f.Uses[0].Path != "./notes.act" {
		t.Errorf("uses = %+v", f.Uses)
	}
	if len(f.Stmts) != 3 {
		t.Fatalf("stmts = %d", len(f.Stmts))
	}
	if _, ok := f.Stmts[0].(*ast.Let); !ok {
		t.Errorf("stmt 0 = %T", f.Stmts[0])
	}
	if len(f.Consts) != 0 || f.Server != nil {
		t.Errorf("consts %+v", f.Consts)
	}
}

func TestParseConstAndFn(t *testing.T) {
	// a script (no server line): every top-level let is a statement, even with an UPPER_CASE name
	if s := parseOK(t, `let LIMIT = 10
let x = 1
`); len(s.Consts) != 0 || len(s.Stmts) != 2 {
		t.Errorf("script: consts %+v stmts %+v", s.Consts, s.Stmts)
	}
	// a server file: every top-level let is a constant, in order, even before the server line
	sv := parseOK(t, `let early = 1
server n "d"
let limit = 10
`)
	if len(sv.Consts) != 2 || sv.Consts[0].Name != "early" || sv.Consts[1].Name != "limit" || len(sv.Stmts) != 0 {
		t.Errorf("server: consts %+v stmts %+v", sv.Consts, sv.Stmts)
	}
	f := parseOK(t, `server n "d"
let LIMIT = 10
fn double(x: int) -> int { return x * 2 }
fn pair(a: int,
        b: int) -> list<int>
{
  return [a, b]
}
`)
	if len(f.Consts) != 1 || f.Consts[0].Name != "LIMIT" || len(f.Stmts) != 0 {
		t.Errorf("consts %+v stmts %+v", f.Consts, f.Stmts)
	}
	if len(f.Fns) != 2 || f.Fns[0].Name != "double" || len(f.Fns[1].Params) != 2 || f.Fns[1].Ret == nil {
		t.Errorf("fns = %+v", f.Fns)
	}
}

func TestParseDefaults(t *testing.T) {
	f := parseOK(t, `action list_notes(limit: int = 10 , status: "draft" | "done" "Which status" = "draft", tag: str? "Tag") -> list<str>
  "List notes."
{
  return []
}
`)
	ps := f.Actions[0].Params
	if len(ps) != 3 {
		t.Fatalf("params = %+v", ps)
	}
	if ps[0].Name != "limit" || sx(ps[0].Default) != "10" || ps[0].Desc != "" {
		t.Errorf("limit = %+v", ps[0])
	}
	if _, ok := ps[1].Type.(*ast.EnumType); !ok || ps[1].Desc != "Which status" || sx(ps[1].Default) != `(str "draft")` {
		t.Errorf("status = %+v", ps[1])
	}
	if ps[2].Default != nil || ps[2].Desc != "Tag" {
		t.Errorf("tag = %+v", ps[2])
	}
}

func TestParseCodemode(t *testing.T) {
	f := parseOK(t, "server n \"d\" codemode\n")
	if f.Server == nil || !f.Server.CodeMode || f.Server.Name != "n" || f.Server.Desc != "d" {
		t.Errorf("server = %+v", f.Server)
	}
	parseFail(t, "server n \"d\" turbo\n", "codemode")
	parseFail(t, "server a \"d\"\nserver b \"e\"\n", "one server")
}

func TestParseActionHeader(t *testing.T) {
	// clauses in any order, several allows, comma-continued value list, CRLF line endings
	src := "action a(x: int) -> int\r\n  timeout 5s\r\n  allow net \"a.com\",\r\n    \"b.com\"\r\n  \"Desc.\"\r\n  allow llm\r\n  allow store\r\n  retry 2\r\n{\r\n  return x\r\n}\r\n"
	a := parseOK(t, src).Actions[0]
	if a.Desc != "Desc." || a.Timeout != 5*time.Second || a.Retry != 2 || a.RetrySafe {
		t.Errorf("action = %+v", a)
	}
	if len(a.Allows) != 3 || len(a.Allows[0].Values) != 2 || a.Allows[1].Kind != "llm" || a.Allows[2].Kind != "store" {
		t.Errorf("allows = %+v", a.Allows)
	}
	// no description is accepted here; the checker reports missing_description
	if b := parseOK(t, "action b() -> null { return null }").Actions[0]; b.Desc != "" {
		t.Errorf("desc = %q", b.Desc)
	}
	// mcp is a keyword token
	b := parseOK(t, `action m() -> null "d"
  allow mcp "github"
  allow write "./out"
{ return null }`).Actions[0]
	if len(b.Allows) != 2 || b.Allows[0].Kind != "mcp" || b.Allows[0].Values[0] != "github" || b.Allows[1].Kind != "write" || b.Allows[1].Values[0] != "./out" {
		t.Errorf("allows = %+v", b.Allows)
	}
	// header on one line, body brace on the same line
	parseOK(t, `action c() -> int "Same line." allow llm { return 1 }`+"\n")
}

func TestParseDeclErrors(t *testing.T) {
	cases := []struct{ src, msg string }{
		{"action a() -> int \"one\" \"two\" { return 1 }", "second description"},
		{"action a() -> int \"d\" allow ftp \"x\" { return 1 }", "ftp"},
		{"action a() -> int \"d\" allow net { return 1 }", "quoted value"},
		{"action a() -> int \"d\" allow llm \"x\" { return 1 }", "no values"},
		{"action a() -> int \"d\" retry safe { return 1 }", "integer"},
		{"action a() -> int \"d\" retry 2 retry 3 { return 1 }", "twice"},
		{"action a() -> int \"d\" timeout 20 { return 1 }", "duration"},
		{"action a() -> int \"d\" foo { return 1 }", "'{'"},
		{"action a() \"d\" { return 1 }", "'->'"},
		{"action a(x) -> int \"d\" { return 1 }", "':'"},
		{"action a() -> int \"d\"", "'{'"},
		{"fn f() { return 1 }", "'->'"},
		{"secret lower x", "after the declaration"},
		{"type X str", "'='"},
		{"use notes.act", "in quotes"},
		{"test x { }", "in quotes"},
		{"test \"t\" { expect 1 == 1 } trailing", "after the declaration"},
	}
	for _, c := range cases {
		parseFail(t, c.src, c.msg)
	}
}
