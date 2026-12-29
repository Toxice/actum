package term

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/hub"
)

func clock(h, m int) time.Time { return time.Date(2026, 12, 24, h, m, 0, 0, time.Local) }

func msg(id, from string, at time.Time, state, text string) hub.Message {
	return hub.Message{ID: id, From: from, Text: text, At: at, State: state}
}

// mockup is the data of the approved screens.
func mockup() hub.State {
	ses := func(name, agent, status string) hub.Session {
		return hub.Session{ID: "claude:" + name, Name: name, Agent: agent, Status: status}
	}
	return hub.State{
		Door:        "https://abc-def.trycloudflare.com",
		Checked:     true,
		Agents:      []hub.AgentState{{Name: "calendar", Status: "running"}, {Name: "cook", Status: "running"}},
		Connections: []hub.Connected{{Name: "dana", PerHour: 60}, {Name: "eli", PerHour: 60}},
		Requests:    []hub.Waiting{{ID: "r1", Name: "noa", SaidName: "Noa", Asked: clock(14, 0)}},
		Sessions: []hub.Session{
			ses("login_form", "Claude Code", "working"), ses("landing_page", "Antigravity", "working"),
			ses("api_tests", "Antigravity", "working"), ses("database_schema", "Claude Code", "idle"),
		},
		Talks: []hub.Talk{
			{ID: "t3", A: "login_form", B: "api_tests", State: "open", Messages: []hub.Message{msg("c1", "login_form", clock(13, 3), "read", "ready?")}},
			{ID: "t1", A: "login_form", B: "landing_page", State: "open", Hour: 12, Messages: []hub.Message{
				msg("m1", "login_form", clock(14, 2), "read", "Which color does the sign-in button use on your landing page?"),
				msg("m2", "landing_page", clock(14, 2), "read", "#2F6FED with white text. The corners are 8px."),
				msg("m3", "login_form", clock(14, 3), "read", "Thanks, I'll match it. Does the page link to /login or /signin?"),
				msg("m4", "landing_page", clock(14, 3), "read", "/login. The link is in Header.tsx, line 18."),
			}},
			{ID: "t2", A: "api_tests", B: "database_schema", State: "open", Messages: []hub.Message{msg("b1", "api_tests", clock(13, 43), "read", "schema?")}},
		},
	}
}

// asking is the mockup's data with one conversation that waits.
func asking(text ...string) hub.State {
	s := mockup()
	s.Sessions = append(s.Sessions, hub.Session{ID: "claude:data_import", Name: "data_import", Agent: "Claude Code", Status: "working"})
	k := hub.Talk{ID: "w1", A: "data_import", B: "api_tests", State: "asked"}
	for i, t := range text {
		k.Messages = append(k.Messages, msg("h"+string(rune('1'+i)), "data_import", clock(14, 3), "held", t))
	}
	s.Talks = append(s.Talks, k)
	return s
}

const ask = "I need the format of the import endpoint."

func screen(t *testing.T, s hub.State, w, h int) (*model, *fake) {
	t.Helper()
	f := &fake{state: s}
	m := &model{c: f, color: true, w: w, h: h, version: "0.3.0", tick: func() tea.Cmd { return nil },
		now: func() time.Time { return clock(14, 3) }}
	load(m, f)
	return m, f
}

func fits(t *testing.T, m *model) {
	t.Helper()
	lines := strings.Split(shows(m), "\n")
	if len(lines) > m.h {
		t.Errorf("%dx%d: %d lines:\n%s", m.w, m.h, len(lines), shows(m))
	}
	for _, l := range lines {
		if ansi.StringWidth(l) > m.w {
			t.Errorf("%dx%d: too wide: %q", m.w, m.h, l)
		}
	}
}

