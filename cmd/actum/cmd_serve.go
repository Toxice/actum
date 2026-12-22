package main

import (
	"context"
	"flag"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/interp"
	"github.com/toxice/actum/internal/mcpserve"
	v1interp "github.com/toxice/actum/internal/v1/interp"
	"github.com/toxice/actum/internal/v1/serve"
)

// cmdServe serves the program as an MCP server: over stdio by default, or over HTTP (with webhooks and schedules)
// when --http is given. In stdio mode stdout is the protocol, so every message goes to stderr.
func cmdServe(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print errors as JSON")
	addr := fs.String("http", "", "serve over HTTP on this address, for example :8080")
	pos, code := parseArgs(fs, args, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 1 {
		return usageErr(stderr, "serve needs one file")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *addr != "" {
		return serveHTTP(ctx, pos[0], *addr, *asJSON, stderr)
	}
	p, ok := loadChecked(pos[0], true, *asJSON, stderr)
	if !ok {
		return 1
	}
	h, _, ok := realHost(p.Dir, *asJSON, stderr)
	if !ok {
		return 1
	}
	rt := interp.New(p, h)
	defer rt.Close() // closes the host too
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

// serveHTTP still runs v1; Task 15 moves it to v2.
func serveHTTP(ctx context.Context, file, addr string, asJSON bool, stderr io.Writer) int {
	p, ok := loadCheckedV1(file, true, asJSON, stderr)
	if !ok {
		return 1
	}
	h, dataDir, ok := realHost(p.Dir, asJSON, stderr)
	if !ok {
		return 1
	}
	rt := v1interp.New(p, h)
	defer rt.Close()
	if err := serve.Run(ctx, rt, addr, dataDir); err != nil {
		printErrs(stderr, []*errs.Error{asErr(err)}, nil, asJSON)
		return 1
	}
	return 0
}
