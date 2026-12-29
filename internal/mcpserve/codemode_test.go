package mcpserve

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/toxice/ostio-cli/internal/steps"
)

const cmSrc = `server "notes" {
  description = "Notes"
  codemode = true
}

secret API_TOKEN
setting REGION = "eu-1"
type Row = {a: int}

action "add_note" {
  description = "Add a note."
  input { title: str "Note title" }
  output { id: str }
  do { GET("https://api.test/{input.title}") }
}

action "double" {
  description = "Double it."
  input { x: int "A number" }
  output = int
  do { input.x.then(_ * 2) }
}

action "slow" {
  description = "Never answers."
  output = any
  do { GET("https://api.test/slow") }
}

action "leak" {
  description = "Returns what a program printed."
  output = str
  do { RUN("printenv") }
}

action "leak_error" {
  description = "Fails with a secret in the message."
  output = str
  do { RUN("printenv").then(FAIL("leaked", _)) }
}

script "hidden" {
  output = int
  do { 1 }
}

hook "guard_shell" {
  on = before_tool
  match = "Bash"
  do { DENY("no") }
}
`

func callScript(t *testing.T, cs *mcp.ClientSession, src string) *mcp.CallToolResult {
	t.Helper()
	return callTool(t, cs, "run_script", map[string]any{"code": src})
}

func result(res *mcp.CallToolResult) string {
	b, _ := json.Marshal(res.StructuredContent)
	return string(b)
}

func TestCodeModeCallsActions(t *testing.T) {
	cs, _ := newClient(t, cmSrc)
	desc := tools(t, cs)["run_script"].Description
	for _, want := range []string{`double(x: int) -> int  // Double it.`, "add_note(title: str) -> {id: str}", "do body"} {
		if !strings.Contains(desc, want) {
			t.Errorf("run_script description lacks %q:\n%s", want, desc)
		}
	}
	res := callScript(t, cs, `[1, 2].map([double(x: _), add_note(title: "n").get("id")])`)
	if res.IsError || result(res) != `{"result":[[2,"p1"],[4,"p1"]]}` {
		t.Fatalf("res: %v %s %s", res.IsError, result(res), text(res))
	}
	// v2.1 uniform .field and (expr).step() in Code Mode
	res = callScript(t, cs, `[1, 2].map([double(x: _), add_note(title: "n").id, (_ + 10).text()])`)
	if res.IsError || result(res) != `{"result":[[2,"p1","11"],[4,"p1","12"]]}` {
		t.Fatalf("v2.1 res: %v %s %s", res.IsError, result(res), text(res))
	}
}

// The example of design 5.14.
func TestCodeModeDesignExample(t *testing.T) {
	cs, _ := newClient(t, `server "s" {
  description = "S"
  codemode = true
}
type File = {path: str, lines: int}
action "list_files" {
  description = "List files."
  input { dir: str "Folder" }
  output = list<str>
  do { ["a.go", "long_name.go", "read.md", "bb.go"] }
}
action "summarize_files" {
  description = "Count lines."
  input { paths: list<str> "Files" }
  output = list<File>
  do { input.paths.map({path: _, lines: _.len().then(_ * 100)}) }
}
`)
	res := callScript(t, cs, `list_files(dir: "src")
  .filter(_.ends_with(".go"))
  .then(summarize_files(paths: _))
  .filter(_.lines > 300)
  .sort_by(_.lines).reverse().take(5)`)
	want := `{"result":[{"lines":1200,"path":"long_name.go"},{"lines":500,"path":"bb.go"},{"lines":400,"path":"a.go"}]}`
	if res.IsError || result(res) != want {
		t.Fatalf("res: %v %s %s", res.IsError, result(res), text(res))
	}
}

func TestCodeModeRejectsDeclarations(t *testing.T) {
	cs, _ := newClient(t, cmSrc)
	for _, src := range []string{
		"script \"f\" { do { 1 } }\nf()", "type T = {a: int}\n1", "use \"./x.act\"\n1",
		"  // a comment\naction \"a\" { do { 1 } }", "secret X\n1", "server \"x\" {}",
	} {
		res := callScript(t, cs, src)
		if !res.IsError || !strings.Contains(text(res), "statements only") {
			t.Errorf("%q: %v %s", src, res.IsError, text(res))
		}
	}
}