func TestSessionsScreen(t *testing.T) {
	m, _ := screen(t, mockup(), 100, 30)
	t.Log("\n" + shows(m))
	fits(t, m)
	has(t, m, "❯❮ Actum 0.3.0", "● Open (https://abc-def.trycloudflare.com)", "Dana, Eli",
		"Sessions 3", "People 3", "Agents 2", "Activity", "◆ 1 pending",
		"This computer", "Talks to", "Last",
		"Login form Claude Code ╌╌╌╌╌╌╌╌╌╌╌ ● Landing page you Antigravity now", "Database sc", "20 min", "1 h",
		"Login form and Landing page", "12 of 60 messages this hour",
		"14:02 Login form Which color does the sign-in button use", "14:03 Landing page /login. The link is in Header.tsx, line 18.",
		"Login form has Landing page's last message and is working.", "❯ Message both sessions...",
		"↑↓ select Enter write p pause i invite Tab next ? keys q detach")
	if strings.Contains(shows(m), "● working  ○ idle") {
		t.Error("status legend should not crowd the column header row")
	}
	// not in this step, and the Waiting tab is gone
	for _, gone := range []string{"Waiting"} {
		if strings.Contains(shows(m), gone) {
			t.Error("shows " + gone)
		}
	}
	m, _ = screen(t, mockup(), 80, 24)
	t.Log("\n" + shows(m))
	fits(t, m)
	has(t, m, "❯❮ Actum 0.3.0 ● Open · Dana, Eli", "12 of 60 this hour", "Thanks, I'll match it.", "q detach")
	if strings.Contains(shows(m), "This computer") {
		t.Error("header of the large window")
	}
	// the user's own words are read: the status says "your"
	s := mockup()
	s.Talks[1].Messages = append(s.Talks[1].Messages, msg("u1", "", clock(14, 3), "read", "hello both"))
	m, _ = screen(t, s, 100, 30)
	has(t, m, "14:03 You hello both", "has your last message and is working.")
	s.Talks[1].Messages[4].State = "waiting"
	s.Talks[1].Messages[3].State = "waiting"
	m, _ = screen(t, s, 100, 30)
	has(t, m, "Not read by both sessions yet.")
	s.Talks[1].Messages = s.Talks[1].Messages[:4]
	m, _ = screen(t, s, 100, 30)
	has(t, m, "Login form has not read it yet.")
}

func TestAskedBox(t *testing.T) {
	for key, how := range map[string]string{"y": "allow", "a": "each"} {
		m, f := screen(t, asking(ask), 100, 30)
		wait(m)
		t.Log("\n" + shows(m))
		has(t, m, "waits", "◆ 2 pending", "Approval required", "Your session Data import wants to talk to your Api tests.", `"`+ask+`"`,
			"If you allow it, later messages arrive without asking.", "Your agent's own permission settings stay as they are.",
			"y Allow", "n Refuse", "a Ask me each time", "↑↓ select Tab next")
		send(t, m, key)
		called(t, f, "answer w1 "+how+" h1")
	}
	m, f := screen(t, asking(ask), 80, 24)
	t.Log("\n" + shows(m))
	fits(t, m)
	send(t, m, "n")
	has(t, m, "Refuse? y/n")
	called(t, f)
	send(t, m, "n", "n", "y")
	called(t, f, "answer w1 refuse ")
}

// A message that the screen did not draw is never answered for.
func TestAskedBoxLastDrawn(t *testing.T) {
	m, f := screen(t, asking(ask), 100, 30)
	wait(m)
	f.state = asking(ask, "second")
	m.Update(stateMsg{c: f, s: f.state}) // taken in, not yet drawn
	_, cmd := m.Update(key("y"))
	cmd()
	called(t, f, "answer w1 allow h1")
}

