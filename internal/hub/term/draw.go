package term

import (
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/toxice/actum/internal/hub"
	"github.com/toxice/actum/internal/hub/look"
)

/* drawing */

func (m *model) View() tea.View {
	v := tea.NewView(m.draw())
	v.AltScreen, v.WindowTitle = true, "ActumHub"
	return v
}

func (m *model) paint(code, s string) string {
	if !m.color && code == "36" {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

// wrap breaks the lines to the width w.
func wrap(lines []string, w int) (out []string) {
	for _, l := range lines {
		out = append(out, strings.Split(ansi.Wrap(l, max(1, w), ""), "\n")...)
	}
	return out
}

// window is the n lines of lines that start at from, moved so that they are full.
func window(lines []string, from, n int) []string {
	from = max(0, min(from, len(lines)-n))
	return lines[from:min(len(lines), from+max(0, n))]
}

func (m *model) draw() string {
	var head []string
	for i, name := range []string{"Agents", "Connections", "Waiting", "Activity"} {
		if i == waitingTab && m.state != nil {
			name += " (" + strconv.Itoa(len(m.state.Requests)) + ")"
		}
		if i == m.tab {
			name = m.paint("1", m.paint("36", "["+name+"]"))
		} else {
			name = " " + name + " "
		}
		head = append(head, name)
	}
	line := strings.Repeat("─", max(0, m.w))
	leave := "q leaves, the hub stays on"
	if m.stops {
		leave = "q stops the hub"
	}
	var message, keys []string
	switch {
	case m.state == nil:
		keys = []string{leave}
	case m.ask != nil && m.ask.refuse:
		message = []string{"Refuse " + m.ask.name + "? y/n"}
		keys = []string{"y refuse   n or Esc close"}
	case m.ask != nil:
		keys = []string{"↑↓ move   space tick   y send   n or Esc close"}
	default:
		if m.note != "" {
			message = []string{m.note}
		} else if p := m.state.Problems; len(p) > 0 {
			message = []string{"Problem: " + look.Clean(p[0].Message) + " (" + look.Clean(p[0].Fix) + ")"}
		}
		tabKeys := [tabs]string{"s stop or start   r reload   ", "p pause or resume   ", "y confirm   n refuse   ", ""}[m.tab]
		if m.w < narrow {
			tabKeys += "Enter details   Esc back   "
		} else {
			tabKeys += "PgUp PgDn details   "
		}
		keys = []string{tabKeys + "↑↓ move   Tab next", leave + "   more on the page: o opens it"}
	}
	foot := append(append(wrap(message, m.w), line), wrap(keys, m.w)...)
	body := max(1, m.h-2-len(foot))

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
	case m.ask != nil && !m.ask.refuse:
		mid = m.confirmLines(body)
	default:
		mid = m.listLines(body)
	}
	for len(mid) < body {
		mid = append(mid, "")
	}
	all := append(append([]string{strings.Join(head, " "), line}, mid[:body]...), foot...)
	if len(all) > m.h {
		all = all[:max(0, m.h)]
	}
	for i := range all {
		all[i] = ansi.Truncate(all[i], max(0, m.w), "…")
	}
	return strings.Join(all, "\n")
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
			list[i] = m.paint("36", list[i])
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
		empty := [tabs]string{"No agents.", "No connections yet. Invite or connect on the page.", "Nothing waits for you.", "Nothing has happened yet."}[m.tab]
		return wrap([]string{empty}, m.w)
	}
	left, right := m.w, 0
	if m.w >= narrow {
		left = min(32, m.w*2/5)
		right = m.w - left - 3
	}
	details := func(w int) []string {
		d := wrap(rows[m.idx[m.tab]].detail, w)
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
			list[i] = m.paint("36", list[i])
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
