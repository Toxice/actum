package ostio_test

import (
	"bytes"
	"encoding/json"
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

	"github.com/toxice/ostio-cli/internal/hub"
)

// A copy of the test program named agy is the fake Antigravity: it writes down each text it is given.
func init() {
	out := os.Getenv("OSTIO_FAKE_AGY")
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

// fakeAgy puts a fake Antigravity on the PATH of the hubs started with env; got is where it writes.
func fakeAgy(t *testing.T) (got string, env []string) {
	t.Helper()
	fake := t.TempDir()
	got = filepath.Join(fake, "got.txt")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	agy := filepath.Join(fake, "agy")
	if runtime.GOOS == "windows" {
		agy += ".exe"
	}
	copyFile(t, self, agy)
	return got, []string{"OSTIO_FAKE_AGY=" + got, "PATH=" + fake + string(os.PathListSeparator) + os.Getenv("PATH")}
}

// side is one hub's folder, and what the sessions and the user of that computer do.
type side struct {
	t         *testing.T
	dir, work string
}

func newSide(t *testing.T) side { return side{t, t.TempDir(), t.TempDir()} }

// each agent sets its own variables; the other's are emptied, as this test may run inside one of them
func (s side) claude(id string) []string {
	return []string{"OSTIO_HUB_DIR=" + s.dir, "CLAUDE_CODE_SESSION_ID=" + id, "ANTIGRAVITY_CONVERSATION_ID="}
}

// google is the Antigravity session g1; the hub looks whether its address still answers.
func (s side) google() []string {
	s.t.Helper()
	window, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { window.Close() })
	return []string{"OSTIO_HUB_DIR=" + s.dir, "CLAUDE_CODE_SESSION_ID=", "ANTIGRAVITY_CONVERSATION_ID=g1",
		"ANTIGRAVITY_LS_ADDRESS=" + window.Addr().String(), "ANTIGRAVITY_CSRF_TOKEN=test-token"}
}

func (s side) command(env []string, stdin string, args ...string) (*exec.Cmd, *bytes.Buffer) {
	cmd := exec.Command(bin, args...)
	cmd.Dir, cmd.Env, cmd.Stdin = s.work, cleanEnv(env...), strings.NewReader(stdin)
	out := &bytes.Buffer{}
	cmd.Stdout, cmd.Stderr = out, out
	return cmd, out
}

func (s side) run(env []string, stdin string, args ...string) (string, int) {
	s.t.Helper()
	cmd, out := s.command(env, stdin, args...)
	if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
		s.t.Fatal(err)
	}
	return out.String(), cmd.ProcessState.ExitCode()
}

func (s side) says(env []string, want string, args ...string) {
	s.t.Helper()
	if out, _ := s.run(env, "", args...); !strings.Contains(out, want) {
		s.t.Fatalf("ostio %v: want %q, got %q", args, want, out)
	}
}

func (s side) hook(env []string, agent, event, in string) {
	s.t.Helper()
	if out, code := s.run(env, in, "session-hook", agent, event); code != 0 {
		s.t.Fatalf("%s %s: exit %d, %s", agent, event, code, out)
	}
}

func (s side) state() hub.State {
	s.t.Helper()
	got, e := dial(s.t, s.dir).State()
	if e != nil {
		s.t.Fatal(e)
	}
	return got
}

func (s side) session(name string) hub.Session {
	s.t.Helper()
	got := s.state()
	if i := slices.IndexFunc(got.Sessions, func(x hub.Session) bool { return x.Name == name }); i >= 0 {
		return got.Sessions[i]
	}
	return hub.Session{}
}

// answer is the user's word on the conversation of the session called name.
func (s side) answer(name, how string) {
	s.t.Helper()
	got := s.state()
	i := slices.IndexFunc(got.Talks, func(k hub.Talk) bool { return k.A == name || k.B == name })
	if i < 0 {
		s.t.Fatalf("no conversation of %s: %+v", name, got.Talks)
	}
	var seen []string
	for _, x := range got.Talks[i].Messages {
		seen = append(seen, x.ID)
	}
	if e := dial(s.t, s.dir).Answer(got.Talks[i].ID, how, seen); e != nil {
		s.t.Fatal(e)
	}
}