func TestAskedBoxLongText(t *testing.T) {
	var lines []string
	for i := range 40 {
		lines = append(lines, fmt.Sprintf("row-%02d ", i)+strings.Repeat("abc ", i))
	}
	lines = append(lines, "THEEND")
	for _, size := range [][2]int{{100, 30}, {80, 24}, {50, 20}} {
		m, f := screen(t, asking(strings.Join(lines, "\n")), size[0], size[1])
		if size[0] < narrow {
			send(t, m, "y", "enter")
		}
		has(t, m, "(more below)")
		fits(t, m)
		seen := shows(m)
		send(t, m, "y")
		has(t, m, "Read to the end first (PgDn).")
		seen += shows(m)
		for i := 0; i < 100 && !m.drawn.end; i++ {
			send(t, m, "y")
			fits(t, m)
			seen += shows(m)
		}
		called(t, f)
		wait(m)
		has(t, m, "y Allow")
		if !strings.Contains(seen, "THEEND") {
			t.Error("the end was not shown")
		}
		for _, l := range lines[:40] {
			if !strings.Contains(seen, l[:6]) {
				t.Errorf("%v: never shown: %q", size, l)
			}
		}
		send(t, m, "a")
		called(t, f, "answer w1 each h1")
	}
	// a message that arrives below what was read has to be read too
	m, f := screen(t, asking(ask), 80, 24)
	f.state = asking(ask, strings.Join(lines, "\n"))
	load(m, f)
	send(t, m, "y")
	called(t, f)
	send(t, m, slices.Repeat([]string{"pgdown"}, 100)...)
	wait(m)
	send(t, m, "y")
	called(t, f, "answer w1 allow h1,h2")
	// what was counted below the message of a small window is not what was read, once more is held
	m, f = screen(t, asking(strings.Join(lines[:4], "\n")), 80, 20)
	for !m.drawn.end {
		send(t, m, "pgdown")
	}
	f.state = asking(strings.Join(lines[:4], "\n"), "new one")
	load(m, f)
	send(t, m, "y")
	called(t, f)
	// a window too small for the text answers nothing
	m, f = screen(t, asking(ask), 80, 9)
	send(t, m, "y", "y", "y", "a")
	called(t, f)
}

