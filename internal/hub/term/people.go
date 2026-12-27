// The People tab: who is connected, what they may reach, links to send and to follow, and the door to other
// computers.
package term

import (
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/hub"
	"github.com/toxice/actum/internal/hub/look"
)

const noSessions = "No session is shared yet. You can tick one later with Enter."

// question is a list to tick: about one request, by its id, or with edit about one person, by name.
type question struct {
	id, name       string
	refuse, edit   bool
	conn, reach    bool            // of the person being changed, when the list was opened
	sessions, acts bool            // which of the two are listed
	ticked         map[string]bool // a session's id, or "agent/action"
	was            map[string]bool // ticked when the list was opened
	listed         map[string]bool // offered when the list was opened
	at             string          // the tick under the cursor
	whole          bool            // who it is about is on the screen
	since          time.Time       // since when; a y counts a second later
	lastTap        time.Time       // previous early y tap, to detect held-down key repeats
}

// invitation is the box with a link to send. The link is a secret: it is nowhere else.
type invitation struct {
	name, link string
	old        bool // they are connected already
}

type invitedMsg struct {
	invitation
	e *errs.Error
}

type openedMsg struct {
	n int
	e *errs.Error
}

func (m *model) connection(name string) *hub.Connected {
	if i := slices.IndexFunc(m.state.Connections, func(c hub.Connected) bool { return c.Name == name }); i >= 0 {
		return &m.state.Connections[i]
	}
	return nil
}

func (m *model) reached(name string) bool {
	return slices.ContainsFunc(m.state.Reach, func(r hub.Reachable) bool { return r.Name == name })
}

func (m *model) remote(name string) hub.RemotePerson {
	if i := slices.IndexFunc(m.state.Remote, func(p hub.RemotePerson) bool { return p.Name == name }); i >= 0 {
		return m.state.Remote[i]
	}
	return hub.RemotePerson{Name: name}
}

func (m *model) isRequest(id string) bool {
	return slices.ContainsFunc(m.state.Requests, func(r hub.Waiting) bool { return r.ID == id })
}

/* keys */

// peopleKey handles a key that only the People tab has; done is false for the others.
func (m *model) peopleKey(k string, at row) (cmd tea.Cmd, done bool) {
	switch k {
	case "p":
		if c := m.connection(at.key); c != nil {
			client, name, paused := m.c, at.key, !c.Paused
			words := [2]string{"Resuming ", "Resumed "}
			if paused {
				words = [2]string{"Pausing ", "Paused "}
			}
			return m.do(words[0]+at.name+"...", words[1]+at.name+".", func() *errs.Error { return client.Update(name, hub.Change{Paused: &paused}) }), true
		}
	case "y", "n":
		if m.isRequest(at.key) && !m.busy {
			q := &question{id: at.key, name: at.name, refuse: k == "n", sessions: true, acts: true, ticked: map[string]bool{}}
			q.at, m.ask = m.first(q), q
		}
	case "enter":
		m.change(at)
	case "l":
		m.writing, m.cur = "@link", len(m.draft["@link"])
		if !m.busy {
			m.setNote("", alertHint)
		}
	case "x":
		switch {
		case m.opening != 0 || strings.HasPrefix(m.state.Door, "https://"):
			c, ran := m.c, "Actum is closed to other computers."
			// shortcut: an own quick tunnel of Cloudflare passes for ours; have the hub say it if that is seen
			if d := m.state.Door; strings.HasPrefix(d, "https://") && !strings.HasSuffix(d, ".trycloudflare.com") {
				ran += " Your own tunnel may still lead here; end it too."
			}
			if cmd = m.do("Closing...", ran, c.Shut); cmd != nil {
				m.opening = 0
			}
			return cmd, true
		default:
			m.opens = true
		}
	default:
		return nil, false
	}
	return nil, true
}

// openAnswer is a key while "Open Actum?" is asked. Opening takes long, so it does not hold up other changes.
func (m *model) openAnswer(k string) tea.Cmd {
	switch k {
	case "n", "esc":
		m.opens = false
	case "y":
		m.openings++
		m.opens, m.opening = false, m.openings
		m.setNote("", alertHint)
		c, n := m.c, m.openings
		run := func() tea.Msg {
			_, e := c.Open("")
			return openedMsg{n, e}
		}
		if sp := m.startProgress(); sp != nil {
			return tea.Batch(run, sp)
		}
		return run
	}
	return nil
}