func TestCodeModeScriptsAreHidden(t *testing.T) {
	cs, _ := newClient(t, cmSrc)
	for _, src := range []string{
		`hidden()`, `guard_shell(tool: "Bash")`, `[1].map(hidden())`,
		`add_note(title: "a").catch(hidden())`,
	} {
		res := callScript(t, cs, src)
		if !res.IsError || !strings.Contains(text(res), "permission_denied") {
			t.Errorf("%q: %v %s", src, res.IsError, text(res))
		}
	}
	// Calls inside string interpolation are refused even earlier at parse time (pure expressions only).
	if res := callScript(t, cs, `[1].then("{_.hidden()}")`); !res.IsError || !strings.Contains(text(res), "parse_error") {
		t.Errorf("interp script call: %v %s", res.IsError, text(res))
	}
	if res := callScript(t, cs, `2.as(k).then(double(x: k))`); res.IsError {
		t.Errorf("own names and actions must work: %s", text(res))
	}
}

// Every effect and decision step is refused before anything runs, wherever it hides.
func TestCodeModeRefusesEverySteps(t *testing.T) {
	cs, h := newClient(t, cmSrc)
	for _, name := range steps.Names(steps.Effect, steps.Decision) {
		for _, src := range []string{
			name + `("a", "b")`,
			`add_note(title: "a").then(` + name + `("a"))`,
			`[].map(` + name + `("a"))`,
			`1.when(_ > 5, ` + name + `("a"), else: 1)`,
			`add_note(title: "a").catch(` + name + `("a"))`,
			`{k: [` + name + `("a")]}`,
		} {
			res := callScript(t, cs, src)
			if !res.IsError || !strings.Contains(text(res), "permission_denied") || !strings.Contains(text(res), name) {
				t.Errorf("%q: %v %s", src, res.IsError, text(res))
			}
		}
	}
	for _, src := range []string{`add_note(title: "a").then("{_.NOW()}")`, `add_note(title: "a").then("x {_.UUID()}")`} {
		if res := callScript(t, cs, src); !res.IsError || !strings.Contains(text(res), "parse_error") {
			t.Errorf("%q: %v %s", src, res.IsError, text(res))
		}
	}
	if n := h.calls.Load(); n != 0 {
		t.Errorf("%d outside calls were made by refused scripts", n)
	}
}

func TestCodeModeRefusesNamesAndOptions(t *testing.T) {
	cs, h := newClient(t, cmSrc)
	for src, code := range map[string]string{
		`API_TOKEN`:                                        "unknown_name",
		`REGION`:                                           "unknown_name",
		`add_note(title: API_TOKEN)`:                       "unknown_name",
		`add_note(title: "{API_TOKEN}")`:                   "unknown_name",
		`add_note(title: "a").then("{REGION}")`:            "unknown_name",
		`add_note(title: "a").catch(API_TOKEN)`:            "unknown_name",
		`[1].map(_ + API_TOKEN.len())`:                     "unknown_name",
		`add_note(title: "a").auth(API_TOKEN)`:             "unknown_name",
		`add_note(title: "a").header("x", "y")`:            "bad_option",
		`add_note(title: "a").query({a: 1})`:               "bad_option",
		`[1].map(_).auth("x")`:                             "bad_option",
		`[1].take(1).catch(2)`:                             "bad_option",
		`1.check(Row).env({a: "b"})`:                       "bad_option",
		`input.API_TOKEN.then(add_note(title: _.text()))`:  "",
		`"x".then("{_}").as(x).then(x).contains("s3cr3t")`: "",
	} {
		res := callScript(t, cs, src)
		if code == "" {
			if strings.Contains(text(res), "s3cr3t-token") {
				t.Errorf("%q: %s", src, text(res))
			}
			continue
		}
		if !res.IsError || !strings.Contains(text(res), code) || strings.Contains(text(res), "s3cr3t-token") {
			t.Errorf("%q: want %s, got %v %s", src, code, res.IsError, text(res))
		}
	}
	if n := h.calls.Load(); n != 1 { // only the input.API_TOKEN line, whose value is null
		t.Errorf("%d outside calls", n)
	}
}

// A script must see what an MCP client sees: else it could split a secret up and carry it past the scrubber.
func TestCodeModeSeesOnlyScrubbedValues(t *testing.T) {
	cs, _ := newClient(t, cmSrc)
	for _, src := range []string{
		`leak().split("").join("-")`,
		`[1].map(leak()).map(_.split("").join("-"))`,
		`add_note(title: "a").then(leak()).replace("s", "s ")`,
		`leak_error().catch(_.message.split("").join("-"))`,
		`leak_error()`,
		`leak().contains("s3cr3t")`,
	} {
		res := callScript(t, cs, src)
		if s := text(res); strings.Contains(s, "s-3-c") || strings.Contains(s, "s 3cr") || strings.Contains(s, "s3cr3t") || strings.Contains(s, ":true") {
			t.Errorf("%q leaked: %s", src, s)
		}
	}
}

