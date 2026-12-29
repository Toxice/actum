// The Sessions tab: the sessions that agents share, their conversations and what waits for the user.
package term

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/hub"
	"github.com/toxice/actum/internal/hub/look"
)

const (
	boxTime  = time.Second // a box must have been on the screen this long before a yes
	maxDraft = 16 << 10
	wide     = 90 // from here the rows have the columns of the large screen
	notHere  = "(contains right-to-left text; open the session to read it)"
)

// foreign is what look.Clean puts for a text it cannot show; it points at the page, which has no sessions.
var foreign = look.Clean("א")

var lineBreaks = regexp.MustCompile(`\r\n|[\n\v\f\r\x{85}\x{2028}\x{2029}]`)

func tidy(s string) string {
	if c := look.Clean(s); c != foreign {
		return c
	}
	return notHere
}

// textLines is a message as lines that are safe to draw, and whether it could be shown.
func textLines(text string) (out []string, ok bool) {
	for _, l := range lineBreaks.Split(text, -1) {
		c := look.Clean(l)
		if c == foreign {
			return []string{notHere}, false
		}
		out = append(out, c)
	}
	return out, true
}

// pad is s in exactly n cells.
func pad(s string, n int) string {
	s = look.Cut(s, n)
	return s + strings.Repeat(" ", max(0, n-ansi.StringWidth(s)))
}

func held(k *hub.Talk) (out []hub.Message) {
	if k == nil {
		return nil
	}
	for _, x := range k.Messages {
		if x.State == "held" && x.From != "" {
			out = append(out, x)
		}
	}
	return out
}

// far splits a name of a friend's session into the friend and the session; person is "" for one of ours.
func far(name string) (person, session string) {
	if p, s, ok := strings.Cut(name, "/"); ok {
		return p, s
	}
	return "", name
}

// titled is a session's name as it reads.
func titled(name string) string {
	_, s := far(name)
	return tidy(show(s))
}

// whose is titled, with the friend's name before that of a friend's session.
func whose(name string) string {
	if p, _ := far(name); p != "" {
		return tidy(show(p)) + "'s " + titled(name)
	}
	return titled(name)
}

// friend is the person of a conversation with a session of another computer, or "".
func friend(k *hub.Talk) string {
	p, _ := far(k.A)
	if p == "" {
		p, _ = far(k.B)
	}
	return p
}

func other(k *hub.Talk, name string) string {
	if k.A == name {
		return k.B
	}
	return k.A
}

// sessionRow is a pending file send, a conversation, or a session that has none yet. a is ours.
type sessionRow struct {
	key, a, b string
	talk      *hub.Talk
	pending   *hub.PendingSend
}

func (r sessionRow) title() string {
	if r.pending != nil {
		return whose(r.a) + " -> " + whose(r.b) + " (file)"
	}
	if r.talk == nil {
		return titled(r.a)
	}
	return whose(r.a) + " and " + whose(r.b)
}

func newest(k *hub.Talk) time.Time {
	if k == nil || len(k.Messages) == 0 {
		return time.Time{}
	}
	return k.Messages[len(k.Messages)-1].At
}

// sessionRows is what waits for the user, then by the newest message; then the sessions without a conversation.
func (m *model) sessionRows() (out []sessionRow) {
	if m.state == nil {
		return nil
	}
	for i := range m.state.PendingSends {
		ps := &m.state.PendingSends[i]
		out = append(out, sessionRow{key: "file " + ps.ID, a: ps.From, b: ps.To, pending: ps})
	}
	talking := map[string]bool{}
	var talks []sessionRow
	for i := range m.state.Talks {
		k := &m.state.Talks[i]
		talking[k.A], talking[k.B] = true, true
		a, b := k.A, k.B
		if p, _ := far(a); p != "" {
			a, b = b, a
		}
		talks = append(talks, sessionRow{key: k.ID, a: a, b: b, talk: k})
	}
	slices.SortStableFunc(talks, func(x, y sessionRow) int {
		if a, b := len(held(x.talk)) > 0, len(held(y.talk)) > 0; a != b {
			if a {
				return -1
			}
			return 1
		}
		return newest(y.talk).Compare(newest(x.talk))
	})
	out = append(out, talks...)
	for _, s := range m.state.Sessions {
		if !talking[s.Name] {
			out = append(out, sessionRow{key: "session " + s.ID, a: s.Name})
		}
	}
	return out
}

func (m *model) session(name string) hub.Session {
	if p, short := far(name); p != "" {
		x := hub.Session{Name: name, Status: "away"}
		sessions := m.remote(p).Sessions
		if i := slices.IndexFunc(sessions, func(s hub.RemoteSession) bool { return s.Name == short }); i >= 0 {
			x.Agent, x.Status = sessions[i].Agent, sessions[i].Status
		}
		return x
	}
	if i := slices.IndexFunc(m.state.Sessions, func(s hub.Session) bool { return s.Name == name }); i >= 0 {
		return m.state.Sessions[i]
	}
	return hub.Session{Name: name, Status: "away"}
}