// change opens the list of what a person may reach.
func (m *model) change(at row) {
	if at.key == "" {
		return
	}
	c, reach := m.connection(at.key), m.reached(at.key)
	if c == nil && !reach {
		m.setNote("Nothing to change yet: "+at.name+" is not connected.", alertHint)
		return
	}
	q := &question{id: at.key, name: at.name, edit: true, conn: c != nil, reach: reach, sessions: c == nil || !c.Other, acts: c != nil,
		ticked: map[string]bool{}, was: map[string]bool{}, listed: map[string]bool{}}
	if q.sessions {
		for _, s := range m.state.Sessions {
			if slices.Contains(s.People, at.key) {
				q.ticked[s.ID], q.was[s.ID] = true, true
			}
		}
	}
	for _, o := range m.choices(q) {
		q.listed[o.key] = true
		if c != nil && !o.session && slices.Contains(c.Allowed, o.key) {
			q.ticked[o.key], q.was[o.key] = true, true
		}
	}
	q.at, m.ask = m.first(q), q
}

// checkAsk closes a list whose request or person is gone, and drops the ticks of what is gone from it.
func (m *model) checkAsk() {
	q := m.ask
	if q == nil {
		return
	}
	// the next key was meant for a question that is gone
	defer func() { m.swallow = m.swallow || m.ask == nil }()
	switch {
	case !q.edit && !m.isRequest(q.id):
		m.ask = nil
		m.setNote(q.name+"'s request is gone; nothing was sent.", alertHint)
	case q.edit && ((m.connection(q.id) != nil) != q.conn || m.reached(q.id) != q.reach):
		m.ask = nil
		if m.connection(q.id) != nil || m.reached(q.id) {
			m.setNote("The connection with "+q.name+" changed; nothing was saved.", alertHint)
		} else {
			m.setNote(q.name+" is gone; nothing was saved.", alertHint)
		}
	default:
		there := map[string]bool{}
		for _, o := range m.choices(q) {
			there[o.key] = true
		}
		for key := range q.ticked {
			if !there[key] {
				delete(q.ticked, key)
			}
		}
	}
}

type choice struct {
	key, label string
	session    bool
}

// choices is what can be ticked now: sessions first, then actions.
func (m *model) choices(q *question) (out []choice) {
	if q.sessions {
		for _, s := range m.state.Sessions {
			out = append(out, choice{s.ID, titled(s.Name), true})
		}
	}
	if q.acts {
		for _, o := range m.offered() {
			out = append(out, choice{o[0], o[1], false})
		}
	}
	return out
}

func (m *model) first(q *question) string {
	if c := m.choices(q); len(c) > 0 {
		return c[0].key
	}
	return ""
}

