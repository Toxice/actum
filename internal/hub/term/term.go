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
	sessionsTab = iota
	peopleTab
	agentsTab
	activityTab
	tabs
)

// client is what the screen uses of hub.Client.
type client interface {
	State() (hub.State, *errs.Error)
	Agent(name, op string) *errs.Error
	Confirm(id string, allowed, sessions []string, perHour int, back bool) *errs.Error
	Refuse(id string) *errs.Error
	Update(name string, change hub.Change) *errs.Error
	Login() (string, *errs.Error)
	Answer(talk, how string, seen []string) *errs.Error
	Write(talk, text string) *errs.Error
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
func Run(ctx context.Context, c *hub.Client, out *os.File, stops bool, note, version string) *errs.Error {
	if e := Check(os.Stdin, out); e != nil {
		return e
	}
	dir, err := peers.Dir()
	if err != nil {
		return errs.New("internal_error", "no hub folder: "+err.Error(), "set ACTUM_HUB_DIR")
	}
	m := &model{c: c, stops: stops, note: note, version: version, color: os.Getenv("NO_COLOR") == "", open: hub.OpenBrowser, w: 80, h: 24,
		redraw: func() tea.Cmd {
			return tea.Tick(boxTime+50*time.Millisecond, func(time.Time) tea.Msg { return redrawMsg{} })
		},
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

type (
	tickMsg   struct{}
	redrawMsg struct{}
)

type stateMsg struct {
	c client
	s hub.State
	e *errs.Error
}

// doneMsg is the answer to what a key asked for.
type doneMsg struct {
	note       string
	e          *errs.Error
	talk, text string // the message that was written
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

	version  string
	now      func() time.Time // nil: time.Now
	light    bool             // the terminal's background
	help     bool             // all keys are shown
	refusing string           // the conversation that "Refuse? y/n" is about
	writing  string           // the conversation that the input line writes to
	draft    map[string][]rune
	cur      int      // the cursor in the draft
	back     int      // lines of the conversation that are scrolled away at the end
	box      boxState // how far the held messages were shown
	drawn    *drawnBox
	answered bool           // no further answer until a state that was asked for after it
	swallow  bool           // the next key was meant for a question that is gone
	redraw   func() tea.Cmd // draws again when a box has been shown long enough; nil in tests
}

func (m *model) Init() tea.Cmd { return tea.Batch(m.fetch(), m.tick(), tea.RequestBackgroundColor) }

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
	_, cmd := m.update(msg)
	switch msg.(type) {
	case tea.KeyPressMsg, tea.WindowSizeMsg, stateMsg:
		if r, ok := m.selected(); m.redraw != nil && ok && m.tab == sessionsTab && len(held(r.talk)) > 0 {
			return m, tea.Batch(cmd, m.redraw())
		}
	}
	return m, cmd
}

func (m *model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
	case tea.BackgroundColorMsg:
		m.light = !msg.IsDark()
	case tea.PasteMsg:
		if m.writing != "" {
			m.insert(msg.Content)
		}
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
		} else if msg.talk != "" && string(m.draft[msg.talk]) == msg.text {
			delete(m.draft, msg.talk)
		}
		m.again = m.asking // the running request may have been answered before the change
		return m, m.fetch()
	case tea.KeyPressMsg:
		return m, m.press(msg)
	}
	return m, nil
}

func (m *model) got(msg stateMsg) {
	if msg.e != nil {
		m.lost, m.state, m.ask, m.note, m.detail = msg.e, nil, nil, "", false
		m.swallow = m.swallow || m.refusing != ""
		m.refusing, m.drawn = "", nil
		return
	}
	m.c, m.lost, m.state = msg.c, nil, &msg.s
	if q := m.ask; q != nil && !slices.ContainsFunc(msg.s.Requests, func(r hub.Waiting) bool { return r.ID == q.id }) {
		m.ask, m.note = nil, q.name+"'s request is gone; nothing was sent."
	}
	if m.refusing != "" && m.talk(m.refusing) == nil {
		m.refusing, m.swallow = "", true
	}
	if !m.busy && !m.again { // this one was asked for after the last answer
		m.answered = false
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
	return func() tea.Msg { return doneMsg{note: ran, e: f()} }
}

func (m *model) press(msg tea.KeyPressMsg) tea.Cmd {
	k := msg.String()
	switch {
	case k == "ctrl+c":
		return tea.Quit
	case m.writing != "":
		return m.typing(k, msg.Text)
	case m.swallow:
		m.swallow = false
		return nil
	case m.help:
		m.help = false
		return nil
	case k == "q":
		return tea.Quit
	}
	if m.state == nil {
		return nil
	}
	if m.ask != nil {
		return m.answer(k)
	}
	if m.refusing != "" {
		return m.refuseTalk(k)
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
	if m.tab == sessionsTab {
		if cmd, done := m.sessionKey(k); done {
			return cmd
		}
	}
	switch k {
	case "?":
		m.help = true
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
			return doneMsg{note: "Opened the page in your browser.", e: e}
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
		if m.tab != peopleTab {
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
		if m.tab != peopleTab || !m.isRequest(at.key) || m.busy {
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
		return m.do("Confirming "+q.name+"...", "Confirmed "+q.name+".", func() *errs.Error { return c.Confirm(q.id, allowed, nil, 0, false) })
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
	case sessionsTab:
		for _, r := range m.sessionRows() {
			out = append(out, row{key: r.key, name: r.title()})
		}
	case peopleTab:
		// who waits for a yes comes first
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
		return append(out, m.people()...)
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

func (m *model) isRequest(id string) bool {
	return slices.ContainsFunc(m.state.Requests, func(r hub.Waiting) bool { return r.ID == id })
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
