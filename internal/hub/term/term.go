// Package term is the terminal screen of ActumHub: a client of the hub's control routes (design 4).
package term

import (
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	xterm "github.com/charmbracelet/x/term"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/hub"
	"github.com/toxice/actum/internal/hub/look"
	"github.com/toxice/actum/internal/peers"
)

const (
	every  = 2 * time.Second
	narrow = 60 // below it, only the list
)

const (
	agentsTab = iota
	connectionsTab
	waitingTab
	activityTab
	tabs
)

// client is what the screen uses of hub.Client.
type client interface {
	State() (hub.State, *errs.Error)
	Agent(name, op string) *errs.Error
	Confirm(id string, allowed []string, perHour int, back bool) *errs.Error
	Refuse(id string) *errs.Error
	Update(name string, change hub.Change) *errs.Error
	Login() (string, *errs.Error)
}

// Check says whether there is a terminal to draw on.
func Check(in io.Reader, out io.Writer) *errs.Error {
	for _, v := range []any{in, out} {
		if f, ok := v.(*os.File); !ok || !xterm.IsTerminal(f.Fd()) {
			return errs.New("validation_error", "this is not a terminal", "run it in a terminal window, or use the page: actum hub")
		}
	}
	return nil
}

// Run shows the hub of c on out until the user leaves or ctx ends. stops says that the hub ends with the screen;
// note is shown at the start.
func Run(ctx context.Context, c *hub.Client, out *os.File, stops bool, note string) *errs.Error {
	if e := Check(os.Stdin, out); e != nil {
		return e
	}
	dir, err := peers.Dir()
	if err != nil {
		return errs.New("internal_error", "no hub folder: "+err.Error(), "set ACTUM_HUB_DIR")
	}
	m := &model{c: c, stops: stops, note: note, color: os.Getenv("NO_COLOR") == "", open: hub.OpenBrowser, w: 80, h: 24,
		tick: func() tea.Cmd { return tea.Tick(every, func(time.Time) tea.Msg { return tickMsg{} }) },
		dial: func() (client, *errs.Error) {
			c, e := hub.Dial(dir)
			if e != nil {
				return nil, e
			}
			return c, nil
		},
	}
	_, err = tea.NewProgram(m, tea.WithContext(ctx), tea.WithOutput(out)).Run()
	if err != nil && ctx.Err() == nil && !errors.Is(err, tea.ErrInterrupted) {
		return errs.New("internal_error", "the screen failed: "+err.Error(), "use the page instead: actum hub")
	}
	return nil
}

type tickMsg struct{}

type stateMsg struct {
	c client
	s hub.State
	e *errs.Error
}

// doneMsg is the answer to what a key asked for.
type doneMsg struct {
	note string
	e    *errs.Error
}

// question waits for the user's yes. It is about one request, by its id.
type question struct {
	id, name string
	refuse   bool
	ticked   map[string]bool // "agent/action"
	at       string          // the tick under the cursor
}

type model struct {
	c     client
	dial  func() (client, *errs.Error)
	open  func(link string) error
	tick  func() tea.Cmd
	stops bool // the hub ends with the screen
	color bool
	w, h  int

	state               *hub.State  // nil until it answers, and while it is gone
	lost                *errs.Error // why it is gone
	asking, again, busy bool        // a state request runs; ask once more after it; a change runs
	tab                 int
	idx                 [tabs]int
	sel                 [tabs]string // the row's key, so that the selection stays on it when rows come and go
	detail              bool         // narrow: the details are shown
	scroll              int          // of the details
	ask                 *question
	note                string
}

func (m *model) Init() tea.Cmd { return tea.Batch(m.fetch(), m.tick()) }

