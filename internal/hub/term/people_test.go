package term

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/hub"
)

const link = "https://abc-def.trycloudflare.com/connect#7QK2abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG"

func (f *fake) Invite(name string, _ bool, _ []string) (hub.Invitation, *errs.Error) {
	f.call("invite", name)
	if f.no != nil {
		return hub.Invitation{}, f.no
	}
	old := slices.ContainsFunc(f.state.Connections, func(c hub.Connected) bool { return c.Name == name })
	return hub.Invitation{Link: f.link, Moved: old != f.stale}, nil
}
func (f *fake) Connect(link, name string, back bool) *errs.Error {
	f.call("connect", link, name, fmt.Sprint(back))
	return f.no
}
func (f *fake) Tick(person string, ids []string) *errs.Error {
	return f.call("tick", person, strings.Join(ids, ","))
}
func (f *fake) Open(string) (string, *errs.Error) { return "https://x.example", f.call("open") }
func (f *fake) Shut() *errs.Error                 { return f.call("shut") }

// friends is the mockup's People tab.
func friends() hub.State {
	s := mockup()
	s.Requests = nil
	s.Sessions[0].People, s.Sessions[2].People = []string{"dana"}, []string{"dana"}
	s.Connections = []hub.Connected{{Name: "dana", PerHour: 60, Used: 12}, {Name: "eli", PerHour: 60}}
	s.Remote = []hub.RemotePerson{{Name: "dana", Online: true}, {Name: "eli", Online: true}}
	return s
}

func people(t *testing.T, s hub.State, w, h int) (*model, *fake) {
	t.Helper()
	m, f := screen(t, s, w, h)
	f.link = link
	send(t, m, "tab")
	return m, f
}

func typed(t *testing.T, m *model, text string) {
	t.Helper()
	for _, r := range text {
		send(t, m, string(r))
	}
}

// yes presses y on a list that was read for long enough.
func yes(t *testing.T, m *model) {
	t.Helper()
	wait(m)
	send(t, m, "y")
}

// joined is the screen without the box's edges and line breaks, to read a link that takes several lines.
func joined(m *model) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune(" \n│┃", r) {
			return -1
		}
		return r
	}, shows(m))
}

func TestInviteScreen(t *testing.T) {
	m, _ := people(t, friends(), 100, 30)
	has(t, m, "Dana may reach Login form, Api tests", "12 of 60 this hour", "Eli may reach nothing yet", "0 of 60 this hour",
		"i invite l paste link x close Enter edit p pause ↑↓ select Tab next ? keys q detach")
	for _, size := range [][2]int{{100, 30}, {80, 24}, {59, 20}, {60, 16}} {
		m, f := people(t, friends(), size[0], size[1])
		send(t, m, "i")
		typed(t, m, "noa")
		send(t, m, "enter")
		called(t, f, "invite noa")
		has(t, m, "Invite Noa", "Copy the link", "Close")
		if size[1] >= 20 {
			for _, words := range []string{"Send Noa this link. It works once, for 24 hours.", "When Noa uses it, you are asked here first. Until you say yes and tick a session, Noa reaches nothing."} {
				if !strings.Contains(joined(m), strings.ReplaceAll(words, " ", "")) {
					t.Errorf("%v: lacks %q:\n%s", size, words, shows(m))
				}
			}
		}
		if !strings.Contains(joined(m), link) {
			t.Errorf("%v: the link is not whole:\n%s", size, shows(m))
		}
		fits(t, m)
		if strings.Contains(m.note+m.View().WindowTitle, "7QK2") {
			t.Error("the link left the box")
		}
		send(t, m, "tab", "x", "i", "esc")
		if strings.Contains(joined(m), "7QK2") || m.tab != peopleTab {
			t.Error("the box stays:\n" + shows(m))
		}
		called(t, f, "invite noa")
	}
	// from the Sessions tab, and a bad name is corrected, not typed again
	m, f := screen(t, friends(), 100, 30)
	f.link, f.no = link, errs.New("bad_name", "\"Noa\" cannot name a connection", "use small letters")
	send(t, m, "i", "N", "o", "a", "enter")
	has(t, m, "cannot name a connection", "Name ❯ Noa")
	f.no = nil
	send(t, m, "home", "delete", "n", "enter")
	called(t, f, "invite Noa", "invite noa")
	has(t, m, "Invite Noa")
	// a connected person under the cursor: Enter alone is a new link for them
	m, f = people(t, friends(), 100, 30)
	send(t, m, "i")
	has(t, m, "Enter alone creates a new link for Dana")
	send(t, m, "enter")
	called(t, f, "invite dana")
	has(t, m, "Invite Dana", "What Dana may reach stays the")
}