// answer is a key while a question is open.
func (m *model) answer(k string) tea.Cmd {
	q, c := m.ask, m.c
	if k == "n" || k == "esc" {
		m.ask = nil
		m.setNote("", alertHint)
		return nil
	}
	if k == "y" && !q.refuse {
		switch {
		case !q.whole:
			m.setNote("Widen the terminal to view peer details.", alertHint)
			return nil
		case m.clock().Sub(q.since) < boxTime:
			now := m.clock()
			if !q.lastTap.IsZero() && now.Sub(q.lastTap) < 150*time.Millisecond {
				q.since = now // a key held down auto-repeating never slips past the safety delay
			}
			q.lastTap = now
			m.setNote("Read the list first, then press y.", alertHint)
			return nil
		}
	}
	offered := m.choices(q)
	i := max(0, slices.IndexFunc(offered, func(o choice) bool { return o.key == q.at }))
	switch {
	case k == "y" && !m.busy:
		m.ask = nil
		m.setNote("", alertHint)
		if q.refuse {
			return m.do("Refusing "+q.name+"...", "Refused "+q.name+".", func() *errs.Error { return c.Refuse(q.id) })
		}
		sessions, allowed := []string{}, []string{} // only what is ticked and still offered
		sameSessions, sameActs := true, true
		for _, o := range offered {
			if o.session {
				sameSessions = sameSessions && q.ticked[o.key] == q.was[o.key]
			} else {
				sameActs = sameActs && q.ticked[o.key] == q.was[o.key]
			}
			switch {
			case !q.ticked[o.key]:
			case o.session:
				sessions = append(sessions, o.key)
			default:
				allowed = append(allowed, o.key)
			}
		}
		if !q.edit {
			// 0 is the hub's usual limit; asking to reach them too stays on the page, where it is off at first
			return m.do("Confirming "+q.name+"...", "Confirmed "+q.name+".", func() *errs.Error { return c.Confirm(q.id, allowed, sessions, 0, false) })
		}
		if sameSessions && sameActs {
			m.setNote("Nothing changed.", alertHint)
			return nil
		}
		if !sameActs { // a tick for what no agent offered just now, as of a broken file, stays
			kept := []string{}
			for _, x := range m.connection(q.id).Allowed {
				if !q.listed[x] && !slices.Contains(allowed, x) {
					kept = append(kept, x)
				}
			}
			allowed = append(kept, allowed...)
		}
		return m.do("Saving...", "Saved what "+q.name+" may reach.", func() *errs.Error {
			if !sameSessions {
				if e := c.Tick(q.id, sessions); e != nil {
					return e
				}
			}
			if sameActs {
				return nil
			}
			return c.Update(q.id, hub.Change{Allowed: &allowed})
		})
	case q.refuse || len(offered) == 0:
	case k == "up":
		q.at = offered[max(0, i-1)].key
	case k == "down":
		q.at = offered[min(len(offered)-1, i+1)].key
	case k == "space":
		if offered[i].key == q.at {
			q.ticked[q.at] = !q.ticked[q.at]
		}
		q.at = offered[i].key // else the entry under the cursor went: this press only shows where it is now
	}
	return nil
}

// offered is every action that can be ticked: what is sent, and how it reads.
func (m *model) offered() (out [][2]string) {
	for _, a := range m.state.Agents {
		for _, x := range a.Actions {
			out = append(out, [2]string{a.Name + "/" + x.Name, show(a.Name) + ": " + show(x.Name)})
		}
	}
	return out
}

/* names and links */

// entering says whether the input line takes a name or a link, not words for a conversation.
func entering(writing string) bool { return strings.HasPrefix(writing, "@") }

// askName opens the line for the name of an invite. On a person who is connected, an empty line means them.
func (m *model) askName(at row) {
	m.linkFor = ""
	if c := m.connection(at.key); m.tab == peopleTab && c != nil && !c.Other {
		m.linkFor = at.key
	}
	m.writing, m.cur = "@invite", len(m.draft["@invite"])
	if !m.busy {
		m.setNote("", alertHint)
	}
}

func (m *model) entryHint() string {
	switch m.writing {
	case "@link":
		return "Paste the invite link."
	case "@name":
		return "Name for this peer:"
	case "@gh-existing":
		return "Existing GitHub repo (owner/repo):"
	case "@gh-create":
		return "New GitHub repo name (Enter to create & upload):"
	}
	if m.linkFor != "" {
		return "Invite name (Enter alone creates a new link for " + show(m.linkFor) + "):"
	}
	return "Name for this peer:"
}

// leave is Esc on a name or link: one step back.
func (m *model) leave() {
	if !m.busy {
		m.setNote("", alertHint)
	}
	if m.writing == "@name" {
		m.writing, m.cur = "@link", len(m.draft["@link"])
		return
	}
	delete(m.draft, m.writing)
	delete(m.draft, "@name")
	m.writing = ""
}