func (m *model) talk(id string) *hub.Talk {
	if m.state != nil {
		if i := slices.IndexFunc(m.state.Talks, func(k hub.Talk) bool { return k.ID == id }); i >= 0 {
			return &m.state.Talks[i]
		}
	}
	return nil
}

// selected is the row under the cursor of the Sessions tab.
func (m *model) selected() (sessionRow, bool) {
	rows := m.sessionRows()
	if len(rows) == 0 {
		return sessionRow{}, false
	}
	return rows[max(0, min(m.idx[sessionsTab], len(rows)-1))], true
}

// waits counts what waits for the user: pending file sends, conversations with held messages, and people who ask.
func (m *model) waits() (n int) {
	if m.state == nil {
		return 0
	}
	n = len(m.state.PendingSends)
	for i := range m.state.Talks {
		if len(held(&m.state.Talks[i])) > 0 {
			n++
		}
	}
	return n + len(m.state.Requests)
}

/* keys */

// sessionKey handles a key on the Sessions tab; done is false for a key that every tab has.
func (m *model) sessionKey(k string) (cmd tea.Cmd, done bool) {
	r, ok := m.selected()
	talk := r.talk
	open := m.w >= narrow || m.detail // the conversation is in sight
	if ok && r.pending != nil && open {
		switch k {
		case "n", "g", "e", "o", "p", "r", "c", "esc":
			return m.pendingSendKey(r.pending, k), true
		}
	}
	switch k {
	case "up", "down":
		if m.w < narrow && m.detail {
			m.scrollBy(map[string]int{"up": -1, "down": 1}[k])
			return nil, true
		}
		step := 1
		if k == "up" {
			step = -1
		}
		m.pick(sessionsTab, m.idx[sessionsTab]+step, m.rows())
		m.back = 0
	case "pgup":
		m.scrollBy(-5)
	case "pgdown":
		m.scrollBy(5)
	case "enter":
		switch {
		case !ok:
		case !open:
			m.detail = true
		case talk == nil:
			m.setNote("No conversation yet: one starts when a session writes to the other.", alertHint)
		default:
			m.writing, m.cur = talk.ID, len(m.draft[talk.ID])
		}
	case "y", "a":
		d := m.drawn
		switch {
		case d == nil || talk == nil || d.talk != talk.ID || m.busy || m.answered: // nothing was shown to say yes to
		case !d.end || !d.last:
			m.box.at += d.view
			m.box.early = true
		case m.clock().Sub(m.box.since) < boxTime:
			now := m.clock()
			if !m.box.lastTap.IsZero() && now.Sub(m.box.lastTap) < 150*time.Millisecond {
				m.box.since = now // a key held down auto-repeating never slips past the safety delay
			}
			m.box.lastTap = now
			m.box.early = true
		case d.unsure && m.box.armed != k:
			m.box.armed, m.box.since = k, m.clock()
		default:
			how := map[string]string{"y": "allow", "a": "each"}[k]
			c, id, seen := m.c, d.talk, d.seen
			return m.answerWith("Allowing...", "Allowed.", func() *errs.Error { return c.Answer(id, how, seen) }), true
		}
	case "n":
		if talk != nil && !m.busy && !m.answered && (len(held(talk)) > 0 || talk.State == "asked") {
			m.refusing = talk.ID
		}
	case "p":
		if talk == nil || talk.State == "refused" || m.answered {
			return nil, true
		}
		how, running, ran := "pause", "Pausing...", "Paused."
		if talk.State == "paused" {
			how, running, ran = "go_on", "Resuming...", "Resumed."
		}
		c, id := m.c, talk.ID
		return m.answerWith(running, ran, func() *errs.Error { return c.Answer(id, how, nil) }), true
	case "t":
		if talk == nil || talk.State == "refused" || m.answered {
			return nil, true
		}
		next := !talk.AfterTurnOnly
		running, ran := "Setting after turn...", "Only after its turn."
		if !next {
			running, ran = "Setting mid-task...", "Mid-task delivery."
		}
		c, id := m.c, talk.ID
		return m.answerWith(running, ran, func() *errs.Error { return c.SetAfterTurnOnly(id, next) }), true
	default:
		return nil, false
	}
	return nil, true
}

// answerWith sends an answer; no other one follows until the screen has the state after it.
func (m *model) answerWith(running, ran string, f func() *errs.Error) tea.Cmd {
	cmd := m.do(running, ran, f)
	m.answered = m.answered || cmd != nil
	return cmd
}

func (m *model) clock() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}

// scrollBy moves what is below the rows: the held messages, or the conversation.
func (m *model) scrollBy(n int) {
	if d := m.drawn; d != nil {
		m.box.at += max(-d.view, min(d.view, n)) // never past what was not shown
		return
	}
	m.back = max(0, m.back-n)
}

