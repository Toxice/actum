package main

import (
	"strings"
	"testing"
)

func TestLanguageCommandsMoved(t *testing.T) {
	for _, c := range []string{"check", "test", "run", "serve", "deploy", "types", "hooks", "guide"} {
		for _, args := range [][]string{{c}, {c, "f.act"}, {c, "--help"}, {"help", c}} {
			var out, errOut strings.Builder
			code := realMain(args, &out, &errOut)
			if code != 2 || out.Len() != 0 || !strings.Contains(errOut.String(), "actum "+c) || !strings.Contains(errOut.String(), "github.com/Toxice/actum-lang") {
				t.Errorf("ostio %v: exit %d, stdout %q, stderr %q", args, code, out.String(), errOut.String())
			}
		}
	}
}

// Claude Code reads 2 as "block". A guard that is still in someone's settings goes on blocking, and a Stop hook never
// blocks, or the agent could not finish.
func TestMovedHook(t *testing.T) {
	for event, want := range map[string]int{
		`{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"hook_event_name":"Stop"}}`: 2,
		`{"hook_event_name":"Stop"}`:         1,
		`{"hook_event_name":"SubagentStop"}`: 1,
		`{"hook_event_name":"AfterAgent"}`:   1,
		`{"event":"stop"}`:                   1,
		`{"stop_hook_active":false}`:         1,
		`{"hook_event_name":"Stop",`:         1,
		`{"hook_event_name":`:                2,
		`not JSON`:                           2,
		``:                                   2,
	} {
		var errOut strings.Builder
		if code, moved := movedToActum("hook", strings.NewReader(event), &errOut); !moved || code != want || !strings.Contains(errOut.String(), "actum hook") {
			t.Errorf("%s: exit %d, want %d; %q", event, code, want, errOut.String())
		}
	}
	if _, moved := movedToActum("hub", strings.NewReader(""), &strings.Builder{}); moved {
		t.Error("hub moved")
	}
}
