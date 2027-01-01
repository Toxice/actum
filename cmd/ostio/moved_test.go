package main

import (
	"os/exec"
	"strings"
	"testing"
	"time"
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

// Help is for a person, and there is no event to wait for.
func TestMovedHookHelpDoesNotWait(t *testing.T) {
	for _, args := range [][]string{{"help", "hook"}, {"hook", "--help"}} {
		cmd := exec.Command(bin, args...)
		in, err := cmd.StdinPipe() // stays open, as a terminal does
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		late := time.AfterFunc(5*time.Second, func() { _ = in.Close(); t.Errorf("ostio %v waits for input", args) })
		_ = cmd.Wait()
		late.Stop()
		if code := cmd.ProcessState.ExitCode(); code != 2 {
			t.Errorf("ostio %v: exit %d", args, code)
		}
	}
}

func TestMovedHookReadsItsEvent(t *testing.T) {
	for _, args := range [][]string{{"hook", "guard.act", "stop"}, {"hook", "guard.act"}} { // also one that is set up wrongly
		cmd := exec.Command(bin, args...)
		cmd.Stdin = strings.NewReader(`{"hook_event_name":"Stop"}`)
		_ = cmd.Run()
		if code := cmd.ProcessState.ExitCode(); code != 1 {
			t.Errorf("ostio %v on a Stop event: exit %d, want 1", args, code)
		}
	}
}