func (m *model) refuseTalk(k string) tea.Cmd {
	c, id := m.c, m.refusing
	switch {
	case k == "n" || k == "esc":
		m.refusing = ""
	case k == "y" && !m.busy:
		m.refusing = ""
		return m.answerWith("Refusing...", "Refused.", func() *errs.Error { return c.Answer(id, "refuse", nil) })
	}
	return nil
}

// typing is a key while the input line is written.
func (m *model) typing(k, text string) tea.Cmd {
	d := m.draft[m.writing]
	m.cur = max(0, min(m.cur, len(d)))
	switch k {
	case "esc":
		if entering(m.writing) {
			m.leave()
			return nil
		}
		m.writing = ""
	case "enter":
		if entering(m.writing) {
			return m.entered()
		}
		if m.busy || m.talk(m.writing) == nil {
			return nil
		}
		id, sent := m.writing, string(d)
		m.writing = ""
		if strings.TrimSpace(sent) == "" {
			return nil
		}
		m.busy = true
		m.setNote("Sending...", alertProgress)
		c := m.c
		run := func() tea.Msg { return doneMsg{"Sent.", c.Write(id, sent), id, sent} }
		if sp := m.startProgress(); sp != nil {
			return tea.Batch(run, sp)
		}
		return run
	case "backspace":
		if m.cur > 0 {
			m.draft[m.writing] = slices.Delete(d, m.cur-1, m.cur)
			m.cur--
		}
	case "delete":
		if m.cur < len(d) {
			m.draft[m.writing] = slices.Delete(d, m.cur, m.cur+1)
		}
	case "ctrl+u":
		if m.cur > 0 {
			m.draft[m.writing] = slices.Delete(d, 0, m.cur)
			m.cur = 0
		}
	case "ctrl+w", "alt+backspace":
		if m.cur > 0 {
			from := m.cur
			for from > 0 && unicode.IsSpace(d[from-1]) {
				from--
			}
			for from > 0 && !unicode.IsSpace(d[from-1]) {
				from--
			}
			m.draft[m.writing] = slices.Delete(d, from, m.cur)
			m.cur = from
		}
	case "left":
		m.cur = max(0, m.cur-1)
	case "right":
		m.cur = min(len(d), m.cur+1)
	case "home", "ctrl+a":
		m.cur = 0
	case "end", "ctrl+e":
		m.cur = len(d)
	default:
		m.insert(text)
	}
	return nil
}

// insert puts typed or pasted text at the cursor, as one line without anything invisible.
func (m *model) insert(text string) {
	if m.draft == nil {
		m.draft = map[string][]rune{}
	}
	d := m.draft[m.writing]
	size := len(string(d))
	var add []rune
	for _, r := range lineBreaks.ReplaceAllString(text, " ") {
		if r == '\t' {
			r = ' '
		}
		if m.writing == "@link" && unicode.IsSpace(r) { // a link that was broken into lines
			continue
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) && r != '\u200c' && r != '\u200d' {
			continue
		}
		if size += len(string(r)); size > maxDraft {
			break
		}
		add = append(add, r)
	}
	m.cur = max(0, min(m.cur, len(d)))
	m.draft[m.writing] = slices.Insert(d, m.cur, add...)
	m.cur += len(add)
}

// inputLine is the line to write to both, or to type a name or a link, and the column of its cursor. It scrolls to keep the cursor in sight.
func (m *model) inputLine() (string, int) {
	l := m.look()
	id := m.writing
	if id == "" {
		if r, ok := m.selected(); ok && r.talk != nil {
			id = r.talk.ID
		}
	}
	label := map[string]string{
		"@invite":      "Name ",
		"@name":        "Name ",
		"@link":        "Link ",
		"@gh-existing": "Repo ",
		"@gh-create":   "New repo ",
	}[id]
	d, room := m.draft[id], max(1, m.w-5-len(label))
	prompt := "  " + l.Dim.Render(label) + l.Accent.Bold(true).Render("❯ ")
	if m.writing == "" {
		if len(d) == 0 {
			return prompt + l.Faint.Render("Message both sessions..."), 0
		}
		return prompt + l.Dim.Render(look.Cut(string(d), room)), 0
	}
	cur := max(0, min(m.cur, len(d)))
	from := cur
	for w := 0; from > 0; from-- {
		if w += ansi.StringWidth(string(d[from-1])); w > room-1 {
			break
		}
	}
	return prompt + look.Cut(string(d[from:]), room), 4 + len(label) + ansi.StringWidth(string(d[from:cur]))
}

