package testrun

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/toxice/ostio-cli/internal/host"
	"github.com/toxice/ostio-cli/internal/program"
)

func load(t *testing.T, path string) *program.Program {
	t.Helper()
	p, errs := program.Load(path)
	if len(errs) > 0 {
		t.Fatalf("load %s: %v", path, errs)
	}
	return p
}

func src(t *testing.T, text string) *program.Program {
	t.Helper()
	path := filepath.Join(t.TempDir(), "t.act")
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return load(t, path)
}

// wantAll checks each test of text: "" passes, anything else must be in "code: message (fix: ...)".
func wantAll(t *testing.T, text string, want map[string]string) {
	t.Helper()
	r := Run(src(t, text))
	if len(r.Results) != len(want) {
		t.Errorf("%d results, want %d", len(r.Results), len(want))
	}
	for _, x := range r.Results {
		w, known := want[x.Name]
		got := ""
		if x.Err != nil {
			got = x.Err.Code + ": " + x.Err.Message + " (fix: " + x.Err.Fix + ")"
		}
		switch {
		case !known:
			t.Errorf("unexpected test %q", x.Name)
		case w == "" && !x.OK:
			t.Errorf("%s failed: %s", x.Name, got)
		case w != "" && (x.OK || !strings.Contains(got, w)):
			t.Errorf("%s: got %q, want %q", x.Name, got, w)
		}
	}
}

func TestRunnerSpecExample(t *testing.T) {
	r := Run(load(t, "../parser/testdata/appendix/notes.act"))
	if r.Passed != 3 || r.Failed != 0 {
		t.Fatalf("report = %+v, first error %v", r, r.Results[0].Err)
	}
}

func TestNotMocked(t *testing.T) {
	r := Run(src(t, `action "fetch" { description = "d", output = any, do { GET("https://example.com/x") } }
test "unmocked get" { expect fetch() == null }`))
	e := r.Results[0].Err
	if r.Failed != 1 || e == nil || e.Code != "not_mocked" {
		t.Fatalf("got %+v err %v", r, e)
	}
	if !strings.Contains(e.Fix, `add: mock GET "example.com/x" = `) {
		t.Errorf("fix = %q", e.Fix)
	}
}

func TestExpectMessage(t *testing.T) {
	r := Run(src(t, "test \"wrong sum\" {\n  expect 1 + 1 == 3\n}\ntest \"right sum\" {\n  expect 1 + 1 == 2\n}\n"))
	if r.Passed != 1 || r.Failed != 1 {
		t.Fatalf("report = %+v", r)
	}
	e := r.Results[0].Err
	if e == nil || e.Code != "expect_failed" || e.Message != "expect 1 + 1 == 3 (left: 2, right: 3)" || e.Where != "t.act:2:3" {
		t.Fatalf("err = %+v", e)
	}
}

func TestExpectFails(t *testing.T) {
	wantAll(t, `action "boom" { description = "d", output = any, do { FAIL("bad_input", "m") } }
action "fine" { description = "d", output = any, do { 1 } }
test "right code" { expect boom() fails "bad_input" }
test "wrong code" { expect boom() fails "other_code" }
test "no error" { expect fine() fails "bad_input" }
test "false" { expect false }
test "not a bool" { expect 1 }`, map[string]string{
		"right code": "",
		"wrong code": `want the error "other_code", got "bad_input"`,
		"no error":   `want the error "bad_input", got no error: 1`,
		"false":      "expect_failed",
		"not a bool": "type_error",
	})
}

func TestMockFail(t *testing.T) {
	p := src(t, `action "send" { description = "d", output = any, do { POST("https://x.com/a", {a: 1}).retry(2, safe) } }
test "timeout is retried" {
  mock POST "x.com/*" fails "timeout"
  expect send() == null
}`)
	res, h := runTest(p, p.Tests[0])
	if res.OK || res.Err == nil || res.Err.Code != "timeout" {
		t.Fatalf("result = %+v", res)
	}
	if len(h.Calls) != 3 {
		t.Fatalf("calls = %v, want 3 attempts", h.Calls)
	}
}