// entered is Enter on a name or link. The line stays until the hub took it, so that it can be corrected.
func (m *model) entered() tea.Cmd {
	id, text := m.writing, string(m.draft[m.writing])
	if m.busy || m.state == nil {
		return nil
	}
	c := m.c
	switch id {
	case "@link":
		if text != "" {
			m.writing, m.cur = "@name", len(m.draft["@name"])
			m.setNote("", alertHint)
		}
	case "@invite":
		if text == "" {
			text = m.linkFor
		}
		if text == "" {
			return nil
		}
		m.busy = true
		m.setNote("Making a link...", alertProgress)
		run := func() tea.Msg {
			got, e := c.Invite(text, false, nil)
			return invitedMsg{invitation{text, got.Link, got.Moved}, e}
		}
		if sp := m.startProgress(); sp != nil {
			return tea.Batch(run, sp)
		}
		return run
	case "@gh-existing", "@gh-create":
		if m.fileUI != nil {
			return m.submitGitHubSend(m.fileUI.id, id, text)
		}
	case "@name":
		if text == "" {
			return nil
		}
		link, ran := string(m.draft["@link"]), "Asked "+show(text)+"'s hub. They have to say yes."
		if m.reached(text) {
			ran = "Saved the new address of " + show(text) + "."
		}
		m.busy = true
		m.setNote("Connecting...", alertProgress)
		run := func() tea.Msg { return doneMsg{ran, c.Connect(link, text, false), id, text} }
		if sp := m.startProgress(); sp != nil {
			return tea.Batch(run, sp)
		}
		return run
	}
	return nil
}

func (m *model) gotLink(msg invitedMsg) {
	m.busy = false
	if m.opening == 0 {
		m.busySince = time.Time{}
	}
	m.setNote("", alertHint)
	switch {
	case msg.e != nil:
		m.setNote(says(msg.e), alertError)
	case m.writing == "@invite": // else the user left, and no one is shown the link
		delete(m.draft, m.writing)
		m.writing, m.tab, m.detail, m.invited = "", peopleTab, false, &msg.invitation
	}
}

// invitedRequest returns the incoming connection request to surface while the invite box is open,
// preferring one that matches the invited peer name.
func (m *model) invitedRequest() *hub.Waiting {
	if m.state == nil || len(m.state.Requests) == 0 {
		return nil
	}
	if m.invited != nil {
		for i := range m.state.Requests {
			if m.state.Requests[i].Name == m.invited.name {
				return &m.state.Requests[i]
			}
		}
	}
	return &m.state.Requests[0]
}

// linkKey is a key while the box with the link is open.
func (m *model) linkKey(k string) tea.Cmd {
	switch k {
	case "enter":
		if req := m.invitedRequest(); req != nil {
			m.invited = nil
			m.setNote("", alertHint)
			m.tab, m.detail, m.scroll = peopleTab, false, 0
			rows := m.rowsOf(peopleTab)
			if i := slices.IndexFunc(rows, func(r row) bool { return r.key == req.ID }); i >= 0 {
				m.pick(peopleTab, i, rows)
			}
		}
	case "esc":
		m.invited = nil
		m.setNote("", alertHint)
	case "c":
		m.setNote("Copied. If it did not arrive, select the link above.", alertSuccess)
		return tea.SetClipboard(m.invited.link)
	}
	return nil
}

/* drawing */

// peopleKeys are the hints below the People tab.
func (m *model) peopleKeys() [][2]string {
	leave := "detach"
	if m.stops {
		leave = "quit"
	}
	if m.invited != nil {
		if m.invitedRequest() != nil {
			return [][2]string{{"Enter", "review"}, {"c", "copy link"}, {"Esc", "close"}, {"q", leave}}
		}
		return [][2]string{{"c", "copy link"}, {"Esc", "close"}, {"q", leave}}
	}
	door := "open"
	if m.opening != 0 || strings.HasPrefix(m.state.Door, "https://") {
		door = "close"
	}
	link := "paste link"
	if m.w < wide {
		link = "link"
	}
	keys := [][2]string{{"i", "invite"}, {"l", link}, {"x", door}}
	rows := m.rows()
	if len(rows) > 0 {
		at := rows[max(0, min(m.idx[peopleTab], len(rows)-1))]
		if m.isRequest(at.key) {
			keys = append(keys, [2]string{"y", "confirm"}, [2]string{"n", "refuse"})
		} else {
			c := m.connection(at.key)
			if c != nil || m.reached(at.key) {
				keys = append(keys, [2]string{"Enter", "edit"})
			}
			if c != nil {
				pause := "pause"
				if c.Paused {
					pause = "resume"
				}
				keys = append(keys, [2]string{"p", pause})
			}
		}
		if m.w >= wide {
			keys = append(keys, [2]string{"↑↓", "select"})
		}
	}
	if m.w >= narrow {
		keys = append(keys, [2]string{"Tab", "next"})
	}
	return append(keys, [2]string{"?", "keys"}, [2]string{"q", leave})
}