// sessionFoot is the input line, empty where there is none, and the key hints.
func (m *model) sessionFoot() (input string, keys [][2]string) {
	leave := "detach"
	if m.stops {
		leave = "quit"
	}
	r, ok := m.selected()
	waiting := len(held(r.talk)) > 0
	open := m.w >= narrow || m.detail
	switch {
	case entering(m.writing):
		input, _ = m.inputLine()
		back := "cancel"
		if m.writing == "@name" {
			back = "back"
		}
		return input, [][2]string{{"Enter", "ok"}, {"Esc", back}}
	case m.writing != "" && m.talk(m.writing) == nil:
		input, _ = m.inputLine()
		return input, [][2]string{{"Esc", "close"}}
	case m.writing != "":
		input, _ = m.inputLine()
		return input, [][2]string{{"Enter", "send"}, {"Esc", "cancel"}}
	case !ok:
		return "", [][2]string{{"Tab", "next"}, {"?", "keys"}, {"q", leave}}
	case waiting && open:
		l := m.look()
		switch d := m.drawn; {
		case m.box.early && d != nil && (!d.end || !d.last):
			return "  " + l.Dim.Render("Read to the end first (PgDn)."), [][2]string{{"PgDn", "more"}, {"↑↓", "select"}, {"Tab", "next"}, {"?", "keys"}, {"q", leave}}
		case d != nil && d.end && d.last && m.clock().Sub(m.box.since) < boxTime && m.box.armed == "":
			return "  " + l.Dim.Render("Read message first (1s)"), [][2]string{{"↑↓", "select"}, {"Tab", "next"}, {"?", "keys"}, {"q", leave}}
		}
		if d := m.drawn; d != nil && (!d.end || !d.last) {
			return "", [][2]string{{"PgDn", "more"}, {"↑↓", "select"}, {"Tab", "next"}, {"?", "keys"}, {"q", leave}}
		}
		return "", [][2]string{{"↑↓", "select"}, {"Tab", "next"}, {"?", "keys"}, {"q", leave}}
	}
	keys = [][2]string{{"↑↓", "select"}}
	if r.talk != nil && open {
		input, _ = m.inputLine()
		pause := "pause"
		if r.talk.State == "paused" {
			pause = "resume"
		}
		keys = append(keys, [2]string{"Enter", "write"}, [2]string{"p", pause})
	} else if !open {
		keys = append(keys, [2]string{"Enter", "open"})
	}
	if m.w >= wide {
		keys = append(keys, [2]string{"i", "invite"})
	}
	return input, append(keys, [2]string{"Tab", "next"}, [2]string{"?", "keys"}, [2]string{"q", leave})
}

/* drawing */

// sessionLayout shares exact column budgets between the Sessions header and rowLine.
type sessionLayout struct {
	compact    bool
	showHeader bool
	showAgentA bool
	showWho    bool
	showAgentB bool
	nameA      int
	agentA     int
	wire       int
	nameB      int
	who        int
	talksCol   int
}

func sessionCols(w, h int) sessionLayout {
	switch {
	case w < narrow:
		return sessionLayout{compact: true}
	case w >= wide:
		// Left prefix " ┃ ● " is 5 cells; nameA(11)+1+agentA(13)+1+wire(11)+2 = 39 -> Talks to at col 44.
		// Above 100 cols, expand nameA, nameB, and who proportionally so wide terminals avoid early truncation.
		extra := max(0, min(w-100, 44))
		addA := extra / 3
		addB := extra / 2
		addWho := min(6, extra-addA-addB)
		return sessionLayout{
			showHeader: h >= 30,
			showAgentA: true,
			showWho:    true,
			showAgentB: true,
			nameA:      11 + addA,
			agentA:     13,
			wire:       11,
			nameB:      16 + addB,
			who:        6 + addWho,
			talksCol:   44 + addA,
		}
	case w >= 76:
		return sessionLayout{
			showWho:    true,
			showAgentB: true,
			nameA:      13,
			wire:       8,
			nameB:      16,
			who:        6,
		}
	default:
		// 60..75 cols: drop "you" and agent names so rows never clip "you" into "yo…" or pad spaces into "…".
		// Left prefix (5) + dot (3) + nameA (14) + sp (1) + wire (6) + sp (2) + dot (2) = 33; leave room for Last ("paused" = 6).
		return sessionLayout{
			nameA: 14,
			wire:  6,
			nameB: max(12, w-42),
		}
	}
}

// sessionGroup classifies a row into urgency buckets inspired by multi-session triage views.
func sessionGroup(r sessionRow) string {
	switch {
	case r.pending != nil || len(held(r.talk)) > 0:
		return "NEEDS YOU"
	case r.talk != nil:
		return "ACTIVE"
	default:
		return "SHARED"
	}
}

