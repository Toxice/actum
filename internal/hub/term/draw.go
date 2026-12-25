package term

import (
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/toxice/actum/internal/hub"
	"github.com/toxice/actum/internal/hub/look"
)

/* drawing */

func (m *model) View() tea.View {
	screen, cursor := m.draw()
	v := tea.NewView(screen)
	v.AltScreen, v.WindowTitle, v.Cursor = true, "ActumHub", cursor
	return v
}

func (m *model) look() look.Look { return look.New(m.color, !m.light) }

// wrap breaks the lines to the width w.
func wrap(lines []string, w int) (out []string) {
	for _, l := range lines {
		// Hardwrap after Wrap: a line that is still too wide would be cut, and its end never read
		out = append(out, strings.Split(ansi.Hardwrap(ansi.Wrap(l, max(1, w), ""), max(1, w), true), "\n")...)
	}
	return out
}

// window is the n lines of lines that start at from, moved so that they are full.
func window(lines []string, from, n int) []string {
	from = max(0, min(from, len(lines)-n))
	return lines[from:min(len(lines), from+max(0, n))]
}

// header is what stands above every tab: the large logo where there is room for it.
func (m *model) header() []string {
	l := m.look()
	waits := ""
	if n := m.waits(); n > 0 {
		words := " wait for you"
		if n == 1 {
			words = " waits for you"
		}
		waits = l.Waits.Bold(true).Render("◆ " + strconv.Itoa(n) + words)
	}
	var names []string
	door := ""
	if s := m.state; s != nil {
		door = look.Clean(s.Door)
		for _, c := range s.Connections {
			names = append(names, show(c.Name))
		}
		for _, r := range s.Reach {
			if !slices.Contains(names, show(r.Name)) {
				names = append(names, show(r.Name))
			}
		}
	}
	// the door on this computer is for agents, not for the user: only a public one is shown
	public := strings.HasPrefix(door, "https://")
	// until the hub has reached itself there
	slow := ""
	if public && !m.state.Checked {
		slow = l.Dim.Render("A new address can take a minute to work.")
	}
	rule := "  " + l.Rule(max(0, m.w-4), "", "")
	tight := m.h < 16

	var out []string
	if m.h >= 30 && m.w >= narrow {
		outside := ""
		switch {
		case public:
			outside = l.Good.Render("Open  ") + door
		case m.state != nil:
			outside = l.Dim.Render("Outside  ") + "Closed"
		}
		connected := ""
		if n := len(names); n > 0 {
			list := names[0]
			if n > 1 {
				list = strings.Join(names[:n-1], ", ") + l.Dim.Render(" and ") + names[n-1]
			}
			connected = l.Dim.Render("Connected to ") + list
		}
		text := []string{l.Bold.Render("ActumHub") + l.Dim.Render(" "+m.version), outside, connected, slow}
		out = append(out, "")
		for i, logo := range l.Logo() {
			out = append(out, "   "+logo+"    "+text[i])
		}
		out = append(out, "", m.right(m.tabLine(), waits), rule)
		return out
	}
	mark := "  " + l.Mark()
	switch {
	case slow != "":
		mark += "  " + l.Good.Render("Open") + "  " + slow
	case public && len(names) > 0:
		mark += "  " + l.Good.Render("Open") + l.Dim.Render("  "+strings.Join(names, ", "))
	case len(names) > 0:
		mark += "  " + l.Dim.Render(strings.Join(names, ", "))
	}
	out = append(out, m.right(mark, waits))
	if !tight {
		out = append(out, "")
	}
	return append(out, m.tabLine(), rule)
}

// right puts tail at the right end of the line s; s is cut to leave it in sight.
func (m *model) right(s, tail string) string {
	if tail == "" {
		return s
	}
	room := max(0, m.w-2-ansi.StringWidth(tail))
	return pad(s, room) + tail
}

func (m *model) tabLine() string {
	l := m.look()
	var counts [tabs]int
	if m.state != nil {
		counts = [tabs]int{len(m.sessionRows()), len(m.rowsOf(peopleTab)), len(m.state.Agents), 0}
	}
	out := []string{}
	for i, name := range []string{"Sessions", "People", "Agents", "Activity"} {
		n := ""
		if counts[i] > 0 {
			n = " " + strconv.Itoa(counts[i])
		}
		switch {
		case i != m.tab:
			name = l.Dim.Render(" "+name) + l.Faint.Render(n+" ")
		case !m.color:
			name = l.Bold.Render("[" + name + n + "]")
		default:
			st := m.filled(l.Accent)
			name = st.Bold(true).Render(" "+name+" ") + st.Render(strings.TrimPrefix(n+" ", " "))
		}
		out = append(out, name)
	}
	return "  " + strings.Join(out, " ")
}