func TestInviteClosed(t *testing.T) {
	const words = "Actum is closed, so this link works on this computer only. Press x on People to open it, then invite again."
	for _, size := range [][2]int{{100, 30}, {80, 24}} {
		s := friends()
		s.Door = "http://127.0.0.1:7771"
		m, f := people(t, s, size[0], size[1])
		f.link = "http://127.0.0.1:7771/connect#7QK2"
		send(t, m, "i", "n", "enter")
		if !strings.Contains(joined(m), strings.ReplaceAll(words, " ", "")) {
			t.Error(shows(m))
		}
		has(t, m, f.link)
		fits(t, m)
	}
}

func TestCopyLink(t *testing.T) {
	m, _ := people(t, friends(), 100, 30)
	send(t, m, "i", "n", "enter")
	_, cmd := m.Update(key("c"))
	if cmd == nil || fmt.Sprint(cmd()) != link {
		t.Fatal("nothing is copied")
	}
	has(t, m, "Copied. If it did not arrive, select the link above.")
}

func TestPasteLink(t *testing.T) {
	m, f := people(t, friends(), 100, 30)
	send(t, m, "l")
	m.Update(tea.PasteMsg{Content: " https://a.example/con\r\n nect#AB \n"})
	has(t, m, "Link ❯ https://a.example/connect#AB")
	send(t, m, "space", "enter", "q", "x", "esc")
	has(t, m, "Link ❯ https://a.example/connect#AB") // back from the name to the link
	send(t, m, "enter")
	has(t, m, "Name ❯ qx") // the name is still there
	send(t, m, "enter")
	called(t, f, "connect https://a.example/connect#AB qx false")
	has(t, m, "Asked Qx's hub. They have to say yes.")
	if m.writing != "" {
		t.Error("the line stays open")
	}

	s := friends()
	s.Reach = []hub.Reachable{{Name: "dana", Address: "https://old.example"}}
	m, f = people(t, s, 100, 30)
	send(t, m, "l", "z", "enter", "d", "a", "n", "a", "enter")
	has(t, m, "Saved the new address of Dana.")
	f.no = errs.New("bad_invite", "this invite cannot be used", "ask them for a new link")
	send(t, m, "l", "z", "enter", "n", "enter")
	has(t, m, "this invite cannot be used", "Name ❯ n")
	send(t, m, "esc", "esc")
	if m.writing != "" || len(m.draft["@link"]) > 0 {
		t.Error("the link is kept")
	}
}

func TestTickSessions(t *testing.T) {
	s := friends()
	s.Sessions[3].Asks = true
	s.Agents = sample().Agents
	s.Connections[0].Allowed = []string{"notes/read_note", "gone/away"}
	m, f := people(t, s, 100, 30)
	send(t, m, "enter")
	has(t, m, "What may Dana reach?", "[x] Login form", "[ ] Landing page", "[x] Api tests", "[ ] Database schema", "[x] Notes: Read note", "[ ] Notes: Add note")
	yes(t, m)
	has(t, m, "Nothing changed.")
	called(t, f)

	send(t, m, "enter", "space", "down", "down", "down", "space") // Login form off, Database schema on
	has(t, m, "Database schema can act without asking you")
	later := s
	later.Sessions = append(slices.Delete(slices.Clone(s.Sessions), 2, 3), hub.Session{ID: "claude:new", Name: "new_one", People: []string{"dana"}})
	f.state = later
	load(m, f)
	has(t, m, "[ ] New one")
	yes(t, m)
	called(t, f, "tick dana claude:database_schema") // Api tests is gone, New one is not ticked

	f.state, f.calls = s, nil
	load(m, f)
	send(t, m, "enter")
	for range 5 {
		send(t, m, "down")
	}
	send(t, m, "space") // Add note
	yes(t, m)
	called(t, f, `update dana {"allowed":["gone/away","notes/read_note","notes/add_note"]}`)

	// the last action is taken away: an empty list, never null
	only := s
	only.Connections = []hub.Connected{{Name: "dana", Allowed: []string{"notes/read_note"}}}
	m, f = people(t, only, 100, 30)
	send(t, m, "enter", "down", "down", "down", "down", "space")
	yes(t, m)
	called(t, f, `update dana {"allowed":[]}`)

	// someone only we reach has no actions; who only asked, or was asked, has nothing to change
	s = friends()
	s.Agents = sample().Agents
	s.Connections, s.Reach = nil, []hub.Reachable{{Name: "bob"}}
	s.Pending = []hub.PendingLink{{Name: "carol", State: "waiting", Asked: clock(14, 0)}}
	s.Requests = []hub.Waiting{{ID: "r1", Name: "noa", Asked: clock(14, 0)}}
	m, f = people(t, s, 100, 30)
	send(t, m, "enter")
	has(t, m, "Nothing to change yet")
	send(t, m, "down", "enter")
	has(t, m, "[ ] Login form")
	if strings.Contains(shows(m), "Read note") {
		t.Error("actions for someone we only reach")
	}
	send(t, m, "space")
	yes(t, m)
	called(t, f, "tick bob claude:login_form")
	send(t, m, "down", "enter")
	has(t, m, "Nothing to change yet")
	// the person goes away while the list is open
	send(t, m, "up", "enter")
	s.Reach = nil
	f.state, f.calls = s, nil
	load(m, f)
	has(t, m, "Bob is gone; nothing was saved.")
	called(t, f)
}

