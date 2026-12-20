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
	"github.com/toxice/actum/internal/interp"
	"github.com/toxice/actum/internal/mcpserve"
)

// cmdServe serves the program as an MCP server over stdio. stdout is the protocol, so every message goes to stderr.
func cmdServe(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print errors as JSON")
	pos, code := parseArgs(fs, args, stderr)
	if code >= 0 {
		return code
	}
	if len(pos) != 1 {
		return usageErr(stderr, "serve needs one file")
	}
	p, ok := loadChecked(pos[0], true, *asJSON, stderr)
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
	if err := mcpserve.ServeStdio(ctx, mcpserve.Build(rt)); err != nil && ctx.Err() == nil {
		printErrs(stderr, []*errs.Error{errs.New("mcp_error", rt.ScrubText(err.Error()), "check that the client speaks MCP over stdio")}, nil, *asJSON)
		return 1
	}
	return 0
}
