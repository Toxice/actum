package term

import (
	"context"
	"encoding/json"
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

type fake struct {
	state hub.State
	err   *errs.Error
	calls []string
	link  string      // what Invite answers
	stale bool        // the screen's list of connections is behind the hub's
	no    *errs.Error // why Invite and Connect are refused
}

func (f *fake) State() (hub.State, *errs.Error) { return f.state, f.err }
func (f *fake) call(s ...string) *errs.Error {
	f.calls = append(f.calls, strings.Join(s, " "))
	return nil
}
func (f *fake) Agent(name, op string) *errs.Error { return f.call(op, name) }
func (f *fake) Confirm(id string, allowed, sessions []string, _ int, back bool) *errs.Error {
	if back {
		return f.call("confirm back", id)
	}
	words := []string{"confirm", id, strings.Join(allowed, ",")}
	if len(sessions) > 0 {
		words = append(words, strings.Join(sessions, ","))
	}
	return f.call(words...)
}
func (f *fake) Refuse(id string) *errs.Error { return f.call("refuse", id) }
func (f *fake) Update(name string, c hub.Change) *errs.Error {
	if c.Allowed != nil {
		sent, _ := json.Marshal(c) // nil and empty are not the same to the hub
		f.calls = append(f.calls, "update "+name+" "+string(sent))
		return nil
	}
	if *c.Paused {
		return f.call("pause", name)
	}
	return f.call("resume", name)
}
func (f *fake) Answer(talk, how string, seen []string) *errs.Error {
	return f.call("answer", talk, how, strings.Join(seen, ","))
}
func (f *fake) SetAfterTurnOnly(talk string, only bool) *errs.Error {
	return f.call("delivery", talk, fmt.Sprintf("%v", only))
}
func (f *fake) Write(talk, text string) *errs.Error { return f.call("write", talk, text) }
func (f *fake) Login() (string, *errs.Error)        { return "http://127.0.0.1:7717/#login=abc", nil }
func (f *fake) ChoosePendingSend(_ context.Context, id string, choice hub.SendChoice) (hub.Receipt, *errs.Error) {
	parts := []string{"choose", id, choice.Mode}
	if choice.CreateRepo {
		parts = append(parts, "create=true")
	}
	if choice.Repo != "" {
		parts = append(parts, "repo="+choice.Repo)
	}
	if choice.Remember {
		parts = append(parts, "remember=true")
	}
	parts = append(parts, fmt.Sprintf("private=%v", choice.Private))
	return hub.Receipt{State: "waiting"}, f.call(parts...)
}

var at = time.Date(2026, 12, 24, 14, 3, 0, 0, time.Local)

func sample() hub.State {
	return hub.State{
		Agents: []hub.AgentState{
			{Name: "notes", File: `C:\agents\notes.act`, Status: "running", Actions: []hub.ActionState{{Name: "read_note", Description: "Read one note by its title"}, {Name: "add_note", Description: "Add a note"}}},
			{Name: "planner", File: `C:\agents\planner.act`, Status: "stopped", Actions: []hub.ActionState{{Name: "plan_day", Description: "Plan a day"}}},
			{Name: "old.act", File: `C:\agents\old.act`, Status: "broken", Problems: []*errs.Error{errs.New("parse_error", "unexpected word on line 3", "check the spelling")}},
		},
		Connections: []hub.Connected{{Name: "avi", Address: "http://127.0.0.1:7728", Allowed: []string{"notes/read_note"}, PerHour: 60, Used: 3, Since: at}},
		Reach:       []hub.Reachable{{Name: "avi", Address: "http://127.0.0.1:7728"}, {Name: "bob_lee", Address: "https://bob.example"}},
		Pending:     []hub.PendingLink{{Name: "carol", Address: "https://carol.example", State: "waiting", Asked: at}},
		Requests: []hub.Waiting{
			{ID: "r1", Name: "dana", SaidName: "Dana C", Address: "https://dana.example", BackInvite: true, Asked: at},
			{ID: "r2", Name: "eli", SaidName: "אלי", Asked: at},
		},
		Events: []hub.Event{{At: at, Conn: "avi", Agent: "notes", Action: "read_note", State: "COMPLETED", Text: "the shopping list\nplease", Took: 1200 * time.Millisecond},
			{At: at, Conn: "dana", Kind: "asked"}, {At: at, Kind: "bad_key"}},
	}
}

func key(s string) tea.KeyPressMsg {
	codes := map[string]rune{"tab": tea.KeyTab, "enter": tea.KeyEnter, "backspace": tea.KeyBackspace, "delete": tea.KeyDelete, "left": tea.KeyLeft, "right": tea.KeyRight, "home": tea.KeyHome, "end": tea.KeyEnd, "pgup": tea.KeyPgUp, "pgdown": tea.KeyPgDown, "esc": tea.KeyEscape, "up": tea.KeyUp, "down": tea.KeyDown, "space": tea.KeySpace}
	if c, ok := codes[s]; ok {
		if s == "space" {
			return tea.KeyPressMsg{Code: c, Text: " "}
		}
		return tea.KeyPressMsg{Code: c}
	}
	return tea.KeyPressMsg{Code: []rune(s)[0], Text: s}
}

// send gives m each key, runs what it asks for and feeds the answers back.
func send(t *testing.T, m *model, keys ...string) {
	t.Helper()
	for _, k := range keys {
		_, cmd := m.Update(key(k))
		m.View()
		for cmd != nil {
			_, cmd = m.Update(cmd())
			m.View()
		}
	}
}

func shows(m *model) string { return ansi.Strip(m.View().Content) }

func has(t *testing.T, m *model, words ...string) {
	t.Helper()
	// wrapped text is compared without its line breaks
	screen := strings.Join(strings.Fields(shows(m)), " ")
	for _, w := range words {
		if !strings.Contains(screen, w) {
			t.Errorf("the screen lacks %q:\n%s", w, shows(m))
		}
	}
}

func load(m *model, f *fake) {
	m.Update(stateMsg{c: f, s: f.state})
	m.View()
}

func newTest(stops bool) (*model, *fake) {
	f := &fake{state: sample()}
	m := &model{c: f, stops: stops, color: true, w: 80, h: 24, tick: func() tea.Cmd { return nil },
		now: func() time.Time { return at }}
	m.dial = func() (client, *errs.Error) { return f, nil }
	load(m, f)
	return m, f
}

func called(t *testing.T, f *fake, want ...string) {
	t.Helper()
	if !slices.Equal(f.calls, want) {
		t.Errorf("calls %q, want %q", f.calls, want)
	}
}

func TestConfirm(t *testing.T) {
	m, f := newTest(false)
	send(t, m, "tab", "y")
	has(t, m, "Confirm Dana? They can reach nothing until you tick it", "[ ] Notes: Read note", "[ ] Planner: Plan day", "confirm on the page")
	called(t, f)
	yes(t, m)
	called(t, f, "confirm r1 ")

	f.calls = nil
	send(t, m, "y", "down", "space", "down", "space", "space")
	has(t, m, "[x] Notes: Add note", "[ ] Planner: Plan day")
	yes(t, m)
	called(t, f, "confirm r1 notes/add_note")

	f.calls = nil
	send(t, m, "y", "space", "n", "y", "esc", "y")
	has(t, m, "[ ] Notes: Read note")
	called(t, f)
}

func TestRefuse(t *testing.T) {
	m, f := newTest(false)
	send(t, m, "tab", "n")
	has(t, m, "Refuse Dana? y/n")
	called(t, f)
	send(t, m, "n")
	called(t, f)
	send(t, m, "down", "n", "y")
	called(t, f, "refuse r2")
}

func TestRequestGone(t *testing.T) {
	for _, open := range []string{"y", "n"} {
		m, f := newTest(false)
		send(t, m, "tab", open)
		f.state.Requests = f.state.Requests[1:]
		load(m, f)
		if m.ask != nil {
			t.Fatal("the question stays open")
		}
		has(t, m, "Dana's request is gone; nothing was sent.")
		send(t, m, "y") // at most asks about the next one
		called(t, f)
	}
}

func TestAgents(t *testing.T) {
	m, f := newTest(false)
	send(t, m, "tab", "tab")
	has(t, m, "Agents 3", "◆ 2 pending", "Notes", "running", "● Read note", "⎿ Read one note", "shared with Avi", "o web UI", "q detach")
	if strings.Contains(shows(m), "> Notes") || strings.Contains(shows(m), " │ ") {
		t.Errorf("Agents tab should use unified ┃ + top/bottom layout, not raw > / │:\n%s", shows(m))
	}
	if !strings.Contains(m.View().Content, "48;2;27;31;59") {
		t.Errorf("Agents tab missing l.Selected row background")
	}
	// Verify hanging indent on wrapped action descriptions at 64 cols.
	mNarrow, _ := newTest(false)
	mNarrow.w = 64
	send(t, mNarrow, "tab", "tab")
	for _, ln := range strings.Split(shows(mNarrow), "\n") {
		if strings.Contains(ln, "Read one note") && !strings.HasPrefix(ln, "    ") {
			t.Errorf("action description missing 4-space hanging indent: %q", ln)
		}
	}
	send(t, m, "s", "r", "down", "s", "r", "down", "s")
	called(t, f, "stop notes", "reload notes", "start planner")
	has(t, m, "has an error")
	send(t, m, "r")
	called(t, f, "stop notes", "reload notes", "start planner", "reload old.act")
}

func TestBusy(t *testing.T) {
	m, f := newTest(false)
	send(t, m, "tab", "tab")
	_, first := m.Update(key("s"))
	_, second := m.Update(key("s"))
	if first == nil || second != nil {
		t.Fatal("a second call starts while the first runs")
	}
	first()
	called(t, f, "stop notes")
}

func TestConnectionsAndActivity(t *testing.T) {
	m, f := newTest(false)
	send(t, m, "tab")
	has(t, m, "Approval required", "Dana wants to connect", "y confirms, n refuses")
	send(t, m, "down", "down")
	has(t, m, "Avi", "Bob lee", "Carol", "3 of 60 calls", "Read note", "You can reach them")
	send(t, m, "p", "down", "p")
	called(t, f, "pause avi")
	send(t, m, "up")
	f.state.Connections[0].Paused = true
	load(m, f)
	has(t, m, "paused")
	send(t, m, "p")
	called(t, f, "pause avi", "resume avi")
	send(t, m, "tab", "tab")
	has(t, m, "14:03", "Avi used Read note", "the shopping list please", "1.2 s", "14:03 Dana asked to connect", "14:03 A wrong key was used")
}

func TestForeignTextInState(t *testing.T) {
	m, f := newTest(false)
	f.state.Agents[0].File = "C:\\דנה\\notes.act"
	f.state.Agents[0].Actions[0].Description = "x\x1b[2Jy"
	load(m, f)
	for range 4 {
		if s := m.View().Content; strings.Contains(s, "דנה") || strings.Contains(s, "אלי") || strings.Contains(s, "\x1b[2J") {
			t.Errorf("raw text on the screen:\n%q", s)
		}
		send(t, m, "down", "tab")
	}
}

func TestQuit(t *testing.T) {
	for _, stops := range []bool{false, true} {
		m, f := newTest(stops)
		want := "q detach"
		if stops {
			want = "q quit"
		}
		has(t, m, want)
		send(t, m, "tab", "tab")
		has(t, m, want)
		for _, k := range []tea.KeyPressMsg{key("q"), {Code: 'c', Mod: tea.ModCtrl}} {
			_, cmd := m.Update(k)
			if cmd == nil || cmd() != tea.Quit() {
				t.Error("did not quit on", k)
			}
		}
		called(t, f)
	}
}

func TestSemanticFooterAlerts(t *testing.T) {
	m, _ := newTest(false)
	send(t, m, "tab", "n")
	if !strings.Contains(shows(m), "? Refuse Dana? y/n") {
		t.Errorf("confirm alert missing ? prefix:\n%s", shows(m))
	}
	m, f := newTest(false)
	f.state.Problems = []hub.Problem{{Message: "hub file broken", Fix: "fix it"}}
	load(m, f)
	if !strings.Contains(shows(m), "✗ Problem: hub file broken") {
		t.Errorf("error alert missing ✗ prefix:\n%s", shows(m))
	}
}

func TestIdleFreeSpinnerAndFooterMargin(t *testing.T) {
	m, f := newTest(false)
	m.w = 58
	ticks := 0
	m.spin = func() tea.Cmd {
		ticks++
		return func() tea.Msg { return spinMsg{} }
	}
	send(t, m, "tab", "tab")
	// Footer at 58 cols leaves a 2-cell right margin matching the rules above.
	lines := strings.Split(shows(m), "\n")
	for _, ln := range lines {
		if strings.Contains(ln, "q detach") && strings.TrimRight(ln, " ") != "" {
			if trail := m.w - ansi.StringWidth(strings.TrimRight(ln, " ")); trail < 2 {
				t.Errorf("footer lacks 2-cell right margin at 58 cols (trail=%d): %q", trail, ln)
			}
		}
	}
	// Start async agent stop: spinner ticks while busy, shows elapsed time, stops when done.
	_, cmd := m.Update(key("s"))
	if cmd == nil || ticks == 0 {
		t.Fatalf("expected spinner tick to start while busy (ticks=%d)", ticks)
	}
	m.Update(spinMsg{})
	pass(m, 4*time.Second)
	has(t, m, "Stopping Notes... (4s)")
	// Finish operation: next spinMsg stops scheduling ticks.
	m.Update(doneMsg{note: "Stopped Notes."})
	prev := ticks
	_, after := m.Update(spinMsg{})
	if after != nil || ticks != prev {
		t.Errorf("spinner kept ticking after idle: after=%v ticks=%d prev=%d", after, ticks, prev)
	}
	has(t, m, "✓ Stopped Notes.")
	// Stale alertSuccess must not leak onto subsequent hint note.
	m.setNote("Plain hint.", alertHint)
	if strings.Contains(shows(m), "✓ Plain hint.") || strings.Contains(shows(m), "✗ Plain hint.") {
		t.Errorf("stale alert icon leaked onto hint:\n%s", shows(m))
	}
	_ = f
}

func TestOpenPage(t *testing.T) {
	m, _ := newTest(false)
	var opened string
	m.open = func(link string) error { opened = link; return nil }
	send(t, m, "o")
	if opened != "http://127.0.0.1:7717/#login=abc" {
		t.Error(opened)
	}
}

func TestHubGoneAndBack(t *testing.T) {
	m, f := newTest(false)
	send(t, m, "tab", "y")
	f.err = errs.New("hub_not_running", "the hub does not answer", "start it again: actum hub")
	_, cmd := m.Update(tickMsg{})
	m.Update(cmd())
	has(t, m, "Actum is not running")
	if m.ask != nil {
		t.Error("the question stays open")
	}
	send(t, m, "y", "y", "s")
	called(t, f)

	back := &fake{state: sample()}
	dials := 0
	m.dial = func() (client, *errs.Error) { dials++; return back, nil }
	_, cmd = m.Update(tickMsg{})
	if _, again := m.Update(tickMsg{}); again != nil {
		t.Error("two requests for the state at once")
	}
	m.Update(cmd())
	if dials != 1 || m.c != client(back) || strings.Contains(shows(m), "not running") {
		t.Error("not back:", dials, shows(m))
	}
}

func TestSizes(t *testing.T) {
	m, f := newTest(false)
	for i := range 40 {
		f.state.Agents = append(f.state.Agents, hub.AgentState{Name: "a" + strings.Repeat("x", i), File: strings.Repeat("long/", 40), Status: "running"})
	}
	load(m, f)
	send(t, m, "tab", "tab")
	for _, size := range [][2]int{{80, 24}, {59, 20}, {30, 10}, {10, 3}} {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		for range 4 {
			for _, k := range []string{"down", "enter", "esc", "y", "esc", "tab"} {
				send(t, m, k)
				lines := strings.Split(shows(m), "\n")
				if len(lines) > size[1] {
					t.Fatalf("%v: %d lines:\n%s", size, len(lines), shows(m))
				}
				for _, l := range lines {
					if ansi.StringWidth(l) > size[0] {
						t.Fatalf("%v: %q is too wide", size, l)
					}
				}
			}
		}
	}

	m, _ = newTest(false)
	send(t, m, "tab", "tab")
	m.Update(tea.WindowSizeMsg{Width: 59, Height: 24})
	if strings.Contains(shows(m), "Read note") {
		t.Error("narrow shows the details:\n" + shows(m))
	}
	send(t, m, "enter")
	has(t, m, "Read note")
	send(t, m, "esc")
	if strings.Contains(shows(m), "Read note") {
		t.Error("esc does not go back")
	}

	// the selection and the ticks stay in sight in a long list
	m, f = newTest(false)
	for i := range 40 {
		f.state.Agents[0].Actions = append(f.state.Agents[0].Actions, hub.ActionState{Name: "act_" + strings.Repeat("y", i)})
	}
	load(m, f)
	send(t, m, "tab", "y")
	for range 30 {
		send(t, m, "down")
	}
	send(t, m, "space")
	has(t, m, "┃ [x]", "Ticked: 1")
}

func TestNoColor(t *testing.T) {
	m, _ := newTest(false)
	send(t, m, "tab")
	if !strings.Contains(m.View().Content, "\x1b[38;2;") {
		t.Error("no color at all")
	}
	m.color = false
	for range 4 {
		if s := m.View().Content; strings.Contains(s, "\x1b[3") || strings.Contains(s, "\x1b[4") || !strings.Contains(shows(m), "┃") && len(m.rows()) > 0 {
			t.Errorf("%q", s)
		}
		send(t, m, "tab")
	}
	// status is a shape, not a color
	m, _ = screen(t, asking(ask), 100, 30)
	m.color = false
	if s := m.View().Content; strings.Contains(s, "\x1b[3") || strings.Contains(s, "\x1b[4") {
		t.Errorf("%q", s)
	}
	has(t, m, "[Sessions 4]", "● Api tests", "○ Database sc", "waits", "◆ 2 pending")
}
