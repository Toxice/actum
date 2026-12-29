package hook

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/toxice/ostio-cli/internal/host"
	"github.com/toxice/ostio-cli/internal/interp"
	"github.com/toxice/ostio-cli/internal/program"
)

type envHost struct{ host.Host }

func (envHost) Getenv(string) (string, bool) { return "", false }

func load(t *testing.T, src string) *program.Program {
	t.Helper()
	path := filepath.Join(t.TempDir(), "h.act")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	p, errList := program.Load(path)
	if len(errList) > 0 {
		t.Fatalf("load: %v", errList[0])
	}
	return p
}

func newRT(t *testing.T, src string) *interp.Runtime {
	rt := interp.New(load(t, src), envHost{})
	rt.Log = &bytes.Buffer{}
	return rt
}

func block(name, attrs, body string) string {
	return "hook \"" + name + "\" {\n  description = \"d\"\n  " + attrs + "\n  do { " + body + " }\n}\n"
}

var (
	pre = `on = before_tool
  match = "Bash"`
	post = `on = after_tool
  match = "Bash"`
	stop = `on = stop`
)

var hooks = block("deny", pre, `input.args.command.when(_.matches("rm -rf /"), DENY("Blocked: {_}"))`) +
	block("ask", pre, `CONFIRM("sure?")`) +
	block("note", pre, `NOTE("careful")`) +
	block("rewrite", pre, `REWRITE({command: "{input.args.command} --ignore-scripts"})`) +
	block("both", pre, `NOTE("n1").tap(CONFIRM("c")).tap(DENY("d")).tap(REWRITE({command: "x"}))`) +
	block("after_deny", post, `DENY("bad result: {input.result.stdout}").tap(NOTE("look"))`) +
	block("after_note", post, `NOTE("saw {input.tool} in {input.session} at {input.cwd}")`) +
	block("finish", stop, `DENY("Run the tests first")`)

const event = `{"hook_event_name":"%s","tool_name":"Bash","tool_input":{"command":"%s","timeout":5},"session_id":"s1","cwd":"/w","tool_response":{"stdout":"boom"}}`

func ev(name, command string) []byte {
	return []byte(strings.Replace(strings.Replace(event, "%s", name, 1), "%s", command, 1))
}

func TestHookJSON(t *testing.T) {
	rt := newRT(t, hooks)
	pre := func(s string) string { return `{"hookSpecificOutput":{"hookEventName":"PreToolUse",` + s + `}}` }
	for _, c := range []struct {
		hook, event, command, want string
	}{
		{"deny", "PreToolUse", "rm -rf /", pre(`"permissionDecision":"deny","permissionDecisionReason":"Blocked: rm -rf /"`)},
		{"ask", "PreToolUse", "ls", pre(`"permissionDecision":"ask","permissionDecisionReason":"sure?"`)},
		{"note", "PreToolUse", "ls", pre(`"additionalContext":"careful"`)},
		{"rewrite", "PreToolUse", "npm install x", pre(`"permissionDecision":"ask","updatedInput":{"command":"npm install x --ignore-scripts","timeout":5}`)},
		{"both", "PreToolUse", "ls", pre(`"permissionDecision":"deny","permissionDecisionReason":"d","additionalContext":"n1"`)},
		{"after_deny", "PostToolUse", "ls", `{"decision":"block","reason":"bad result: boom","hookSpecificOutput":{"hookEventName":"PostToolUse","additionalContext":"look"}}`},
		{"after_note", "PostToolUse", "ls", `{"hookSpecificOutput":{"hookEventName":"PostToolUse","additionalContext":"saw Bash in s1 at /w"}}`},
		{"finish", "Stop", "ls", `{"decision":"block","reason":"Run the tests first"}`},
		{"deny", "PreToolUse", "ls", ""},
	} {
		out, exit, errLine := Run(rt, c.hook, ev(c.event, c.command))
		if string(out) != c.want || exit != 0 || errLine != "" {
			t.Errorf("%s %s:\n got %s (exit %d, %q)\nwant %s", c.hook, c.command, out, exit, errLine, c.want)
		}
		if len(out) > 0 && !json.Valid(out) {
			t.Errorf("%s: not JSON", c.hook)
		}
		if strings.Contains(string(out), `"allow"`) {
			t.Errorf("%s: a hook must never allow", c.hook)
		}
	}
}