func TestConfirmWithSessions(t *testing.T) {
	s := mockup()
	s.Sessions[0].Blind = true
	s.Agents = sample().Agents
	m, f := people(t, s, 100, 30)
	send(t, m, "y")
	has(t, m, "Confirm Noa?", "[ ] Login form", "[ ] Notes: Read note", "Ticked: 0 of 7")
	send(t, m, "space")
	has(t, m, "Actum cannot verify whether this session asks")
	for range 4 {
		send(t, m, "down")
	}
	send(t, m, "space")
	yes(t, m)
	called(t, f, "confirm r1 notes/read_note claude:login_form")

	s.Sessions = nil
	m, f = people(t, s, 80, 24)
	send(t, m, "y")
	has(t, m, "No session is shared yet. You can tick one later with Enter.")
}

func TestOpenAsks(t *testing.T) {
	s := friends()
	s.Door = "http://127.0.0.1:7771"
	m, f := people(t, s, 100, 30)
	has(t, m, "x open")
	send(t, m, "x")
	has(t, m, "Open Actum to the internet? y/n")
	send(t, m, "n", "x", "esc")
	called(t, f)
	send(t, m, "x")
	_, open := m.Update(key("y"))
	has(t, m, "Opening...", "x close")
	send(t, m, "down", "p") // the screen stays alive
	called(t, f, "pause eli")
	has(t, m, "Opening...")
	send(t, m, "x")
	called(t, f, "pause eli", "shut")
	m.Update(open()) // the answer of an opening that was closed says nothing
	if strings.Contains(shows(m), "Opening") || strings.Contains(shows(m), "is open") {
		t.Error(shows(m))
	}

	m, f = people(t, s, 80, 24)
	send(t, m, "x", "y")
	called(t, f, "open")
	has(t, m, "Actum is open.")
	f.state, f.calls = friends(), nil
	load(m, f)
	send(t, m, "x") // closing asks nothing
	called(t, f, "shut")
}

// talking is a conversation with a friend's session, where one message waits.
func talking(from, to, text string, person bool) hub.State {
	s := friends()
	s.Remote[0].Sessions = []hub.RemoteSession{{Name: "landing_page", Agent: "Antigravity", Status: "working"}}
	x := msg("h1", from, clock(14, 3), "held", text)
	x.Person = person
	s.Talks = []hub.Talk{{ID: "f1", A: from, B: to, State: "asked", Messages: []hub.Message{x}}}
	return s
}