func TestCodeModeTimeout(t *testing.T) {
	old := scriptTimeout
	scriptTimeout = 20 * time.Millisecond
	defer func() { scriptTimeout = old }()
	cs, _ := newClient(t, cmSrc)
	for _, src := range []string{`slow()`, `slow().catch("swallowed")`, `[1, 2, 3].map(slow()).catch("swallowed")`} {
		res := callScript(t, cs, src)
		if !res.IsError || !strings.Contains(text(res), "timeout") {
			t.Fatalf("%s: %v %s", src, res.IsError, text(res))
		}
	}
	if r := callScript(t, cs, "1"); r.IsError {
		t.Fatalf("server died: %s", text(r))
	}
}

func TestCodeModeRejectsAllow(t *testing.T) {
	cs, _ := newClient(t, cmSrc)
	res := callScript(t, cs, "allow { net = [\"evil.com\"] }\n1")
	if !res.IsError || !strings.Contains(text(res), "permission_denied") || !strings.Contains(text(res), "scripts in Code Mode can only call this server's actions") {
		t.Fatalf("res: %v %s", res.IsError, text(res))
	}
}

func TestCodeModeNoDirectIO(t *testing.T) {
	cs, h := newClient(t, cmSrc)
	res := callScript(t, cs, `GET("https://api.test/x")`)
	if !res.IsError || !strings.Contains(text(res), "permission_denied") || h.calls.Load() != 0 {
		t.Fatalf("res: %v %s", res.IsError, text(res))
	}
}

func TestCodeModeResultCap(t *testing.T) {
	cs, _ := newClient(t, cmSrc)
	res := callScript(t, cs, `"x"`+strings.Repeat(`.then("{_}{_}")`, 20))
	if !res.IsError || !strings.Contains(text(res), "too_large") {
		t.Fatalf("res: %v %.200s", res.IsError, text(res))
	}
}

func TestCodeModeOffByDefault(t *testing.T) {
	cs, _ := newClient(t, notesSrc)
	if tools(t, cs)["run_script"] != nil {
		t.Fatal("run_script without codemode")
	}
}

func TestCodeModeEnvIsRefused(t *testing.T) {
	cs, _ := newClient(t, cmSrc)
	for _, src := range []string{`env("API_TOKEN")`, `[1].map(env("API_TOKEN", "d"))`} {
		res := callScript(t, cs, src)
		if !res.IsError || !strings.Contains(text(res), "permission_denied") || !strings.Contains(text(res), "action arguments") || strings.Contains(text(res), "s3cr3t-token") {
			t.Fatalf("%s: %v %s", src, res.IsError, text(res))
		}
	}
}

func TestCodeModeSourceLimits(t *testing.T) {
	cs, _ := newClient(t, cmSrc)
	res := callScript(t, cs, `"`+strings.Repeat("a", 1<<20)+`"`)
	if !res.IsError || !strings.Contains(text(res), "too_large") || !strings.Contains(text(res), "script is larger") {
		t.Fatalf("big source: %v %.200s", res.IsError, text(res))
	}
	for name, src := range map[string]string{
		"lists":  strings.Repeat("[", 100000) + "1" + strings.Repeat("]", 100000),
		"chains": strings.Repeat("1.then(", 10000) + "1" + strings.Repeat(")", 10000),
		"sum":    "1.then(1" + strings.Repeat("+1", 500000) + ")",
		"or":     "1.then(true" + strings.Repeat(" or true", 130000) + ")",
	} {
		res = callScript(t, cs, src)
		if !res.IsError || !strings.Contains(text(res), "parse_error") {
			t.Fatalf("deep %s: %v %.200s", name, res.IsError, text(res))
		}
	}
	for _, src := range []string{`range(1000000000)`, `range(1000).map(range(1000).map(range(1000)))`} {
		if res = callScript(t, cs, src); !res.IsError || !strings.Contains(text(res), "loop_limit") {
			t.Fatalf("%s: %v %.200s", src, res.IsError, text(res))
		}
	}
	if res = callScript(t, cs, "double(x: 2)"); res.IsError {
		t.Fatalf("after limits: %s", text(res))
	}
}

func TestCodeModeSharedValueIsTooLarge(t *testing.T) {
	cs, _ := newClient(t, cmSrc)
	start := time.Now()
	res := callScript(t, cs, `"[1]".json()`+strings.Repeat(`.then([_, _])`, 30))
	// generous: -race slows the 10 MB write ~10x; the bug this guards was a multi-minute hang
	if !res.IsError || !strings.Contains(text(res), "too_large") || time.Since(start) > 30*time.Second {
		t.Fatalf("%v %.200s after %v", res.IsError, text(res), time.Since(start))
	}
}

func TestCodeModeRejectsLLMBlock(t *testing.T) {
	if err := wholeBlock(`llm "x" { base = "https://h" }`); err == nil || !strings.Contains(err.Message, "llm block") {
		t.Fatalf("got %v", err)
	}
}
