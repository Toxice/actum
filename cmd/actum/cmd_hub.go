package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"

	"github.com/toxice/actum/internal/bridge"
	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/hub"
	"github.com/toxice/actum/internal/hub/desk"
	"github.com/toxice/actum/internal/hub/look"
	"github.com/toxice/actum/internal/hub/term"
	"github.com/toxice/actum/internal/peers"
)

// iconExe is what the icons start; "" is this program. Tests set it.
var iconExe string

// cmdHub runs the user's agents and their control page until Ctrl+C.
func cmdHub(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("hub", flag.ContinueOnError)
	port := fs.Int("port", 0, "the control page's port (default 7717); the agents' door uses the next one")
	quiet := fs.Bool("no-browser", false, "do not open the page")
	terminal := fs.Bool("terminal", false, "show the hub in this terminal, not in the browser")
	install := fs.Bool("install", false, "make the icon that starts the hub with these files")
	uninstall := fs.Bool("uninstall", false, "remove the icons")
	onDesktop := fs.Bool("desktop", false, "with --install: an icon on the desktop too")
	atLogin := fs.Bool("at-login", false, "with --install: start when you log in")
	pos, code := parseArgs(fs, args, stdout, stderr)
	if code >= 0 {
		return code
	}
	other := *port != 0 || *quiet || *terminal
	switch {
	case *install && !*uninstall && !other:
		return hubInstall(desk.Options{Exe: iconExe, Files: pos, Desktop: *onDesktop, AtLogin: *atLogin}, stdout, stderr)
	case *uninstall && !*install && !other && !*onDesktop && !*atLogin && len(pos) == 0:
		return hubUninstall(stdout, stderr)
	case *install || *uninstall || *onDesktop || *atLogin:
		return usageErr(stderr, "usage: actum hub --install [--desktop] [--at-login] [files] | --uninstall")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// a sign-in link that an agent reads would let it answer for the user
	agent := inAgent()
	if agent && *terminal {
		printErrs(stderr, []*errs.Error{errs.New("agent_session", "cannot open the TUI inside an agent session", "open it from a terminal of your own: actum hub --terminal")}, nil, false)
		return 1
	}
	o := hub.Options{Files: pos, Port: *port, Open: !*quiet, Out: stdout, NoLink: agent, Version: version}
	run := hub.Run
	if *terminal {
		run = hubScreen
	}
	if e := run(ctx, o); e != nil {
		printErrs(stderr, []*errs.Error{e}, nil, false)
		return 1
	}
	return 0
}

// inAgent says whether a primary coding-agent session runs this command.
func inAgent() bool {
	return bridge.InSession(os.Getenv)
}

// hubInstall makes the icons. It starts no hub.
func hubInstall(o desk.Options, stdout, stderr io.Writer) int {
	for _, p := range o.Files { // an icon with a mistyped file would fail at every click
		if _, err := os.Stat(p); err != nil {
			return deskFailed(errs.New("not_found", "cannot read "+err.Error(), "give .act files or folders that exist"), stderr)
		}
	}
	made, err := desk.Install(o)
	l, print, styled := look.Of(stdout)
	for _, p := range made {
		if styled {
			print(l.Good.Render("✓ ") + l.Dim.Render("Made: ") + p + "\n")
		} else {
			fmt.Fprintln(stdout, "Made: "+p)
		}
	}
	if err != nil {
		return deskFailed(err, stderr)
	}
	return 0
}

func hubUninstall(stdout, stderr io.Writer) int {
	have, err := desk.Present()
	if err == nil {
		err = desk.Remove()
	}
	if err != nil {
		return deskFailed(err, stderr)
	}
	l, print, styled := look.Of(stdout)
	for _, p := range have {
		if styled {
			print(l.Good.Render("✓ ") + l.Dim.Render("Removed: ") + p + "\n")
		} else {
			fmt.Fprintln(stdout, "Removed: "+p)
		}
	}
	if len(have) == 0 {
		if styled {
			print(l.Dim.Render("There was no icon to remove.") + "\n")
		} else {
			fmt.Fprintln(stdout, "There was no icon to remove.")
		}
	}
	return 0
}

func deskFailed(err error, stderr io.Writer) int {
	var e *errs.Error
	if !errors.As(err, &e) {
		e = errs.New("internal_error", err.Error(), "try again")
	}
	printErrs(stderr, []*errs.Error{e}, nil, false)
	return 1
}

// hubScreen is `actum hub --terminal`: the screen on the running hub, or on one that runs in this process until
// the screen ends.
func hubScreen(ctx context.Context, o hub.Options) *errs.Error {
	if e := term.Check(os.Stdin, o.Out); e != nil {
		return e
	}
	out := o.Out.(*os.File) // taken now: hostHub points os.Stdout elsewhere
	c, stop, e := hostHub(ctx, o)
	if c == nil {
		return e
	}
	note := ""
	if stop == nil && len(o.Files) > 0 {
		note = "Actum hub is already running; skipped the files you named."
	}
	e = term.Run(ctx, c, out, stop != nil, note, version)
	if stop != nil {
		fmt.Fprintln(out, "Stopping the hub...")
		if broke := stop(); e == nil {
			e = broke
		}
	}
	return e
}

// hostHub gives a client of the running hub, with no stop. When none runs, it runs one here, and all that the hub
// and its agents write goes to hub.log, as the screen has the terminal; stop ends that hub and gives the
// terminal back. With no client and no error, ctx ended first.
func hostHub(ctx context.Context, o hub.Options) (c *hub.Client, stop func() *errs.Error, e *errs.Error) {
	fail := func(err error) (*hub.Client, func() *errs.Error, *errs.Error) {
		return nil, nil, errs.New("internal_error", "the hub folder cannot be used: "+err.Error(), "check that it can be written, or set ACTUM_HUB_DIR")
	}
	dir, err := peers.Dir()
	if err != nil {
		return fail(err)
	}
	if c, e = hub.Dial(dir); e == nil || e.Code != "hub_not_running" {
		return c, nil, e
	}
	path := filepath.Join(dir, "hub.log")
	var file *os.File
	if err = os.MkdirAll(dir, 0o700); err == nil {
		// made anew, so that it has our mode; where it cannot be removed, it is emptied
		_ = os.Remove(path)
		file, err = os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	}
	if err != nil {
		return fail(err)
	}
	// the runtimes and the MCP servers they start take os.Stderr as it is when they are made
	stdout, stderr, logs := os.Stdout, os.Stderr, log.Writer()
	os.Stdout, os.Stderr = file, file
	log.SetOutput(file)
	restore := func() {
		os.Stdout, os.Stderr = stdout, stderr
		log.SetOutput(logs)
		file.Close()
	}

	ctx, cancel := context.WithCancel(ctx)
	first := &firstWrite{w: file, text: make(chan string, 1)}
	o.Out, o.Open, o.NoLink = first, false, true // an agent could read the sign-in link in the log
	ran := make(chan *errs.Error, 1)
	go func() { ran <- hub.Run(ctx, o) }()
	stop = func() *errs.Error {
		cancel()
		e := <-ran
		restore()
		return e
	}
	// the hub writes first when it serves, or when it found another one that got there before us
	select {
	case text := <-first.text:
		if !strings.HasPrefix(text, "Actum hub is already running.") {
			if c, e = hub.Dial(dir); e != nil {
				stop()
				return nil, nil, e
			}
			return c, stop, nil
		}
		e = <-ran
	case e = <-ran:
	}
	ended := ctx.Err() != nil
	cancel()
	restore()
	if e != nil || ended {
		return nil, nil, e
	}
	c, e = hub.Dial(dir)
	return c, nil, e
}

// firstWrite passes on what is written, and gives the first piece of it.
type firstWrite struct {
	w    io.Writer
	once sync.Once
	text chan string
}

func (f *firstWrite) Write(p []byte) (int, error) {
	n, err := f.w.Write(p)
	f.once.Do(func() { f.text <- string(p) })
	return n, err
}

// cmdConnect asks the running hub to connect to the hub behind a link.
func cmdConnect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("connect", flag.ContinueOnError)
	as := fs.String("as", "", "the name you give them")
	pos, code := parseArgs(fs, args, stdout, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 1 || *as == "" {
		return usageErr(stderr, "usage: actum connect <link> --as <name>")
	}
	fail := func(e *errs.Error) int {
		printErrs(stderr, []*errs.Error{e}, nil, false)
		return 1
	}
	// whom to connect to is the user's own decision
	if inAgent() {
		return fail(errs.New("agent_session", "the hub is not connected inside an agent's session", "connect from a terminal of your own: actum connect"))
	}
	dir, err := peers.Dir()
	if err != nil {
		return fail(errs.New("internal_error", "no hub folder: "+err.Error(), "set ACTUM_HUB_DIR"))
	}
	c, e := hub.Dial(dir)
	var before hub.State
	if e == nil {
		before, e = c.State()
	}
	if e == nil {
		e = c.Connect(pos[0], *as, true)
	}
	if e != nil {
		return fail(e)
	}
	// for someone we reach already, the link was one for their changed address: nothing waits for a yes
	if slices.ContainsFunc(before.Reach, func(r hub.Reachable) bool { return r.Name == *as }) {
		if l, print, styled := look.Of(stdout); styled {
			print(l.Good.Render("✓ ") + "Saved the new address of " + l.Bold.Render(look.Clean(*as)) + ".\n")
			return 0
		}
		fmt.Fprintln(stdout, "Saved the new address of "+look.Clean(*as)+".")
		return 0
	}
	checkCode := ""
	if after, e := c.State(); e == nil {
		if i := slices.IndexFunc(after.Pending, func(p hub.PendingLink) bool { return p.Name == *as }); i >= 0 && after.Pending[i].Check != "" {
			checkCode = look.Clean(after.Pending[i].Check)
		}
	}
	if l, print, ok := look.Of(stdout); ok {
		check := ""
		if checkCode != "" {
			check = "    " + l.Dim.Render("Check code: ") + l.Bold.Render(checkCode) + l.Dim.Render(". Verify this code out of band.") + "\n"
		}
		print("\n  " + l.Good.Render("✓ ") + "Requested connection to " + look.Clean(*as) + "'s hub.\n    " + l.Dim.Render("Waiting for approval. Check status with: actum hub --terminal") + "\n" + check)
		return 0
	}
	fmt.Fprintln(stdout, "Request sent. Waiting for approval; check status in actum hub --terminal.")
	if checkCode != "" {
		fmt.Fprintln(stdout, "Check code: "+checkCode+". Verify this code out of band.")
	}
	return 0
}