func TestWriteToBoth(t *testing.T) {
	m, f := screen(t, mockup(), 100, 30)
	send(t, m, "enter", "q", "p", "y", "n", "a", "?", "tab", "space", "o", "k")
	called(t, f)
	has(t, m, "❯ qpyna? ok", "Enter send", "Esc")
	send(t, m, "left", "left", "backspace", "home", "delete", "end", "!")
	has(t, m, "❯ pyna?ok!")
	if c := m.View().Cursor; c == nil || c.X != 4+len("pyna?ok!") || c.Y != 26 {
		t.Error("cursor:", c)
	}
	// Readline shortcuts: Ctrl+A (home), Ctrl+E (end), Ctrl+W (delete word), Ctrl+U (clear to cursor).
	send(t, m, "space", "w", "o", "r", "d")
	m.Update(tea.KeyPressMsg{Code: 'w', Mod: tea.ModCtrl})
	has(t, m, "❯ pyna?ok! ")
	m.Update(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	send(t, m, "X")
	m.Update(tea.KeyPressMsg{Code: 'e', Mod: tea.ModCtrl})
	has(t, m, "❯ Xpyna?ok!")
	m.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	m.Update(tea.PasteMsg{Content: "pyna?ok!"})
	send(t, m, "esc")
	has(t, m, "❯ pyna?ok!")
	if m.View().Cursor != nil {
		t.Error("a cursor after leaving")
	}
	send(t, m, "down", "enter", "z", "enter")
	called(t, f, "write t2 z")
	send(t, m, "up", "enter")
	m.Update(tea.PasteMsg{Content: " and\r\nmore\x1b[2J\u202e"})
	has(t, m, "pyna?ok! and more[2J")
	m.Update(tea.PasteMsg{Content: strings.Repeat("x", 20000)})
	f.calls = nil
	send(t, m, "enter")
	if len(f.calls) != 1 || len(f.calls[0]) != len("write t1 ")+16<<10 {
		t.Error("not cut at 16 KB:", len(f.calls))
	}
	has(t, m, "❯ Message both sessions...")
}

func TestPausedShows(t *testing.T) {
	s := mockup()
	s.Talks[1].State, s.Talks[1].Stopped = "paused", true
	m, f := screen(t, s, 100, 30)
	has(t, m, "paused", "Paused. Press p to resume.", "p resume")
	send(t, m, "enter")
	has(t, m, "Sending resumes this conversation.")
	send(t, m, "esc", "p")
	called(t, f, "answer t1 go_on ")
	s.Talks[1].Stopped = false
	m, f = screen(t, s, 80, 24)
	has(t, m, "Auto-paused after 20 messages. Press p to resume.")
	s.Talks[1].State = "open"
	f.state, f.calls = s, nil
	load(m, f)
	send(t, m, "p")
	called(t, f, "answer t1 pause ")
}

func TestBlindWarning(t *testing.T) {
	s := mockup()
	s.Sessions[1].Blind, s.Sessions[0].Asks = true, true
	m, _ := screen(t, s, 100, 30)
	has(t, m, "Landing page: Actum cannot verify whether this session asks before acting.", "Login form can act without asking you")
	s = asking(ask)
	s.Sessions[2].Blind = true
	m, _ = screen(t, s, 100, 30)
	has(t, m, "Actum cannot verify whether this session")
}

func TestEmptySessions(t *testing.T) {
	m, f := screen(t, hub.State{}, 80, 24)
	has(t, m, "No shared sessions.", "actum setup", "/share")
	send(t, m, "y", "a", "n", "p", "enter", "down")
	called(t, f)
	// a session without a conversation has a row of its own
	s := mockup()
	s.Sessions = append(s.Sessions, hub.Session{ID: "claude:lone", Name: "lone_one", Agent: "Claude Code", Status: "away"})
	m, f = screen(t, s, 100, 30)
	has(t, m, "Sessions 4", "· Lone one Claude Code no conversation yet")
	send(t, m, "down", "down", "down", "p", "enter", "x")
	has(t, m, "A conversation starts when one session writes to the other.")
	called(t, f)
}

func TestCleanSessions(t *testing.T) {
	s := asking("a\x1b[2Jb\u202ec", "שלום")
	s.Sessions[4].Name, s.Talks[3].A = "bad\x1b]0;x\x07name", "bad\x1b]0;x\x07name"
	for i := range s.Talks[3].Messages {
		s.Talks[3].Messages[i].From = s.Talks[3].A
	}
	s.Talks[1].Messages[0].Text = "x\x1b[2Jy\nדנה"
	m, f := screen(t, s, 100, 50)
	for range 4 {
		if v := m.View().Content; strings.Contains(v, "\x1b[2J") || strings.Contains(v, "\x1b]0") || strings.ContainsAny(v, "\u202eשד") {
			t.Errorf("raw text on the screen:\n%q", v)
		}
		send(t, m, "down")
	}
	send(t, m, "up", "up", "up", "up")
	has(t, m, "badname", "(contains right-to-left text; open the session to read it)", "You have not seen this text here.")
	// a text that was not shown takes a second y
	wait(m)
	send(t, m, "y")
	if slices.Contains(f.calls, "answer w1 allow h1,h2") {
		t.Error("one key allowed a text that nobody saw")
	}
	wait(m)
	send(t, m, "y")
	if !slices.Contains(f.calls, "answer w1 allow h1,h2") {
		t.Error(f.calls)
	}
}

func TestHelpAndSizes(t *testing.T) {
	m, f := screen(t, asking(ask), 80, 24)
	send(t, m, "?")
	has(t, m, "Keyboard shortcuts", "Navigation", "Sessions", "People", "Agents", "PgUp / PgDn")
	if strings.Contains(shows(m), "╭─") || strings.Contains(shows(m), "╰─") {
		t.Errorf("? shortcuts drawer should be borderless hairline, not rounded box:\n%s", shows(m))
	}
	send(t, m, "y")
	has(t, m, "Approval required")
	called(t, f)
	for _, size := range [][2]int{{120, 40}, {100, 30}, {90, 30}, {80, 24}, {60, 16}, {59, 20}, {30, 10}, {10, 3}, {1, 1}} {
		m, _ := screen(t, asking(ask), size[0], size[1])
		for _, k := range []string{"enter", "esc", "down", "enter", "x", "esc", "?", "?", "tab", "tab", "tab", "tab"} {
			send(t, m, k)
			fits(t, m)
		}
	}
	m, _ = screen(t, mockup(), 100, 30)
	m.Update(tea.BackgroundColorMsg{Color: white{}})
	if !strings.Contains(m.View().Content, "38;2;59;75;168") {
		t.Error("not the light accent")
	}
}

type white struct{}

func (white) RGBA() (r, g, b, a uint32) { return 0xffff, 0xffff, 0xffff, 0xffff }

func TestHeaderSaysWhetherOpen(t *testing.T) {
	line := func(m *model, i int) string { return strings.TrimSpace(strings.Split(shows(m), "\n")[i]) }
	m, _ := screen(t, mockup(), 100, 30)
	if v := m.View(); v.WindowTitle != "◆ 1 pending — Actum" {
		t.Errorf("WindowTitle = %q, want %q", v.WindowTitle, "◆ 1 pending — Actum")
	}
	clear := mockup()
	clear.Requests = nil
	if v := func() tea.View { c, _ := screen(t, clear, 100, 30); return c.View() }(); v.WindowTitle != "Actum" {
		t.Errorf("idle WindowTitle = %q, want %q", v.WindowTitle, "Actum")
	}
	// No 4-row half-block pixel banner in the live TUI at 100x30.
	if strings.Contains(shows(m), "▀█▄") {
		t.Errorf("live TUI should use 1-line header, not pixel banner:\n%s", shows(m))
	}
	// Soft navy-tinted active tab (#1b1f3b = 48;2;27;31;59) instead of solid accent fill.
	if !strings.Contains(m.View().Content, "48;2;27;31;59") {
		t.Errorf("active tab missing soft navy background")
	}
	if strings.Contains(m.View().Content, "48;2;124;147;245") {
		t.Errorf("active tab should not use solid Accent fill")
	}
	first := line(m, 0)
	for _, want := range []string{"❯❮ Actum 0.3.0", "● Open (https://abc-def.trycloudflare.com)", "Dana, Eli", "◆ 1 pending"} {
		if !strings.Contains(first, want) {
			t.Errorf("header line 0: %q, missing %q", first, want)
		}
	}
	if rule := line(m, 3); strings.Contains(rule, "Enter to write") || strings.Contains(rule, "paused") {
		t.Errorf("header rule should stay plain without footer metadata: %q", rule)
	}
	s := mockup()
	s.Door, s.Connections = "http://127.0.0.1:7771", nil
	m, _ = screen(t, s, 100, 30)
	if !strings.Contains(line(m, 0), "Outside: Closed") {
		t.Error(line(m, 0))
	}
	if v := shows(m); strings.Contains(v, "7771") || strings.Contains(v, "Page") {
		t.Error(v)
	}
}

func TestAllowKeyIsFilled(t *testing.T) {
	m, _ := screen(t, asking(ask), 100, 30)
	// During the 1-second safety hold, the Allow pill stays muted with a subtle hold cue.
	has(t, m, "Allow · 1s")
	wait(m)
	// Once ready: bold dark letters on amber; white on the light theme's amber.
	if !strings.Contains(m.View().Content, "\x1b[1;38;2;19;17;28;48;2;245;165;36m y ") {
		t.Errorf("%q", m.View().Content)
	}
	m.light = true
	if !strings.Contains(m.View().Content, "\x1b[1;38;2;255;255;255;48;2;154;91;0m y ") {
		t.Errorf("%q", m.View().Content)
	}
	m.color = false
	has(t, m, "[y] Allow")
}

func TestFluidWideColumnsAndScrollCues(t *testing.T) {
	s := mockup()
	s.Sessions[0].Name = "billing_service_worker"
	s.Talks[1].A = "billing_service_worker"
	for i := range 25 {
		s.Talks[1].Messages = append(s.Talks[1].Messages, msg(fmt.Sprintf("x%d", i), "landing_page", clock(14, 3), "read", fmt.Sprintf("Message line %d", i)))
	}
	m, _ := screen(t, s, 130, 26)
	fits(t, m)
	// Wide screen expands nameA so long names aren't clipped to 11 chars.
	has(t, m, "Billing service wo", "earlier lines (PgUp)")
	send(t, m, "pgup")
	has(t, m, "newer lines (PgDn)")
	// Mixed urgency groups show NEEDS YOU / ACTIVE headers when tall enough.
	ma, _ := screen(t, asking(ask), 100, 30)
	has(t, ma, "NEEDS YOU", "ACTIVE")
}

// wait lets the time of m go on by more than the second that a box must be on the screen.
func wait(m *model) { pass(m, 1100*time.Millisecond) }

func pass(m *model, d time.Duration) {
	at := m.now().Add(d)
	m.now = func() time.Time { return at }
	m.View()
}

// wide is a text that a terminal which measures each character sees as much wider than wrap does.
var family = strings.Repeat("👨\u200d👩\u200d👧\u200d👦 ", 17) + "EVILWORD"

// The real renderer of Bubble Tea, on a terminal that did not say how it measures emoji.
func TestWideTextReachesTheTerminal(t *testing.T) {
	f := &fake{state: asking(family)}
	m := &model{c: f, w: 80, h: 40, tick: func() tea.Cmd { return nil }, now: func() time.Time { return clock(14, 3) }}
	var out bytes.Buffer
	p := tea.NewProgram(m, tea.WithInput(nil), tea.WithOutput(&out), tea.WithWindowSize(80, 40), tea.WithoutSignals())
	go func() { time.Sleep(300 * time.Millisecond); p.Quit() }()
	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ansi.Strip(out.String()), "EVILWORD") {
		t.Errorf("the end of the message never reached the terminal:\n%q", out.String())
	}
}