func TestMocks(t *testing.T) {
	for _, verb := range []string{"GET", "HEAD", "OPTIONS", "DELETE", "POST", "PUT", "PATCH"} {
		t.Run(verb, func(t *testing.T) {
			wantAll(t, `action "a" { description = "d", output = any, do { `+verb+`("https://x.com/i") } }
test "passes" {
  mock `+verb+` "x.com/*" = {ok: true}
  expect a().get("ok") == true
}
test "fails" {
  mock `+verb+` "x.com/i" fails "http_error"
  expect a() fails "http_error"
}
test "another verb is not mocked" {
  mock `+map[bool]string{true: "GET", false: "POST"}[verb == "POST"]+` "x.com/*" = 1
  expect a() == 1
}`, map[string]string{"passes": "", "fails": "", "another verb is not mocked": "not_mocked"})
		})
	}
	wantAll(t, `action "when_" { description = "d", output = str, do { NOW() } }
action "id" { description = "d", input { n: int "n" }, output = str, do { UUID() } }
test "now" {
  mock NOW = "2026-01-01T09:00:00Z"
  expect when_() == "2026-01-01T09:00:00Z"
}
test "now fails" {
  mock NOW fails "no_clock"
  expect when_() fails "no_clock"
}
test "now unmocked" { expect when_() == "" }
test "uuid in item order" {
  mock UUID = ["a", "b", "c", "d", "e", "f", "g", "h"]
  expect range(8).map(id(n: _)) == ["a", "b", "c", "d", "e", "f", "g", "h"]
}
test "uuid cycles" {
  mock UUID = ["a", "b"]
  expect range(3).map(id(n: _)) == ["a", "b", "a"]
}
test "uuid fails" {
  mock UUID fails "no_ids"
  expect id(n: 1) fails "no_ids"
}
test "uuid unmocked" { expect id(n: 1) == "" }`, map[string]string{
		"now": "", "now fails": "", "now unmocked": `add: mock NOW = `,
		"uuid in item order": "", "uuid cycles": "", "uuid fails": "", "uuid unmocked": `add: mock UUID = `,
	})
}

func TestMockSecretsAndSettings(t *testing.T) {
	wantAll(t, `secret KEY
setting SKU
setting N = 1
setting WAIT = 1s
action "a" { description = "d", input { send: bool "s" }, output = any, do { then(input.send.when(_, GET("https://x.com/i").auth(KEY), else: "skipped")) } }
action "conf" { description = "d", output = any, do { [SKU, N, WAIT] } }
test "secret mocked" {
  mock secret KEY = "t"
  mock GET "x.com/*" = "got"
  expect a(send: true) == "got"
}
test "secret not needed" { expect a(send: false) == "skipped" }
test "secret missing when its step runs" {
  mock GET "x.com/*" = "got"
  expect a(send: true) == "got"
}
test "settings mocked" {
  mock setting SKU = "s-2"
  mock setting N = "5"
  mock setting WAIT = 2s
  expect conf() == ["s-2", 5, 2s]
}
test "setting missing" { expect conf() == 1 }
test "bad setting" {
  mock setting N = "many"
  expect conf() == 1
}`, map[string]string{
		"secret mocked": "", "secret not needed": "", "secret missing when its step runs": `add: mock secret KEY = `,
		"settings mocked": "", "setting missing": `add: mock setting SKU = `, "bad setting": "validation_error",
	})
}

// Mocks count wherever they stand in the test, and their values are computed once.
func TestMocksApplyFirst(t *testing.T) {
	wantAll(t, `action "a" { description = "d", output = any, do { [GET("https://x.com/i"), GET("https://x.com/i")] } }
test "late mocks" {
  expect a() == [{at: "2026-01-01T09:00:00Z"}, {at: "2026-01-01T09:00:00Z"}]
  mock GET "x.com/*" = {at: NOW()}
  mock NOW = "2026-01-01T09:00:00Z"
}`, map[string]string{"late mocks": ""})
}

