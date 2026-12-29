package interp

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/toxice/ostio-cli/internal/value"
)

const guardHeader = `mcp "files" { stdio = "files-server" }
action "del" {
  description = "d"
  input { path: str "p" }
  output = any
  do { TOOL("files/delete_file", {path: input.path}) }
}
`

func guardHook(name, attrs, body string) string {
	return "hook \"" + name + "\" {\n  description = \"d\"\n  " + attrs + "\n  do { " + body + " }\n}\n"
}

const beforeDelete = `on = before_tool
  match = "files/delete.*"`

func TestHookGuardsTool(t *testing.T) {
	run := func(hooks string) (string, string, string) {
		sent := ""
		h := &mcpHost{call: func(_, tool string, args any) (any, error) {
			if tool == "delete_file" {
				b, _ := value.Marshal(args)
				sent = string(b)
			}
			return "done", nil
		}}
		rt := newRT(t, guardHeader+hooks, h)
		got := call(t, rt, "del", `{"path":"a"}`)
		return got, sent, rt.Log.(*bytes.Buffer).String()
	}
	for _, c := range []struct{ name, hooks, want, sent, log string }{
		{"deny", guardHook("h", beforeDelete, `DENY("no")`), "!hook_denied", "", ""},
		{"confirm", guardHook("h", beforeDelete, `CONFIRM("sure?")`), "!hook_denied", "", ""},
		{"error", guardHook("h", beforeDelete, `input.args.nothing.lower()`), "!hook_denied", "", ""},
		{"error open", guardHook("h", beforeDelete+"\n  fail = open", `input.args.nothing.lower()`), `"done"`, `{"path":"a"}`, ""},
		{"rewrite", guardHook("h", beforeDelete, `REWRITE({path: "b", dry: true})`), `"done"`, `{"path":"b","dry":true}`, ""},
		{"note", guardHook("h", beforeDelete, `NOTE("deleting {input.args.path}")`), `"done"`, `{"path":"a"}`, "deleting a"},
		{"sees tool", guardHook("h", beforeDelete, `input.tool.when(_ == "files/delete_file", DENY("x"))`), "!hook_denied", "", ""},
		{"other tool", guardHook("h", "on = before_tool\n  match = \"files/delete\"", `DENY("x")`), `"done"`, `{"path":"a"}`, ""},
		{"deny after rewrite", guardHook("a", beforeDelete, `REWRITE({path: "/"})`) + guardHook("b", beforeDelete, `input.args.path.when(_ == "/", DENY("root"))`), "!hook_denied", "", ""},
		{"own call", guardHook("h", beforeDelete, `TOOL("files/delete_log", {})`), `"done"`, `{"path":"a"}`, ""},
	} {
		got, sent, log := run(c.hooks)
		if got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
		if sent != c.sent {
			t.Errorf("%s: sent %q, want %q", c.name, sent, c.sent)
		}
		if !strings.Contains(log, c.log) {
			t.Errorf("%s: log %q, want %q", c.name, log, c.log)
		}
	}
}

func TestHookAfterTool(t *testing.T) {
	h := &mcpHost{call: func(string, string, any) (any, error) { return "done", nil }}
	rt := newRT(t, guardHeader+guardHook("h", "on = after_tool\n  match = \"files/.*\"", `input.result.when(_ == "done", DENY("rejected"))`), h)
	_, err := rt.Call(context.Background(), "del", obj(t, `{"path":"a"}`))
	if err == nil || err.Code != "hook_denied" || !strings.Contains(err.Message, "rejected") || h.calls != 1 {
		t.Errorf("err %v, %d calls", err, h.calls)
	}
}

// The same at run time: a hook's permission error never tells to add an allow block.
func TestHookPermissionFix(t *testing.T) {
	rt := newRT(t, "hook \"h\" {\n  description = \"d\"\n  on = before_tool\n  match = \"x\"\n  do { GET(\"https://a.example/x\").then(GET(input.args.url)) }\n}\n",
		&redirHost{loc: "https://evil.example/y"})
	_, err := rt.Call(context.Background(), "h", obj(t, `{"args":{"url":"https://evil.example/"}}`))
	if err == nil || err.Code != "permission_denied" || strings.Contains(err.Fix, "add: allow") || !strings.Contains(err.Fix, "script") {
		t.Errorf("%v (fix: %s)", err, err.Fix)
	}
}
