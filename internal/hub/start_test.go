package hub

import (
	"context"
	"io"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/hub/look"
)

// fakeTerminal makes every Out a terminal without color.
func fakeTerminal(t *testing.T) {
	old := look.Of
	look.Of = func(w io.Writer) (look.Look, func(string), bool) {
		return look.New(false, true), func(s string) { io.WriteString(w, s) }, true
	}
	t.Cleanup(func() { look.Of = old })
}

func TestReportPlain(t *testing.T) {
	g := newAgentRig(t)
	dir, _ := hubDir(t)
	file := g.write("here.act", notes("here", "hi"))
	port := freePort(t)
	r := start(t, dir, Options{Files: []string{file}, Port: port, Version: "9.9.9"})
	got := r.out.String()
	before, _, _ := strings.Cut(got, "#login=")
	_, after, _ := strings.Cut(got, "\n")
	if before != "Hub: http://127.0.0.1:"+strconv.Itoa(port)+"/" || after != "Agents: here\nOutside: closed.\n" {
		t.Errorf("%q", got)
	}
}

// screen runs a hub in a terminal and gives what it printed.
func screen(t *testing.T, dir string, o Options) (string, *running) {
	ctx, cancel := context.WithCancel(context.Background())
	r := &running{t: t, out: &logBuf{}, cancel: cancel, err: make(chan *errs.Error, 1), dir: dir}
	o.Out = r.out
	if o.Port == 0 {
		o.Port = freePort(t)
	}
	go func() { r.err <- Run(ctx, o) }()
	t.Cleanup(r.stop)
	for end := time.Now().Add(10 * time.Second); !strings.Contains(r.out.String(), "Ctrl+C"); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no screen:", r.out.String())
		}
	}
	return ansi.Strip(r.out.String()), r
}

func TestReportStyled(t *testing.T) {
	fakeTerminal(t)
	g := newAgentRig(t)
	dir, opened := hubDir(t)
	files := []string{g.write("cal.act", notes("calendar", "hi")), g.write("travel.act", "server \"travel\" {\n  oops \"x\"\n}\n")}

	port := freePort(t)
	got, r := screen(t, dir, Options{Files: files, Port: port, Open: true, Version: "0.2.0"})
	address := "http://127.0.0.1:" + strconv.Itoa(port)
	for _, want := range []string{
		"\n    ▀█▄             Actum 0.2.0\n",
		"Page      " + address + "  opened in your browser\n",
		"Outside   Closed.\n",
		"Agents    calendar\n",
		"\n  ✗ travel.act failed to start\n    Line 2: ",
		"\n    Fix: ",
		"\n  Run actum setup once, then /share in your coding agent (or actum share --tmux <name>)\n  to add a session.\n  Press Ctrl+C to stop the hub.\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "#login=") || strings.Contains(got, "actum open") || !strings.Contains(opened.String(), "#login=") {
		t.Error(got, opened)
	}

	// a second hub: the same block, with that sentence first
	var again logBuf
	if e := Run(context.Background(), Options{Files: files, Port: freePort(t), Out: &again}); e != nil {
		t.Fatal(e)
	}
	got = ansi.Strip(again.String())
	for _, want := range []string{"\n  Actum hub is already running.\n", "Agents    calendar\n", "travel.act failed to start", "Skipped the files you named",
		"Page      sign in with the link below\n", "\n  " + address + "/#login="} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Ctrl+C") || strings.Index(got, "already") > strings.Index(got, "▀█▄") {
		t.Error(got)
	}
	r.stop()

	// no browser: the whole link on its own line
	port = freePort(t)
	got, r = screen(t, dir, Options{Port: port})
	_, link, _ := strings.Cut(got, "\n  http://127.0.0.1:"+strconv.Itoa(port)+"/#login=")
	if code, _, _ := strings.Cut(link, "\n"); len(code) < 20 || strings.Contains(code, " ") {
		t.Error(got)
	}
	r.stop()

	// an agent's session: the plain address and the note; no agents
	t.Chdir(t.TempDir())
	port = freePort(t)
	other := t.TempDir()
	t.Setenv("ACTUM_HUB_DIR", other)
	got, _ = screen(t, other, Options{Port: port, NoLink: true})
	if strings.Contains(got, "#login=") || !strings.Contains(got, "Page      http://127.0.0.1:"+strconv.Itoa(port)+"\n") ||
		!strings.Contains(got, "not shown inside an agent's session") || !strings.Contains(got, "Agents    none\n") {
		t.Error(got)
	}
}

func TestStartScreenOpen(t *testing.T) {
	t.Parallel()
	for checked, slow := range map[bool]bool{false: true, true: false} {
		var got string
		s := State{Door: "https://made-up-name.trycloudflare.com", Checked: checked, Agents: []AgentState{}}
		startScreen(Options{}, look.New(false, true), func(x string) { got = x }, "http://127.0.0.1:1/#login=x", s, true)
		if got = ansi.Strip(got); !strings.Contains(got, "Outside   Open, at the address below.\n") || !strings.Contains(got, "\n  "+s.Door+"\n") ||
			strings.Contains(got, "A new address can take a minute to work.") != slow {
			t.Error(checked, got)
		}
	}
}

func TestSplashDynamicWidth(t *testing.T) {
	old := screenWidth
	t.Cleanup(func() { screenWidth = old })

	s := State{Agents: []AgentState{
		{Name: "alpha_service", Status: "running"},
		{Name: "beta_service", Status: "running"},
		{Name: "gamma_service", Status: "running"},
		{Name: "delta_service", Status: "running"},
		{Name: "epsilon_service", Status: "running"},
	}}
	// At 80 columns, the long list is cut to ~50 cells.
	screenWidth = func(io.Writer) int { return 80 }
	var narrow string
	startScreen(Options{Version: "0.4.0"}, look.New(false, true), func(x string) { narrow = x }, "http://127.0.0.1:1/#login=x", s, true)
	if strings.Contains(ansi.Strip(narrow), "epsilon_service") {
		t.Errorf("80-col splash should truncate long agent list:\n%s", ansi.Strip(narrow))
	}

	// At 120 columns, all 5 agent names fit cleanly.
	screenWidth = func(io.Writer) int { return 120 }
	var wide string
	startScreen(Options{Version: "0.4.0"}, look.New(false, true), func(x string) { wide = x }, "http://127.0.0.1:1/#login=x", s, true)
	if !strings.Contains(ansi.Strip(wide), "epsilon_service") {
		t.Errorf("120-col splash should show full agent list:\n%s", ansi.Strip(wide))
	}
}