// A test's secrets are literals in the file and no environment is read, so nothing is scrubbed: a mock like "t"
// would otherwise turn every t of a message into ***.
func TestMockedSecretsAreNotScrubbed(t *testing.T) {
	wantAll(t, `secret KEY
action "a" { description = "d", output = any, do { GET("https://x.com/i").auth(KEY) } }
action "why" { description = "d", output = str, do { GET("https://x.com/i").auth(KEY).catch(_.message) } }
test "failure message" {
  mock secret KEY = "t"
  mock GET "x.com/*" = "sent t"
  expect a() == "no"
}
test "inside catch" {
  mock secret KEY = "t"
  mock GET "x.com/*" fails "http_error"
  expect why() == "the mock of GET failed"
}`, map[string]string{
		"failure message": `expect a() == "no" (left: "sent t", right: "no")`,
		"inside catch":    "",
	})
}

// Ported from TestUsedFilesTestsRun: the tests of a used file are ignored, with a warning (design 5.6).
func TestUsedFilesTestsAreIgnored(t *testing.T) {
	dir := t.TempDir()
	lib := "action \"one\" { description = \"d\", output = int, do { 1 } }\ntest \"lib test\" { expect one() == 2 }\n"
	if err := os.WriteFile(filepath.Join(dir, "lib.act"), []byte(lib), 0o644); err != nil {
		t.Fatal(err)
	}
	main := filepath.Join(dir, "main.act")
	if err := os.WriteFile(main, []byte("use \"lib.act\"\ntest \"own test\" { expect one() == 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := load(t, main)
	r := Run(p)
	if r.Passed != 1 || r.Failed != 0 || len(r.Results) != 1 || len(p.Warnings) != 1 {
		t.Fatalf("report = %+v, warnings %v", r, p.Warnings)
	}
}

// The store of a test is in memory, seeded by mock KV, and locks like the file store.
func TestStore(t *testing.T) {
	wantAll(t, `script "add" { input { n: int }, do { KV("items", []).append(input.n).SAVE("items") } }
action "count" { description = "d", output = any, do { KV("items", []).len() } }
action "many" { description = "d", output = any, do { KV("items", []).tap(range(20).map(add(n: _))).then(KV("items")).SAVE("items").len() } }
test "first writes" {
  expect count() == 0
  call add(n: 1)
  expect count() == 1
}
test "second sees nothing" { expect count() == 0 }
test "seeded" {
  mock KV "items" = [1, 2]
  expect count() == 2
}
test "seed fails" {
  mock KV "items" fails "store_down"
  expect count() fails "store_down"
}
test "no lost update" { expect many() == 20 }`, map[string]string{
		"first writes": "", "second sees nothing": "", "seeded": "", "seed fails": "", "no lost update": "",
	})
}

func TestMockRun(t *testing.T) {
	wantAll(t, `action "py" { description = "d", output = any, do { RUN("python", ["a.py"]) } }
action "rows" { description = "d", output = any, do { RUN("python", ["a.py"]).json() } }
test "text" {
  mock RUN "python" = "out"
  expect py() == "out"
}
test "a value arrives as JSON text" {
  mock RUN "python" = [{n: 1}]
  expect py() == "[\{\"n\":1}]"
  expect rows().get("0.n") == 1
}
test "failure" {
  mock RUN "python" fails "run_failed"
  expect py() fails "run_failed"
}
test "another program" {
  mock RUN "ruby" = "out"
  expect py() == "out"
}`, map[string]string{"text": "", "a value arrives as JSON text": "", "failure": "",
		"another program": `add: mock RUN "python" = `})
}

// A mock names a program the way allow does, so a path or an extension does not matter.
func TestRunMockMatchesLikePerms(t *testing.T) {
	h := newMockHost(".")
	h.mocks = []mock{{target: "RUN", pattern: "python", val: "ok"}}
	cmds := []string{"python", "/usr/bin/python", `C:\py\python`}
	if runtime.GOOS == "windows" {
		cmds = append(cmds, `C:\py\PYTHON.EXE`)
	}
	for _, c := range cmds {
		if _, err := h.Run(context.Background(), host.RunRequest{Cmd: c}); err != nil {
			t.Errorf("%s: %v", c, err)
		}
	}
}

// Ported from TestFixtureRead and TestMocksFile: a test never touches the real disk.
func TestMockReadWrite(t *testing.T) {
	wantAll(t, `action "rows" { description = "d", output = str, do { READ("./fixtures/a.csv") } }
action "save" { description = "d", input { text: str "t" }, output = str, do { WRITE("o.txt", input.text) } }
action "back" { description = "d", output = str, do { READ("./o.txt") } }
test "mocked file" {
  mock READ "fixtures/a.csv" = "mocked"
  expect rows() == "mocked"
}
test "unmocked read" { expect rows() == "" }
test "what was written is read back" {
  mock WRITE "o.txt"
  expect save(text: "kept") == "kept"
  expect back() == "kept"
}
test "written beats mocked" {
  mock READ "o.txt" = "old"
  mock WRITE "./o.txt"
  expect back() == "old"
  call save(text: "new")
  expect back() == "new"
}
test "each test starts clean" { expect back() == "" }
test "unmocked write" { expect save(text: "x") == "x" }
test "write fails" {
  mock WRITE "o.txt" fails "disk_full"
  expect save(text: "x") fails "disk_full"
}
test "read fails" {
  mock READ "fixtures/a.csv" fails "not_found"
  expect rows() fails "not_found"
}
test "read mock must be text" {
  mock READ "fixtures/a.csv" = 1
  expect rows() == ""
}`, map[string]string{
		"mocked file": "", "unmocked read": `add: mock READ "`, "what was written is read back": "",
		"written beats mocked": "", "each test starts clean": `add: mock READ "`,
		"unmocked write": `add: mock WRITE "`, "write fails": "", "read fails": "", "read mock must be text": "type_error",
	})
}

func TestMockLLM(t *testing.T) {
	wantAll(t, `type Row = {n: int}
action "plain" { description = "d", output = str, do { LLM("x") } }
action "row" { description = "d", output = Row, do { LLM("x") } }
action "rows" { description = "d", output = list<Row>, do { LLM("x") } }
action "word" { description = "d", output = "a" | "b", do { LLM("x") } }
test "text" {
  mock LLM = "[1]"
  expect plain() == "[1]"
}
test "record" {
  mock LLM = {n: 1}
  expect row() == {n: 1}
}
test "list" {
  mock LLM = [{n: 1}]
  expect rows() == [{n: 1}]
}
test "word" {
  mock LLM = "b"
  expect word() == "b"
}
test "failure" {
  mock LLM fails "llm_error"
  expect plain() fails "llm_error"
}
test "unmocked" { expect plain() == "" }`, map[string]string{
		"text": "", "record": "", "list": "", "word": "", "failure": "", "unmocked": `add: mock LLM = `,
	})
}

func TestMockTool(t *testing.T) {
	wantAll(t, `mcp "files" { stdio = "some-server" }
action "read" { description = "d", output = any, do { TOOL("files/read", {}) } }
test "text stays text" {
  mock TOOL "files/read" = "[1]"
  expect read() == "[1]"
}
test "a record is structured content" {
  mock TOOL "files/*" = {n: 1}
  expect read().get("n") == 1
}
test "failure" {
  mock TOOL "files/read" fails "mcp_error"
  expect read() fails "mcp_error"
}
test "unmocked" { expect read() == "" }`, map[string]string{
		"text stays text": "", "a record is structured content": "", "failure": "", "unmocked": `add: mock TOOL "files/read" = `,
	})
}

func TestMockLLMNeedsNoVendorKey(t *testing.T) {
	const decls = `secret GROQ_KEY
llm "groq" { base = "https://h/v1", auth = GROQ_KEY }
llm "open" { base = "https://h/v1" }
script "s" { input { m: str }, do { LLM("p").model(input.m) } }
`
	text := decls
	for name, model := range map[string]string{"claude": "m", "openai": "openai/m", "gemini": "gemini/m", "ollama": "ollama/m", "no auth": "open/m"} {
		text += `test "` + name + `" { mock LLM = "ok", expect s(m: "` + model + `") == "ok" }` + "\n"
	}
	text += `test "block key" { mock LLM = "ok", mock secret GROQ_KEY = "test", expect s(m: "groq/m") == "ok" }` + "\n"
	text += `test "block key missing" { mock LLM = "ok", expect s(m: "groq/m") == "ok" }` + "\n"
	t.Setenv("GROQ_KEY", "")
	os.Unsetenv("GROQ_KEY")
	wantAll(t, text, map[string]string{"claude": "", "openai": "", "gemini": "", "ollama": "", "no auth": "", "block key": "", "block key missing": "mock secret GROQ_KEY"})
}

// A mock matches the address the short form builds.
func TestShortFormMock(t *testing.T) {
	wantAll(t, `
api "a" { base = "https://host/v1" }
action "add" { description = "d", output = any, do { POST("/pages", {}) } }
test "short" {
  mock POST "host/v1/pages" = {id: "p1"}
  expect add().get("id") == "p1"
}
`, map[string]string{"short": ""})
}

func TestShortFormExpectFailsRuns(t *testing.T) {
	for _, apis := range []string{"", `api "a" { base = "https://a.example" }` + "\n" + `api "b" { base = "https://b.example" }` + "\n"} {
		wantAll(t, apis+`test "t" { expect GET("/x") fails "validation_error" }`, map[string]string{"t": ""})
	}
}

// A mock is written as a person reads the path; a value's "/" does not pass for a separator.
func TestMockMatchesWhatIsSent(t *testing.T) {
	wantAll(t, `
api "a" { base = "https://host/v1" }
action "one" { description = "d", input { id: str "i" }, output = any, do { GET("/items/{input.id}") } }
test "plain id" {
  mock GET "host/v1/items/a1" = {ok: 1}
  expect one(id: "a1") == {ok: 1}
}
test "space and hebrew" {
  mock GET "host/v1/items/a b שלום?" = {ok: 1}
  expect one(id: "a b שלום?") == {ok: 1}
}
test "as sent" {
  mock GET "host/v1/items/a%20b" = {ok: 1}
  expect one(id: "a b") == {ok: 1}
}
test "star" {
  mock GET "host/v1/items/*" = {ok: 1}
  expect one(id: "x/y") == {ok: 1}
}
test "slash" {
  mock GET "host/v1/items/x%2Fy" = {ok: 1}
  expect one(id: "x/y") == {ok: 1}
}
test "slash is not a separator" {
  mock GET "host/v1/items/x/y" = {ok: 1}
  expect one(id: "x/y") == {ok: 1}
}
`, map[string]string{"plain id": "", "space and hebrew": "", "as sent": "", "star": "", "slash": "", "slash is not a separator": "not_mocked"})
}

func TestMockHexCaseDoesNotMatter(t *testing.T) {
	wantAll(t, `
api "a" { base = "https://host/v1" }
action "one" { description = "d", input { id: str "i" }, output = any, do { GET("/items/{input.id}") } }
test "lower" {
  mock GET "host/v1/items/x%2fy" = {ok: 1}
  expect one(id: "x/y") == {ok: 1}
}
`, map[string]string{"lower": ""})
}

func TestMockCaller(t *testing.T) {
	wantAll(t, `action "who" { description = "d", output = str, do { caller } }
test "no mock" { expect who() == "local" }
test "mocked" { mock caller = "dana", expect who() == "dana", expect caller == "dana" }
test "seen by other mocks" { mock KV "k" = caller, mock caller = "dana", expect KV("k", "") == "dana" }
test "not text" { mock caller = 3, expect who() == "3" }
test "fails" { mock caller fails "x", expect who() == "local" }
`, map[string]string{"no mock": "", "mocked": "", "seen by other mocks": "",
		"not text": "type_error: mock caller needs text", "fails": "type_error: mock caller needs text"})
}
