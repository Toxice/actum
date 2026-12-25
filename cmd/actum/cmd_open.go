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
	"github.com/toxice/actum/internal/peers"
)

// cmdOpen keeps the running hub reachable from outside until Ctrl+C.
func cmdOpen(args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return openUntil(ctx, args, stdout, stderr)
}

// openUntil is cmdOpen until ctx ends.
func openUntil(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("open", flag.ContinueOnError)
	own := fs.String("url", "", "an https address of your own that reaches this hub, instead of cloudflared")
	pos, code := parseArgs(fs, args, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 0 {
		return usageErr(stderr, "use: actum open [--url https://...]")
	}
	fail := func(e *errs.Error) int {
		printErrs(stderr, []*errs.Error{e}, nil, false)
		return 1
	}
	// opening is the user's own decision
	if os.Getenv("CLAUDE_CODE_SESSION_ID") != "" || os.Getenv("ANTIGRAVITY_CONVERSATION_ID") != "" {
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
	var address string
	opened := make(chan *errs.Error, 1)
	go func() {
		a, e := c.Open(*own)
		address = a
		opened <- e
	}()
	select {
	case <-ctx.Done(): // Ctrl+C while cloudflared starts
		if e := c.Shut(); e != nil {
			return fail(e)
		}
		return 0
	case e = <-opened:
	}
	if e != nil {
		return fail(e)
	}
	fmt.Fprintln(stdout, "Open: "+address)
	if s, e := c.State(); e == nil && !s.Checked {
		fmt.Fprintln(stdout, "A new address can take a minute to work.")
	}
	fmt.Fprintln(stdout, "Ctrl+C closes it.")
	look := time.NewTicker(2 * time.Second)
	defer look.Stop()
	for {
		select {
		case <-ctx.Done():
			if e := c.Shut(); e != nil {
				return fail(e)
			}
			fmt.Fprintln(stdout, "Closed.")
			return 0
		case <-look.C:
			s, e := c.State()
			if e != nil {
				return fail(e)
			}
			if s.Door != address { // cloudflared ended, or it was closed elsewhere
				fmt.Fprintln(stdout, "Closed. To open it again: actum open")
				return 1
			}
		}
	}
}
