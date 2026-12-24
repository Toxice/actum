package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/hub"
	"github.com/toxice/actum/internal/peers"
)

// cmdHub runs the user's agents and their control page until Ctrl+C.
func cmdHub(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("hub", flag.ContinueOnError)
	port := fs.Int("port", 0, "the control page's port (default 7717); the agents' door uses the next one")
	quiet := fs.Bool("no-browser", false, "do not open the page")
	pos, code := parseArgs(fs, args, stderr)
	if code >= 0 {
		return code
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if e := hub.Run(ctx, hub.Options{Files: pos, Port: *port, Open: !*quiet, Out: stdout}); e != nil {
		printErrs(stderr, []*errs.Error{e}, nil, false)
		return 1
	}
	return 0
}

// cmdConnect asks the running hub to connect to the hub behind a link.
func cmdConnect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("connect", flag.ContinueOnError)
	as := fs.String("as", "", "the name you give them")
	pos, code := parseArgs(fs, args, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 1 || *as == "" {
		return usageErr(stderr, "connect needs a link and a name: actum connect <link> --as dana")
	}
	fail := func(e *errs.Error) int {
		printErrs(stderr, []*errs.Error{e}, nil, false)
		return 1
	}
	dir, err := peers.Dir()
	if err != nil {
		return fail(errs.New("internal_error", "no hub folder: "+err.Error(), "set ACTUM_HUB_DIR"))
	}
	c, e := hub.Dial(dir)
	if e == nil {
		e = c.Connect(pos[0], *as, true)
	}
	if e != nil {
		return fail(e)
	}
	fmt.Fprintln(stdout, "Asked. Waiting for their yes; your hub's page shows it.")
	return 0
}