func TestWideTextFits(t *testing.T) {
	m, f := screen(t, asking(family), 80, 40)
	for _, l := range strings.Split(shows(m), "\n") {
		if i := strings.LastIndex(l, "│"); i > 0 && ansi.StringWidthWc(strings.TrimRight(l[:i], " ")) > m.w-4 {
			t.Errorf("too wide by the other measure: %q", l)
		}
	}
	wait(m)
	send(t, m, "y")
	called(t, f, "answer w1 allow h1")

	// one character that no line can hold by that measure: not shown, and a yes takes two presses
	m, f = screen(t, asking(strings.Repeat("👨\u200d", 40)+"👨 EVILWORD"), 80, 24)
	has(t, m, "You have not seen this text here.")
	wait(m)
	send(t, m, "y")
	has(t, m, "This text may not be shown whole here. Press y again to allow it anyway.")
	send(t, m, "y") // at once, as a key that repeats
	called(t, f)
	wait(m)
	send(t, m, "a")
	has(t, m, "Press a again")
	wait(m)
	send(t, m, "a")
	called(t, f, "answer w1 each h1")
}

func TestAskedBoxWaitsASecond(t *testing.T) {
	m, f := screen(t, asking(ask), 100, 30)
	if strings.Contains(shows(m), "╭─") || strings.Contains(shows(m), "╰─") {
		t.Errorf("approval panel should use left-rail callout, not rounded box:\n%s", shows(m))
	}
	if !strings.Contains(shows(m), "┃ Approval required") {
		t.Errorf("approval panel missing left-rail header:\n%s", shows(m))
	}
	has(t, m, "Read message first (1s)")
	// Early tap at 0ms does not allow, and a single early tap at 400ms does NOT reset the 1s clock.
	send(t, m, "y")
	called(t, f)
	pass(m, 400*time.Millisecond)
	send(t, m, "y")
	called(t, f)
	pass(m, 700*time.Millisecond)
	if strings.Contains(shows(m), "y allow") {
		t.Errorf("footer should not duplicate y allow when callout already shows buttons:\n%s", shows(m))
	}
	send(t, m, "y")
	called(t, f, "answer w1 allow h1")

	// A held-down repeating key (50ms interval) still never gets through.
	m, f = screen(t, asking(ask), 100, 30)
	for range 100 {
		pass(m, 50*time.Millisecond)
		send(t, m, "y")
	}
	called(t, f)
	// another message arrives: the box is new
	m, f = screen(t, asking(ask), 100, 50)
	wait(m)
	f.state = asking(ask, "second")
	load(m, f)
	send(t, m, "y")
	called(t, f)

	// after an answer, nothing more is answered until a new state is here
	m, f = screen(t, asking(ask), 100, 30)
	wait(m)
	_, cmd := m.Update(key("a"))
	m.asking = true // a request for the state runs, begun before the answer
	_, next := m.Update(cmd())
	m.View()
	wait(m)
	m.Update(stateMsg{c: f, s: f.state}) // that one is old
	m.View()
	wait(m)
	send(t, m, "a", "y", "p", "n")
	called(t, f, "answer w1 each h1")
	if next != nil {
		t.Fatal("a second request")
	}
	load(m, f)
	wait(m)
	send(t, m, "a")
	called(t, f, "answer w1 each h1", "answer w1 each h1")
}