func TestHookFailClosed(t *testing.T) {
	bad := `input.args.nothing.lower()`
	rt := newRT(t, block("closed", pre, bad)+block("open", pre+"\n  fail = open", bad)+
		block("after", post, bad)+block("fail", pre, `FAIL("no", "custom failure")`)+
		block("slow", pre, `range(1000000).map(range(1000000).len())`))
	for _, c := range []struct{ name, stdin, want string }{
		{"closed", string(ev("PreToolUse", "ls")), "null"},
		{"after", string(ev("PostToolUse", "ls")), "null"},
		{"fail", string(ev("PreToolUse", "ls")), "custom failure"},
		{"slow", string(ev("PreToolUse", "ls")), "items"},
		{"closed", `{"hook_event_name":`, "JSON"},
		{"closed", `[1]`, "JSON"},
		{"closed", ``, "JSON"},
		{"closed", `{} {}`, "JSON"},
		{"nope", string(ev("PreToolUse", "ls")), "no hook"},
		{"closed", string(ev("PostToolUse", "ls")), "PostToolUse"},
	} {
		out, exit, errLine := Run(rt, c.name, []byte(c.stdin))
		if exit != 2 || len(out) != 0 || !strings.Contains(errLine, c.want) {
			t.Errorf("%s %q: exit %d out %q err %q, want exit 2 naming %q", c.name, c.stdin, exit, out, errLine, c.want)
		}
	}
	out, exit, _ := Run(rt, "open", ev("PreToolUse", "ls"))
	if exit != 0 || len(out) != 0 {
		t.Errorf("fail = open: exit %d out %q", exit, out)
	}
	if _, exit, _ := Run(rt, "open", []byte(`{`)); exit != 2 {
		t.Errorf("fail = open with bad stdin: exit %d, want 2", exit)
	}
}

func TestStopInRunNeverExits2(t *testing.T) {
	rt := newRT(t, block("bad", stop, `input.args.nothing`)+block("closed", stop+"\n  fail = closed", `input.args.nothing`))
	for _, stdin := range []string{`{"hook_event_name":"Stop"}`, `{"hook_event_name":"SubagentStop"}`, `{"hook_event_name":"Stop",`, `{}`} {
		for _, name := range []string{"bad", "closed", "nope"} {
			out, exit, _ := Run(rt, name, []byte(stdin))
			if name == "nope" && stdin == `{}` {
				continue // nothing says this is a stop event
			}
			if exit == 2 || len(out) != 0 {
				t.Errorf("%s %s: exit %d out %q", name, stdin, exit, out)
			}
		}
	}
	if out, exit, _ := Run(rt, "bad", []byte(`{"hook_event_name":"Stop","stop_hook_active":true}`)); exit != 0 || len(out) != 0 {
		t.Errorf("stop_hook_active: exit %d out %q", exit, out)
	}
}

