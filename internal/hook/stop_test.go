package hook

import (
	"strings"
	"testing"
)

// The model writes tool_input, so nothing in it may turn a blocked call into an allowed one.
func TestOnlyTheTopLevelMakesAStopEvent(t *testing.T) {
	deep := strings.Repeat(`[`, 20000) + strings.Repeat(`]`, 20000)
	for _, c := range []struct {
		in   string
		stop bool
	}{
		{`{"hook_event_name":"Stop","stop_hook_active":false}`, true},
		{`{"hook_event_name":"SubagentStop"}`, true},
		{`{"stop_hook_active":false}`, true},
		{`{"hook_event_name":"PreToolUse","tool_input":{"stop_hook_active":false}}`, false},
		{`{"hook_event_name":"PreToolUse","tool_input":{"hook_event_name":"Stop"}}`, false},
		{`{"tool_input":{"hook_event_name":"SubagentStop"},"hook_event_name":"PreToolUse"}`, false},
		{`{"hook_event_name":"PreToolUse","tool_input":{"command":"\"stop_hook_active\""}}`, false},
		{`{"hook_event_name":"PreToolUse","tool_input":{"stop_hook_active":1,"d":` + deep + `}}`, false},
		{`["stop_hook_active"]`, false},
		{`{"hook_event_name":"Stop", broken`, true}, // only the text is left to read
		{`{"hook_event_name":"PreToolUse", broken`, false},
	} {
		if got := IsStop([]byte(c.in)); got != c.stop {
			t.Errorf("%.90s: IsStop = %v", c.in, got)
		}
	}
}

func TestToolInputCannotStopABlock(t *testing.T) {
	rt := newRT(t, block("boom", pre, `FAIL("boom", "x")`)+block("finish", stop, `FAIL("boom", "x")`))
	for _, key := range []string{`"stop_hook_active":true`, `"hook_event_name":"Stop"`} {
		in := []byte(`{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"ls",` + key + `}}`)
		if _, exit, _ := Run(rt, "boom", in); exit != 2 || FailCode(in) != 2 {
			t.Errorf("%s: exit %d, want 2", key, exit)
		}
	}
	// a Stop event never exits 2, whatever its text holds
	for name, in := range map[string]string{"finish": `{"hook_event_name":"Stop","last_assistant_message":"PreToolUse"}`, "boom": `{"hook_event_name":"Stop","x":"\"PreToolUse\""}`} {
		if _, exit, _ := Run(rt, name, []byte(in)); exit == 2 {
			t.Errorf("%s: a Stop event exited 2", name)
		}
	}
	// a stop hook given a PreToolUse event still blocks
	if _, exit, _ := Run(rt, "finish", []byte(`{"hook_event_name":"PreToolUse","tool_name":"Bash"}`)); exit != 2 {
		t.Errorf("stop hook on PreToolUse: exit %d", exit)
	}
}

// Neither a cut-off event nor a stray stop_hook_active turns a guard off.
func TestGuardIsNotSwitchedOffByTheEvent(t *testing.T) {
	rt := newRT(t, block("block_all", pre, `DENY("blocked")`)+block("after", "on = after_tool", `DENY("no")`))
	for _, name := range []string{"PreToolUse", ""} {
		in := `{"stop_hook_active":true,"tool_name":"Bash","tool_input":{}}`
		if name != "" {
			in = `{"hook_event_name":"` + name + `",` + in[1:]
		}
		if out, exit, line := Run(rt, "block_all", []byte(in)); exit != 0 || !strings.Contains(string(out), `"deny"`) {
			t.Errorf("event %q: exit %d out %s %s", name, exit, out, line)
		}
		if Active([]byte(in)) {
			t.Errorf("event %q: Active", name)
		}
	}
	big := []byte(`{"hook_event_name":"PreToolUse","tool_name":"mcp__s__t","tool_input":{"stop_hook_active":true,"pad":"` + strings.Repeat("a", MaxInput) + `"}}`)
	for _, in := range [][]byte{big[:MaxInput+1], []byte(`{"tool_input":{"stop_hook_active":true`), []byte(`{"stop_hook_active":true, broken`)} {
		if _, exit, _ := Run(rt, "block_all", in); exit != 2 || FailCode(in) != 2 {
			t.Errorf("%.60s: exit %d, FailCode %d", in, exit, FailCode(in))
		}
	}
	// a broken event for an after_tool hook is not a Stop either
	if out, exit, _ := Run(rt, "after", []byte(`{"stop_hook_active":true,"tool_name":"Bash"}`)); exit != 0 || !strings.Contains(string(out), `"block"`) {
		t.Errorf("after_tool with a nameless event: exit %d out %s", exit, out)
	}
}

// Once the hook is known, its declared event decides the exit code too.
func TestFailCodeFollowsTheDeclaredHook(t *testing.T) {
	rt := newRT(t, block("guard", pre, `DENY("x")`)+block("finish", stop, `DENY("x")`))
	nameless := []byte(`{"stop_hook_active":false}`)
	if got := FailCodeFor(rt.Prog.Actions["guard"], nameless); got != 2 {
		t.Errorf("guard: %d", got)
	}
	if got := FailCodeFor(rt.Prog.Actions["finish"], []byte(`{"broken`)); got != 1 {
		t.Errorf("stop hook: %d", got)
	}
}