func (m *model) sessionLines(room int) []string {
	rows := m.sessionRows()
	if len(rows) == 0 {
		l := m.look()
		return wrap([]string{"",
			"  " + l.Bold.Render("No shared sessions."),
			"",
			"  " + l.Dim.Render("Run ") + l.Bold.Render("actum setup") + l.Dim.Render(" once, then ") + l.Bold.Render("/share") + l.Dim.Render(" in your coding agent (or ") + l.Bold.Render("actum share --tmux <name>") + l.Dim.Render(")."),
		}, m.w)
	}
	if m.w < narrow && m.detail {
		return m.panel(room)
	}
	at := max(0, min(m.idx[sessionsTab], len(rows)-1))
	cols := sessionCols(m.w, m.h)
	var out []string
	if cols.showHeader {
		l := m.look()
		head := pad("   "+l.Faint.Render("This computer"), cols.talksCol) + l.Faint.Render("Talks to")
		out = append(out, pad(head, m.w-6)+l.Faint.Render("Last"))
	}
	listBudget := len(rows)
	if m.w >= narrow {
		reserve := 9 // the conversation under the rows
		if len(held(rows[at].talk)) > 0 {
			reserve = 14
		}
		listBudget = max(min(len(rows), 3), room-len(out)-reserve)
	} else {
		listBudget = room
	}
	groups := map[string]bool{}
	for _, r := range rows {
		groups[sessionGroup(r)] = true
	}
	showGroups := m.w >= narrow && m.h >= 24 && len(rows) >= 3 && len(groups) >= 2 && listBudget >= len(rows)+len(groups)
	if showGroups {
		l := m.look()
		prev := ""
		for i, r := range rows {
			if g := sessionGroup(r); g != prev {
				label := l.Faint.Render(g)
				if g == "NEEDS YOU" {
					label = l.Waits.Bold(true).Render(g)
				}
				out = append(out, "   "+label)
				prev = g
			}
			out = append(out, m.rowLine(r, i == at))
		}
	} else {
		n := min(len(rows), max(0, listBudget))
		from := max(0, min(at-n/2, len(rows)-n))
		for i := from; i < from+n; i++ {
			out = append(out, m.rowLine(rows[i], i == at))
		}
	}
	if m.w < narrow {
		return out
	}
	out = append(out, "")
	return append(out, m.panel(room-len(out))...)
}

// last is the Last column.
func (m *model) last(k *hub.Talk) (string, bool) {
	switch {
	case k == nil:
		return "", false
	case len(held(k)) > 0:
		return "waits", true
	case k.State == "paused" || k.State == "refused":
		return k.State, false
	case len(k.Messages) == 0:
		return "", false
	}
	switch d := m.clock().Sub(newest(k)); {
	case d < time.Minute:
		return "now", false
	case d < time.Hour:
		return strconv.Itoa(int(d.Minutes())) + " min", false
	case d < 24*time.Hour:
		return strconv.Itoa(int(d.Hours())) + " h", false
	default:
		return strconv.Itoa(int(d.Hours()/24)) + " d", false
	}
}

func (m *model) rowLine(r sessionRow, sel bool) string {
	l := m.look()
	// every part of a chosen row has its background, as each ends with a reset
	on := func(s lipgloss.Style) lipgloss.Style {
		if sel && m.color {
			return s.Background(l.Selected.GetBackground())
		}
		return s
	}
	plain := on(lipgloss.NewStyle())
	sp := func(n int) string { return plain.Render(strings.Repeat(" ", max(0, n))) }
	cell := func(s lipgloss.Style, text string, n int) string {
		text = look.Cut(text, n)
		return on(s).Render(text) + sp(n-ansi.StringWidth(text))
	}
	dot := func(status string) string {
		switch status {
		case "working":
			return on(l.Good).Render("●")
		case "idle":
			return on(l.Faint).Render("○")
		}
		return on(l.Faint).Render("·")
	}
	a := m.session(r.a)
	when, waits := m.last(r.talk)
	if r.pending != nil {
		when, waits = "file", true
	}
	wire := l.Faint
	if waits {
		wire = l.Waits
	} else if sel {
		wire = l.Accent
	}
	line := sp(1) + dot(a.Status) + sp(1)
	name := titled(r.a)
	who := "you"
	if p, _ := far(r.b); p != "" {
		who = tidy(show(p))
	}
	cols := sessionCols(m.w, m.h)
	switch {
	case cols.compact:
		if r.talk != nil {
			name += " ╌ " + whose(r.b)
		}
		line += on(l.Bold).Render(name)
	default:
		line += cell(l.Bold, name, cols.nameA) + sp(1)
		if cols.showAgentA {
			line += cell(l.Dim, tidy(a.Agent), cols.agentA) + sp(1)
		}
		if r.talk == nil && r.pending == nil {
			line += on(l.Faint).Render("no conversation yet")
			break
		}
		b := m.session(r.b)
		bName := titled(r.b)
		if !cols.showWho {
			bName = whose(r.b)
		}
		line += on(wire).Render(strings.Repeat("╌", cols.wire)) + sp(2) + dot(b.Status) + sp(1) + cell(l.Bold, bName, cols.nameB)
		if cols.showWho {
			line += sp(1) + cell(lipgloss.NewStyle(), who, cols.who)
		}
		if cols.showAgentB {
			line += on(l.Dim).Render(tidy(b.Agent))
		}
	}
	tail := l.Faint
	if waits {
		tail = l.Waits
	}
	mark := sp(1)
	if sel {
		mark = on(l.Accent).Render("┃")
	}
	// column 1 is the mark, and the age ends two cells before the window does
	room := max(0, m.w-5-ansi.StringWidth(when))
	line = look.Cut(line, room)
	return " " + mark + line + sp(room-ansi.StringWidth(line)) + sp(1) + on(tail).Render(when) + sp(1)
}

