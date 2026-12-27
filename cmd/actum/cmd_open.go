package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/hub"
	"github.com/toxice/actum/internal/hub/look"
	"github.com/toxice/actum/internal/peers"
)

// every way the user can end the command closes the hub; SIGHUP is a terminal that is closed
var openSignals = []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}

// Vars so that the tests can shorten them.
var (
	lookEvery = 2 * time.Second
	lookFor   = 10 * time.Second // of looks that fail, before the command gives up
	openWait  = 5 * time.Second  // for the answer of Open, after Ctrl+C
)

// opener is what keepOpen uses of hub.Client.
type opener interface {
	Open(url string) (string, *errs.Error)
	Shut() *errs.Error
	State() (hub.State, *errs.Error)
}

// cmdOpen keeps the running hub reachable from outside until Ctrl+C.
func cmdOpen(args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), openSignals...)
	defer stop()
	return openUntil(ctx, args, stdout, stderr)
}

// openUntil is cmdOpen until ctx ends.
func openUntil(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("open", flag.ContinueOnError)
	own := fs.String("url", "", "an https address of your own that reaches this hub, instead of cloudflared")
	pos, code := parseArgs(fs, args, stdout, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 0 {
		return usageErr(stderr, "usage: actum open [--url https://...]")
	}
	fail := func(e *errs.Error) int {
		printErrs(stderr, []*errs.Error{e}, nil, false)
		return 1
	}
	// opening is the user's own decision
	if inAgent() {
		return fail(errs.New("agent_session", "the hub is not opened inside an agent's session", "open it from a terminal of your own: actum open"))
	}
	dir, err := peers.Dir()
	if err != nil {
		return fail(errs.New("internal_error", "no hub folder: "+err.Error(), "set ACTUM_HUB_DIR"))
	}
	c, e := hub.Dial(dir)
	if e != nil {
		return fail(e)
	}
	return keepOpen(ctx, c, *own, stdout, stderr)
}

// keepOpen opens the hub and watches it until ctx ends or it is closed elsewhere.
func keepOpen(ctx context.Context, c opener, own string, stdout, stderr io.Writer) int {
	fail := func(e *errs.Error) int {
		printErrs(stderr, []*errs.Error{e}, nil, false)
		return 1
	}
	l, print, styled := look.Of(stdout)
	closed := func() {
		if styled {
			print(l.Dim.Render("Closed.") + "\n")
		} else {
			fmt.Fprintln(stdout, "Closed.")
		}
		if own != "" {
			if styled {
				print(l.Dim.Render("Your own tunnel may still lead here; end it too.") + "\n")
			} else {
				fmt.Fprintln(stdout, "Your own tunnel may still lead here; end it too.")
			}
		}
	}
	var address string
	var e *errs.Error
	opened := make(chan *errs.Error, 1)
	go func() {
		a, e := c.Open(own)
		address = a
		opened <- e
	}()
	select {
	case <-ctx.Done(): // Ctrl+C while cloudflared starts
		e = c.Shut()
		select { // the close may have overtaken the open: close again after its answer
		case <-opened:
		case <-time.After(openWait):
		}
		if again := c.Shut(); again != nil {
			e = again
		}
		if e != nil {
			return fail(e)
		}
		closed()
		return 0
	case e = <-opened:
	}
	if e != nil {
		return fail(e)
	}
	if styled {
		print(l.Good.Render("✓ ") + l.Bold.Render("Open: ") + l.Accent.Underline(true).Render(address) + "\n")
		if s, e := c.State(); e == nil && !s.Checked {
			print(l.Dim.Render("A new address can take a minute to work.") + "\n")
		}
		print(l.Faint.Render("Ctrl+C closes it.") + "\n")
	} else {
		fmt.Fprintln(stdout, "Open: "+address)
		if s, e := c.State(); e == nil && !s.Checked {
			fmt.Fprintln(stdout, "A new address can take a minute to work.")
		}
		fmt.Fprintln(stdout, "Ctrl+C closes it.")
	}
	look := time.NewTicker(lookEvery)
	defer look.Stop()
	var failing time.Time // since when the looks fail
	for {
		select {
		case <-ctx.Done():
			if e := c.Shut(); e != nil {
				return fail(e)
			}
			closed()
			return 0
		case <-look.C:
			s, e := c.State()
			if e != nil {
				if failing.IsZero() {
					failing = time.Now()
				}
				if time.Since(failing) < lookFor {
					continue
				}
				_ = c.Shut() // the error below holds either way
				return fail(errs.New(e.Code, "the hub may still be open to the internet, as it does not answer: "+e.Message, "see it with: actum hub --terminal; "+e.Fix))
			}
			failing = time.Time{}
			if s.Door != address { // cloudflared ended, or it was closed elsewhere
				closed()
				fmt.Fprintln(stdout, "Run actum open to reopen.")
				return 1
			}
		}
	}
}
