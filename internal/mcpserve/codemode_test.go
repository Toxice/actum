package mcpserve

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const cmSrc = `server notes "Notes" codemode

action add_note(title: str "Note title") -> {id: str}
  "Add a note."
  allow net "api.test"
{ return {id: http.get("https://api.test/" + title).id} }

action double(x: int) -> int
  "Double it."
{ return x * 2 }

action each(xs: list<str>, f: any) -> any
  "Maps f over xs."
  allow net "api.test"
{ return xs.map(f) }

fn hidden(x: int) -> int { return x }

let LIMIT = 5
`

func callScript(t *testing.T, cs *mcp.ClientSession, src string) *mcp.CallToolResult {
	t.Helper()
	return callTool(t, cs, "run_script", map[string]any{"source": src})
}

func TestCodeModeCallsActions(t *testing.T) {
	cs, _ := newClient(t, cmSrc)
	tools, _ := cs.ListTools(context.Background(), nil)
	var desc string
	for _, tl := range tools.Tools {
		if tl.Name == "run_script" {
			desc = tl.Description
		}
	}
	if !strings.Contains(desc, "double(x: int) -> int  // Double it.") || !strings.Contains(desc, "add_note(title: str)") {
		t.Errorf("run_script description lacks the signatures:\n%s", desc)
	}
	res := callScript(t, cs, "return par([1, 2], (x) => [double(x), add_note(\"n\").id])\n")
	var got struct{ Result [][]any }
	b, _ := json.Marshal(res.StructuredContent)
	json.Unmarshal(b, &got)
	if res.IsError || len(got.Result) != 2 || got.Result[0][0] != float64(2) || got.Result[1][0] != float64(4) || got.Result[1][1] != "p1" {
		t.Fatalf("res: %v %s %s", res.IsError, b, text(res))
	}
}

func TestCodeModeLambdaCannotBorrowActionPerms(t *testing.T) {
	cs, _ := newClient(t, cmSrc)
	res := callScript(t, cs, "return each([\"a\"], (u) => http.get(\"https://api.test/boom\"))\n")
	if !res.IsError || !strings.Contains(text(res), "type_error") || strings.Contains(text(res), "internal_error") {
		t.Fatalf("res: %v %s", res.IsError, text(res))
	}
}

func TestCodeModeRejectsDeclarations(t *testing.T) {
	cs, _ := newClient(t, cmSrc)
	for _, src := range []string{"fn f() -> int { return 1 }\nreturn f()\n", "type T = {a: int}\nreturn 1\n", "use \"./x.act\"\nreturn 1\n"} {
		res := callScript(t, cs, src)
		if !res.IsError || !strings.Contains(text(res), "statements only") {
			t.Errorf("%q: %v %s", src, res.IsError, text(res))
		}
	}
}

func TestCodeModeHidesPrivateFnsAndConsts(t *testing.T) {
	cs, _ := newClient(t, cmSrc)
	for _, src := range []string{"return hidden(1)\n", "return LIMIT\n"} {
		res := callScript(t, cs, src)
		if !res.IsError || !strings.Contains(text(res), "unknown_name") {
			t.Errorf("%q: %v %s", src, res.IsError, text(res))
		}
	}
	if res := callScript(t, cs, "let k = 2\nreturn double(k)\n"); res.IsError {
		t.Errorf("own lets and actions must work: %s", text(res))
	}
}

func TestCodeModeTimeout(t *testing.T) {
	old := scriptTimeout
	scriptTimeout = 20 * time.Millisecond
	defer func() { scriptTimeout = old }()
	cs, _ := newClient(t, cmSrc)
	res := callScript(t, cs, "while true { }\n")
	if !res.IsError || !strings.Contains(text(res), "timeout") {
		t.Fatalf("res: %v %s", res.IsError, text(res))
	}
	if r := callScript(t, cs, "return 1\n"); r.IsError {
		t.Fatalf("server died: %s", text(r))
	}
}

func TestCodeModeRejectsAllow(t *testing.T) {
	cs, _ := newClient(t, cmSrc)
	res := callScript(t, cs, "allow net \"evil.com\"\nreturn 1\n")
	if !res.IsError || !strings.Contains(text(res), "permission_denied") || !strings.Contains(text(res), "scripts in Code Mode can only call this server's actions") {
		t.Fatalf("res: %v %s", res.IsError, text(res))
	}
}