// panel is what is below the rows: a pending file send, the box of what waits, or the conversation.
func (m *model) panel(room int) []string {
	r, _ := m.selected()
	if r.pending != nil {
		m.box = boxState{}
		return m.pendingSendBox(r.pending, room)
	}
	if len(held(r.talk)) > 0 {
		return m.askedBox(r.talk, room)
	}
	m.box = boxState{}
	return m.conversation(r, room)
}

// warnings says what the user cannot rely on with these sessions.
func (m *model) warnings(names ...string) (out []string) {
	for _, n := range names {
		s := m.session(n)
		if s.Blind {
			out = append(out, titled(n)+": Actum cannot verify whether this session asks before acting.")
		}
		if s.Asks {
			out = append(out, titled(n)+" can act without asking you: every message to it waits for you.")
		}
	}
	return out
}

// status is where the last message of the conversation is.
func (m *model) status(k *hub.Talk) string {
	switch {
	case k.State == "refused":
		return "You refused this conversation."
	case k.State == "paused" && k.Stopped:
		return "Paused. Press p to resume."
	case k.State == "paused":
		return "Auto-paused after 20 messages. Press p to resume."
	case len(k.Messages) == 0:
		return ""
	}
	last := k.Messages[len(k.Messages)-1]
	from, _ := far(last.From)
	if p := friend(k); p != "" && from == "" { // it left from here
		switch {
		case last.State == "sent":
			return tidy(show(p)) + "'s computer has the last message."
		case last.State == "waiting" && !m.remote(p).Online:
			return tidy(show(p)) + " is not online. It is sent when they are."
		}
	}
	by, to := "your", []string{k.B, k.A}
	if last.From != "" {
		to = []string{other(k, last.From)}
		by = whose(last.From) + "'s"
	}
	switch last.State {
	case "waiting":
		if last.From == "" {
			return "Not read by both sessions yet."
		}
		return whose(to[0]) + " has not read it yet."
	case "read":
		for _, n := range to {
			if m.session(n).Status == "working" {
				return whose(n) + " has " + by + " last message and is working."
			}
		}
	}
	return ""
}

func (m *model) conversation(r sessionRow, room int) []string {
	l := m.look()
	k := r.talk
	title, tail := r.title(), ""
	if k != nil {
		tail = strconv.Itoa(k.Hour) + " of 60 messages this hour"
		if m.w < wide {
			tail = strconv.Itoa(k.Hour) + " of 60 this hour"
		}
		if k.AfterTurnOnly {
			tail = "after turn · " + tail
		}
	}
	out := []string{"  " + l.Rule(max(0, m.w-4), title, tail)}
	if m.h >= 30 {
		out = append(out, "")
	}
	indent := func(s lipgloss.Style, lines ...string) (in []string) {
		for _, x := range wrap(lines, m.w-5) {
			in = append(in, "   "+s.Render(x))
		}
		return in
	}
	var foot, list []string
	if k == nil {
		foot = append(indent(l.Faint, "No conversation yet. A conversation starts when one session writes to the other."), m.treeLines(l.Dim, m.warnings(r.a)...)...)
	} else {
		if s := m.status(k); s != "" {
			if strings.HasSuffix(s, "is working.") {
				foot = append(foot, m.prefixedLines(l.Accent.Render("✳ "), l.Dim, s)...)
			} else {
				foot = append(foot, indent(l.Faint, s)...)
			}
		}
		foot = append(foot, m.treeLines(l.Dim, m.warnings(r.a, r.b)...)...)
		for _, x := range k.Messages {
			who, name := l.Bold, "You"
			if x.From != "" {
				name = author(x)
			}
			if x.From == r.a {
				who = l.Accent.Bold(true)
			}
			text, _ := textLines(x.Text)
			for _, a := range x.Attachments {
				text = append(text, "[file] "+tidy(a.Name)+" ("+formatSize(a.Size)+")")
			}
			if x.State == "refused" {
				text = append(text, "(refused, not delivered)")
			}
			start := "   " + l.Faint.Render(x.At.Local().Format("15:04")) + "  " + pad(who.Render(look.Cut(name, 13)), 14)
			if m.w < narrow {
				list = append(list, start)
				list = append(list, indent(lipgloss.NewStyle(), text...)...)
				continue
			}
			for i, t := range wrap(text, m.w-26) {
				if i > 0 {
					start = strings.Repeat(" ", 24)
				}
				list = append(list, start+t)
			}
		}
	}
	avail := max(0, room-len(out)-len(foot)-1)
	m.back = max(0, min(m.back, len(list)-avail))
	end := len(list) - m.back
	startIdx := max(0, end-avail)
	above := startIdx > 0 && avail >= 3
	below := m.back > 0 && avail >= 3+(map[bool]int{true: 1}[above])
	msgAvail := avail
	if above {
		msgAvail--
	}
	if below {
		msgAvail--
	}
	startIdx = max(0, end-msgAvail)
	if above {
		out = append(out, "   "+l.Faint.Render("↑ "+strconv.Itoa(startIdx)+" earlier lines (PgUp)"))
	}
	out = append(out, list[startIdx:end]...)
	if below {
		out = append(out, "   "+l.Faint.Render("↓ "+strconv.Itoa(m.back)+" newer lines (PgDn)"))
	}
	if len(list) > 0 && len(foot) > 0 {
		out = append(out, "")
	}
	return append(out, foot...)
}