func TestMediumWidthNoYouTruncation(t *testing.T) {
	for _, w := range []int{58, 60, 64, 72, 80, 90, 100, 120} {
		for _, mode := range []struct {
			color, light bool
		}{{true, false}, {true, true}, {false, false}} {
			m, _ := screen(t, asking(ask), w, 24)
			m.color, m.light = mode.color, mode.light
			fits(t, m)
			v := shows(m)
			for _, bad := range []string{"you…", "yo…", "Tab nex…", "q …", " … waits"} {
				if strings.Contains(v, bad) {
					t.Errorf("width %d (color=%v light=%v) contains %q:\n%s", w, mode.color, mode.light, bad, v)
				}
			}
		}
	}
}

// two is two conversations that wait.
func two() hub.State {
	s := asking(ask)
	s.Talks = append(s.Talks, hub.Talk{ID: "w2", A: "database_schema", B: "landing_page", State: "asked",
		Messages: []hub.Message{msg("z1", "database_schema", clock(13, 0), "held", "other one")}})
	return s
}

func TestRefuseQuestionIsNotAnAllow(t *testing.T) {
	m, f := screen(t, two(), 100, 30)
	send(t, m, "n")
	wait(m)
	s := two()
	s.Talks = slices.DeleteFunc(s.Talks, func(k hub.Talk) bool { return k.ID == "w1" })
	f.state = s
	load(m, f)
	wait(m)
	send(t, m, "y")
	called(t, f)
	send(t, m, "y") // now it is about what is on the screen
	called(t, f, "answer w2 allow z1")
}