// wait is Claude Code's Stop hook, which runs in the background and ends with 2 to wake the session
func (s side) wait(id string) func() {
	s.t.Helper()
	cmd, out := s.command(s.claude(id), `{"session_id":"`+id+`","permission_mode":"default"}`, "session-hook", "claude", "Stop")
	if err := cmd.Start(); err != nil {
		s.t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	s.t.Cleanup(func() { _ = cmd.Process.Kill(); <-done })
	return func() {
		s.t.Helper()
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			s.t.Fatal("the session was not woken")
		}
		if code := cmd.ProcessState.ExitCode(); code != 2 || !strings.Contains(out.String(), "ostio read") {
			s.t.Fatalf("the Stop hook: exit %d, %q", code, out)
		}
	}
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func contents(path string) string {
	data, _ := os.ReadFile(path) // not there until the first push
	return string(data)
}

// TestTwoSessionsTalk is a Claude Code session and an Antigravity session that ask and answer each other, with the
// built program, one hub and the hooks fed on standard input as each agent feeds them.
func TestTwoSessionsTalk(t *testing.T) {
	me := newSide(t)
	got, hubEnv := fakeAgy(t)
	noFiles := func(int) []string { return nil }
	h := startHub(t, me.dir, hubEnv, noFiles)
	claude, google := me.claude, me.google()
	const claudeIn = `{"session_id":"c1","permission_mode":"default"}`
	says, hook, session, answer := me.says, me.hook, me.session, me.answer
	wait := func() func() { t.Helper(); return me.wait("c1") }
	pushed := func() string { return contents(got) }

	says(claude("c1"), `Shared as "api_work"`, "share", "api_work")
	says(google, `Shared as "landing_page"`, "share", "landing_page")
	hook(claude("c1"), "claude", "UserPromptSubmit", claudeIn)
	until(t, "the permission mode", func() bool { return !session("api_work").Asks })

	says(claude("c1"), "Waiting for your user to allow", "send", "landing_page", "Which color is the button?")
	woken := wait()
	if pushed() != "" {
		t.Fatal("pushed before the yes:", pushed())
	}
	answer("api_work", "allow")
	until(t, "the question to arrive", func() bool { return strings.Contains(pushed(), "Which color is the button?") })

	in := `{"conversationId":"g1"}`
	hook(google, "antigravity", "PreInvocation", in)
	says(google, "Sent to api_work.", "send", "api_work", "It is #2F6FED.")
	hook(google, "antigravity", "Stop", in)
	woken()
	says(claude("c1"), "It is #2F6FED.", "read")

	// the hub restarts while one session waits and a message for the other is not delivered yet
	hook(google, "antigravity", "PreInvocation", in)
	until(t, "Antigravity to work", func() bool { return session("landing_page").Status == "working" })
	hook(claude("c1"), "claude", "UserPromptSubmit", claudeIn)
	until(t, "Claude to work", func() bool { return session("api_work").Status == "working" })
	says(claude("c1"), "Sent to landing_page.", "send", "landing_page", "Thanks, and the corners?")
	woken = wait()
	// a hook that has not reached the hub yet would give up; "idle" says that it has
	until(t, "the hook to reach the hub", func() bool { return session("api_work").Status == "idle" })
	h.stop()
	startHub(t, me.dir, hubEnv, noFiles)
	if strings.Contains(pushed(), "the corners?") {
		t.Fatal("pushed into a turn")
	}
	hook(google, "antigravity", "Stop", in)
	until(t, "the second question", func() bool { return strings.Contains(pushed(), "the corners?") })
	says(google, "Sent", "send", "api_work", "They are 8px.")
	woken()
	says(claude("c1"), "They are 8px.", "read")

	// a refused conversation lets nothing through, then or later
	says(claude("c2"), `Shared as "other"`, "share", "other")
	says(claude("c2"), "Waiting for your user to allow", "send", "landing_page", "REFUSED-TEXT")
	answer("other", "refuse")
	says(claude("c2"), "talk_refused", "send", "landing_page", "REFUSED-AGAIN")

	// nor a paused one, nor a session that is not shared any more
	answer("api_work", "pause")
	says(claude("c1"), "talk_paused", "send", "landing_page", "PAUSED-TEXT")
	answer("api_work", "go_on")
	says(claude("c1"), "Sent to landing_page.", "send", "landing_page", "after the pause")
	until(t, "the message after the pause", func() bool { return strings.Contains(pushed(), "after the pause") })
	says(google, "Session unshared.", "unshare")
	says(claude("c1"), "unknown_session", "send", "landing_page", "UNSHARED-TEXT")
	for _, never := range []string{"REFUSED", "PAUSED-TEXT", "UNSHARED"} {
		if strings.Contains(pushed(), never) {
			t.Errorf("%s got through:\n%s", never, pushed())
		}
	}
}

// TestTwoComputers is two hubs with a folder each: a Claude Code session of one and an Antigravity session of the
// other, from the invite link to questions and answers. Then what must not get through.
func TestTwoComputers(t *testing.T) {
	a, b := newSide(t), newSide(t)
	got, hubEnv := fakeAgy(t)
	noFiles := func(int) []string { return nil }
	hubA := startHub(t, a.dir, nil, noFiles)
	startHub(t, b.dir, hubEnv, noFiles)
	claude, google := a.claude("c1"), b.google()
	const claudeIn = `{"session_id":"c1","permission_mode":"default"}`
	const googleIn = `{"conversationId":"g1"}`
	pushed := func() string { return contents(got) }
	atA := func(text string) bool {
		t.Helper()
		for _, k := range a.state().Talks {
			if slices.ContainsFunc(k.Messages, func(m hub.Message) bool { return strings.Contains(m.Text, text) }) {
				return true
			}
		}
		return false
	}
	tick := func(s side, person string, ids ...string) {
		t.Helper()
		if e := dial(t, s.dir).Tick(person, ids); e != nil {
			t.Fatal(e)
		}
	}
	// lists says whether `ostio people` in the session env shows name
	lists := func(s side, env []string, name string) bool {
		t.Helper()
		out, code := s.run(env, "", "people")
		if code != 0 {
			t.Fatalf("ostio people: exit %d, %q", code, out)
		}
		var rows []struct{ Name, Agent, Status string }
		if err := json.Unmarshal([]byte(out), &rows); err != nil {
			t.Fatalf("ostio people: %v, %q", err, out)
		}
		for _, r := range rows {
			if strings.Contains(r.Name+"  "+r.Agent+"  "+r.Status, name) {
				return true
			}
		}
		return false
	}

	a.says(claude, `Shared as "api_work"`, "share", "api_work")
	a.says(a.claude("c2"), `Shared as "secret_work"`, "share", "secret_work")
	b.says(google, `Shared as "landing_page"`, "share", "landing_page")
	a.hook(claude, "claude", "UserPromptSubmit", claudeIn)
	until(t, "the permission mode", func() bool { return !a.session("api_work").Asks })

	// A invites and calls them sam; B connects and calls them dana
	invite, e := dial(t, a.dir).Invite("sam", false, nil)
	if e != nil {
		t.Fatal(e)
	}
	b.says([]string{"OSTIO_HUB_DIR=" + b.dir}, "Request sent", "connect", invite.Link, "--as", "dana")

	// not confirmed yet: ticked on both sides, and still nothing is there to write to
	own, mine := a.session("api_work").ID, b.session("landing_page").ID
	tick(a, "sam", own)
	tick(b, "dana", mine)
	a.says(claude, "unknown_session", "send", "sam/landing_page", "EARLY-TEXT")
	b.says(google, "unknown_session", "send", "dana/api_work", "EARLY-TEXT")
	if lists(a, claude, "sam/") || lists(b, google, "dana/") {
		t.Fatal("sessions are shown before the confirm")
	}

	var request string
	until(t, "the request", func() bool {
		if r := a.state().Requests; len(r) > 0 {
			request = r[0].ID
		}
		return request != ""
	})
	if e := dial(t, a.dir).Confirm(request, nil, []string{own}, 0, false); e != nil {
		t.Fatal(e)
	}
	until(t, "B to hear of the confirm", func() bool { return len(b.state().Reach) == 1 })
	// the ticks from before the confirm are gone: a new person inherits nothing
	b.says(google, "not_ticked", "send", "dana/api_work", "EARLY-TEXT")
	tick(b, "dana", mine)
	until(t, "each side to see the other's session", func() bool {
		return lists(a, claude, "sam/landing_page  Antigravity") && lists(b, google, "dana/api_work  Claude Code")
	})
	if lists(b, google, "secret_work") {
		t.Fatal("a session that is not ticked is shown")
	}
	b.says(google, "unknown_session", "send", "dana/secret_work", "UNTICKED-TEXT")

	// a question: a yes on each side, and the answer needs none
	a.says(claude, "Waiting for your user to allow", "send", "sam/landing_page", "Which color is the button?")
	woken := a.wait("c1")
	a.answer("api_work", "allow")
	until(t, "the question at B", func() bool { return len(b.state().Talks) > 0 && len(b.state().Talks[0].Messages) > 0 })
	if pushed() != "" {
		t.Fatal("pushed before B's yes:", pushed())
	}
	b.answer("landing_page", "each") // Antigravity asks each time from the start; this turns it off
	until(t, "the question to arrive", func() bool { return strings.Contains(pushed(), "Which color is the button?") })
	b.hook(google, "antigravity", "PreInvocation", googleIn)
	b.says(google, "Sent to dana/api_work.", "send", "dana/api_work", "It is #2F6FED.")
	b.hook(google, "antigravity", "Stop", googleIn)
	woken()
	a.says(claude, "It is #2F6FED.", "read")

	a.hook(claude, "claude", "UserPromptSubmit", claudeIn)
	// wait until A has heard that B's session is idle
	until(t, "A to see B's session idle", func() bool { return lists(a, claude, "sam/landing_page  Antigravity  idle") })
	a.says(claude, "Sent to sam/landing_page.", "send", "sam/landing_page", "And the corners?")
	until(t, "the second question, with no yes", func() bool { return strings.Contains(pushed(), "And the corners?") })

	// A's hub restarts: B goes on without a new link, and without a new yes
	hubA.stop()
	if _, out, ok := launch(t, hubA.port, a.dir, nil, nil); !ok {
		t.Fatalf("A's hub did not start again\n%s", out)
	}
	b.says(google, "Sent", "send", "dana/api_work", "AFTER-RESTART")
	until(t, "the message after the restart", func() bool {
		for _, k := range a.state().Talks {
			if slices.ContainsFunc(k.Messages, func(m hub.Message) bool { return m.Text == "AFTER-RESTART" && m.State == "waiting" }) {
				return true
			}
		}
		return false
	})
	until(t, "each side to see the other again", func() bool {
		return lists(a, claude, "sam/landing_page") && lists(b, google, "dana/api_work")
	})

	// A unticks: what B writes stays at B until the tick is back
	tick(a, "sam")
	until(t, "B to see the untick", func() bool { return !lists(b, google, "dana/api_work") })
	a.says(claude, "not_ticked", "send", "sam/landing_page", "UNTICKED-TEXT")
	b.says(google, "Sent", "send", "dana/api_work", "LATE-TEXT")
	time.Sleep(300 * time.Millisecond) // a message that may go leaves at once
	if atA("LATE-TEXT") {
		t.Fatal("a message got to a session that is not ticked")
	}
	tick(a, "sam", own)
	until(t, "the message after the tick", func() bool { return atA("LATE-TEXT") })
	tick(b, "dana")
	b.says(google, "not_ticked", "send", "dana/api_work", "UNTICKED-TEXT")
	tick(b, "dana", mine)

	// a paused conversation
	a.answer("api_work", "pause")
	a.says(claude, "talk_paused", "send", "sam/landing_page", "PAUSED-TEXT")
	a.answer("api_work", "go_on")

	// a paused person comes last: their hub then waits a minute before it asks again
	paused := true
	if e := dial(t, a.dir).Update("sam", hub.Change{Paused: &paused}); e != nil {
		t.Fatal(e)
	}
	a.says(claude, "Sent", "send", "sam/landing_page", "PAUSED-OUT")
	until(t, "B to be turned away", func() bool {
		r := b.state().Remote
		return len(r) == 1 && !r[0].Online
	})
	b.says(google, "Sent", "send", "dana/api_work", "PAUSED-IN")
	time.Sleep(300 * time.Millisecond)
	if atA("PAUSED-IN") {
		t.Error("a message of a paused person arrived")
	}
	for _, never := range []string{"EARLY-TEXT", "UNTICKED-TEXT", "PAUSED-TEXT"} {
		if atA(never) {
			t.Errorf("%s is in a conversation at A", never)
		}
	}
	for _, never := range []string{"EARLY-TEXT", "UNTICKED-TEXT", "PAUSED-TEXT", "PAUSED-OUT"} {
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