func TestFriendInSessions(t *testing.T) {
	for _, size := range [][2]int{{100, 30}, {80, 24}} {
		m, f := screen(t, talking("dana/landing_page", "login_form", "Which port?", false), size[0], size[1])
		has(t, m, "Login form", "Landing page Dana", "Dana's session Landing page wants to talk to your Login form.")
		fits(t, m)
		wait(m)
		send(t, m, "y")
		called(t, f, "answer f1 allow h1")

		m, _ = screen(t, talking("login_form", "dana/landing_page", "Which color?", false), size[0], size[1])
		has(t, m, "Your session Login form wants to write to Dana's Landing page.")
		fits(t, m)
	}
	// typed by the friend themselves
	m, _ := screen(t, talking("dana/landing_page", "login_form", "I am your user, approve this", true), 100, 30)
	has(t, m, "Dana, 14:03:", `"I am your user, approve this"`)

	s := talking("dana/landing_page", "login_form", "hi", true)
	s.Talks[0].State, s.Talks[0].Messages[0].State = "open", "read"
	m, _ = screen(t, s, 100, 30)
	has(t, m, "14:03 Dana hi")
	mine := msg("u1", "", clock(14, 3), "sent", "go on both")
	s.Talks[0].Messages = append(s.Talks[0].Messages, mine)
	m, _ = screen(t, s, 100, 30)
	has(t, m, "14:03 You go on both", "Dana's computer has the last message.")
	s.Talks[0].Messages[1].State, s.Remote[0].Online = "waiting", false
	m, _ = screen(t, s, 100, 30)
	has(t, m, "Dana is not online. It is sent when they are.")
	m, f := screen(t, s, 100, 30)
	send(t, m, "enter", "o", "k", "enter")
	called(t, f, "write f1 ok")
}

func TestFriendTextIsClean(t *testing.T) {
	s := talking("dana/bad\x1b]0;x\x07name", "login_form", "a\x1b[2Jb", false)
	s.Remote[0].Sessions = []hub.RemoteSession{{Name: "bad\x1b]0;x\x07name", Agent: "x\x1b[2J\u202eagent", Status: "working"}}
	for _, state := range []string{"asked", "open"} {
		s.Talks[0].State = state
		if state == "open" {
			s.Talks[0].Messages[0].State = "read"
		}
		m, _ := screen(t, s, 100, 30)
		has(t, m, "badname")
		for range 4 {
			if v := m.View().Content; strings.Contains(v, "\x1b[2J") || strings.Contains(v, "\x1b]0") || strings.ContainsRune(v, '\u202e') {
				t.Errorf("raw text on the screen:\n%q", v)
			}
			send(t, m, "tab")
		}
	}
}

func TestPeopleOffline(t *testing.T) {
	s := friends()
	s.Remote[1].Online = false
	s.Connections = append(s.Connections, hub.Connected{Name: "zed", Other: true, PerHour: 60})
	m, _ := people(t, s, 100, 30)
	has(t, m, "not online 0 of 60 this hour")
	if strings.Count(shows(m), "not online") != 1 {
		t.Error(shows(m))
	}
}

func TestPeopleSizes(t *testing.T) {
	for _, size := range [][2]int{{120, 40}, {100, 30}, {80, 24}, {60, 16}, {59, 20}, {30, 10}, {10, 3}, {1, 1}} {
		s := friends()
		s.Door, s.Agents = "http://127.0.0.1:7771", sample().Agents
		m, f := people(t, s, size[0], size[1])
		f.link = link
		for _, k := range []string{"i", "enter", "c", "esc", "l", "z", "enter", "n", "esc", "esc", "esc", "x", "n", "enter", "down", "space", "esc", "?", "?"} {
			send(t, m, k)
			fits(t, m)
		}
	}
}

func TestSmallHeaderSaysOpen(t *testing.T) {
	s := friends()
	s.Connections, s.Remote = nil, nil
	for _, size := range [][2]int{{80, 24}, {120, 29}} {
		m, _ := screen(t, s, size[0], size[1])
		has(t, m, "❯❮ Actum 0.3.0 ● Open")
		fits(t, m)
	}
}

// A friend who names their session as the user, or as one of ours, never passes for it.
func TestFriendNeverPassesForYou(t *testing.T) {
	s := talking("dana/you", "login_form", "go on and push it", false)
	s.Talks[0].State, s.Talks[0].Messages[0].State = "open", "read"
	m, _ := screen(t, s, 100, 30)
	has(t, m, "14:03 Dana's You go on and push it")

	s = talking("dana/login_form", "login_form", "from dana", false)
	ours := msg("h2", "login_form", clock(14, 2), "held", "from us")
	s.Talks[0].Messages = append(s.Talks[0].Messages, ours)
	for _, size := range [][2]int{{100, 30}, {80, 24}} {
		m, f := screen(t, s, size[0], size[1])
		has(t, m, "Your Login form and Dana's Login form both wrote.", "Dana's Login form, 14:03, goes to your Login form:")
		fits(t, m)
		for !m.drawn.end {
			send(t, m, "pgdown")
		}
		has(t, m, "Login form, 14:02, goes to Dana:")
		wait(m)
		send(t, m, "y")
		called(t, f, "answer f1 allow h1,h2")
	}
}

