package main

import (
	"context"
	"flag"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/interp"
	"github.com/toxice/ostio-cli/internal/mcpserve"
	"github.com/toxice/ostio-cli/internal/serve"
)

// cmdServe serves the program as an MCP server: over stdio by default, or over HTTP (with webhooks and schedules)
// when --http is given. In stdio mode stdout is the protocol, so every message goes to stderr.
func cmdServe(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print errors as JSON")
	addr := fs.String("http", "", "serve over HTTP on this address, for example :8080")
	pos, code := parseArgs(fs, args, stdout, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 1 {
		return usageErr(stderr, "usage: ostio serve <file.act> [--json] [--http ADDR]")
	}
	p, ok := loadChecked(pos[0], true, *asJSON, stderr)
	if !ok {
		return 1
	}
	h, dataDir, ok := realHost(p.Dir, *asJSON, stderr)
	if !ok {
		return 1
	}
	rt := interp.New(p, h)
	defer rt.Close() // closes the host too
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *addr != "" {
		if err := serve.Run(ctx, rt, *addr, dataDir); err != nil {
			printErrs(stderr, []*errs.Error{asErr(err)}, rt.ScrubText, *asJSON)
			return 1
		}
		return 0
	}
	if e := rt.CheckSettings(); e != nil {
		printErrs(stderr, []*errs.Error{e}, rt.ScrubText, *asJSON)
		return 1
	}
	if err := mcpserve.ServeStdio(ctx, mcpserve.Build(rt)); err != nil && ctx.Err() == nil {
		printErrs(stderr, []*errs.Error{errs.New("mcp_error", rt.ScrubText(err.Error()), "check that the client speaks MCP over stdio")}, nil, *asJSON)
		return 1
	}
	return 0
}