// fetch asks for the state, one request at a time; a hub that was lost is looked for again.
func (m *model) fetch() tea.Cmd {
	if m.asking {
		return nil
	}
	m.asking = true
	c, dial, lost := m.c, m.dial, m.lost != nil
	return func() tea.Msg {
		if lost {
			found, e := dial()
			if e != nil {
				return stateMsg{e: e}
			}
			c = found
		}
		s, e := c.State()
		return stateMsg{c, s, e}
	}
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
	case tickMsg:
		return m, tea.Batch(m.fetch(), m.tick())
	case stateMsg:
		m.asking = false
		m.got(msg)
		if m.again {
			m.again = false
			return m, m.fetch()
		}
	case doneMsg:
		m.busy, m.note = false, msg.note
		if msg.e != nil {
			m.note = says(msg.e)
		}
		m.again = m.asking // the running request may have been answered before the change
		return m, m.fetch()
	case tea.KeyPressMsg:
		return m, m.press(msg.String())
	}
	return m, nil
}

func (m *model) got(msg stateMsg) {
	if msg.e != nil {
		m.lost, m.state, m.ask, m.note, m.detail = msg.e, nil, nil, "", false
		return
	}
	m.c, m.lost, m.state = msg.c, nil, &msg.s
	if q := m.ask; q != nil && !slices.ContainsFunc(msg.s.Requests, func(r hub.Waiting) bool { return r.ID == q.id }) {
		m.ask, m.note = nil, q.name+"'s request is gone; nothing was sent."
	}
	// each tab keeps its row, or the place where it was
	for tab := range tabs {
		rows := m.rowsOf(tab)
		if i := slices.IndexFunc(rows, func(r row) bool { return r.key == m.sel[tab] }); i >= 0 {
			m.idx[tab] = i
		} else {
			m.pick(tab, m.idx[tab], rows)
		}
	}
}

// pick selects row i of tab, as far as there is one.
func (m *model) pick(tab, i int, rows []row) {
	m.idx[tab] = max(0, min(i, len(rows)-1))
	m.sel[tab] = ""
	// the top of the activity follows what is newest
	if len(rows) > 0 && (tab != activityTab || m.idx[tab] > 0) {
		m.sel[tab] = rows[m.idx[tab]].key
	}
}

// do runs a change of the hub; only one at a time.
func (m *model) do(running, ran string, f func() *errs.Error) tea.Cmd {
	if m.busy {
		return nil
	}
	m.busy, m.note = true, running
	return func() tea.Msg { return doneMsg{ran, f()} }
}

func (m *model) press(k string) tea.Cmd {
	if k == "ctrl+c" || k == "q" {
		return tea.Quit
	}
	if m.state == nil {
		return nil
	}
	if m.ask != nil {
		return m.answer(k)
	}
	if !m.busy {
		m.note = ""
	}
	rows := m.rows()
	var at row
	if len(rows) > 0 {
		at = rows[m.idx[m.tab]]
	}
	full := m.w < narrow && m.detail // narrow: the details have the arrows
	switch k {
	case "tab", "right":
		m.tab, m.scroll, m.detail = (m.tab+1)%tabs, 0, false
	case "shift+tab", "left":
		m.tab, m.scroll, m.detail = (m.tab+tabs-1)%tabs, 0, false
	case "up", "down":
		step := 1
		if k == "up" {
			step = -1
		}
		if full {
			m.scroll += step
		} else {
			m.pick(m.tab, m.idx[m.tab]+step, rows)
			m.scroll = 0
		}
	case "pgup":
		m.scroll -= 5
	case "pgdown":
		m.scroll += 5
	case "enter":
		m.detail, m.scroll = len(rows) > 0, 0
	case "esc":
		m.detail = false
	case "o":
		c, open := m.c, m.open
		return func() tea.Msg {
			link, e := c.Login()
			if e == nil && open(link) != nil {
				return doneMsg{note: "No browser could be opened; open " + look.Clean(link)}
			}
			return doneMsg{"Opened the page in your browser.", e}
		}
	case "s", "r":
		if m.tab != agentsTab || at.key == "" {
			return nil
		}
		a := m.state.Agents[m.idx[m.tab]]
		op := "reload"
		if k == "s" {
			switch a.Status {
			case "running":
				op = "stop"
			case "stopped":
				op = "start"
			default:
				m.note = at.name + " has an error; fix its file, then press r."
				return nil
			}
		} else if a.Status == "stopped" {
			m.note = at.name + " is stopped; press s to start it."
			return nil
		}
		c := m.c
		words := map[string][2]string{"stop": {"Stopping ", "Stopped "}, "start": {"Starting ", "Started "}, "reload": {"Reloading ", "Reloaded "}}[op]
		return m.do(words[0]+at.name+"...", words[1]+at.name+".", func() *errs.Error { return c.Agent(a.Name, op) })
	case "p":
		if m.tab != connectionsTab {
			return nil
		}
		i := slices.IndexFunc(m.state.Connections, func(c hub.Connected) bool { return c.Name == at.key })
		if i < 0 {
			return nil
		}
		c, name, paused := m.c, at.key, !m.state.Connections[i].Paused
		words := [2]string{"Resuming ", "Resumed "}
		if paused {
			words = [2]string{"Pausing ", "Paused "}
		}
		return m.do(words[0]+at.name+"...", words[1]+at.name+".", func() *errs.Error { return c.Update(name, hub.Change{Paused: &paused}) })
	case "y", "n":
		if m.tab != waitingTab || at.key == "" || m.busy {
			return nil
		}
		m.ask = &question{id: at.key, name: at.name, refuse: k == "n", ticked: map[string]bool{}}
	}
	return nil
}