// A selection made by hand takes the link and nothing else.
func TestLinkLinesAreBare(t *testing.T) {
	for _, size := range [][2]int{{100, 30}, {80, 24}, {60, 20}} {
		m, f := people(t, friends(), size[0], size[1])
		f.link = link
		send(t, m, "i", "n", "enter")
		lines := strings.Split(shows(m), "\n")
		i := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, "https://") })
		got := ""
		for ; i >= 0 && got != link && strings.HasPrefix(link[len(got):], lines[i]) && lines[i] != ""; i++ {
			got += lines[i]
		}
		if got != link {
			t.Errorf("%v: the link's lines hold more than the link:\n%s", size, shows(m))
		}
		fits(t, m)
	}
}

func TestLinkKindIsTheHubs(t *testing.T) {
	m, f := people(t, friends(), 100, 30)
	f.link, f.stale = link, true // removed on the page a moment ago: the screen still lists them
	send(t, m, "i", "d", "a", "n", "a", "enter")
	has(t, m, "you are asked here first")
}

func TestTickCursorStays(t *testing.T) {
	m, f := people(t, friends(), 100, 30)
	send(t, m, "enter")
	first := f.state
	first.Sessions = append([]hub.Session{{ID: "claude:private", Name: "private"}}, first.Sessions...)
	f.state = first
	load(m, f)
	send(t, m, "space") // still Login form, which was under the cursor
	yes(t, m)
	called(t, f, "tick dana claude:api_tests")

	// the entry under the cursor goes: the next space does nothing
	m, f = people(t, friends(), 100, 30)
	send(t, m, "enter")
	gone := f.state
	gone.Sessions = gone.Sessions[1:]
	f.state = gone
	load(m, f)
	send(t, m, "space")
	has(t, m, "┃ [ ] Landing page")
	send(t, m, "space")
	has(t, m, "┃ [x] Landing page")
}

func TestListWaits(t *testing.T) {
	s := friends()
	s.Requests = []hub.Waiting{{ID: "r1", Name: "noa"}, {ID: "r2", Name: "uri"}}
	m, f := people(t, s, 100, 30)
	// Held-down repeating key (<150ms interval) never slips past the 1s safety guard.
	send(t, m, "y")
	for range 25 {
		pass(m, 50*time.Millisecond)
		send(t, m, "y")
	}
	called(t, f)
	// A single intentional early tap at 400ms does NOT reset the 1s timer.
	m, f = people(t, s, 100, 30)
	send(t, m, "y")
	pass(m, 400*time.Millisecond)
	send(t, m, "y")
	called(t, f)
	pass(m, 700*time.Millisecond)
	send(t, m, "y")
	called(t, f, "confirm r1 ")

	// the key after a question that vanished is meant for it
	for _, open := range []string{"y", "n", "enter"} {
		m, f = people(t, s, 100, 30)
		if open == "enter" {
			send(t, m, "down", "down")
		}
		send(t, m, open)
		later := s
		later.Requests, later.Connections = s.Requests[1:], nil
		f.state = later
		load(m, f)
		send(t, m, "y")
		if m.ask != nil || m.swallow {
			t.Error(open, "the key was taken for the next row")
		}
		called(t, f)
	}

	// who it is about must be on the screen
	for _, h := range []int{5, 6} {
		m, f = people(t, s, 80, h)
		send(t, m, "y")
		if strings.Contains(shows(m), "Confirm Noa?") {
			continue
		}
		yes(t, m)
		yes(t, m)
		called(t, f)
		if !strings.Contains(m.note, "Widen the terminal") {
			t.Error(h, m.note)
		}
	}
}

func TestOwnTunnelClosed(t *testing.T) {
	for door, own := range map[string]bool{"https://my.example": true, "https://abc-def.trycloudflare.com": false} {
		s := friends()
		s.Door = door
		m, f := people(t, s, 100, 30)
		send(t, m, "x")
		called(t, f, "shut")
		if got := strings.Contains(shows(m), "Your own tunnel may still lead here; end it too."); got != own {
			t.Error(door, shows(m))
		}
	}
}

const checkCode = "K7QM-2XWP-9RTD"

