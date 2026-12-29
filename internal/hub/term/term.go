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
	every     = 2 * time.Second
	spinEvery = 120 * time.Millisecond
	narrow    = 60 // below it, only the list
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
	Invite(name string, other bool, actions []string) (hub.Invitation, *errs.Error)
	Connect(link, name string, back bool) *errs.Error
	Tick(person string, ids []string) *errs.Error
	Open(url string) (string, *errs.Error)
	Shut() *errs.Error
	Login() (string, *errs.Error)
	Answer(talk, how string, seen []string) *errs.Error
	SetAfterTurnOnly(talk string, only bool) *errs.Error
	Write(talk, text string) *errs.Error
	ChoosePendingSend(ctx context.Context, id string, choice hub.SendChoice) (hub.Receipt, *errs.Error)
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
		spin: func() tea.Cmd {
			return tea.Tick(spinEvery, func(time.Time) tea.Msg { return spinMsg{} })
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
	spinMsg   struct{}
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

type alertKind int

const (
	alertHint alertKind = iota
	alertProgress
	alertSuccess
	alertConfirm
	alertError
)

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
	noteKind            alertKind

	linkFor  string      // who a new link is for when the name line is left empty
	invited  *invitation // the box with a link to send
	opens    bool        // "Open ActumHub to the internet? y/n"
	opening  int         // the number of the opening that runs, 0 while none does
	openings int

	version   string
	now       func() time.Time // nil: time.Now
	light     bool             // the terminal's background
	help      bool             // all keys are shown
	refusing  string           // the conversation that "Refuse? y/n" is about
	writing   string           // the conversation that the input line writes to
	fileUI    *pendingFileUI   // sender transport choice state for a PendingSend
	draft     map[string][]rune
	cur       int      // the cursor in the draft
	back      int      // lines of the conversation that are scrolled away at the end
	box       boxState // how far the held messages were shown
	drawn     *drawnBox
	answered  bool           // no further answer until a state that was asked for after it
	swallow   bool           // the next key was meant for a question that is gone
	redraw    func() tea.Cmd // draws again when a box has been shown long enough; nil in tests
	spin      func() tea.Cmd // advances the progress spinner while busy/opening; nil in tests
	spinFrame int
	busySince time.Time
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
	case spinMsg:
		if m.busy || m.opening != 0 {
			m.spinFrame++
			return m, m.spinTick()
		}
		return m, nil
	case stateMsg:
		m.asking = false
		m.got(msg)
		if m.again {
			m.again = false
			return m, m.fetch()
		}
	case invitedMsg:
		m.gotLink(msg)
		m.again = m.asking
		return m, m.fetch()
	case openedMsg:
		if msg.n != m.opening { // it was closed meanwhile
			return m, nil
		}
		m.opening = 0
		if !m.busy {
			m.busySince = time.Time{}
		}
		if msg.e != nil {
			m.setNote(says(msg.e), alertError)
		} else {
			m.setNote("Actum is open.", alertSuccess)
		}
		m.again = m.asking
		return m, m.fetch()
	case doneMsg:
		m.busy = false
		if m.opening == 0 {
			m.busySince = time.Time{}
		}
		if msg.e != nil {
			m.setNote(says(msg.e), alertError)
		} else {
			m.setNote(msg.note, alertSuccess)
			if msg.talk != "" && string(m.draft[msg.talk]) == msg.text {
				delete(m.draft, msg.talk)
				if msg.talk == "@name" { // the link is not kept
					delete(m.draft, "@link")
					if m.writing == msg.talk || m.writing == "@link" {
						m.writing = ""
					}
				}
			}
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
		m.lost, m.state, m.ask, m.detail = msg.e, nil, nil, false
		m.setNote("", alertHint)
		m.swallow = m.swallow || m.refusing != "" || m.opens || m.ask != nil
		m.refusing, m.drawn, m.invited, m.opens, m.opening = "", nil, nil, false, 0
		m.busySince = time.Time{}
		return
	}
	m.c, m.lost, m.state = msg.c, nil, &msg.s
	m.checkAsk()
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

// setNote updates the footer notice and its semantic kind together so stale icons never linger.
func (m *model) setNote(msg string, kind alertKind) {
	m.note, m.noteKind = msg, kind
}

// startProgress marks the start of an async operation and returns a spinner tick if enabled.
func (m *model) startProgress() tea.Cmd {
	if m.busySince.IsZero() {
		m.busySince = m.clock()
		m.spinFrame = 0
	}
	return m.spinTick()
}

func (m *model) spinTick() tea.Cmd {
	if m.spin == nil {
		return nil
	}
	return m.spin()
}

// do runs a change of the hub; only one at a time.
func (m *model) do(running, ran string, f func() *errs.Error) tea.Cmd {
	if m.busy {
		return nil
	}
	m.busy = true
	m.setNote(running, alertProgress)
	run := func() tea.Msg { return doneMsg{note: ran, e: f()} }
	if sp := m.startProgress(); sp != nil {
		return tea.Batch(run, sp)
	}
	return run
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
	if m.opens {
		return m.openAnswer(k)
	}
	if m.invited != nil {
		return m.linkKey(k)
	}
	if !m.busy {
		m.setNote("", alertHint)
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
	if m.tab == peopleTab {
		if cmd, done := m.peopleKey(k, at); done {
			return cmd
		}
	}
	switch k {
	case "i":
		if m.tab == sessionsTab || m.tab == peopleTab {
			m.askName(at)
		}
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
				return doneMsg{note: "Couldn't open a browser; open " + look.Clean(link)}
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
				m.setNote(at.name+" has an error; fix its file, then press r.", alertError)
				return nil
			}
		} else if a.Status == "stopped" {
			m.setNote(at.name+" is stopped; press s to start it.", alertHint)
			return nil
		}
		c := m.c
		words := map[string][2]string{"stop": {"Stopping ", "Stopped "}, "start": {"Starting ", "Started "}, "reload": {"Reloading ", "Reloaded "}}[op]
		return m.do(words[0]+at.name+"...", words[1]+at.name+".", func() *errs.Error { return c.Agent(a.Name, op) })
	}
	return nil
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
	status           string // agents: running, stopped, broken
	detail           []string
	mid, tail        string // person: what they may reach + count; agent: status + action count; activity: timestamp + summary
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
			d := []string{"File: " + look.Clean(a.File)}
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
				who := "private"
				if len(may) > 0 {
					who = "shared with " + strings.Join(may, ", ")
				}
				d = append(d, "", "\x00act:"+show(x.Name)+"\x00"+who, "\x00desc:"+look.Clean(x.Description))
			}
			tail := strconv.Itoa(len(a.Actions)) + " actions"
			if len(a.Actions) == 1 {
				tail = "1 action"
			}
			if len(a.Actions) == 0 && a.Status == "broken" {
				tail = "error"
			}
			out = append(out, row{key: a.File, name: show(a.Name), label: show(a.Name) + "  " + status, status: a.Status, mid: status, tail: tail, detail: d})
		}
	case sessionsTab:
		for _, r := range m.sessionRows() {
			out = append(out, row{key: r.key, name: r.title()})
		}
	case peopleTab:
		// who waits for a yes comes first
		for _, r := range s.Requests {
			name := show(r.Name)
			d := append([]string{name + " wants to connect"}, compare(r)...)
			// theirs, so it stands below the code, and is too short to play one beside it
			said := []rune(strings.Join(strings.Fields(look.Clean(r.SaidName)), " "))
			d = append(d, `From "`+string(said[:min(len(said), 30)])+`", with your invite`, "Asked "+ago(r.Asked))
			if r.Address != "" {
				d = append(d, "Address: "+look.Clean(r.Address))
			}
			if r.BackInvite {
				d = append(d, "They also sent a way to reach them.")
			}
			d = append(d, "", "y confirms, n refuses")
			out = append(out, row{key: r.ID, name: name, detail: d, mid: "wants to connect"})
		}
		return append(out, m.people()...)
	case activityTab:
		for _, e := range s.Events {
			atTime := e.At.Local().Format("15:04")
			if said := noted(e); said != "" {
				out = append(out, row{key: e.At.Format(time.RFC3339Nano) + e.Kind + e.Conn, name: said,
					label: atTime + " " + said, mid: atTime, tail: e.At.Local().Format("2 Jan 15:04:05"),
					detail: []string{e.At.Local().Format("2 Jan 15:04:05")}})
				continue
			}
			end := map[string]string{"COMPLETED": "Answered", "FAILED": "Failed", "CANCELED": "Stopped"}[e.State]
			if end == "" {
				end = look.Clean(e.State)
			}
			used := show(e.Conn) + " used " + show(e.Action)
			d := []string{"Agent: " + show(e.Agent), e.At.Local().Format("2 Jan 15:04:05"),
				end + " after " + strconv.FormatFloat(e.Took.Seconds(), 'f', 1, 64) + " s"}
			if e.Text != "" {
				d = append(d, "", `"`+look.Clean(e.Text)+`"`)
			}
			key := e.At.Format(time.RFC3339Nano) + e.Conn + e.Agent + e.Action
			mark := ""
			if e.State != "COMPLETED" {
				mark = " (" + strings.ToLower(end) + ")"
			}
			out = append(out, row{key: key, name: used + mark, label: atTime + " " + used + mark, mid: atTime, tail: end, detail: d})
		}
	}
	return out
}

// noted says what an event tells about a person; "" for a call.
func noted(e hub.Event) string {
	who := show(e.Conn)
	switch e.Kind {
	case "asked":
		return who + " asked to connect"
	case "confirmed":
		return "You confirmed " + who
	case "refused":
		return "You refused " + who
	case "removed":
		return "You removed " + who
	case "moved":
		return who + " has a new address"
	case "bad_key":
		return "A wrong key was used"
	}
	return ""
}