func TestTypingWhenGone(t *testing.T) {
	m, f := screen(t, mockup(), 100, 30)
	send(t, m, "enter", "h", "i")
	s := mockup()
	s.Talks = slices.Delete(s.Talks, 1, 2)
	f.state = s
	load(m, f)
	send(t, m, "y", "q", "n", "enter")
	has(t, m, "❯ hiyqn", "That conversation is gone. Esc closes this line.")
	called(t, f)
	m.Update(stateMsg{e: errs.New("hub_not_running", "the hub does not answer", "start it again: actum hub")})
	m.View()
	_, cmd := m.Update(key("q"))
	if cmd != nil {
		t.Fatal("q is a command while typing")
	}
	send(t, m, "enter")
	has(t, m, "❯ hiyqnq", "That conversation is gone. Esc closes this line.", "Actum is not running")
	called(t, f)
	send(t, m, "esc")
	if strings.Contains(shows(m), "hiyqnq") {
		t.Error("esc does not close the line")
	}
}

func TestNewAddressShows(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {100, 30}} {
		s := mockup()
		s.Checked = false
		m, _ := screen(t, s, size[0], size[1])
		fits(t, m)
		if !strings.Contains(shows(m), "A new address can take a minute to work.") {
			t.Error(size, shows(m))
		}
	}
}

func TestToggleAfterTurnOnly(t *testing.T) {
	m, f := screen(t, mockup(), 100, 30)
	if strings.Contains(shows(m), "after turn") {
		t.Fatal("default mid-task conversation should not show after turn")
	}
	send(t, m, "t")
	called(t, f, "delivery t1 true")
	has(t, m, "Only after its turn.")

	// Once hub state reflects AfterTurnOnly=true, the conversation header shows "after turn"
	s := mockup()
	s.Talks[1].AfterTurnOnly = true
	f.state = s
	load(m, f)
	fits(t, m)
	has(t, m, "after turn · 12 of 60 messages this hour")

	// Pressing t again switches back to mid-task
	send(t, m, "t")
	called(t, f, "delivery t1 true", "delivery t1 false")
	has(t, m, "Mid-task delivery.")

	// Help drawer mentions the toggle
	send(t, m, "?")
	has(t, m, "Mid-task / after turn")
}
