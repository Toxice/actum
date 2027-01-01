package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"syscall"

	"github.com/toxice/ostio-cli/internal/bridge"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/hub"
	"github.com/toxice/ostio-cli/internal/hub/clean"
	"github.com/toxice/ostio-cli/internal/peers"
)

// cmdHub runs the hub until Ctrl+C.
func cmdHub(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("hub", flag.ContinueOnError)
	port := fs.Int("port", 0, "the control port (default 7717); the agents' door uses the next one")
	pos, code := parseArgs(fs, args, stdout, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 0 {
		return usageErr(stderr, "usage: ostio hub [--port N]\n.act programs are run by Actum now: actum serve "+pos[0])
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if e := hub.Run(ctx, hub.Options{Port: *port, Out: stdout}); e != nil {
		printErrs(stderr, []*errs.Error{e}, nil, false)
		return 1
	}
	return 0
}

// inAgent says whether a primary coding-agent session runs this command.
func inAgent() bool {
	return bridge.InSession(os.Getenv)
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
		return usageErr(stderr, "usage: ostio connect <link> --as <name>")
	}
	fail := func(e *errs.Error) int {
		printErrs(stderr, []*errs.Error{e}, nil, false)
		return 1
	}
	// whom to connect to is the user's own decision
	if inAgent() {
		return fail(errs.New("agent_session", "the hub is not connected inside an agent's session", "connect from a terminal of your own: ostio connect"))
	}
	dir, err := peers.Dir()
	if err != nil {
		return fail(errs.New("internal_error", "no hub folder: "+err.Error(), "set OSTIO_HUB_DIR"))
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
		fmt.Fprintln(stdout, "Saved the new address of "+clean.Text(*as)+".")
		return 0
	}
	checkCode := ""
	if after, e := c.State(); e == nil {
		if i := slices.IndexFunc(after.Pending, func(p hub.PendingLink) bool { return p.Name == *as }); i >= 0 && after.Pending[i].Check != "" {
			checkCode = clean.Text(after.Pending[i].Check)
		}
	}

	fmt.Fprintln(stdout, "Request sent. They allow it in the Ostio app on their computer.")
	if checkCode != "" {
		fmt.Fprintln(stdout, "Check code: "+checkCode+". Verify this code out of band.")
	}
	return 0
}