func (m *model) prefixedLines(prefix string, s lipgloss.Style, lines ...string) (out []string) {
	pw := ansi.StringWidth(prefix)
	for _, x := range lines {
		for i, ln := range wrap([]string{x}, max(1, m.w-5-pw)) {
			if i == 0 {
				out = append(out, "   "+prefix+s.Render(ln))
			} else {
				out = append(out, "   "+strings.Repeat(" ", pw)+s.Render(ln))
			}
		}
	}
	return out
}

func (m *model) treeLines(s lipgloss.Style, lines ...string) []string {
	return m.prefixedLines(m.look().Faint.Render("⎿ "), s, lines...)
}

// author is who wrote x: a session, or with Person the friend themselves.
func author(x hub.Message) string {
	if p, _ := far(x.From); p != "" && x.Person {
		return tidy(show(p))
	}
	return whose(x.From) // never "You", nor the name of one of ours
}

// boxState is how far the held messages of one conversation were shown. It starts again when what it counted moves,
// and when other messages are held: the lines that were counted may then be other ones.
type boxState struct {
	talk, ids       string
	width, at, high int
	early           bool      // y or a was pressed before the end or before 1s
	page            string    // what the last page shows, "" while it is not shown
	since           time.Time // when that page came on the screen
	lastTap         time.Time // previous early y/a tap, to detect held-down key repeats
	armed           string    // the key that was pressed once on a text that may not be shown whole
}

// drawnBox is the box on the screen: a yes is about it and nothing else.
type drawnBox struct {
	talk      string
	seen      []string // the held messages that the box holds
	end, last bool     // every line of it has been shown; the last page is on the screen
	view      int      // lines of it that fit
	unsure    bool     // a text of it was not shown
}

// narrowed breaks the lines that are wider than w by either measure: a terminal may count every character of an
// emoji on its own.
func narrowed(lines []string, w int) (out []string) {
	for _, l := range lines {
		if ansi.StringWidthWc(l) <= w {
			out = append(out, l)
			continue
		}
		part, used := "", 0
		for l != "" {
			c, width := ansi.FirstGraphemeCluster(l, ansi.GraphemeWidth)
			if width = max(width, ansi.StringWidthWc(c)); used+width > w && part != "" {
				out, part, used = append(out, part), "", 0
			}
			part, used, l = part+c, used+width, l[len(c):]
		}
		out = append(out, part)
	}
	return out
}

