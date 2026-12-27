package term

import (
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/toxice/actum/internal/hub/look"
)

/* drawing */

func (m *model) View() tea.View {
	screen, cursor := m.draw()
	v := tea.NewView(screen)
	v.AltScreen, v.WindowTitle, v.Cursor = true, "Actum", cursor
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

// header is the 1-line live chrome bar above every tab, followed by the tab strip and rule.
func (m *model) header() []string {
	l := m.look()
	waits := ""
	if n := m.waits(); n > 0 {
		waits = l.Waits.Bold(true).Render("◆ " + strconv.Itoa(n) + " pending")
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
	slow := ""
	if public && !m.state.Checked {
		slow = l.Dim.Render("A new address can take a minute to work.")
	}
	rule := "  " + l.Rule(max(0, m.w-4), "", "")
	tight := m.h < 16

	mark := "  " + l.Mark()
	if m.version != "" && m.w >= 48 {
		mark += l.Dim.Render(" " + m.version)
	}
	switch {
	case slow != "":
		mark += "  " + l.Good.Render("● Open") + "  " + slow
	case public:
		mark += "  " + l.Good.Render("● Open")
		if m.w >= 90 {
			mark += l.Dim.Render(" (" + door + ")")
		}
		if len(names) > 0 {
			mark += l.Dim.Render(" · ") + strings.Join(names, ", ")
		}
	case m.state != nil:
		if m.w >= 72 {
			mark += "   " + l.Dim.Render("Outside: ") + "Closed"
			if len(names) > 0 {
				mark += l.Dim.Render(" · ") + strings.Join(names, ", ")
			}
		} else if len(names) > 0 {
			mark += "  " + l.Dim.Render(strings.Join(names, ", "))
		}
	}

	out := []string{m.right(mark, waits)}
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
			tab := l.Selected.Bold(true)
			cnt := l.Selected.Foreground(l.Accent.GetForeground())
			name = tab.Render(" "+name) + cnt.Render(n+" ")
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
	"Tab, Shift+Tab, ← →   switch tab", "↑ ↓   select", "PgUp PgDn   scroll details",
	"Sessions: Enter message both, Esc keep draft and close",
	"Sessions: p pause or resume", "Sessions: y allow, a ask each time, n refuse",
	"Sessions, People: i invite peer", "People: l paste link, Enter edit, x open or close",
	"People: y confirm, n refuse, p pause or resume", "Permissions: space tick, y send or save, Esc back",
	"Agents: s stop or start, r reload", "Narrow window: Enter details, Esc back",
	"o open web UI   ? this list   q quit",
}

func (m *model) footer() (foot []string, input int) {
	l := m.look()
	rule := "  " + l.Rule(max(0, m.w-4), "", "")
	leave := "detach"
	if m.stops {
		leave = "quit"
	}
	var message string
	kind := alertHint
	switch {
	case entering(m.writing) && m.note == "":
		message, kind = m.entryHint(), alertHint
	case m.writing != "" && !entering(m.writing) && m.talk(m.writing) == nil:
		message, kind = "That conversation is gone. Esc closes this line.", alertError
	case m.writing != "" && !entering(m.writing) && m.talk(m.writing) != nil && m.talk(m.writing).State == "paused" && m.talk(m.writing).Stopped:
		message, kind = "Sending resumes this conversation.", alertHint
	case m.state == nil:
	case m.ask != nil && m.ask.refuse:
		message, kind = "Refuse "+m.ask.name+"? y/n", alertConfirm
	case m.refusing != "":
		message, kind = "Refuse? y/n", alertConfirm
	case m.opens:
		message, kind = "Open Actum to the internet? y/n", alertConfirm
	case m.opening != 0: // stays in sight while the user does other things
		message, kind = strings.TrimSpace("Opening... "+m.note), alertProgress
	case m.note != "":
		message, kind = m.note, m.noteKind
	case len(m.state.Problems) > 0:
		p := m.state.Problems[0]
		message, kind = "Problem: "+look.Clean(p.Message)+" ("+look.Clean(p.Fix)+")", alertError
	}
	if message != "" {
		foot = m.alertLines(message, kind)
	}
	foot = append(foot, rule)
	input = -1
	var hints [][2]string
	switch {
	case m.help:
		hints = [][2]string{{"any key", "close"}}
	case m.state != nil && m.ask != nil && m.ask.refuse:
		hints = [][2]string{{"y", "refuse"}, {"n / Esc", "cancel"}}
	case m.state != nil && m.ask != nil && m.ask.edit:
		hints = [][2]string{{"↑↓", "select"}, {"space", "tick"}, {"y", "save"}, {"Esc", "back"}}
	case m.state != nil && m.ask != nil:
		hints = [][2]string{{"↑↓", "select"}, {"space", "tick"}, {"y", "send"}, {"n / Esc", "cancel"}}
	case m.state != nil && m.opens:
		hints = [][2]string{{"y", "open"}, {"n / Esc", "cancel"}}
	case m.writing != "" || m.state != nil && (m.tab == sessionsTab || m.tab == peopleTab):
		var line string
		if m.writing == "" && m.tab == peopleTab {
			hints = m.peopleKeys()
		} else {
			line, hints = m.sessionFoot()
		}
		if m.writing != "" && line != "" {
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
		hints = [][2]string{{"q", leave}}
	default:
		if m.tab == agentsTab {
			hints = append(hints, [2]string{"s", "stop/start"}, [2]string{"r", "reload"})
		}
		if m.w < narrow {
			hints = append(hints, [2]string{"Enter", "details"}, [2]string{"Esc", "back"})
		} else {
			hints = append(hints, [2]string{"PgUp/PgDn", "scroll"})
		}
		hints = append(hints, [2]string{"o", "web UI"}, [2]string{"↑↓", "select"}, [2]string{"Tab", "next"}, [2]string{"?", "keys"}, [2]string{"q", leave})
	}
	foot = append(foot, "  "+l.Keys(max(0, m.w-2), hints...))
	if m.h >= 16 {
		foot = append(foot, "")
	}
	return foot, input
}

// alertLines styles the footer notice line by semantic kind with hanging indent.
func (m *model) alertLines(message string, kind alertKind) []string {
	l := m.look()
	var prefix string
	style := l.Dim
	switch kind {
	case alertError:
		prefix, style = l.Bad.Bold(true).Render("✗ "), l.Bad
	case alertConfirm:
		prefix, style = l.Waits.Bold(true).Render("? "), l.Bold
	case alertSuccess:
		prefix, style = l.Good.Render("✓ "), l.Dim
	case alertProgress:
		prefix, style = l.Dim.Render("… "), l.Dim
	}
	padW := 2
	if prefix != "" {
		padW = 4
	}
	lines := wrap([]string{message}, max(1, m.w-padW))
	for i := range lines {
		if i == 0 {
			lines[i] = "  " + prefix + style.Render(lines[i])
		} else {
			lines[i] = strings.Repeat(" ", padW) + style.Render(lines[i])
		}
	}
	return lines
}

func (m *model) draw() (string, *tea.Cursor) {
	m.drawn = nil
	head := m.header()
	foot, input := m.footer()
	room := max(0, m.h-len(head)-len(foot))

	var mid []string
	switch {
	case m.lost != nil:
		mid = []string{"Actum is not running.", "Retrying every 2 seconds."}
		if m.lost.Code != "hub_not_running" {
			mid = append(mid, "", says(m.lost))
		}
		mid = wrap(mid, m.w)
	case m.state == nil:
		mid = []string{"Connecting to hub..."}
	case m.help:
		mid = m.boxed("All keys", wrap(allKeys, min(70, m.w)-6), false)
	case m.ask != nil && !m.ask.refuse:
		mid = m.confirmLines(room)
	case m.tab == sessionsTab:
		mid = m.sessionLines(room)
	case m.tab == peopleTab:
		mid = m.peopleLines(room)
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
	return m.boxedAt(min(70, m.w), title, lines, waits)
}

func (m *model) boxedAt(w int, title string, lines []string, waits bool) []string {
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

// callout renders a left-rail callout of at most 70 cells, indented where there is room.
func (m *model) callout(title string, lines []string, waits bool) []string {
	w := min(70, m.w)
	if w < 8 {
		return lines
	}
	indent := strings.Repeat(" ", min(2, m.w-w))
	out := strings.Split(m.look().Callout(w, title, lines, waits), "\n")
	for i := range out {
		out[i] = indent + out[i]
	}
	return out
}

func (m *model) listLines(body int) []string {
	rows := m.rows()
	if len(rows) == 0 {
		empty := [tabs]string{"", "", "No agents.", "Nothing has happened yet."}[m.tab]
		return wrap([]string{"", "  " + empty}, m.w)
	}
	at := max(0, min(m.idx[m.tab], len(rows)-1))
	if m.w < narrow && m.detail {
		return m.listDetail(rows[at], body)
	}
	n := len(rows)
	if m.w >= narrow {
		n = min(n, max(min(n, 3), body-9))
	} else {
		n = min(n, body)
	}
	from := max(0, min(at-n/2, len(rows)-n))
	out := make([]string, 0, body)
	for i := from; i < from+n; i++ {
		out = append(out, m.listRowLine(rows[i], i == at))
	}
	if m.w < narrow {
		return out
	}
	out = append(out, "")
	return append(out, m.listDetail(rows[at], max(1, body-len(out)))...)
}

func (m *model) listRowLine(r row, sel bool) string {
	l := m.look()
	on := func(s lipgloss.Style) lipgloss.Style {
		if sel && m.color {
			return s.Background(l.Selected.GetBackground())
		}
		return s
	}
	plain := on(lipgloss.NewStyle())
	sp := func(n int) string { return plain.Render(strings.Repeat(" ", max(0, n))) }
	mark := sp(1)
	if sel {
		mark = on(l.Accent).Render("┃")
	}
	var line string
	if m.tab == agentsTab {
		var dot string
		st := l.Dim
		switch r.status {
		case "running":
			dot, st = on(l.Good).Render("●"), l.Good
		case "broken":
			dot, st = on(l.Bad).Render("✗"), l.Bad
		default:
			dot = on(l.Faint).Render("○")
		}
		line = sp(1) + dot + sp(1) + on(l.Bold).Render(r.name) + sp(2) + on(st).Render(r.mid)
	} else {
		line = sp(1) + on(l.Faint).Render(r.mid) + sp(2) + on(l.Bold).Render(r.name)
	}
	end := r.tail
	if m.w < narrow {
		end = ""
	}
	room := max(0, m.w-5-ansi.StringWidth(end))
	line = look.Cut(line, room)
	tail := on(l.Faint).Render(end)
	if m.tab == agentsTab && r.status == "broken" {
		tail = on(l.Bad).Render(end)
	}
	return " " + mark + line + sp(room-ansi.StringWidth(line)) + sp(1) + tail + sp(1)
}

func (m *model) listDetail(r row, room int) []string {
	l := m.look()
	headTail := r.mid
	if m.tab == activityTab {
		headTail = r.tail
	}
	out := []string{"  " + l.Rule(max(0, m.w-4), r.name, headTail)}
	if room <= 1 {
		return out
	}
	var d []string
	tw := max(1, m.w-4)
	for _, raw := range r.detail {
		switch {
		case raw == "":
			d = append(d, "")
		case strings.HasPrefix(raw, "File: "):
			for i, ln := range wrap([]string{strings.TrimPrefix(raw, "File: ")}, max(1, tw-6)) {
				if i == 0 {
					d = append(d, "  "+l.Dim.Render("File: ")+ln)
				} else {
					d = append(d, "        "+ln)
				}
			}
		case strings.HasPrefix(raw, "Problem: "):
			for i, ln := range wrap([]string{strings.TrimPrefix(raw, "Problem: ")}, max(1, tw-2)) {
				if i == 0 {
					d = append(d, "  "+l.Bad.Bold(true).Render("✗ ")+l.Bad.Render(ln))
				} else {
					d = append(d, "    "+l.Bad.Render(ln))
				}
			}
		case strings.HasPrefix(raw, "\x00act:"):
			rest := strings.TrimPrefix(raw, "\x00act:")
			name, who, _ := strings.Cut(rest, "\x00")
			whoStyle := l.Faint
			if strings.HasPrefix(who, "shared with ") {
				whoStyle = l.Accent
			}
			d = append(d, "  "+l.Bold.Render(name)+"   "+whoStyle.Render(who))
		case strings.HasPrefix(raw, "\x00desc:"):
			desc := strings.TrimPrefix(raw, "\x00desc:")
			for _, ln := range wrap([]string{desc}, max(1, m.w-6)) {
				d = append(d, "    "+l.Dim.Render(ln))
			}
		default:
			for _, ln := range wrap([]string{raw}, tw) {
				d = append(d, "  "+ln)
			}
		}
	}
	avail := room - 1
	m.scroll = max(0, min(m.scroll, len(d)-avail))
	shown := slices.Clone(window(d, m.scroll, avail))
	if m.scroll+avail < len(d) && len(shown) > 0 {
		shown[len(shown)-1] = "  " + l.Dim.Render("(more below)")
	}
	return append(out, shown...)
}