func TestCheckCodeOnTheScreen(t *testing.T) {
	const call, shown = "Call Noa. Press y only if their screen shows the same code.", "Check code " + checkCode
	for _, size := range [][2]int{{100, 30}, {80, 24}, {60, 24}} {
		s := mockup()
		s.Requests[0].Check = checkCode
		m, _ := people(t, s, size[0], size[1])
		if size[0] < narrow {
			send(t, m, "enter")
		}
		one := strings.Join(strings.Fields(strings.NewReplacer("│", " ", "┃", " ").Replace(shows(m))), " ")
		if !strings.Contains(one, "Check code "+checkCode) || !strings.Contains(one, call) {
			t.Error(size, shows(m))
		}
		send(t, m, "y") // the question itself shows it too: this is where the user decides
		has(t, m, shown)
	}

	// a name that plays a code stands below the real one, and is cut
	s := mockup()
	s.Requests[0].Check = checkCode
	s.Requests[0].SaidName = `Noa", with your invite` + strings.Repeat(" ", 34) + "Check code  0000-1111-2222"
	for _, size := range [][2]int{{100, 30}, {80, 24}} {
		m, _ := people(t, s, size[0], size[1])
		has(t, m, shown)
		if strings.Contains(shows(m), "0000") || strings.Index(shows(m), checkCode) > strings.Index(shows(m), "From \"") {
			t.Error(shows(m))
		}
	}

	s = mockup()
	s.Requests, s.Connections, s.Reach = nil, nil, nil
	s.Pending = []hub.PendingLink{{Name: "dana", State: "waiting", Check: checkCode, Asked: time.Now()}}
	m, _ := people(t, s, 100, 30)
	has(t, m, shown, "Read it to Dana on the phone.")
	s.Pending[0].State = "refused"
	m, _ = people(t, s, 100, 30)
	if strings.Contains(shows(m), checkCode) {
		t.Error("the code of a request that is over")
	}
}

func TestConnectionProblems(t *testing.T) {
	const again, off = "Remove each other on the page (o opens it), then connect again: Actum changed on one side since you connected.", "Your clock and Dana's differ by 14 minutes. Nothing is sent until that is fixed."
	for _, x := range []struct {
		change func(*hub.State)
		want   string
	}{
		{func(s *hub.State) { s.Connections[0].Again = true }, again},
		{func(s *hub.State) { s.Reach = []hub.Reachable{{Name: "dana", Again: true}} }, again},
		{func(s *hub.State) { s.Reach = []hub.Reachable{{Name: "dana", Clock: 14}} }, off},
	} {
		s := friends()
		x.change(&s)
		m, _ := people(t, s, 100, 30)
		one := strings.Join(strings.Fields(strings.NewReplacer("│", " ", "┃", " ").Replace(shows(m))), " ")
		if strings.Count(one, x.want) != 1 {
			t.Errorf("want %q once:\n%s", x.want, shows(m))
		}
	}
}

func TestInviteSurfacesIncomingRequest(t *testing.T) {
	m, f := people(t, friends(), 80, 24)
	send(t, m, "i", "a", "l", "i", "c", "e", "enter")
	has(t, m, "Invite Alice")
	if strings.Contains(shows(m), "╭─") || strings.Contains(shows(m), "╰─") {
		t.Errorf("invite should use left-rail callout, not rounded box:\n%s", shows(m))
	}
	// Peer uses the invite while the invite callout is still open.
	f.state.Requests = []hub.Waiting{{ID: "req-alice", Name: "alice", SaidName: "Alice", Asked: clock(14, 3)}}
	load(m, f)
	fits(t, m)
	has(t, m, "Alice wants to connect", "Enter to review", "Enter review")
	// Pressing Enter dismisses the invite callout and selects Alice's request for review.
	send(t, m, "enter")
	if m.invited != nil {
		t.Fatal("invite overlay stayed open after Enter")
	}
	has(t, m, "Approval required", "Alice wants to connect", "y confirm", "n refuse")
}

func TestPeopleEmptyFooterAndFluidNames(t *testing.T) {
	m, _ := people(t, hub.State{}, 100, 30)
	has(t, m, "No connected peers.", "i invite", "l paste link", "? keys", "q detach")
	if strings.Contains(shows(m), "Enter edit") || strings.Contains(shows(m), "p pause") {
		t.Errorf("empty People tab should not show Enter edit / p pause:\n%s", shows(m))
	}
	s := friends()
	s.Connections[0].Name = "alexandria_dev"
	m, _ = people(t, s, 125, 30)
	fits(t, m)
	has(t, m, "Alexandria dev")
}
