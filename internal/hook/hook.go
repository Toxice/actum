// Package hook is Claude Code's side of the hooks of design 5.13: its event JSON in, its reply JSON out, and
// the settings snippet. A reply only ever tightens: there is no "allow".
package hook

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/toxice/ostio-cli/internal/ast"
	"github.com/toxice/ostio-cli/internal/interp"
	"github.com/toxice/ostio-cli/internal/program"
	"github.com/toxice/ostio-cli/internal/value"
)

// MaxInput is the largest event read from stdin.
const MaxInput = 10 << 20

// grace is how long past the hook's own limit Ostio waits before it gives up; the snippet tells Claude Code
// to wait longer still, so Ostio always answers first.
const grace = 5 * time.Second

var events = map[string]string{"before_tool": "PreToolUse", "after_tool": "PostToolUse", "stop": "Stop"}

// top reads the event's own fields, the top level of the object, as far as the input goes. What the model wrote
// sits deeper, in tool_input, and must not decide what kind of event this is. whole is false for input that is
// cut off or broken; active and hasActive are stop_hook_active.
func top(stdin []byte) (name string, active, hasActive, whole bool) {
	dec := json.NewDecoder(bytes.NewReader(stdin))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return
		}
		var value json.Token
		for depth := 0; ; { // the whole value, without building it, however deep it is
			t, err := dec.Token()
			if err != nil {
				return
			}
			if depth == 0 {
				value = t
			}
			switch t {
			case json.Delim('{'), json.Delim('['):
				depth++
			case json.Delim('}'), json.Delim(']'):
				depth--
			}
			if depth == 0 {
				break
			}
		}
		switch key {
		case "hook_event_name", "hookEventName", "event":
			if name == "" {
				name, _ = value.(string)
			}
		case "stop_hook_active":
			hasActive = true
			active = value == true
		}
	}
	if _, err := dec.Token(); err != nil {
		return
	}
	_, err := dec.Token()
	whole = err == io.EOF
	return
}

func stopName(name string) bool {
	return name == "Stop" || name == "SubagentStop" || name == "AfterAgent" || name == "stop"
}

func eventMatches(on, event string) bool {
	if event == "" {
		return true
	}
	switch on {
	case "before_tool":
		return event == "PreToolUse" || event == "BeforeTool" || event == "preToolUse"
	case "after_tool":
		return event == "PostToolUse" || event == "AfterTool" || event == "postToolUse"
	case "stop":
		return stopName(event)
	}
	return false
}

// IsStop reports a Stop event. Nothing may block one, or the agent could never finish. A broken or cut-off
// event is one only when its own top level already says so.
func IsStop(stdin []byte) bool {
	name, _, hasActive, whole := top(stdin)
	return stopName(name) || name == "" && hasActive && whole
}

// Active reports a Stop event whose harness is already continuing because of a stop hook.
func Active(stdin []byte) bool {
	name, active, _, whole := top(stdin)
	return stopName(name) && active && whole
}

// FailCode is the exit code of a hook that could not answer: 2 blocks in Claude Code, 1 only shows the error.
func FailCode(stdin []byte) int {
	if IsStop(stdin) {
		return 1
	}
	return 2
}

// FailCodeFor is FailCode once the hook is known: one declared on = stop is treated as a Stop, and a guard
// is not unless the event names itself Stop.
func FailCodeFor(a *ast.Action, stdin []byte) int {
	name, _, _, _ := top(stdin)
	switch {
	case a == nil || a.Kind != "hook":
		return FailCode(stdin)
	case a.On == "stop" && name != "PreToolUse" || stopName(name):
		return 1
	}
	return 2
}

// Run answers one event with the hook called name. exit 0 comes with the reply, or nothing for no opinion;
// any other exit comes with errLine for stderr.
func Run(rt *interp.Runtime, name string, stdin []byte) (stdout []byte, exit int, errLine string) {
	if Active(stdin) {
		return nil, 0, ""
	}
	// the declared event counts too: a stop hook is treated as one, and a guard never is
	name0, active, _, whole := top(stdin)
	if a := rt.Prog.Actions[name]; a != nil && a.Kind == "hook" && a.On == "stop" && name0 == "" && active && whole {
		return nil, 0, ""
	}
	fail := func(msg string) ([]byte, int, string) {
		a := rt.Prog.Actions[name]
		code := FailCodeFor(a, stdin)
		return nil, code, rt.ScrubText(msg)
	}
	defer func() {
		if r := recover(); r != nil {
			stdout, exit, errLine = fail(fmt.Sprintf("hook %s: internal panic: %v", name, r))
		}
	}()
	a := rt.Prog.Actions[name]
	if a == nil || a.Kind != "hook" || events[a.On] == "" {
		return fail("there is no hook " + name + " in the file")
	}
	event, args, err := read(stdin)
	if err != nil {
		return fail("hook " + name + ": the event on stdin is not a JSON object: " + err.Error())
	}
	if !eventMatches(a.On, event) {
		return fail("hook " + name + " has on = " + a.On + " but got a " + event + " event; print the settings again with ostio hooks print")
	}
	// a broken chain under fail = open is no opinion; stop hooks are open unless they say otherwise
	open := a.Fail == "open" || a.Fail == "" && a.On == "stop"
	chainFail := func(msg string) ([]byte, int, string) {
		if open {
			return nil, 0, rt.ScrubText("warning: " + msg)
		}
		return fail(msg)
	}

	type answer struct {
		out  []byte
		exit int
		line string
	}
	done := make(chan answer, 1)
	go func() { // a step that ignores its deadline must not outlast the harness, which would not block
		var r answer
		defer func() { // a panic here would end the process with exit code 2, even on a Stop event
			if p := recover(); p != nil {
				r.out, r.exit, r.line = chainFail(fmt.Sprintf("hook %s: internal panic: %v", name, p))
			}
			done <- r
		}()
		v, rerr := rt.Call(context.Background(), name, args)
		switch {
		case rerr != nil:
			r.out, r.exit, r.line = chainFail(fmt.Sprintf("hook %s failed: %s: %s (fix: %s)", name, rerr.Code, rerr.Message, rerr.Fix))
		case v != nil:
			out, merr := reply(a.On, name, v.(*value.Object))
			if merr == nil {
				if clean := rt.ScrubText(string(out)); json.Valid([]byte(clean)) {
					r.out = []byte(clean)
					break
				}
				merr = fmt.Errorf("hiding a secret broke the reply")
			}
			r.out, r.exit, r.line = chainFail("hook " + name + ": " + merr.Error())
		}
	}()
	select {
	case r := <-done:
		return r.out, r.exit, r.line
	case <-time.After(rt.Prog.Limit(a) + grace):
		return chainFail("hook " + name + " ran out of time")
	}
}