func (m *model) askedBox(k *hub.Talk, room int) []string {
	l := m.look()
	list := held(k)
	w := min(70, m.w)
	tw := w - 6
	small := []string{"Widen the terminal to read the pending message."}
	if w < 20 {
		return wrap(small, m.w)
	}
	from, to := list[0].From, other(k, list[0].From)
	bold := func(n string) string { return l.Bold.Render(whose(n)) }
	intro := l.Bold.Render("Your session ") + bold(from) + " wants to talk to your " + bold(to) + "."
	wrote := bold(from) + " wrote to your " + bold(to) + "."
	mine := to // the session of this computer whose setting decides
	comes, _ := far(from)
	goes, _ := far(to)
	switch {
	case comes != "":
		intro = l.Bold.Render(tidy(show(comes))+"'s session ") + l.Bold.Render(titled(from)) + " wants to talk to your " + bold(to) + "."
	case goes != "":
		mine = from
		intro = l.Bold.Render("Your session ") + bold(from) + " wants to write to " + bold(to) + "."
		wrote = "Your " + bold(from) + " wrote to " + bold(to) + "."
	}
	// held both ways, with a friend: a yes also sends our own agent's words, so each says where it goes
	ours, theirs := "", ""
	for _, x := range list {
		if p, _ := far(x.From); p != "" {
			theirs = x.From
		} else {
			ours = x.From
		}
	}
	both := friend(k) != "" && ours != "" && theirs != ""
	if both {
		intro = l.Bold.Render("Your ") + bold(ours) + " and " + bold(theirs) + " both wrote."
		wrote = intro
	}
	var foot []string
	switch {
	case both && k.State == "asked":
		foot = []string{"If you allow it, later messages arrive without asking.", "Your agent's own permission settings stay as they are."}
	case k.State == "asked" && !m.session(mine).Asks:
		foot = []string{"If you allow it, later messages arrive without asking.", "Your agent's own permission settings stay as they are."}
	case k.State != "asked":
		intro = wrote
		if k.EachTime {
			foot = []string{"Each message here requires your approval."}
		}
	}
	footStart := len(foot)
	foot = append(foot, m.warnings(k.A, k.B)...)

	var content []string
	var ids []string
	unsure := false
	tooWide := func(l string) bool { return ansi.StringWidthWc(l) > tw }
	for i, x := range list {
		ids = append(ids, x.ID)
		if i > 0 {
			content = append(content, "")
		}
		if len(list) > 1 || x.Person { // what a friend typed never passes for their agent's words
			label := author(x) + ", " + x.At.Local().Format("15:04")
			if both {
				if p, _ := far(x.From); p != "" {
					label += ", goes to your " + titled(ours)
				} else {
					label += ", goes to " + tidy(show(friend(k)))
				}
			}
			for _, line := range wrap([]string{label + ":"}, tw) {
				content = append(content, l.Dim.Render(line))
			}
		}
		text, ok := textLines(x.Text)
		if !ok {
			unsure = true // or one key would allow what nobody saw
			content = append(content, wrap(append(text, "You have not seen this text here."), tw)...)
			continue
		}
		text = narrowed(wrap(text, tw-2), tw-2)
		if slices.ContainsFunc(text, tooWide) {
			unsure = true
			content = append(content, wrap([]string{"(this text cannot be shown here, open the session to read it)", "You have not seen this text here."}, tw)...)
			continue
		}
		text[0] = `"` + text[0]
		text[len(text)-1] += `"`
		content = append(content, text...)
		if len(x.Attachments) > 0 {
			content = append(content, renderAttachmentLines(x.Attachments, tw, l)...)
		}
	}

	head := wrap([]string{intro}, tw)
	var dim []string
	for i, line := range foot {
		if i >= footStart {
			for j, ln := range wrap([]string{line}, max(1, tw-2)) {
				if j == 0 {
					dim = append(dim, l.Faint.Render("⎿ ")+l.Dim.Render(ln))
				} else {
					dim = append(dim, "  "+l.Dim.Render(ln))
				}
			}
			continue
		}
		for _, ln := range wrap([]string{line}, tw) {
			dim = append(dim, l.Dim.Render(ln))
		}
	}
	// top header rule, two blanks around the text, one before the buttons, and the buttons
	full := len(dim) == 0
	r := room - len(head) - len(dim) - 5
	if !full && r >= min(len(content), 3) || full && r+1 >= min(len(content), 3) {
		full = true
		if len(dim) == 0 {
			r++
		}
	} else {
		full = false
		content = append(append(content, ""), dim...) // read with the rest
		r = room - len(head) - 2
	}
	total := len(content)
	r = min(total, r)
	if r < min(total, 2) {
		return wrap(small, m.w)
	}
	view := r
	if total > r {
		view = r - 1 // the last line says that there is more
	}

	st := &m.box
	if key := strings.Join(ids, " "); st.talk != k.ID || st.ids != key || st.width != w {
		*st = boxState{talk: k.ID, ids: key, width: w}
	}
	st.at = max(0, min(st.at, total-view))
	if st.at <= st.high {
		st.high = max(st.high, st.at+view)
	}
	end := st.high >= total
	last := st.at+view >= total
	page := ""
	if end && last {
		page = ansi.Strip(strings.Join(slices.Concat(head, content[st.at:], dim), "\n"))
	}
	if page != st.page {
		st.page, st.since, st.armed = page, m.clock(), ""
	}
	st.early = st.early && (page == "" || m.clock().Sub(st.since) < boxTime)
	m.drawn = &drawnBox{talk: k.ID, seen: ids, end: end, last: last, view: view, unsure: unsure}

	shown := slices.Clone(content[st.at : st.at+view])
	if total > r {
		more := ""
		if st.at+view < total {
			more = l.Bold.Render("(more below)")
		}
		shown = append(shown, more)
	}
	each := "Ask me each time"
	if k.EachTime {
		each = "Stop asking each time"
	}
	ready := end && last && m.clock().Sub(st.since) >= boxTime
	no := l.Selected.Bold(true)
	var yes string
	switch {
	case !m.color:
		yes = l.Bold.Render("[y]") + " Allow"
	case ready:
		yes = m.filled(l.Waits).Bold(true).Render(" y ") + " Allow"
	default:
		yes = l.Selected.Foreground(l.Dim.GetForeground()).Bold(true).Render(" y ") + l.Dim.Render(" Allow · 1s")
	}
	buttons := yes + "   " + no.Render(" n ") + " Refuse   " + no.Render(" a ") + " " + each

	body := head
	if full {
		body = append(append(body, ""), shown...)
		if len(dim) > 0 {
			body = append(append(body, ""), dim...)
		}
		body = append(body, "")
	} else {
		body = append(body, shown...)
	}
	return m.callout("Approval required", append(body, buttons), true)
}