func TestSnippet(t *testing.T) {
	p := load(t, block("a", pre, `DENY("x")`)+block("b", `on = after_tool
  match = "files/delete.*"
  fail = open`, `NOTE("x")`)+block("c", stop, `DENY("x")`)+block("e", `on = before_tool
  match = "Edit|Write"`, `DENY("x")`))
	got := string(Snippet(p, `C:\Program Files\ostio.exe`, `C:\my hooks\h.act`))
	var doc struct {
		Hooks map[string][]struct {
			Matcher *string          `json:"matcher"`
			Hooks   []map[string]any `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal([]byte(got), &doc); err != nil {
		t.Fatalf("%v\n%s", err, got)
	}
	before, after, stops := doc.Hooks["PreToolUse"], doc.Hooks["PostToolUse"], doc.Hooks["Stop"]
	if len(before) != 2 || len(after) != 1 || len(stops) != 1 {
		t.Fatalf("one entry per hook:\n%s", got)
	}
	if *before[0].Matcher != "Bash" || *before[1].Matcher != "Edit|Write" || *after[0].Matcher != "^(?:files/delete.*)$" || stops[0].Matcher != nil {
		t.Errorf("matchers:\n%s", got)
	}
	h := before[0].Hooks[0]
	args, _ := json.Marshal(h["args"])
	if h["type"] != "command" || h["command"] != `C:\Program Files\ostio.exe` || string(args) != `["hook","C:\\my hooks\\h.act","a"]` {
		t.Errorf("exec form:\n%s", got)
	}
	if h["onFailure"] != "block" || after[0].Hooks[0]["onFailure"] != nil || stops[0].Hooks[0]["onFailure"] != nil {
		t.Errorf("onFailure:\n%s", got)
	}
	if h["timeout"].(float64) <= 60 {
		t.Errorf("Claude Code must wait longer than Ostio's 60 s:\n%s", got)
	}
}

func TestSnippetForTargets(t *testing.T) {
	p := load(t, block("a", pre, `DENY("x")`)+block("b", post, `NOTE("y")`)+block("c", stop, `DENY("z")`))
	for _, tc := range []struct {
		target, wantKey, wantNote string
	}{
		{"claude-code", "PreToolUse", "--bare"},
		{"gemini-cli", "BeforeTool", "settings.json"},
		{"codex", "PreToolUse", "Codex"},
		{"cursor", "preToolUse", "hooks.json"},
		{"antigravity", "PreToolUse", "Antigravity"},
	} {
		out, note, err := SnippetFor(tc.target, p, `/usr/local/bin/ostio`, `/tmp/guard.act`)
		if err != nil {
			t.Fatalf("%s: %v", tc.target, err)
		}
		if !json.Valid(out) || !strings.Contains(string(out), tc.wantKey) || !strings.Contains(note, tc.wantNote) {
			t.Errorf("%s:\nout=%s\nnote=%s", tc.target, out, note)
		}
	}
	if _, _, err := SnippetFor("unknown-harness", p, "ostio", "h.act"); err == nil || !strings.Contains(err.Error(), "gemini-cli") {
		t.Fatalf("expected error listing targets, got %v", err)
	}
}

func TestHookRunMultiTargetEvents(t *testing.T) {
	rt := newRT(t, hooks)
	cases := []struct {
		name, stdin, want string
	}{
		{"deny", `{"hook_event_name":"BeforeTool","tool_name":"Bash","tool_input":{"command":"rm -rf /"}}`, `"deny"`},
		{"after_note", `{"hook_event_name":"AfterTool","tool_name":"Bash","session_id":"g1","cwd":"/w"}`, `saw Bash in g1 at /w`},
		{"finish", `{"hook_event_name":"AfterAgent"}`, `"block"`},
		{"deny", `{"hook_event_name":"preToolUse","toolName":"Bash","toolInput":{"command":"rm -rf /"}}`, `"deny"`},
		{"finish", `{"hook_event_name":"stop"}`, `"block"`},
	}
	for _, c := range cases {
		out, exit, errLine := Run(rt, c.name, []byte(c.stdin))
		if exit != 0 || !strings.Contains(string(out), c.want) || errLine != "" {
			t.Errorf("%s %s: exit %d out %q err %q", c.name, c.stdin, exit, out, errLine)
		}
	}
	// Gemini AfterAgent and Cursor stop events must never exit 2 on failure
	for _, s := range []string{`{"hook_event_name":"AfterAgent"}`, `{"hook_event_name":"stop"}`} {
		if !IsStop([]byte(s)) || FailCode([]byte(s)) != 1 {
			t.Errorf("%s should be treated as stop event", s)
		}
	}
}
