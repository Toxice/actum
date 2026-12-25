package actum_test

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/toxice/actum/internal/hub"
)

// A copy of the test program named agy is the fake Antigravity: it writes down each text it is given.
func init() {
	out := os.Getenv("ACTUM_FAKE_AGY")
	if out == "" || len(os.Args) < 2 || os.Args[1] != "agentapi" {
		return
	}
	f, err := os.OpenFile(out, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		_, err = f.WriteString(os.Args[len(os.Args)-1] + "\n")
		err = errors.Join(err, f.Close())
	}
	if err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

// TestTwoSessionsTalk is a Claude Code session and an Antigravity session that ask and answer each other, with the
// built program, one hub and the hooks fed on standard input as each agent feeds them.
func TestTwoSessionsTalk(t *testing.T) {
	dir, work, fake := t.TempDir(), t.TempDir(), t.TempDir()
	got := filepath.Join(fake, "got.txt")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	agy := filepath.Join(fake, "agy")
	if runtime.GOOS == "windows" {
		agy += ".exe"
	}
	copyFile(t, self, agy)
	hubEnv := []string{"ACTUM_FAKE_AGY=" + got, "PATH=" + fake + string(os.PathListSeparator) + os.Getenv("PATH")}
	noFiles := func(int) []string { return nil }
	h := startHub(t, dir, hubEnv, noFiles)
	window, err := net.Listen("tcp", "127.0.0.1:0") // the hub looks whether the session's address still answers
	if err != nil {
		t.Fatal(err)
	}
	defer window.Close()

	// each agent sets its own variables; the other's are emptied, as this test may run inside one of them
	claude := func(id string) []string {
		return []string{"ACTUM_HUB_DIR=" + dir, "CLAUDE_CODE_SESSION_ID=" + id, "ANTIGRAVITY_CONVERSATION_ID="}
	}
	google := []string{"ACTUM_HUB_DIR=" + dir, "CLAUDE_CODE_SESSION_ID=", "ANTIGRAVITY_CONVERSATION_ID=g1",
		"ANTIGRAVITY_LS_ADDRESS=" + window.Addr().String(), "ANTIGRAVITY_CSRF_TOKEN=test-token"}
	command := func(env []string, stdin string, args ...string) (*exec.Cmd, *bytes.Buffer) {
		cmd := exec.Command(bin, args...)
		cmd.Dir, cmd.Env, cmd.Stdin = work, cleanEnv(env...), strings.NewReader(stdin)
		out := &bytes.Buffer{}
		cmd.Stdout, cmd.Stderr = out, out
		return cmd, out
	}
	run := func(env []string, stdin string, args ...string) (string, int) {
		t.Helper()
		cmd, out := command(env, stdin, args...)
		if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
			t.Fatal(err)
		}
		return out.String(), cmd.ProcessState.ExitCode()
	}
	says := func(env []string, want string, args ...string) {
		t.Helper()
		if out, _ := run(env, "", args...); !strings.Contains(out, want) {
			t.Fatalf("actum %v: want %q, got %q", args, want, out)
		}
	}
	const claudeIn = `{"session_id":"c1","permission_mode":"default"}`
	hook := func(env []string, agent, event, in string) {
		t.Helper()
		if out, code := run(env, in, "session-hook", agent, event); code != 0 {
			t.Fatalf("%s %s: exit %d, %s", agent, event, code, out)
		}
	}
	until := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("timed out waiting for %s", what)
			}
		}
	}
	state := func() hub.State {
		t.Helper()
		s, e := dial(t, dir).State()
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	session := func(name string) hub.Session {
		t.Helper()
		s := state()
		if i := slices.IndexFunc(s.Sessions, func(x hub.Session) bool { return x.Name == name }); i >= 0 {
			return s.Sessions[i]
		}
		return hub.Session{}
	}
	pushed := func() string {
		data, _ := os.ReadFile(got) // not there until the first push
		return string(data)
	}
	between := func(a string) hub.Talk {
		t.Helper()
		s := state()
		i := slices.IndexFunc(s.Talks, func(k hub.Talk) bool { return k.A == a })
		if i < 0 {
			t.Fatalf("no conversation of %s: %+v", a, s.Talks)
		}
		return s.Talks[i]
	}
	answer := func(a, how string) {
		t.Helper()
		k := between(a)
		var seen []string
		for _, x := range k.Messages {
			seen = append(seen, x.ID)
		}
		if e := dial(t, dir).Answer(k.ID, how, seen); e != nil {
			t.Fatal(e)
		}
	}
	// wait is Claude Code's Stop hook, which runs in the background and ends with 2 to wake the session
	wait := func() func() {
		t.Helper()
		cmd, out := command(claude("c1"), claudeIn, "session-hook", "claude", "Stop")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		t.Cleanup(func() { _ = cmd.Process.Kill(); <-done })
		return func() {
			t.Helper()
			select {
			case <-done:
			case <-time.After(15 * time.Second):
				t.Fatal("the session was not woken")
			}
			if code := cmd.ProcessState.ExitCode(); code != 2 || !strings.Contains(out.String(), "actum read") {
				t.Fatalf("the Stop hook: exit %d, %q", code, out)
			}
		}
	}

	says(claude("c1"), `Shared as "api_work"`, "share", "api_work")
	says(google, `Shared as "landing_page"`, "share", "landing_page")
	hook(claude("c1"), "claude", "UserPromptSubmit", claudeIn)
	until("the permission mode", func() bool { return !session("api_work").Asks })

	says(claude("c1"), "waits until your user allows", "send", "landing_page", "Which color is the button?")
	woken := wait()
	if pushed() != "" {
		t.Fatal("pushed before the yes:", pushed())
	}
	answer("api_work", "allow")
	until("the question to arrive", func() bool { return strings.Contains(pushed(), "Which color is the button?") })

	in := `{"conversationId":"g1"}`
	hook(google, "antigravity", "PreInvocation", in)
	says(google, "Sent to api_work.", "send", "api_work", "It is #2F6FED.")
	hook(google, "antigravity", "Stop", in)
	woken()
	says(claude("c1"), "It is #2F6FED.", "read")

	// the hub restarts while one session waits and a message for the other is not delivered yet
	hook(google, "antigravity", "PreInvocation", in)
	until("Antigravity to work", func() bool { return session("landing_page").Status == "working" })
	hook(claude("c1"), "claude", "UserPromptSubmit", claudeIn)
	until("Claude to work", func() bool { return session("api_work").Status == "working" })
	says(claude("c1"), "Sent to landing_page.", "send", "landing_page", "Thanks, and the corners?")
	woken = wait()
	// a hook that has not reached the hub yet would give up; "idle" says that it has
	until("the hook to reach the hub", func() bool { return session("api_work").Status == "idle" })
	h.stop()
	startHub(t, dir, hubEnv, noFiles)
	if strings.Contains(pushed(), "the corners?") {
		t.Fatal("pushed into a turn")
	}
	hook(google, "antigravity", "Stop", in)
	until("the second question", func() bool { return strings.Contains(pushed(), "the corners?") })
	says(google, "Sent", "send", "api_work", "They are 8px.")
	woken()
	says(claude("c1"), "They are 8px.", "read")

	// a refused conversation lets nothing through, then or later
	says(claude("c2"), `Shared as "other"`, "share", "other")
	says(claude("c2"), "waits until your user allows", "send", "landing_page", "REFUSED-TEXT")
	answer("other", "refuse")
	says(claude("c2"), "talk_refused", "send", "landing_page", "REFUSED-AGAIN")

	// nor a paused one, nor a session that is not shared any more
	answer("api_work", "pause")
	says(claude("c1"), "talk_paused", "send", "landing_page", "PAUSED-TEXT")
	answer("api_work", "go_on")
	says(claude("c1"), "Sent to landing_page.", "send", "landing_page", "after the pause")
	until("the message after the pause", func() bool { return strings.Contains(pushed(), "after the pause") })
	says(google, "not shared any more", "unshare")
	says(claude("c1"), "unknown_session", "send", "landing_page", "UNSHARED-TEXT")
	for _, never := range []string{"REFUSED", "PAUSED-TEXT", "UNSHARED"} {
		if strings.Contains(pushed(), never) {
			t.Errorf("%s got through:\n%s", never, pushed())
		}
	}
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	in, err := os.Open(from)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(out, in)
	if err := errors.Join(err, out.Close()); err != nil {
		t.Fatal(err)
	}
}