// answer is a key while a question is open.
func (m *model) answer(k string) tea.Cmd {
	q, c := m.ask, m.c
	if k == "n" || k == "esc" {
		m.ask = nil
		return nil
	}
	offered := m.offered()
	i := max(0, slices.IndexFunc(offered, func(o [2]string) bool { return o[0] == q.at }))
	switch {
	case k == "y" && !m.busy:
		m.ask = nil
		if q.refuse {
			return m.do("Refusing "+q.name+"...", "Refused "+q.name+".", func() *errs.Error { return c.Refuse(q.id) })
		}
		allowed := []string{} // only what is ticked and still offered
		for _, o := range offered {
			if q.ticked[o[0]] {
				allowed = append(allowed, o[0])
			}
		}
		// 0 is the hub's usual limit; asking to reach them too stays on the page, where it is off at first
		return m.do("Confirming "+q.name+"...", "Confirmed "+q.name+".", func() *errs.Error { return c.Confirm(q.id, allowed, 0, false) })
	case q.refuse || len(offered) == 0:
	case k == "up" || k == "down":
		if k == "up" {
			i = max(0, i-1)
		} else {
			i = min(len(offered)-1, i+1)
		}
		q.at = offered[i][0]
	case k == "space":
		q.at = offered[i][0]
		q.ticked[q.at] = !q.ticked[q.at]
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

// show is a name as the page writes it, cleaned.
func show(name string) string {
	if errs.Snake.MatchString(name) {
		name = strings.ToUpper(name[:1]) + strings.TrimRight(strings.ReplaceAll(name[1:], "_", " "), " ")
	}
	return look.Clean(name)
}

func says(e *errs.Error) string {
	s := look.Clean(e.Message)
	if e.Fix != "" {
		s += " (" + look.Clean(e.Fix) + ")"
	}
	return s
}

// row is one line of a list: key finds it again, name is it in a sentence.
type row struct {
	key, name, label string
	detail           []string
}

func (m *model) rows() []row { return m.rowsOf(m.tab) }

func (m *model) rowsOf(tab int) (out []row) {
	s := m.state
	if s == nil {
		return nil
	}
	switch tab {
	case agentsTab:
		for _, a := range s.Agents {
			status := look.Clean(a.Status)
			if status == "broken" {
				status = "has an error"
			}
			d := []string{show(a.Name) + ", " + status, "File: " + look.Clean(a.File)}
			for _, p := range a.Problems {
				where := ""
				if p.Where != "" {
					where = look.Clean(p.Where) + ": "
				}
				d = append(d, "", "Problem: "+where+says(p))
			}
			for _, x := range a.Actions {
				var may []string
				for _, c := range s.Connections {
					if slices.Contains(c.Allowed, a.Name+"/"+x.Name) {
						may = append(may, show(c.Name))
					}
				}
				who := "nobody may use it"
				if len(may) > 0 {
					who = "used by " + strings.Join(may, ", ")
				}
				d = append(d, "", show(x.Name)+" - "+who, "  "+look.Clean(x.Description))
			}
			out = append(out, row{a.File, show(a.Name), show(a.Name) + "  " + status, d})
		}
	case connectionsTab:
		return m.people()
	case waitingTab:
		for _, r := range s.Requests {
			name := show(r.Name)
			d := []string{name + " wants to connect", `From "` + look.Clean(r.SaidName) + `", with your invite`, "Asked " + ago(r.Asked)}
			if r.Address != "" {
				d = append(d, "Address: "+look.Clean(r.Address))
			}
			if r.BackInvite {
				d = append(d, "They also sent a way to reach them.")
			}
			d = append(d, "", "y confirms, n refuses")
			out = append(out, row{r.ID, name, name + " wants to connect", d})
		}
	case activityTab:
		for _, e := range s.Events {
			end := map[string]string{"COMPLETED": "Answered", "FAILED": "Failed", "CANCELED": "Stopped"}[e.State]
			if end == "" {
				end = look.Clean(e.State)
			}
			used := show(e.Conn) + " used " + show(e.Action)
			d := []string{used, "Agent: " + show(e.Agent), e.At.Local().Format("2 Jan 15:04:05"),
				end + " after " + strconv.FormatFloat(e.Took.Seconds(), 'f', 1, 64) + " s"}
			if e.Text != "" {
				d = append(d, "", `"`+look.Clean(e.Text)+`"`)
			}
			key := e.At.Format(time.RFC3339Nano) + e.Conn + e.Agent + e.Action
			mark := ""
			if e.State != "COMPLETED" {
				mark = " (" + strings.ToLower(end) + ")"
			}
			out = append(out, row{key, show(e.Conn), e.At.Local().Format("15:04") + " " + used + mark, d})
		}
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
		status, d := "", []string{who, ""}
		if c := p.conn; c != nil {
			status = "connected"
			var uses []string
			for _, o := range m.offered() {
				if slices.Contains(c.Allowed, o[0]) {
					uses = append(uses, o[1])
				}
			}
			if len(uses) == 0 {
				uses = []string{"nothing yet"}
			}
			if c.Paused {
				status = "paused"
				d = append(d, "Paused: cannot reach you until you resume (p)")
			} else {
				d = append(d, "Can reach you: "+strconv.Itoa(c.Used)+" of "+strconv.Itoa(c.PerHour)+" calls this hour")
			}
			d = append(d, "Can use: "+strings.Join(uses, ", "))
			if c.Other {
				d = append(d, "Not an Actum hub")
			}
			if c.Address != "" {
				d = append(d, "Address: "+look.Clean(c.Address))
			}
		} else if p.reach != nil {
			status = "you reach them"
			d = append(d, "Cannot reach you")
		}
		if p.reach != nil {
			d = append(d, "", "You can reach them at "+look.Clean(p.reach.Address))
		}
		if a := p.pending; a != nil {
			words := map[string]string{"waiting": "You asked to reach them " + ago(a.Asked) + ". Waiting for their yes.",
				"refused": "They said no to your request.", "failed": "Your request to reach them did not go through."}[a.State]
			if status == "" {
				status = map[string]string{"waiting": "asked", "refused": "said no", "failed": "not connected"}[a.State]
			}
			d = append(d, "", words)
		}
		out = append(out, row{name, who, who + "  " + status, d})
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