// personLine is one row of the list: the name, what they may reach, and at the end the count.
func (m *model) personLine(r row, sel bool) string {
	l := m.look()
	on := func(s lipgloss.Style) lipgloss.Style {
		if sel && m.color {
			return s.Background(l.Selected.GetBackground())
		}
		return s
	}
	plain := on(lipgloss.NewStyle())
	sp := func(n int) string { return plain.Render(strings.Repeat(" ", max(0, n))) }
	mid, tail := l.Dim, l.Faint
	if m.isRequest(r.key) {
		mid = l.Waits
	}
	name, mark := l.Bold, sp(1)
	if sel {
		mark = on(l.Accent).Render("┃")
		name = l.Accent.Bold(true)
	}
	end := r.tail
	if m.w < narrow {
		end = ""
	}
	room := max(0, m.w-5-ansi.StringWidth(end))
	text, may := r.mid, strings.HasPrefix(r.mid, "may reach ")
	nameW := 9
	if m.w >= wide {
		nameW = min(16, 9+(m.w-wide)/5)
	}
	nameCell := look.Cut(r.name, nameW)
	line := sp(1) + on(name).Render(nameCell) + sp(nameW-ansi.StringWidth(nameCell)) + sp(1)
	if may {
		line += on(mid).Render("may reach  ") + plain.Render(strings.TrimPrefix(text, "may reach "))
	} else {
		line += on(mid).Render(text)
	}
	line = look.Cut(line, room)
	return " " + mark + line + sp(room-ansi.StringWidth(line)) + sp(1) + on(tail).Render(end) + sp(1)
}

// peopleLines is the rows, and below them the details of the chosen one, or the callout with a link.
func (m *model) peopleLines(room int) []string {
	rows := m.rows()
	at := 0
	if len(rows) > 0 {
		at = max(0, min(m.idx[peopleTab], len(rows)-1))
	}
	list := func(n int) (out []string) {
		n = max(0, min(n, len(rows)))
		from := max(0, min(at-n/2, len(rows)-n))
		for i := from; i < from+n; i++ {
			out = append(out, m.personLine(rows[i], i == at))
		}
		return out
	}
	if m.invited != nil {
		var alert []string
		if req := m.invitedRequest(); req != nil {
			l := m.look()
			msg := "◆ " + show(req.Name) + " wants to connect — press Enter to review"
			if room >= 14 && m.w >= 24 {
				alert = m.callout("Approval required", wrap([]string{l.Bold.Render(msg)}, min(70, m.w)-4), true)
			} else {
				alert = wrap([]string{"  " + l.Waits.Bold(true).Render("┃ "+msg)}, m.w)
			}
		}
		availForBox := room
		if len(alert) > 0 {
			availForBox = max(1, room-len(alert)-1)
		}
		box := m.linkBox(availForBox)
		used := len(box)
		if len(alert) > 0 {
			used += len(alert) + 1
		}
		out := list(room - used - 1)
		if len(out) > 0 && (len(alert) > 0 || len(box) > 0) {
			out = append(out, "")
		}
		if len(alert) > 0 {
			out = append(out, alert...)
			out = append(out, "")
		}
		return append(out, box...)
	}
	if len(rows) == 0 {
		l := m.look()
		return wrap([]string{"",
			"  " + l.Bold.Render("No connected peers."),
			"",
			"  " + l.Dim.Render("Press ") + l.Bold.Render("i") + l.Dim.Render(" to invite someone, or ") + l.Bold.Render("l") + l.Dim.Render(" to paste an invite link."),
		}, m.w)
	}
	out := list(max(3, room-9))
	out = append(out, "")
	left := max(0, room-len(out))
	l := m.look()
	var d []string
	if r := rows[at]; m.isRequest(r.key) && m.w >= 20 {
		w := min(70, m.w)
		d = m.callout("Approval required", m.stylePeopleDetail(r.detail, w-6), true)
	} else {
		d = []string{"  " + l.Rule(max(0, m.w-4), r.name, "")}
		for _, x := range m.stylePeopleDetail(r.detail, max(1, m.w-5)) {
			d = append(d, "   "+x)
		}
	}
	m.scroll = max(0, min(m.scroll, len(d)-left))
	shown := slices.Clone(window(d, m.scroll, left))
	if left > 2 && m.scroll > 0 && len(shown) > 0 {
		shown[0] = "   " + l.Dim.Render("(more above)")
	}
	if left > 0 && m.scroll+left < len(d) && len(shown) > 0 {
		shown[len(shown)-1] = "   " + l.Dim.Render("(more below)")
	}
	return append(out, shown...)
}

