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

	"github.com/toxice/actum/internal/interp"
	"github.com/toxice/actum/internal/program"
	"github.com/toxice/actum/internal/value"
)

// MaxInput is the largest event read from stdin.
const MaxInput = 10 << 20

// grace is how long past the hook's own limit Actum waits before it gives up; the snippet tells Claude Code
// to wait longer still, so Actum always answers first.
const grace = 5 * time.Second

var events = map[string]string{"before_tool": "PreToolUse", "after_tool": "PostToolUse", "stop": "Stop"}

var stopRe = regexp.MustCompile(`"hook_event_name"\s*:\s*"(Subagent)?Stop"|"stop_hook_active"`)

// top is the event's own fields, for valid JSON. What the model wrote sits deeper, in tool_input, and must not
// decide what kind of event this is.
func top(stdin []byte) (fields map[string]json.RawMessage, name string, valid bool) {
	err := json.Unmarshal(stdin, &fields)
	if err != nil && !json.Valid(stdin) && !strings.Contains(err.Error(), "exceeded max depth") {
		return nil, "", false
	}
	_ = json.Unmarshal(fields["hook_event_name"], &name)
	return fields, name, true
}

// IsStop reports a Stop event. Nothing may block one, or the agent could never finish, so it reads even
// broken input.
func IsStop(stdin []byte) bool {
	fields, name, valid := top(stdin)
	if !valid {
		return stopRe.Match(stdin)
	}
	_, active := fields["stop_hook_active"]
	return name == "Stop" || name == "SubagentStop" || name == "" && active
}

// preToolUse reports an event that a failure should block.
func preToolUse(stdin []byte) bool {
	_, name, valid := top(stdin)
	if !valid {
		return bytes.Contains(stdin, []byte(`"PreToolUse"`))
	}
	return name == "PreToolUse"
}

// Active reports that the harness is already continuing because of a stop hook.
func Active(stdin []byte) bool {
	var in struct {
		Active bool `json:"stop_hook_active"`
	}
	return json.Unmarshal(stdin, &in) == nil && in.Active
}

// FailCode is the exit code of a hook that could not answer: 2 blocks in Claude Code, 1 only shows the error.
func FailCode(stdin []byte) int {
	if IsStop(stdin) {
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
	fail := func(msg string) ([]byte, int, string) {
		a := rt.Prog.Actions[name]
		code := FailCode(stdin)
		if a != nil && a.Kind == "hook" && a.On == "stop" && !preToolUse(stdin) {
			code = 1
		}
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
	if event != "" && event != events[a.On] && !(a.On == "stop" && event == "SubagentStop") {
		return fail("hook " + name + " has on = " + a.On + " but got a " + event + " event; print the settings again with actum hooks print")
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
	for _, m := range [][2]string{{"tool_name", "tool"}, {"tool_input", "args"}, {"tool_response", "result"}, {"session_id", "session"}, {"cwd", "cwd"}} {
		if x, ok := in.Get(m[0]); ok {
			args.Set(m[1], x)
		}
	}
	e, _ := in.Get("hook_event_name")
	event, _ = e.(string)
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