// read turns Claude Code's event into the hook's input.
func read(stdin []byte) (event string, args *value.Object, err error) {
	if len(stdin) > MaxInput {
		return "", nil, fmt.Errorf("it is larger than 10 MB")
	}
	dec := json.NewDecoder(bytes.NewReader(stdin))
	dec.UseNumber()
	v, err := value.DecodeJSON(dec, 0)
	if err != nil {
		return "", nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return "", nil, fmt.Errorf("extra text after the object")
	}
	in, ok := v.(*value.Object)
	if !ok {
		return "", nil, fmt.Errorf("it is not an object")
	}
	args = value.NewObject()
	for _, m := range [][2]string{
		{"tool_name", "tool"}, {"toolName", "tool"},
		{"tool_input", "args"}, {"toolInput", "args"},
		{"tool_response", "result"}, {"toolResponse", "result"},
		{"session_id", "session"}, {"sessionId", "session"}, {"conversation_id", "session"}, {"conversationId", "session"},
		{"cwd", "cwd"},
	} {
		if _, already := args.Get(m[1]); already {
			continue
		}
		if x, ok := in.Get(m[0]); ok {
			args.Set(m[1], x)
		}
	}
	for _, k := range []string{"hook_event_name", "hookEventName", "event"} {
		if e, ok := in.Get(k); ok {
			if s, ok := e.(string); ok && s != "" {
				event = s
				break
			}
		}
	}
	return event, args, nil
}

// reply is the decision record in Claude Code's words.
func reply(on, name string, rec *value.Object) ([]byte, error) {
	get := func(k string) string { v, _ := rec.Get(k); s, _ := v.(string); return s }
	decision, reason, note := get("decision"), get("reason"), get("note")
	if decision == "deny" && reason == "" {
		reason = "denied by the hook " + name
	}
	out, specific := value.NewObject(), value.NewObject()
	specific.Set("hookEventName", events[on])
	if on == "before_tool" {
		switch decision {
		case "deny":
			specific.Set("permissionDecision", "deny")
		case "ask", "rewrite": // a changed call is always shown to the user
			specific.Set("permissionDecision", "ask")
		}
		if reason != "" {
			specific.Set("permissionDecisionReason", reason)
		}
		if args, ok := rec.Get("args"); ok {
			specific.Set("updatedInput", args)
		}
	} else if decision == "deny" {
		out.Set("decision", "block")
		out.Set("reason", reason)
	}
	if note != "" {
		specific.Set("additionalContext", note)
	}
	if specific.Len() > 1 {
		out.Set("hookSpecificOutput", specific)
	}
	return value.Marshal(out)
}

// simple is a matcher Claude Code compares exactly; any other it reads as an unanchored regex.
var simple = regexp.MustCompile(`^[A-Za-z0-9_|-]*$`)

type handler struct {
	Type      string   `json:"type"`
	Command   string   `json:"command"`
	Args      []string `json:"args"`
	Timeout   int      `json:"timeout"`
	OnFailure string   `json:"onFailure,omitempty"`
}

type entry struct {
	Matcher string    `json:"matcher,omitempty"`
	Hooks   []handler `json:"hooks"`
}

// Snippet is the part of Claude Code's settings.json that runs p's hooks: one entry each, in file order.
// Exec form (command and args) needs no quoting.
func Snippet(p *program.Program, exe, file string) []byte {
	byEvent := map[string][]entry{}
	for _, a := range p.Entry.Actions {
		if a.Kind != "hook" || events[a.On] == "" {
			continue
		}
		h := handler{Type: "command", Command: exe, Args: []string{"hook", file, a.Name},
			Timeout: int((p.Limit(a) + grace + 30*time.Second) / time.Second)}
		if a.Fail != "open" && a.On != "stop" {
			h.OnFailure = "block"
		}
		m := a.Match
		if !simple.MatchString(m) {
			m = "^(?:" + m + ")$"
		}
		byEvent[events[a.On]] = append(byEvent[events[a.On]], entry{Matcher: m, Hooks: []handler{h}})
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(map[string]any{"hooks": byEvent}) // strings and ints only
	return []byte(b.String())
}