func (m *model) stylePeopleDetail(lines []string, w int) (out []string) {
	l := m.look()
	w = max(1, w)
	for _, raw := range lines {
		switch {
		case raw == "":
			out = append(out, "")
		case strings.HasPrefix(raw, "Check code  "):
			code := strings.TrimPrefix(raw, "Check code  ")
			for i, ln := range wrap([]string{code}, max(1, w-12)) {
				if i == 0 {
					out = append(out, l.Dim.Render("Check code  ")+l.Bold.Render(ln))
				} else {
					out = append(out, "            "+l.Bold.Render(ln))
				}
			}
		case strings.HasPrefix(raw, "Sessions: "), strings.HasPrefix(raw, "Can reach you: "),
			strings.HasPrefix(raw, "Can use: "), strings.HasPrefix(raw, "Address: "), strings.HasPrefix(raw, "Paused: "):
			label, val, _ := strings.Cut(raw, ": ")
			prefix := label + ": "
			pw := ansi.StringWidth(prefix)
			for i, ln := range wrap([]string{val}, max(1, w-pw)) {
				if i == 0 {
					out = append(out, l.Dim.Render(prefix)+ln)
				} else {
					out = append(out, strings.Repeat(" ", pw)+ln)
				}
			}
		case strings.HasPrefix(raw, "Remove each other"), strings.HasPrefix(raw, "Your clock"), raw == "Not an Actum hub":
			for i, ln := range wrap([]string{raw}, max(1, w-2)) {
				if i == 0 {
					out = append(out, l.Faint.Render("⎿ ")+l.Dim.Render(ln))
				} else {
					out = append(out, "  "+l.Dim.Render(ln))
				}
			}
		default:
			out = append(out, wrap([]string{raw}, w)...)
		}
	}
	return out
}

// linkBox renders the invite link in a left-rail callout; the link lines stay bare at column 0 so manual
// drag selection copies only the URL.
func (m *model) linkBox(room int) []string {
	l := m.look()
	in := m.invited
	w := min(78, m.w)
	who := show(in.name)
	small := wrap([]string{"Widen the terminal to view the link. Press c to copy, Esc to close."}, m.w)
	if w < 20 {
		return small
	}
	tw := w - 4
	intro := wrap([]string{"Send " + who + " this link. It works once, for 24 hours."}, tw)
	var link []string
	// the link's lines are as wide as the window and stand outside the rail, so that a selection by hand holds only them
	for _, x := range strings.Split(ansi.Hardwrap(look.Clean(in.link), m.w, true), "\n") {
		link = append(link, l.Accent.Underline(true).Render(x))
	}
	after := "When " + who + " uses it, you are asked here first. Until you say yes and tick a session, " + who + " reaches nothing."
	if in.old {
		after = "It is a new address for your connection. What " + who + " may reach stays the same."
	}
	explain := wrap([]string{after}, tw)
	for i := range explain {
		explain[i] = l.Dim.Render(explain[i])
	}
	var closed []string
	if !strings.HasPrefix(in.link, "https://") {
		closed = wrap([]string{"Actum is closed, so this link works on this computer only. Press x on People to open it, then invite again."}, tw)
	}
	key := l.Selected.Bold(true)
	btnLine := key.Render(" c ") + " Copy the link   " + key.Render(" Esc ") + " Close"
	if m.invitedRequest() != nil {
		btnLine = m.filled(l.Waits).Bold(true).Render(" Enter ") + " Review request   " + btnLine
		if !m.color {
			btnLine = l.Bold.Render("[Enter]") + " Review request   " + l.Bold.Render("[c]") + " Copy the link   " + l.Bold.Render("[Esc]") + " Close"
		}
	}
	buttons := []string{btnLine}

	parts := [][]string{intro, link, explain, closed, buttons}
	at := 0 // where the link starts
	join := func(gap bool) (out []string) {
		for i, p := range parts {
			if len(p) > 0 && len(out) > 0 && gap {
				out = append(out, "")
			}
			if i == 1 {
				at = len(out)
			}
			out = append(out, p...)
		}
		return out
	}
	body := join(true)
	for _, drop := range []int{-1, 2, 0} { // the blank lines go first, then the words around the link
		if len(body)+1 <= room {
			break
		}
		if drop >= 0 {
			parts[drop] = nil
		}
		body = join(false)
	}
	if len(body)+1 > room {
		return small
	}
	out := m.calloutAt(w, "Invite "+who, body, false)
	copy(out[1+at:], link) // bare full-width link lines below the top header
	return out
}

