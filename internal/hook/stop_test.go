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
