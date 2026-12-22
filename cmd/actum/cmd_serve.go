package main

import (
	"context"
	"flag"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/host"
	"github.com/toxice/actum/internal/v1/interp"
	"github.com/toxice/actum/internal/v1/mcpserve"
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
	p, ok := loadCheckedV1(pos[0], true, *asJSON, stderr)
	if !ok {
		return 1
	}
	dotenv, derr := host.LoadDotEnv(filepath.Join(p.Dir, ".env"))
	if derr != nil {
		printErrs(stderr, []*errs.Error{asErr(derr)}, nil, *asJSON)
		return 1
	}
	dataDir := os.Getenv("ACTUM_DATA_DIR")
	if dataDir == "" {
		dataDir = filepath.Join(p.Dir, ".actum")
	}
	rt := interp.New(p, host.NewReal(dataDir, dotenv))
	defer rt.Close() // closes the host too
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *addr != "" {
		if err := serve.Run(ctx, rt, *addr, dataDir); err != nil {
			printErrs(stderr, []*errs.Error{asErr(err)}, nil, *asJSON)
			return 1
		}
		return 0
	}
	if err := mcpserve.ServeStdio(ctx, mcpserve.Build(rt)); err != nil && ctx.Err() == nil {
		printErrs(stderr, []*errs.Error{errs.New("mcp_error", rt.ScrubText(err.Error()), "check that the client speaks MCP over stdio")}, nil, *asJSON)
		return 1
	}
	return 0
}
