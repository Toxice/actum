package mcpserve

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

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
	res := callScript(t, cs, "let rs = par([1, 2, 3], (x) => double(x))\nreturn {rs: rs, id: add_note(\"a\").id}\n")
	b, _ := json.Marshal(res.StructuredContent)
	if res.IsError || string(b) != `{"result":{"id":"p1","rs":[2,4,6]}}` && string(b) != `{"result":{"rs":[2,4,6],"id":"p1"}}` {
		t.Fatalf("res: %v %s %s", res.IsError, b, text(res))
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