// filled is a style with c's color behind the letters.
func (m *model) filled(c lipgloss.Style) lipgloss.Style {
	on := "#13111c"
	if m.light {
		on = "#ffffff"
	}
	return lipgloss.NewStyle().Background(c.GetForeground()).Foreground(lipgloss.Color(on))
}

// allKeys is what ? shows.
var allKeys = []string{
	"Tab, Shift+Tab, ← →   next or last tab", "↑ ↓   choose", "PgUp PgDn   read on, or back",
	"Sessions: Enter write to both, Esc keep the text and leave",
	"Sessions: p pause or go on", "Sessions: y allow, a ask each time, n refuse",
	"People: y confirm, n refuse, p pause or resume", "People, confirming: space tick, y send",
	"Agents: s stop or start, r reload", "Narrow window: Enter details, Esc back",
	"o open the page", "? this list", "q leave",
}

func (m *model) footer() (foot []string, input int) {
	l := m.look()
	rule := "  " + l.Rule(max(0, m.w-4), "", "")
	leave := "q leaves, the hub stays on"
	if m.stops {
		leave = "q stops the hub"
	}
	var message string
	switch {
	case m.writing != "" && m.talk(m.writing) == nil:
		message = "That conversation is gone. Esc closes this line."
	case m.state == nil:
	case m.ask != nil && m.ask.refuse:
		message = "Refuse " + m.ask.name + "? y/n"
	case m.refusing != "":
		message = "Refuse? y/n"
	case m.note != "":
		message = m.note
	case len(m.state.Problems) > 0:
		p := m.state.Problems[0]
		message = "Problem: " + look.Clean(p.Message) + " (" + look.Clean(p.Fix) + ")"
	}
	if message != "" {
		foot = wrap([]string{message}, m.w)
	}
	foot = append(foot, rule)
	input = -1
	var keys []string
	switch {
	case m.help:
		keys = []string{"any key closes"}
	case m.state != nil && m.ask != nil && m.ask.refuse:
		keys = []string{"y refuse   n or Esc close"}
	case m.state != nil && m.ask != nil:
		keys = []string{"↑↓ move   space tick   y send   n or Esc close"}
	case m.writing != "" || m.state != nil && m.tab == sessionsTab:
		line, hints := m.sessionFoot()
		if line != "" {
			input = len(foot)
		}
		below := "  " + l.Keys(max(0, m.w-2), hints...)
		// the warning takes the two lines there are, so that the box above does not move
		if m.writing == "" && m.drawn != nil && m.box.armed != "" {
			text := wrap([]string{"This text may not be shown whole here. Press " + m.box.armed + " again to allow it anyway."}, max(1, m.w-2))
			line, below = "  "+l.Waits.Bold(true).Render(text[0]), ""
			if len(text) > 1 {
				below = "  " + l.Waits.Bold(true).Render(strings.Join(text[1:], " "))
			}
		}
		foot = append(foot, line, below)
		if m.h >= 16 {
			foot = append(foot, "")
		}
		return foot, input
	case m.state == nil:
		keys = []string{leave}
	default:
		tabKeys := ""
		switch m.tab {
		case peopleTab:
			tabKeys = "p pause or resume   "
			if rows := m.rows(); len(rows) > 0 && m.isRequest(rows[m.idx[m.tab]].key) {
				tabKeys = "y confirm   n refuse   "
			}
		case agentsTab:
			tabKeys = "s stop or start   r reload   "
		}
		if m.w < narrow {
			tabKeys += "Enter details   Esc back   "
		} else {
			tabKeys += "PgUp PgDn details   "
		}
		keys = []string{tabKeys + "↑↓ move   Tab next   ? all keys", leave + "   more on the page: o opens it"}
	}
	return append(foot, wrap(keys, m.w)...), input
}