// compare says how the user finds out whether a request comes from the person they invited.
func compare(r hub.Waiting) []string {
	if r.Check == "" {
		return nil
	}
	return []string{"Check code  " + look.Clean(r.Check), "Call " + show(r.Name) + ". Press y only if their screen shows the same code."}
}

// confirmLines is the list to tick, moved so that the cursor is in sight.
func (m *model) confirmLines(body int) []string {
	q, offered := m.ask, m.choices(m.ask)
	top := []string{"Confirm " + q.name + "? They can reach nothing until you tick it"}
	if q.edit {
		top = []string{"What may " + q.name + " reach?"}
	}
	if i := slices.IndexFunc(m.state.Requests, func(r hub.Waiting) bool { return r.ID == q.id }); !q.edit && i >= 0 {
		top = append(top, compare(m.state.Requests[i])...)
	}
	first := len(wrap(top, m.w-4)) // the lines that say who it is about
	whole := first <= body
	body = max(1, body)
	if i := slices.IndexFunc(m.state.Requests, func(r hub.Waiting) bool { return r.ID == q.id }); !q.edit && i >= 0 && m.state.Requests[i].BackInvite {
		top = append(top, "They also sent a way to reach them; to use it, confirm on the page.")
	}
	if q.sessions && len(m.state.Sessions) == 0 {
		top = append(top, noSessions)
	}
	n, cursor := 0, 0
	at := max(0, slices.IndexFunc(offered, func(o choice) bool { return o.key == q.at }))
	var list, ticked []string
	for i, o := range offered {
		if i == 0 || o.session != offered[i-1].session {
			head := "Actions"
			if o.session {
				head = "Sessions"
			}
			list = append(list, m.look().Dim.Render(head))
		}
		mark, box := "  ", "[ ] "
		if q.ticked[o.key] {
			box, n = "[x] ", n+1
			if j := slices.IndexFunc(m.state.Sessions, func(s hub.Session) bool { return s.ID == o.key }); o.session && j >= 0 {
				ticked = append(ticked, m.state.Sessions[j].Name)
			}
		}
		line := box + o.label
		if i == at {
			cursor = len(list)
			l := m.look()
			bar := l.Accent.Render("┃ ")
			if m.color {
				rowW := max(0, m.w-6)
				cut := look.Cut(line, rowW)
				padSp := strings.Repeat(" ", max(0, rowW-ansi.StringWidth(cut)))
				line = bar + l.Selected.Foreground(l.Accent.GetForeground()).Bold(true).Render(cut+padSp)
			} else {
				line = bar + l.Bold.Render(line)
			}
		} else {
			line = mark + line
		}
		list = append(list, line)
	}
	if len(offered) == 0 {
		list = []string{"No agent actions available."}
	}
	top = append(wrap(top, m.w-4), "Ticked: "+strconv.Itoa(n)+" of "+strconv.Itoa(len(offered)), "")
	warn := wrap(m.warnings(ticked...), m.w-4)
	if len(warn) > 0 {
		warn = append([]string{""}, warn...)
	}
	warn = warn[:min(len(warn), max(0, body/3))]
	room := max(1, body-len(top)-len(warn))
	if len(top)+room+len(warn) > body {
		top = top[:max(0, body-room-len(warn))]
	}
	if whole = whole && first <= len(top); !whole {
		q.since = time.Time{}
	} else if q.since.IsZero() {
		q.since = m.clock()
	}
	q.whole = whole
	out := append(append(top, window(list, cursor-room/2, room)...), warn...)
	for i := range out {
		out[i] = "  " + out[i]
	}
	return out
}