func TestCodeModeNoDirectIO(t *testing.T) {
	cs, _ := newClient(t, cmSrc)
	res := callScript(t, cs, "return http.get(\"https://api.test/x\")\n")
	if !res.IsError || !strings.Contains(text(res), "permission_denied") {
		t.Fatalf("res: %v %s", res.IsError, text(res))
	}
}

func TestCodeModeResultCap(t *testing.T) {
	cs, _ := newClient(t, cmSrc)
	res := callScript(t, cs, "let s = \"x\"\nfor i in [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20] { s = s + s }\nreturn s\n")
	if !res.IsError || !strings.Contains(text(res), "too_large") {
		t.Fatalf("res: %v %.200s", res.IsError, text(res))
	}
}

func TestCodeModeOffByDefault(t *testing.T) {
	cs, _ := newClient(t, notesSrc)
	tools, _ := cs.ListTools(context.Background(), nil)
	for _, tl := range tools.Tools {
		if tl.Name == "run_script" {
			t.Fatal("run_script without codemode")
		}
	}
}

func TestCodeModeCyclicRecordIsACleanError(t *testing.T) {
	cs, _ := newClient(t, cmSrc)
	res := callScript(t, cs, "let a = {who: \"x\"}\na.me = a\nreturn double(x: a)\n")
	if !res.IsError || !strings.Contains(text(res), "contains itself") {
		t.Fatalf("cycle: %v %s", res.IsError, text(res))
	}
	res = callScript(t, cs, "let l = [1]\nl[0] = l\nreturn double(x: l)\n")
	if !res.IsError || !strings.Contains(text(res), "contains itself") {
		t.Fatalf("list cycle: %v %s", res.IsError, text(res))
	}
	if res = callScript(t, cs, "return double(x: 2)\n"); res.IsError { // the server is still up
		t.Fatalf("after cycle: %s", text(res))
	}
}

func TestCodeModeEnvIsRefused(t *testing.T) {
	cs, _ := newClient(t, cmSrc)
	res := callScript(t, cs, "return env(\"API_TOKEN\")\n")
	if !res.IsError || !strings.Contains(text(res), "permission_denied") || !strings.Contains(text(res), "action arguments") || strings.Contains(text(res), "s3cr3t-token") {
		t.Fatalf("env: %v %s", res.IsError, text(res))
	}
	res = callScript(t, cs, "return par([1], (x) => env(\"API_TOKEN\", \"d\"))\n")
	if !res.IsError || strings.Contains(text(res), "s3cr3t-token") {
		t.Fatalf("env in lambda: %v %s", res.IsError, text(res))
	}
}

func TestCodeModeSourceLimits(t *testing.T) {
	cs, _ := newClient(t, cmSrc)
	res := callScript(t, cs, "let s = \""+strings.Repeat("a", 1<<20)+"\"\nreturn 1\n")
	if !res.IsError || !strings.Contains(text(res), "too_large") || !strings.Contains(text(res), "script is larger") {
		t.Fatalf("big source: %v %.200s", res.IsError, text(res))
	}
	res = callScript(t, cs, "return "+strings.Repeat("[", 100000)+"1"+strings.Repeat("]", 100000)+"\n")
	if !res.IsError || !strings.Contains(text(res), "parse_error") {
		t.Fatalf("deep source: %v %.200s", res.IsError, text(res))
	}
	if res = callScript(t, cs, "return double(x: 2)\n"); res.IsError {
		t.Fatalf("after limits: %s", text(res))
	}
}

func TestCodeModeSharedValueIsTooLarge(t *testing.T) {
	cs, _ := newClient(t, cmSrc)
	start := time.Now()
	res := callScript(t, cs, "let a = json.parse(\"[1]\")\nlet i = 0\nwhile i < 30 {\n  a = [a, a]\n  i = i + 1\n}\nreturn a\n")
	// generous: -race slows the 10 MB write ~10x; the bug this guards was a multi-minute hang
	if !res.IsError || !strings.Contains(text(res), "too_large") || time.Since(start) > 30*time.Second {
		t.Fatalf("%v %.200s after %v", res.IsError, text(res), time.Since(start))
	}
}