func (m *model) draw() (string, *tea.Cursor) {
	m.drawn = nil
	head := m.header()
	foot, input := m.footer()
	room := max(0, m.h-len(head)-len(foot))

	var mid []string
	switch {
	case m.lost != nil:
		mid = []string{"ActumHub is not running.", "Trying again every 2 seconds."}
		if m.lost.Code != "hub_not_running" {
			mid = append(mid, "", says(m.lost))
		}
		mid = wrap(mid, m.w)
	case m.state == nil:
		mid = []string{"Asking the hub..."}
	case m.help:
		mid = m.boxed("All keys", wrap(allKeys, min(70, m.w)-6), false)
	case m.ask != nil && !m.ask.refuse:
		mid = m.confirmLines(max(1, room))
	case m.tab == sessionsTab:
		mid = m.sessionLines(room)
	default:
		mid = m.listLines(max(1, room))
	}
	if m.tab == sessionsTab {
		foot, input = m.footer() // its hints follow what was just drawn; its height stays
	}
	for len(mid) < room {
		mid = append(mid, "")
	}
	all := append(append(head, mid[:room]...), foot...)
	if len(all) > m.h {
		all = all[:max(0, m.h)]
	}
	for i := range all {
		all[i] = ansi.Truncate(all[i], max(0, m.w), "…")
	}
	var cursor *tea.Cursor
	if y := len(head) + room + input; input >= 0 && m.writing != "" && y < m.h {
		_, at := m.inputLine()
		cursor = tea.NewCursor(at, y)
	}
	return strings.Join(all, "\n"), cursor
}

// boxed is a box of at most 70 cells, indented where there is room.
func (m *model) boxed(title string, lines []string, waits bool) []string {
	w := min(70, m.w)
	if w < 8 {
		return lines
	}
	indent := strings.Repeat(" ", min(3, m.w-w))
	out := strings.Split(m.look().Box(w, title, lines, waits), "\n")
	for i := range out {
		out[i] = indent + out[i]
	}
	return out
}

// confirmLines is the question about a request, with the list moved so that the cursor is in sight.
func (m *model) confirmLines(body int) []string {
	q, offered := m.ask, m.offered()
	top := []string{"Confirm " + q.name + "? They can use nothing until you tick actions"}
	if i := slices.IndexFunc(m.state.Requests, func(r hub.Waiting) bool { return r.ID == q.id }); i >= 0 && m.state.Requests[i].BackInvite {
		top = append(top, "They also sent a way to reach them; to use it, confirm on the page.")
	}
	n := 0
	at := max(0, slices.IndexFunc(offered, func(o [2]string) bool { return o[0] == q.at }))
	list := make([]string, len(offered))
	for i, o := range offered {
		mark, box := "  ", "[ ] "
		if q.ticked[o[0]] {
			box, n = "[x] ", n+1
		}
		if i == at {
			mark = "> "
		}
		list[i] = mark + box + o[1]
		if i == at {
			list[i] = m.look().Accent.Render(list[i])
		}
	}
	if len(offered) == 0 {
		list = []string{"Your agents offer nothing to use right now."}
	}
	top = append(wrap(top, m.w), "Ticked: "+strconv.Itoa(n)+" of "+strconv.Itoa(len(offered)), "")
	room := max(1, body-len(top))
	if len(top)+room > body {
		top = top[:max(0, body-room)]
	}
	return append(top, window(list, at-room/2, room)...)
}

func (m *model) listLines(body int) []string {
	rows := m.rows()
	if len(rows) == 0 {
		empty := [tabs]string{"", "No connections yet. Invite or connect on the page.", "No agents.", "Nothing has happened yet."}[m.tab]
		return wrap([]string{empty}, m.w)
	}
	left, right := m.w, 0
	if m.w >= narrow {
		left = min(32, m.w*2/5)
		right = m.w - left - 3
	}
	details := func(w int) []string {
		d := wrap(rows[m.idx[m.tab]].detail, w)
		if m.tab == peopleTab && w >= 20 && m.isRequest(rows[m.idx[m.tab]].key) {
			d = strings.Split(m.look().Box(w, "Waits for you", wrap(rows[m.idx[m.tab]].detail, w-4), true), "\n")
		}
		m.scroll = max(0, min(m.scroll, len(d)-body))
		shown := slices.Clone(window(d, m.scroll, body))
		if m.scroll+body < len(d) {
			shown[len(shown)-1] = "(more below)"
		}
		return shown
	}
	if right == 0 && m.detail {
		return details(m.w)
	}
	list := make([]string, len(rows))
	for i, r := range rows {
		mark := "  "
		if i == m.idx[m.tab] {
			mark = "> "
		}
		list[i] = ansi.Truncate(mark+r.label, left, "…")
		if i == m.idx[m.tab] {
			list[i] = m.look().Accent.Render(list[i])
		}
	}
	list = window(list, m.idx[m.tab]-body/2, body)
	if right == 0 {
		return list
	}
	d := details(right)
	out := make([]string, body)
	for i := range out {
		var a, b string
		if i < len(list) {
			a = list[i]
		}
		if i < len(d) {
			b = d[i]
		}
		out[i] = a + strings.Repeat(" ", max(0, left-ansi.StringWidth(a))) + " │ " + b
	}
	return out
}