// people joins who reaches us, whom we reach and whom we asked, by name, as the page does.
func (m *model) people() (out []row) {
	type person struct {
		conn    *hub.Connected
		reach   *hub.Reachable
		pending *hub.PendingLink
	}
	all, names := map[string]*person{}, []string{}
	get := func(name string) *person {
		if all[name] == nil {
			all[name], names = &person{}, append(names, name)
		}
		return all[name]
	}
	for i, c := range m.state.Connections {
		get(c.Name).conn = &m.state.Connections[i]
	}
	for i, r := range m.state.Reach {
		get(r.Name).reach = &m.state.Reach[i]
	}
	for i, p := range m.state.Pending {
		get(p.Name).pending = &m.state.Pending[i]
	}
	for _, name := range names {
		p, who := all[name], show(name)
		var d, may, uses []string
		tail := ""
		for _, s := range m.state.Sessions {
			if slices.Contains(s.People, name) {
				may = append(may, titled(s.Name))
			}
		}
		if len(may) > 0 {
			d = append(d, "Sessions: "+strings.Join(may, ", "))
		}
		if c := p.conn; c != nil {
			for _, o := range m.offered() {
				if slices.Contains(c.Allowed, o[0]) {
					uses = append(uses, o[1])
				}
			}
			may = append(may, uses...)
			if len(uses) == 0 {
				uses = []string{"nothing yet"}
			}
			count := strconv.Itoa(c.Used) + " of " + strconv.Itoa(c.PerHour)
			tail = count + " this hour"
			if c.Paused {
				tail = "paused"
				d = append(d, "Paused: cannot reach you until you resume (p)")
			} else {
				d = append(d, "Can reach you: "+count+" calls this hour")
			}
			d = append(d, "Can use: "+strings.Join(uses, ", "))
			if c.Other {
				d = append(d, "Not an Actum hub")
			}
			if c.Address != "" {
				d = append(d, "Address: "+look.Clean(c.Address))
			}
		} else if p.reach != nil {
			d = append(d, "Cannot reach you")
		}
		if p.reach != nil {
			d = append(d, "You can reach them at "+look.Clean(p.reach.Address))
		}
		if p.conn != nil && p.conn.Again || p.reach != nil && p.reach.Again {
			d = append(d, "Remove each other on the page (o opens it), then connect again: Actum changed on one side since you connected.")
		}
		if p.reach != nil && p.reach.Clock != 0 {
			d = append(d, "Your clock and "+who+"'s differ by "+strconv.Itoa(p.reach.Clock)+" minutes. Nothing is sent until that is fixed.")
		}
		mid := "may reach nothing yet"
		if len(may) > 0 {
			mid = "may reach " + strings.Join(may, ", ")
		}
		if (p.conn != nil && !p.conn.Other || p.conn == nil && p.reach != nil) && !m.remote(name).Online {
			tail = strings.TrimSpace("not online  " + tail)
		}
		if a := p.pending; a != nil {
			words := map[string]string{"waiting": "You requested to connect " + ago(a.Asked) + ". Waiting for approval.",
				"refused": "They refused your request.", "failed": "Your connection request did not go through."}[a.State]
			if p.conn == nil && p.reach == nil {
				mid = map[string]string{"waiting": "asked, waiting for approval", "refused": "refused", "failed": "not connected"}[a.State]
			}
			d = append(d, words)
			if a.State == "waiting" && a.Check != "" {
				d = append(d, "Check code  "+look.Clean(a.Check), "Read it to "+who+" on the phone.")
			}
		}
		out = append(out, row{key: name, name: who, detail: d, mid: mid, tail: tail})
	}
	return out
}

func ago(t time.Time) string {
	switch d := time.Since(t); {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return strconv.Itoa(int(d.Minutes())) + " min ago"
	case d < 24*time.Hour:
		return strconv.Itoa(int(d.Hours())) + " h ago"
	default:
		return strconv.Itoa(int(d.Hours()/24)) + " days ago"
	}
}
